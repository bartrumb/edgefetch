/**
 * R2 manifest writer + idempotent `IngestWorkflow` (`META` D1 tracking in chunks of 50 statements per `db.batch()`,
 * plus scheduled 90-day `fetches` history pruning).
 *
 * Follows Cloudflare Workflows & D1 limits strictly:
 *  - Workflow event & step return payloads stay tiny (< 8 KiB counts/keys; full manifests live in R2 `tmp/manifests/<jobId>.json`).
 *  - Every D1 write uses unique constraints (`ON CONFLICT DO UPDATE`) so Workflow retries and duplicate runs are 100% idempotent.
 *  - `fetches` never stores URL query strings or bodies (linking to `pages.id`).
 */
import { base64ToBytes, bytesToHex, sha256Hex } from './bytes';
import { applyHubSecretOverlayFromBinding } from './hub-secrets';
import { WorkflowEntrypoint, type WorkflowEvent, type WorkflowStep } from 'cloudflare:workers';
import { isPage } from './node-page';
import { D1FtsSearchIndex, isCollectionKey } from './search-index';
import { deriveMarkdownDocument } from './stored-pages';
import {
  MAX_ARTIFACT_CONTENT_BYTES,
  isValidSha256Hex,
  r2ArtifactKey,
  r2ManifestKey,
  type ArtifactRetention,
  type IngestWorkflowParams,
  type OptionalStorageBindings,
} from './storage';
import { callCoreWasm } from './wasm-bridge';

const TRACK_BATCH_CHUNK = 25; // Up to 3 statements per item (artifact + page + fetch) = <= 75 statements per D1 batch()
const FETCH_RETENTION_MS = 90 * 24 * 60 * 60_000; // 90-day default fetch history retention

export interface ManifestResultItem {
  id: string;
  url: string;
  kind?: string;
  status?: number;
  outcome?: string;
  problem?: string;
  contentType?: string;
  etag?: string;
  lastModified?: string;
  attempts?: number;
  durationMs?: number;
  timing?: {
    ttfbMs?: number;
  };
  contentSha256?: string;
  artifact?: {
    blobSha256: string;
    contentSha256: string;
    contentBytes: number;
    storedBytes: number;
    encoding: 'gzip';
    retention: ArtifactRetention;
  };
}

export interface JobManifest {
  jobId: string;
  via: string;
  siteId?: string;
  crawlId?: string;
  collectionId?: string;
  fetchedAt: number;
  results: ManifestResultItem[];
}

/**
 * Strips inline `body` fields from a completed reply and writes a compact JSON manifest to `tmp/manifests/<jobId>.json` in R2.
 */
export async function writeJobManifestToR2(params: {
  bucket: R2Bucket;
  jobId: string;
  via: string;
  siteId?: string;
  crawlId?: string;
  collectionId?: string;
  rawReplyText: string;
  now?: number;
}): Promise<{ ok: true; manifestKey: string; itemCount: number } | { ok: false; error: string }> {
  let parsed: { results?: Array<Record<string, unknown>> };
  try {
    parsed = JSON.parse(params.rawReplyText) as typeof parsed;
  } catch {
    return { ok: false, error: 'invalid_reply_json' };
  }
  if (!Array.isArray(parsed.results) || parsed.results.length === 0) {
    return { ok: false, error: 'empty_results' };
  }

  const { kept } = callCoreWasm<{ kept: Array<{ item: ManifestResultItem; from: number; needsHash: boolean }> }>('ingest_items', {
    results: parsed.results.map((r) => ({
      fields: Object.fromEntries(KEPT_FIELDS.map((name) => [name, r?.[name]])),
      body: hasInlineBody(r) ? 'inline' : r?.body === '' ? 'empty' : '',
    })),
  });
  const cleanItems: ManifestResultItem[] = [];
  for (const { item, from, needsHash } of kept) {
    const contentSha256 = needsHash ? await hashOfBody(parsed.results[from]!) : undefined;
    cleanItems.push(contentSha256 ? { ...item, contentSha256 } : item);
  }

  if (cleanItems.length === 0) {
    return { ok: false, error: 'no_valid_items' };
  }

  const manifest: JobManifest = {
    jobId: params.jobId,
    via: params.via,
    ...(params.siteId ? { siteId: params.siteId } : {}),
    ...(params.crawlId ? { crawlId: params.crawlId } : {}),
    ...(params.collectionId && isCollectionKey(params.collectionId) ? { collectionId: params.collectionId } : {}),
    fetchedAt: params.now ?? Date.now(),
    results: cleanItems,
  };

  const manifestKey = r2ManifestKey(params.jobId);
  await params.bucket.put(manifestKey, JSON.stringify(manifest), {
    httpMetadata: { contentType: 'application/json' },
  });
  return { ok: true, manifestKey, itemCount: cleanItems.length };
}

/** The fields of a result that the manifest can keep. A body is too large for a WASM call, and only its hash is kept. */
const KEPT_FIELDS = [
  'id', 'url', 'kind', 'status', 'outcome', 'problem', 'contentType', 'etag', 'lastModified', 'attempts', 'durationMs',
  'timing', 'contentSha256', 'artifact', 'truncated', 'bodyOmitted',
];

const hasInlineBody = (r: Record<string, unknown> | undefined): boolean =>
  (typeof r?.body === 'string' && r.body !== '') || (typeof r?.bodyBase64 === 'string' && r.bodyBase64 !== '');

async function hashOfBody(r: Record<string, unknown>): Promise<string | undefined> {
  const text = typeof r.body === 'string' ? r.body : '';
  const encoded = text ? (r.bodyEncoding === 'base64' ? text : '') : r.bodyBase64;
  if (typeof encoded !== 'string' || !encoded) return sha256Hex(text);
  try {
    return await sha256Hex(base64ToBytes(encoded));
  } catch {
    return undefined; // not base64
  }
}

export async function loadManifestFromR2(bucket: R2Bucket, manifestKey: string): Promise<JobManifest> {
  const obj = await bucket.get(manifestKey);
  if (!obj) {
    throw new Error(`manifest not found in R2: ${manifestKey}`);
  }
  const parsed = (await obj.json()) as JobManifest;
  if (!parsed || typeof parsed.jobId !== 'string' || !Array.isArray(parsed.results)) {
    throw new Error(`invalid manifest payload at ${manifestKey}`);
  }
  return parsed;
}

/** What a database row says about an item beyond the item's own fields (`internal/ingest`). */
interface ItemRow {
  host: string;
  robots: string;
  problem: string | null;
  contentSha256: string | null;
  artifactKey?: string;
  forgetsOther: boolean;
}

const pageIdOf = async (url: string): Promise<string> => `pg_${(await sha256Hex(url)).slice(0, 32)}`;

/**
 * Writes one chunk (<= 25 items) of `JobManifest` into `META` D1 inside a single atomic `db.batch()`.
 * Idempotent under retries: re-running the same `(jobId, requestId)` updates in place without creating duplicates.
 */
export async function trackManifestChunkInMetaD1(
  metaDb: D1Database,
  manifest: Pick<JobManifest, 'jobId' | 'via' | 'siteId' | 'crawlId' | 'fetchedAt'>,
  items: ManifestResultItem[],
): Promise<{ tracked: number; rowsWritten: number }> {
  const stmts: D1PreparedStatement[] = [];
  const now = manifest.fetchedAt;

  const { rows } = callCoreWasm<{ rows: Array<ItemRow | null> }>('ingest_rows', {
    via: manifest.via,
    items: items.map(({ url, outcome, status, problem, etag, lastModified, contentSha256, artifact }) => ({
      url, outcome: outcome ?? 'error', status, problem, etag, lastModified, contentSha256, artifact,
    })),
  });

  for (const [i, item] of items.entries()) {
    const row = rows[i];
    if (!row) continue;
    const { host, contentSha256: contentSha } = row;
    const pageId = await pageIdOf(item.url);
    const fetchId = `ft_${(await sha256Hex(`${manifest.jobId}:${item.id}`)).slice(0, 32)}`;
    const artifactContentSha = item.artifact?.contentSha256 ?? null;
    const blobSha = item.artifact?.blobSha256 ?? null;
    const forgetsOther = row.forgetsOther ? 1 : 0;

    if (item.artifact) {
      stmts.push(
        metaDb
          .prepare(
            `INSERT INTO artifacts
             (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, created_at, last_seen_at)
             VALUES (?, ?, ?, ?, 'gzip', ?, ?, ?, ?, ?)
             ON CONFLICT(blob_sha256) DO UPDATE SET
               last_seen_at = MAX(artifacts.last_seen_at, excluded.last_seen_at),
               retention = CASE WHEN artifacts.retention = 'stored' OR excluded.retention = 'stored' THEN 'stored' ELSE 'transient' END`,
          )
          .bind(
            item.artifact.blobSha256,
            item.artifact.contentSha256,
            row.artifactKey,
            item.artifact.retention,
            item.artifact.storedBytes,
            item.artifact.contentBytes,
            item.contentType ?? null,
            now,
            now,
          ),
      );
    }

    stmts.push(
      metaDb
        .prepare(
          `INSERT INTO pages
           (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
           ON CONFLICT(url) DO UPDATE SET
             latest_fetch_id = excluded.latest_fetch_id,
             latest_status = excluded.latest_status,
             latest_outcome = excluded.latest_outcome,
             etag = CASE
               WHEN excluded.latest_content_sha256 IS NOT NULL THEN
                 CASE
                   WHEN pages.latest_content_sha256 IS excluded.latest_content_sha256 THEN COALESCE(excluded.etag, pages.etag)
                   ELSE excluded.etag
                 END
               WHEN excluded.latest_status = 304 THEN COALESCE(excluded.etag, pages.etag)
               WHEN ? = 1 THEN
                 CASE
                   WHEN ? IS NOT NULL AND pages.latest_content_sha256 IS ? THEN COALESCE(excluded.etag, pages.etag)
                   ELSE NULL
                 END
               ELSE pages.etag
             END,
             last_modified = CASE
               WHEN excluded.latest_content_sha256 IS NOT NULL THEN
                 CASE
                   WHEN pages.latest_content_sha256 IS excluded.latest_content_sha256 THEN COALESCE(excluded.last_modified, pages.last_modified)
                   ELSE excluded.last_modified
                 END
               WHEN excluded.latest_status = 304 THEN COALESCE(excluded.last_modified, pages.last_modified)
               WHEN ? = 1 THEN
                 CASE
                   WHEN ? IS NOT NULL AND pages.latest_content_sha256 IS ? THEN COALESCE(excluded.last_modified, pages.last_modified)
                   ELSE NULL
                 END
               ELSE pages.last_modified
             END,
             last_fetched_at = MAX(COALESCE(pages.last_fetched_at, 0), excluded.last_fetched_at),
             last_changed_at = CASE
               WHEN excluded.latest_content_sha256 IS NOT NULL AND pages.latest_content_sha256 IS NOT excluded.latest_content_sha256
                 THEN excluded.last_changed_at
               ELSE pages.last_changed_at
             END,
             latest_content_sha256 = CASE
               WHEN excluded.latest_content_sha256 IS NOT NULL THEN excluded.latest_content_sha256
               WHEN excluded.latest_status = 304 THEN pages.latest_content_sha256
               WHEN ? = 1 AND (? IS NULL OR pages.latest_content_sha256 IS NOT ?) THEN NULL
               ELSE pages.latest_content_sha256
             END`,
        )
        .bind(
          pageId,
          item.url,
          host,
          fetchId,
          item.status ?? 0,
          item.outcome ?? 'error',
          artifactContentSha,
          item.etag ?? null,
          item.lastModified ?? null,
          now,
          now,
          artifactContentSha ? now : null,
          forgetsOther,
          contentSha,
          contentSha,
          forgetsOther,
          contentSha,
          contentSha,
          forgetsOther,
          contentSha,
          contentSha,
        ),
    );

    stmts.push(
      metaDb
        .prepare(
          `INSERT INTO fetches
           (id, job_id, request_id, crawl_id, page_id, site_id, via, final_host, status, outcome, robots_decision, problem, attempts, duration_ms, ttfb_ms, content_sha256, blob_sha256, fetched_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
           ON CONFLICT(job_id, request_id) DO UPDATE SET
             status = excluded.status,
             outcome = excluded.outcome,
             duration_ms = excluded.duration_ms,
             content_sha256 = COALESCE(excluded.content_sha256, fetches.content_sha256),
             blob_sha256 = COALESCE(excluded.blob_sha256, fetches.blob_sha256)`,
        )
        .bind(
          fetchId,
          manifest.jobId,
          item.id,
          manifest.crawlId ?? null,
          pageId,
          manifest.siteId ?? null,
          manifest.via,
          host,
          item.status ?? 0,
          item.outcome ?? 'error',
          row.robots,
          row.problem,
          item.attempts ?? 1,
          item.durationMs ?? 0,
          item.timing?.ttfbMs ?? null,
          contentSha,
          blobSha,
          now,
        ),
    );
  }

  if (stmts.length === 0) return { tracked: 0, rowsWritten: 0 };
  const batchRes = await metaDb.batch(stmts);
  const rowsWritten = batchRes.reduce((sum, r) => sum + (r.meta?.rows_written ?? 0), 0);
  return { tracked: items.length, rowsWritten };
}

interface StoredBody {
  blobSha256: string;
  contentSha256: string;
  contentBytes: number;
  contentType?: string;
  url?: string;
}

interface IndexPage {
  pageId: string;
  url: string;
  contentSha256: string;
  fetchedAt: number;
}

export type ArtifactRejectionReason =
  | 'decompression_limit_exceeded'
  | 'content_hash_mismatch'
  | 'content_bytes_mismatch'
  | 'corrupt_gzip';

export type ArtifactVerificationResult =
  | {
      status: 'verified';
      blobSha256: string;
      contentSha256: string;
      contentBytes: number;
      alreadyVerified: boolean;
      uncompressedBytes?: Uint8Array;
    }
  | {
      status: 'expired';
      blobSha256: string;
      error: 'artifact_expired';
    }
  | {
      status: 'rejected';
      blobSha256: string;
      reason: ArtifactRejectionReason;
    };

export interface IngestPipelineOptions {
  maxContentBytes?: number;
  now?: number;
  searchWarnBytes?: number;
  searchMaxBytes?: number;
  searchInitialSizeBytes?: number;
  onSearchCapacityWarning?: (sizeBytes: number) => Promise<void> | void;
  onArtifactRejected?: (info: {
    jobId: string;
    siteId?: string;
    blobSha256: string;
    claimedContentSha256: string;
    reason: ArtifactRejectionReason;
  }) => Promise<void> | void;
}

/**
 * Checks whether at least one stored artifact in `META` D1 with `content_sha256` has passed streaming decompression
 * and SHA-256 verification (`verified_at IS NOT NULL`). Extraction (`S6`) and `SEARCH` indexing (`S7`) MUST check this
 * before reusing cached/stored content so unverified agent claims are never trusted.
 */
export async function isContentVerifiedInMetaD1(metaDb: D1Database, contentSha256: string): Promise<boolean> {
  if (!isValidSha256Hex(contentSha256)) return false;
  const row = await metaDb
    .prepare('SELECT 1 AS ok FROM artifacts WHERE content_sha256 = ? AND verified_at IS NOT NULL LIMIT 1')
    .bind(contentSha256)
    .first<{ ok: number }>();
  return row?.ok === 1;
}

async function rejectPoisonedArtifact(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  blobSha256: string;
  claimedContentSha256: string;
  reason: ArtifactRejectionReason;
}): Promise<void> {
  const { bucket, metaDb, blobSha256, claimedContentSha256, reason } = params;
  // Delete both raw/ and tmp/ keys from R2 so a poisoned or gzip-bomb payload can never be hydrated or reused.
  await Promise.all([
    bucket.delete(r2ArtifactKey('stored', blobSha256)).catch(() => undefined),
    bucket.delete(r2ArtifactKey('transient', blobSha256)).catch(() => undefined),
  ]);

  // Scrub FK references in `fetches`, clear unbacked `pages.latest_content_sha256`, and remove the bad `artifacts` row.
  await metaDb.batch([
    metaDb
      .prepare(
        `UPDATE fetches
         SET blob_sha256 = NULL,
             content_sha256 = NULL,
             outcome = 'error',
             problem = ?
         WHERE blob_sha256 = ?`,
      )
      .bind(`artifact verification failed: ${reason}`, blobSha256),
    metaDb
      .prepare(
        `UPDATE pages
         SET latest_content_sha256 = NULL
         WHERE latest_content_sha256 = ?
           AND NOT EXISTS (
             SELECT 1 FROM artifacts
             WHERE content_sha256 = ? AND blob_sha256 != ? AND verified_at IS NOT NULL
           )`,
      )
      .bind(claimedContentSha256, claimedContentSha256, blobSha256),
    metaDb.prepare('DELETE FROM artifacts WHERE blob_sha256 = ?').bind(blobSha256),
  ]);
}

/**
 * Streams a `stored` R2 gzip artifact through `DecompressionStream('gzip')` -> bounded byte cap -> `crypto.DigestStream('SHA-256')`
 * in O(chunk) memory without buffering 16 MiB in the Worker isolate.
 *  - Sets `artifacts.verified_at` in `META` D1 when `SHA-256(uncompressed)` and `contentBytes` match the agent's claim.
 *  - Deletes the R2 object and scrubs `META` D1 if decompression exceeds `maxContentBytes`, gzip is corrupt, or hashes mismatch.
 *  - Returns `{ status: 'expired', error: 'artifact_expired' }` cleanly if the R2 object is missing/expired.
 */
export async function verifyStoredArtifact(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  blobSha256: string;
  expectedContentSha256: string;
  expectedContentBytes?: number;
  maxContentBytes?: number;
  captureBytesMax?: number;
  now?: number;
}): Promise<ArtifactVerificationResult> {
  const {
    bucket,
    metaDb,
    blobSha256,
    expectedContentSha256,
    expectedContentBytes,
    maxContentBytes = MAX_ARTIFACT_CONTENT_BYTES,
    captureBytesMax = 0,
    now = Date.now(),
  } = params;

  const existingRow = await metaDb
    .prepare('SELECT content_sha256, content_bytes, verified_at, retention FROM artifacts WHERE blob_sha256 = ? LIMIT 1')
    .bind(blobSha256)
    .first<{ content_sha256: string; content_bytes: number; verified_at: number | null; retention?: string | null }>();

  const claimed = { sha256: expectedContentSha256, bytes: expectedContentBytes ?? null };
  const recorded = existingRow && {
    sha256: existingRow.content_sha256, bytes: existingRow.content_bytes, verified: existingRow.verified_at !== null,
  };
  // Go decides (`internal/ingest`): a false claim about a body never removes one that is what its record says.
  const judge = (read?: { sha256: string; bytes: number }) =>
    callCoreWasm<{ status: string; reason?: ArtifactRejectionReason; stamp?: boolean; delete?: boolean }>('ingest_judge', { claimed, recorded, read });
  if (existingRow && existingRow.verified_at !== null) {
    const known = judge();
    if (known.status === 'rejected') return { status: 'rejected', blobSha256, reason: known.reason! };
    if (captureBytesMax <= 0) {
      return {
        status: 'verified', blobSha256, contentSha256: existingRow.content_sha256, contentBytes: existingRow.content_bytes, alreadyVerified: true,
      };
    }
  }

  const primaryTier: ArtifactRetention = existingRow?.retention === 'transient' ? 'transient' : 'stored';
  const fallbackTier: ArtifactRetention = primaryTier === 'stored' ? 'transient' : 'stored';
  let obj = await bucket.get(r2ArtifactKey(primaryTier, blobSha256));
  if (!obj) {
    obj = await bucket.get(r2ArtifactKey(fallbackTier, blobSha256));
  }
  if (!obj) {
    return { status: 'expired', blobSha256, error: 'artifact_expired' };
  }

  const DigestStreamCtor = (
    crypto as unknown as {
      DigestStream?: new (algo: string) => WritableStream<Uint8Array> & { readonly digest: Promise<ArrayBuffer> };
    }
  ).DigestStream;
  let fallbackChunks: Uint8Array[] | null = null;
  let resolveFallbackDigest: ((buf: ArrayBuffer) => void) | null = null;
  const digestStream: WritableStream<Uint8Array> & { readonly digest: Promise<ArrayBuffer> } = DigestStreamCtor
    ? new DigestStreamCtor('SHA-256')
    : (() => {
        fallbackChunks = [];
        const digest = new Promise<ArrayBuffer>((res) => {
          resolveFallbackDigest = res;
        });
        const ws = new WritableStream<Uint8Array>({
          write(chunk) {
            fallbackChunks!.push(new Uint8Array(chunk));
          },
          async close() {
            const total = fallbackChunks!.reduce((acc, c) => acc + c.byteLength, 0);
            const joined = new Uint8Array(total);
            let off = 0;
            for (const c of fallbackChunks!) {
              joined.set(c, off);
              off += c.byteLength;
            }
            fallbackChunks = null;
            resolveFallbackDigest!(await crypto.subtle.digest('SHA-256', joined));
          },
        });
        return Object.assign(ws, { digest });
      })();
  const digestWriter = digestStream.getWriter();
  const decompressed = obj.body.pipeThrough(new DecompressionStream('gzip') as unknown as TransformStream<Uint8Array, Uint8Array>);
  const reader = decompressed.getReader();

  let totalBytes = 0;
  let capturedChunks: Uint8Array[] | null = captureBytesMax > 0 ? [] : null;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        totalBytes += value.byteLength;
        if (totalBytes > maxContentBytes) {
          await reader.cancel('decompression bomb cap exceeded').catch(() => undefined);
          await digestWriter.abort('decompression bomb cap exceeded').catch(() => undefined);
          await rejectPoisonedArtifact({
            bucket,
            metaDb,
            blobSha256,
            claimedContentSha256: expectedContentSha256,
            reason: 'decompression_limit_exceeded',
          });
          return { status: 'rejected', blobSha256, reason: 'decompression_limit_exceeded' };
        }
        if (capturedChunks) {
          if (totalBytes <= captureBytesMax) {
            capturedChunks.push(new Uint8Array(value));
          } else {
            capturedChunks = null;
          }
        }
        await digestWriter.write(value);
      }
    }
    await digestWriter.close();
  } catch {
    await reader.cancel('corrupt gzip').catch(() => undefined);
    await digestWriter.abort('corrupt gzip').catch(() => undefined);
    await rejectPoisonedArtifact({
      bucket,
      metaDb,
      blobSha256,
      claimedContentSha256: expectedContentSha256,
      reason: 'corrupt_gzip',
    });
    return { status: 'rejected', blobSha256, reason: 'corrupt_gzip' };
  }

  const actualSha256 = bytesToHex(await digestStream.digest);
  const verdict = judge({ sha256: actualSha256, bytes: totalBytes });
  if (verdict.stamp) {
    await metaDb
      .prepare(
        `UPDATE artifacts
         SET verified_at = COALESCE(verified_at, ?),
             content_bytes = ?,
             last_seen_at = MAX(last_seen_at, ?)
         WHERE blob_sha256 = ?`,
      )
      .bind(now, totalBytes, now, blobSha256)
      .run();
  }
  if (verdict.status === 'rejected') {
    const reason = verdict.reason!;
    if (verdict.delete) await rejectPoisonedArtifact({ bucket, metaDb, blobSha256, claimedContentSha256: expectedContentSha256, reason });
    return { status: 'rejected', blobSha256, reason };
  }

  let uncompressedBytes: Uint8Array | undefined;
  if (capturedChunks && capturedChunks.length > 0) {
    uncompressedBytes = new Uint8Array(totalBytes);
    let offset = 0;
    for (const ch of capturedChunks) {
      uncompressedBytes.set(ch, offset);
      offset += ch.byteLength;
    }
  }

  return {
    status: 'verified',
    blobSha256,
    contentSha256: actualSha256,
    contentBytes: totalBytes,
    alreadyVerified: false,
    ...(uncompressedBytes ? { uncompressedBytes } : {}),
  };
}

/**
 * Executes the full deterministic ingest pipeline (`load-manifest` -> `track-<n>` chunks -> `verify-<blobSha>`),
 * runnable both inside `IngestWorkflow.run()` (wrapping each phase in `step.do`) and directly in local `workerd` tests!
 */
export async function executeIngestPipeline(
  env: OptionalStorageBindings,
  params: IngestWorkflowParams,
  runStep: <T>(name: string, fn: () => Promise<T>) => Promise<T> = (_n, fn) => fn(),
  options: IngestPipelineOptions = {},
): Promise<{
  jobId: string;
  totalItems: number;
  chunks: number;
  verifiedCount: number;
  rejectedCount: number;
  expiredCount: number;
  derivedCount: number;
  indexedCount: number;
  capacityStoppedCount: number;
}> {
  if (!env.ARTIFACTS || !env.META) {
    return {
      jobId: params.jobId,
      totalItems: 0,
      chunks: 0,
      verifiedCount: 0,
      rejectedCount: 0,
      expiredCount: 0,
      derivedCount: 0,
      indexedCount: 0,
      capacityStoppedCount: 0,
    };
  }

  const summary = await runStep('load-manifest', async () => {
    const manifest = await loadManifestFromR2(env.ARTIFACTS!, params.manifestKey);
    const chunks = Math.ceil(manifest.results.length / TRACK_BATCH_CHUNK);
    const trackedInLoad = chunks === 1;
    if (trackedInLoad && manifest.results.length > 0) {
      await trackManifestChunkInMetaD1(env.META!, manifest, manifest.results);
    }
    const { bodies: storedArtifacts, pages } = callCoreWasm<{ bodies: StoredBody[]; pages: Array<{ url: string; contentSha256: string }> }>(
      'ingest_bodies', { items: manifest.results.filter((item) => item.artifact) },
    );
    const indexPages: IndexPage[] = [];
    for (const { url, contentSha256 } of pages) indexPages.push({ pageId: await pageIdOf(url), url, contentSha256, fetchedAt: manifest.fetchedAt });
    indexPages.sort((a, b) => a.pageId.localeCompare(b.pageId));
    return {
      totalItems: manifest.results.length,
      chunks,
      trackedInLoad,
      collectionId: params.collectionId ?? manifest.collectionId,
      storedArtifacts,
      indexPages,
    };
  });

  if (!summary.trackedInLoad) {
    for (let c = 0; c < summary.chunks; c++) {
      await runStep(`track-${c}`, async () => {
        const manifest = await loadManifestFromR2(env.ARTIFACTS!, params.manifestKey);
        const slice = manifest.results.slice(c * TRACK_BATCH_CHUNK, (c + 1) * TRACK_BATCH_CHUNK);
        return await trackManifestChunkInMetaD1(env.META!, manifest, slice);
      });
    }
  }

  let verifiedCount = 0;
  let rejectedCount = 0;
  let expiredCount = 0;
  let derivedCount = 0;
  let indexedCount = 0;
  let capacityStoppedCount = 0;
  const activeCollection = summary.collectionId && isCollectionKey(summary.collectionId) ? summary.collectionId : undefined;
  const shouldIndexSearch = Boolean(env.SEARCH && activeCollection);

  const pagesByContentSha = new Map<string, IndexPage[]>();
  for (const pg of summary.indexPages) {
    const list = pagesByContentSha.get(pg.contentSha256) ?? [];
    list.push(pg);
    pagesByContentSha.set(pg.contentSha256, list);
  }

  const INGEST_ARTIFACT_STEP_BATCH = 8;
  const INLINE_DERIVE_CAPTURE_BYTES = 2 * 1024 * 1024;
  const seenDerivedShas = new Set<string>();
  let stopIndexingForCapacity = false;

  for (let b = 0; b < summary.storedArtifacts.length; b += INGEST_ARTIFACT_STEP_BATCH) {
    const artifactBatch = summary.storedArtifacts.slice(b, b + INGEST_ARTIFACT_STEP_BATCH);
    const batchIdx = Math.floor(b / INGEST_ARTIFACT_STEP_BATCH);
    const batchOut = await runStep(`process-artifacts-${batchIdx}`, async () => {
      let bVerified = 0;
      let bRejected = 0;
      let bExpired = 0;
      let bDerived = 0;
      let bIndexed = 0;
      let bCapStopped = 0;
      const derivedShas: string[] = [];
      const rejectedItems: Array<{ blobSha256: string; claimedContentSha256: string; reason: ArtifactRejectionReason }> = [];
      const searchIndex =
        shouldIndexSearch && !stopIndexingForCapacity
          ? new D1FtsSearchIndex(env.SEARCH!, {
              ...(options.searchWarnBytes !== undefined ? { warnBytes: options.searchWarnBytes } : {}),
              ...(options.searchMaxBytes !== undefined ? { maxBytes: options.searchMaxBytes } : {}),
              ...(options.searchInitialSizeBytes !== undefined ? { initialSizeBytes: options.searchInitialSizeBytes } : {}),
              ...(options.onSearchCapacityWarning ? { onCapacityWarning: options.onSearchCapacityWarning } : {}),
            })
          : null;

      for (const art of artifactBatch) {
        const verifyRes = await verifyStoredArtifact({
          bucket: env.ARTIFACTS!,
          metaDb: env.META!,
          blobSha256: art.blobSha256,
          expectedContentSha256: art.contentSha256,
          expectedContentBytes: art.contentBytes,
          captureBytesMax: INLINE_DERIVE_CAPTURE_BYTES,
          ...(options.maxContentBytes !== undefined ? { maxContentBytes: options.maxContentBytes } : {}),
          ...(options.now !== undefined ? { now: options.now } : {}),
        });

        if (verifyRes.status === 'verified') {
          bVerified++;
          if (!seenDerivedShas.has(verifyRes.contentSha256)) {
            const pagesForSha = pagesByContentSha.get(verifyRes.contentSha256) ?? [];
            const needMdForSearch = Boolean(searchIndex && pagesForSha.length > 0 && bCapStopped === 0);
            const deriveRes = await deriveMarkdownDocument({
              bucket: env.ARTIFACTS!,
              metaDb: env.META!,
              blobSha256: art.blobSha256,
              contentSha256: verifyRes.contentSha256,
              ...(art.contentType ? { contentType: art.contentType } : {}),
              ...(art.url ? { baseUrl: art.url } : {}),
              alreadyVerified: true,
              ...(verifyRes.uncompressedBytes ? { preloadedBytes: verifyRes.uncompressedBytes } : {}),
              includeMarkdown: needMdForSearch,
              ...(options.now !== undefined ? { now: options.now } : {}),
            });
            if (deriveRes.status === 'derived' || deriveRes.status === 'cached') {
              bDerived++;
              seenDerivedShas.add(verifyRes.contentSha256);
              derivedShas.push(verifyRes.contentSha256);
              if (needMdForSearch && searchIndex) {
                const markdown = deriveRes.markdown?.trim();
                if (markdown && isPage(deriveRes.state)) {
                  for (const pg of pagesForSha) {
                    const idxRes = await searchIndex.replacePageChunks({
                      collectionId: activeCollection!,
                      documentId: deriveRes.documentId,
                      pageId: pg.pageId,
                      url: pg.url,
                      title: deriveRes.title ?? '',
                      markdown,
                      fetchedAt: pg.fetchedAt,
                    });
                    if (idxRes.status === 'indexed') {
                      bIndexed++;
                    } else if (idxRes.status === 'capacity_reached') {
                      bCapStopped++;
                      break;
                    }
                  }
                }
              }
            }
          }
        } else if (verifyRes.status === 'rejected') {
          bRejected++;
          rejectedItems.push({
            blobSha256: art.blobSha256,
            claimedContentSha256: art.contentSha256,
            reason: verifyRes.reason,
          });
        } else {
          bExpired++;
        }
      }

      return {
        bVerified,
        bRejected,
        bExpired,
        bDerived,
        bIndexed,
        bCapStopped,
        derivedShas,
        rejectedItems,
      };
    });

    for (const s of batchOut.derivedShas) {
      seenDerivedShas.add(s);
    }
    verifiedCount += batchOut.bVerified;
    rejectedCount += batchOut.bRejected;
    expiredCount += batchOut.bExpired;
    derivedCount += batchOut.bDerived;
    indexedCount += batchOut.bIndexed;
    capacityStoppedCount += batchOut.bCapStopped;
    if (batchOut.bCapStopped > 0) {
      stopIndexingForCapacity = true;
    }
    if (options.onArtifactRejected && batchOut.rejectedItems.length > 0) {
      for (const rj of batchOut.rejectedItems) {
        await options.onArtifactRejected({
          jobId: params.jobId,
          ...(params.siteId ? { siteId: params.siteId } : {}),
          blobSha256: rj.blobSha256,
          claimedContentSha256: rj.claimedContentSha256,
          reason: rj.reason,
        });
      }
    }
  }

  return {
    jobId: params.jobId,
    totalItems: summary.totalItems,
    chunks: summary.chunks,
    verifiedCount,
    rejectedCount,
    expiredCount,
    derivedCount,
    indexedCount,
    capacityStoppedCount,
  };
}

/** Deletes `fetches` history older than `retentionMs` (default 90 days) in bounded batches of `limit`. */
export async function pruneExpiredFetchHistory(
  metaDb: D1Database,
  nowMs = Date.now(),
  retentionMs = FETCH_RETENTION_MS,
  limit = 500,
): Promise<number> {
  const cutoff = nowMs - retentionMs;
  const res = await metaDb
    .prepare('DELETE FROM fetches WHERE id IN (SELECT id FROM fetches WHERE fetched_at < ? ORDER BY fetched_at ASC LIMIT ?)')
    .bind(cutoff, limit)
    .run();
  return res.meta?.changes ?? 0;
}

export class IngestWorkflow extends WorkflowEntrypoint<OptionalStorageBindings, IngestWorkflowParams> {
  override async run(event: WorkflowEvent<IngestWorkflowParams>, step: WorkflowStep): Promise<{ jobId: string; totalItems: number; chunks: number }> {
    return await executeIngestPipeline(
      // Admin-managed provider-key overrides (vault) apply to workflow runs too.
      await applyHubSecretOverlayFromBinding(this.env),
      event.payload,
      <T>(name: string, fn: () => Promise<T>) => step.do(name, () => fn() as never) as Promise<T>,
    );
  }
}
