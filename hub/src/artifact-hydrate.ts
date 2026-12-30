/** Moves bodies between a node's fetch reply and the stored artifacts it names. */
import { base64ToBytes, encodeBodyForWire } from './bytes';
import { SizeCappedCache } from './size-capped-cache';
import {
  type ArtifactRetention,
  readVerifiedArtifactFromR2,
  writeArtifactToR2,
} from './storage';
import { callCoreWasm } from './wasm-bridge';

/** The text of all bodies in one reply, below the 20 MiB a caller is promised as the most. */
export const INLINE_HYDRATION_BUDGET_BYTES = 18 << 20;

interface DecodedArtifact {
  retention: ArtifactRetention;
  blobSha256: string;
  contentSha256: string;
  bytes: Uint8Array;
}

/** Bodies that just arrived. A node's reply follows its uploads, so most need not be read back from R2. */
const DECODED_TTL_MS = 15_000;
const MAX_DECODED_BYTES = 1 << 20;
let decodedByBucket = new WeakMap<object, SizeCappedCache<DecodedArtifact & { expiresAt: number }>>();

export function resetDecodedArtifactsForTests(): void {
  decodedByBucket = new WeakMap();
}

export function rememberDecodedArtifact(bucket: R2Bucket, artifact: DecodedArtifact, now: number): void {
  const size = artifact.bytes.byteLength;
  if (size === 0 || size > MAX_DECODED_BYTES) return;
  let cache = decodedByBucket.get(bucket);
  if (!cache) decodedByBucket.set(bucket, (cache = new SizeCappedCache(16, 8 << 20)));
  cache.set(`${artifact.retention}:${artifact.blobSha256}`, { ...artifact, expiresAt: now + DECODED_TTL_MS }, size);
}

function recallDecoded(bucket: R2Bucket, { blobSha256, contentSha256 }: ReplyArtifact): Uint8Array | null {
  const cache = decodedByBucket.get(bucket);
  const hit = cache?.get(`transient:${blobSha256}`) ?? cache?.get(`stored:${blobSha256}`);
  if (!hit || hit.expiresAt <= Date.now() || (contentSha256 && hit.contentSha256 !== contentSha256)) return null;
  return hit.bytes;
}

interface ReplyArtifact {
  blobSha256?: string;
  contentSha256?: string;
  contentBytes?: number;
  retention?: string;
}

interface ReplyResult {
  id?: string;
  kind?: string;
  outcome?: string;
  truncated?: boolean;
  body?: unknown;
  bodyBase64?: unknown;
  bodyEncoding?: 'utf-8' | 'base64';
  bodyOmitted?: boolean;
  extractedOnNode?: boolean;
  artifactError?: string;
  artifactSet?: unknown;
  artifact?: ReplyArtifact & Record<string, unknown>;
}

function parseReply(text: string): { results: Array<ReplyResult | null> } | null {
  try {
    const reply = JSON.parse(text) as { results?: unknown } | null;
    return Array.isArray(reply?.results) ? (reply as { results: ReplyResult[] }) : null;
  } catch {
    return null;
  }
}

function utf8Length(text: string): number {
  let bytes = 0;
  for (let at = 0; at < text.length; at += 1 << 20) bytes += new TextEncoder().encode(text.slice(at, at + (1 << 20))).byteLength;
  return bytes;
}

/**
 * Puts stored bodies back into a fetch reply, up to `budgetBytes` in all and `maxPerItemBytes` each. A body left out gets
 * `bodyOmitted: true` and keeps its `artifact`, so the caller can page it. Binary results and those in `wholeBodyIds`
 * are exempt from the limit per item.
 */
export async function hydrateReplyBodiesFromR2(
  replyText: string,
  bucket: R2Bucket,
  budgetBytes = INLINE_HYDRATION_BUDGET_BYTES,
  maxPerItemBytes = Infinity,
  wholeBodyIds?: ReadonlySet<string>,
): Promise<string> {
  const reply = parseReply(replyText);
  if (!reply || !reply.results.some((r) => Boolean(r?.artifact?.blobSha256))) return replyText;

  const perItemBytes = Number.isFinite(maxPerItemBytes) && maxPerItemBytes > 0 ? maxPerItemBytes : 0;
  const { load, omitted, left } = callCoreWasm<{ load: number[]; omitted: number[]; left: number }>('inline_bodies', {
    budgetBytes,
    perItemBytes,
    results: reply.results.map((r) => ({
      bytes:
        (typeof r?.body === 'string' ? utf8Length(r.body) : 0) +
        (typeof r?.bodyBase64 === 'string' ? r.bodyBase64.length : 0),
      hasArtifactBlob: Boolean(r?.artifact?.blobSha256),
      hasBodyString: typeof r?.body === 'string',
      hasBodyBase64: typeof r?.bodyBase64 === 'string' && r.bodyBase64.length > 0,
      contentBytes: r?.artifact?.contentBytes ?? 0,
      whole: r?.kind === 'binary' || (r?.id !== undefined && wholeBodyIds?.has(r.id)),
      extracted: r?.extractedOnNode === true,
    })),
  });
  if (omitted.length === 0) return replyText;
  for (const i of omitted) reply.results[i]!.bodyOmitted = true;

  let room = Math.max(0, left);
  for (const i of load) {
    const r = reply.results[i] as ReplyResult & { artifact: ReplyArtifact & { blobSha256: string } };
    const { artifact } = r;
    const whole = r?.kind === 'binary' || (r?.id !== undefined && Boolean(wholeBodyIds?.has(r.id)));
    let bytes = recallDecoded(bucket, artifact);
    if (!bytes) {
      const loaded = await readVerifiedArtifactFromR2({
        bucket,
        blobSha256: artifact.blobSha256,
        preferredRetention: artifact.retention === 'stored' ? 'stored' : 'transient',
        expectedContentSha256: artifact.contentSha256,
      });
      if (!loaded.ok) {
        r.artifactError = loaded.error;
        continue;
      }
      ({ bytes } = loaded);
    }
    if (!whole && perItemBytes > 0 && bytes.byteLength > perItemBytes) continue;
    const encoded = encodeBodyForWire(bytes);
    const size = encoded.bodyEncoding === 'base64' ? encoded.body.length : bytes.byteLength;
    if (size > room || (!whole && perItemBytes > 0 && size > perItemBytes)) continue;
    Object.assign(r, encoded);
    delete r.bodyOmitted;
    room -= size;
  }
  return JSON.stringify(reply);
}

/**
 * Stores the successful bodies of a reply, so that the caller can page them. For the owner those are the bodies of nodes
 * without artifact upload, which have no artifact yet. For a member (`tenant`) they are all bodies, under the member's own key.
 */
export async function storeReplyBodies(
  replyText: string,
  bucket: R2Bucket,
  { retention, tenant }: { retention: ArtifactRetention; tenant?: { userId: string; keepBodies: boolean } },
): Promise<string> {
  const reply = parseReply(replyText);
  if (!reply) return replyText;
  const plan = callCoreWasm<{
    store: number[];
    maxContentBytes: number;
    stripBody: boolean;
    artifactMeta: Record<string, unknown>;
  }>('inline_bodies_store', {
    candidates: reply.results.map((r) => ({
      outcome: typeof r?.outcome === 'string' ? r.outcome : '',
      hasBodyString: typeof r?.body === 'string',
      bodyNonEmpty: typeof r?.body === 'string' && r.body.length > 0,
      hasArtifact: Boolean(r?.artifact),
      hasArtifactSet: Boolean(r?.artifactSet),
      truncated: r?.truncated === true,
    })),
    retention,
    hasTenant: Boolean(tenant),
    keepBodies: Boolean(tenant?.keepBodies),
  });
  if (plan.store.length === 0) return replyText;
  const storeSet = new Set(plan.store);
  let inlineBudget = INLINE_HYDRATION_BUDGET_BYTES;
  for (let idx = 0; idx < reply.results.length; idx++) {
    if (storeSet.has(idx)) continue;
    const other = reply.results[idx];
    if (typeof other?.body === 'string') inlineBudget -= utf8Length(other.body);
    if (typeof other?.bodyBase64 === 'string') inlineBudget -= other.bodyBase64.length;
  }
  inlineBudget = Math.max(0, inlineBudget);

  let changed = false;
  for (const i of plan.store) {
    const r = reply.results[i]!;
    const body = r.body as string;
    const bodyWireBytes = r.bodyEncoding === 'base64' ? body.length : utf8Length(body);
    let storedOk = false;
    try {
      const rawBytes = r.bodyEncoding === 'base64' ? base64ToBytes(body) : new TextEncoder().encode(body);
      if (rawBytes.byteLength > plan.maxContentBytes) {
        if (r.artifact) {
          delete r.artifact;
          changed = true;
        }
        if (plan.stripBody || bodyWireBytes > inlineBudget) {
          delete r.body;
          delete r.bodyBase64;
          delete r.bodyEncoding;
          r.bodyOmitted = true;
          r.artifactError = 'storage_failed';
          changed = true;
        } else {
          inlineBudget -= bodyWireBytes;
        }
        continue;
      }
      const stored = await writeArtifactToR2({
        bucket, rawBytes, retention, ...(tenant ? { userId: tenant.userId, privateOnly: true } : {}),
      });
      r.artifact = { ...stored, contentBytes: rawBytes.byteLength, ...plan.artifactMeta };
      changed = true;
      storedOk = true;
    } catch {
      // Never leave unscoped/unverified node-claimed artifact metadata when R2 storage fails.
      if (r.artifact) {
        delete r.artifact;
      }
      r.artifactError = 'storage_failed';
      changed = true;
      if (plan.stripBody || bodyWireBytes > inlineBudget) {
        delete r.body;
        delete r.bodyBase64;
        delete r.bodyEncoding;
        r.bodyOmitted = true;
      } else {
        inlineBudget -= bodyWireBytes;
      }
      continue;
    }
    if (storedOk) {
      if (plan.stripBody) {
        delete r.body;
        delete r.bodyBase64;
        delete r.bodyEncoding;
        r.bodyOmitted = true;
      } else {
        inlineBudget = Math.max(0, inlineBudget - bodyWireBytes);
      }
    }
  }
  return changed ? JSON.stringify(reply) : replyText;
}
