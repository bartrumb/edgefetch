/**
 * The hub's optional storage: the `ARTIFACTS`, `META` and `SEARCH` bindings, where each stored object lives in R2, and
 * writing and reading them back with their hashes checked. A hub without these bindings works, it only keeps nothing.
 */
import { base64ToBytes, gunzip, gzip, readCapped, sha256Hex, TooLarge } from './bytes';
import type { LlmEnvBindings } from './llm';
import { SizeCappedCache } from './size-capped-cache';
import { callCoreWasm } from './wasm-bridge';

export type ArtifactRetention = 'transient' | 'stored';
export type ArtifactVisibility = 'public' | 'private';

export interface IngestWorkflowParams {
  manifestKey: string;
  jobId: string;
  siteId?: string;
  collectionId?: string;
  via: string;
}

export interface OptionalStorageBindings extends LlmEnvBindings {
  VAULT_MASTER_KEY?: string;
  SAFE_PUBLIC_FETCH?: typeof fetch;
  SAFE_FETCH?: typeof fetch;
  ARTIFACTS?: R2Bucket;
  META?: D1Database;
  SEARCH?: D1Database;
  INGEST?: {
    create(options?: { id?: string; params?: IngestWorkflowParams }): Promise<{ id: string }>;
  };
  CRAWL?: {
    create(options?: { id?: string; params?: unknown }): Promise<{ id: string }>;
  };
}

// Equal to scrapePipelineVersion in internal/hub/scrape_envelope.go, which a Go test checks. Raise both when the same page gives
// other Markdown.
export const SCRAPE_PIPELINE_VERSION = 53;
/** How long the bucket's lifecycle rules keep what is under `tmp/` and `raw/`. */
export const MAX_ARTIFACT_CONTENT_BYTES = 16 << 20;

export function isValidSha256Hex(raw: unknown): raw is string {
  return typeof raw === 'string' && raw.length === 64 && callCoreWasm<{ valid: boolean }>('storage_is_sha256', { sha256: raw }).valid;
}

/** The names of users seen lately, as storage keys have them: most requests ask for the same few. */
const userNames = new SizeCappedCache<string>(256);

export function sanitizeStorageUserId(userId?: string): string {
  if (!userId || userId === 'owner') return 'owner';
  const known = userNames.get(userId);
  if (known) return known;
  const { user } = callCoreWasm<{ user: string }>('tenant_user', { userId });
  userNames.set(userId, user);
  return user;
}

interface StoredObject {
  kind: 'artifact' | 'derived' | 'manifest' | 'set-block' | 'set-index' | 'catalog' | 'photo';
  sha256?: string;
  retention?: ArtifactRetention;
  version?: number;
  format?: string;
  jobId?: string;
  /** Set when the object is private to a user. */
  userId?: string | undefined;
}

/** An object's name in the bucket. Go decides (`internal/storagekeys`). Throws when a part of the name is not valid. */
export const storageKey = (object: StoredObject): string => callCoreWasm<{ key: string }>('storage_key', object).key;

/** The key of a gzipped body, by the hash of its gzip bytes. */
export const r2ArtifactKey = (retention: ArtifactRetention, sha256: string): string => storageKey({ kind: 'artifact', retention, sha256 });

/** The key of a search result's picture, kept as it came under the hash of its bytes. `userId` makes it private to a user. */
export const r2PhotoKey = (sha256: string, userId?: string): string => storageKey({ kind: 'photo', sha256, ...(userId ? { userId } : {}) });

/** The key of the list of results a job hands to `IngestWorkflow`. */
export const r2ManifestKey = (jobId: string): string => storageKey({ kind: 'manifest', jobId });

/** The key of something made from a body, such as its Markdown. */
export const r2DerivedKey = (version: number, format: string, sha256: string): string =>
  storageKey({ kind: 'derived', version, format, sha256 });

export function r2PrivateDerivedKey(userId: string, pipelineVersion: number, format: string, contentSha256: string): string {
  return storageKey({ kind: 'derived', version: pipelineVersion, format, sha256: contentSha256, userId });
}

/** Where an object of this user goes, and what is recorded with it. Go decides (`internal/storagekeys`). */
function placeFor(userId: string, privateOnly: boolean, object: StoredObject): { key: string; owner: Record<string, string>; id?: string } {
  return callCoreWasm('storage_place', { userId, privateOnly, object });
}

export async function writeArtifactToR2(params: {
  bucket: R2Bucket;
  rawBytes: Uint8Array;
  retention?: ArtifactRetention;
  userId?: string;
  privateOnly?: boolean;
}): Promise<{ blobSha256: string; contentSha256: string; storedBytes: number }> {
  const { bucket, rawBytes, retention = 'transient', userId = 'owner', privateOnly = false } = params;
  const contentSha256 = await sha256Hex(rawBytes);
  const packed = await gzip(rawBytes);
  const blobSha256 = await sha256Hex(packed);
  const { key, owner } = placeFor(userId, privateOnly, { kind: 'artifact', retention, sha256: blobSha256 });
  await bucket.put(key, packed, {
    sha256: blobSha256,
    httpMetadata: { contentType: 'application/gzip' },
    customMetadata: { contentSha256, contentBytes: String(rawBytes.byteLength), retention, ...owner },
  });
  return { blobSha256, contentSha256, storedBytes: packed.byteLength };
}

/** Stores a page's Markdown for `read_artifact` and returns its ID, `md:<sha256 of the Markdown>`. */
export async function storeMarkdown(params: { bucket: R2Bucket; userId: string; privateOnly: boolean; markdown: string }): Promise<string> {
  const bytes = new TextEncoder().encode(params.markdown);
  const sha = await sha256Hex(bytes);
  const page = { kind: 'derived', version: SCRAPE_PIPELINE_VERSION, format: 'markdown', sha256: sha } as const;
  const { key, owner, id } = placeFor(params.userId, params.privateOnly, page);
  await params.bucket.put(key, bytes, {
    httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
    customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION), ...owner },
  });
  return id!;
}

/** Verifies and stores a node-gzipped raw artifact (HTML/JSON) under its 64-hex blob SHA-256 without Markdown sanitization. */
export async function storeRawRelayArtifact(params: {
  bucket: R2Bucket;
  userId: string;
  privateOnly: boolean;
  rawGzipB64: string;
  blobSha256: string;
  contentSha256: string;
  contentBytes: number;
}): Promise<string> {
  const { bucket, userId, privateOnly, rawGzipB64, blobSha256, contentSha256, contentBytes } = params;
  if (!isValidSha256Hex(blobSha256) || !isValidSha256Hex(contentSha256)) {
    throw new Error('invalid_raw_artifact_hash');
  }
  if (!Number.isSafeInteger(contentBytes) || contentBytes < 0 || contentBytes > MAX_ARTIFACT_CONTENT_BYTES) {
    throw new Error('raw_artifact_size_invalid');
  }
  const maxB64Len = Math.ceil((MAX_ARTIFACT_CONTENT_BYTES / 3) * 4) + 8;
  if (rawGzipB64.length === 0 || rawGzipB64.length > maxB64Len) {
    throw new Error('raw_artifact_size_invalid');
  }
  const packed = base64ToBytes(rawGzipB64);
  if (packed.byteLength === 0 || packed.byteLength > MAX_ARTIFACT_CONTENT_BYTES) {
    throw new Error('raw_artifact_size_invalid');
  }
  if ((await sha256Hex(packed)) !== blobSha256) {
    throw new Error('raw_artifact_blob_hash_mismatch');
  }
  const unpacked = await readCapped(gunzip(new Response(packed).body!), MAX_ARTIFACT_CONTENT_BYTES);
  if (unpacked.byteLength !== contentBytes || (await sha256Hex(unpacked)) !== contentSha256) {
    throw new Error('raw_artifact_content_hash_mismatch');
  }
  const { key, owner } = placeFor(userId, privateOnly, { kind: 'artifact', retention: 'transient', sha256: blobSha256 });
  await bucket.put(key, packed, {
    sha256: blobSha256,
    httpMetadata: { contentType: 'application/gzip' },
    customMetadata: { contentSha256, contentBytes: String(unpacked.byteLength), retention: 'transient', ...owner },
  });
  return blobSha256;
}

type ReadArtifactResult =
  | {
      ok: true;
      bytes: Uint8Array;
      contentSha256: string;
      retention: ArtifactRetention;
    }
  | {
      ok: false;
      status: number;
      error: 'artifact_expired' | 'decompression_limit_exceeded' | 'content_hash_mismatch' | 'corrupt_gzip';
    };

/** Finds an artifact, the user's own first, and unpacks it. */
export async function readVerifiedArtifactFromR2(params: {
  bucket: R2Bucket;
  blobSha256: string;
  preferredRetention?: ArtifactRetention;
  expectedContentSha256?: string;
  maxContentBytes?: number;
  userId?: string;
  visibility?: ArtifactVisibility;
}): Promise<ReadArtifactResult> {
  const {
    bucket,
    blobSha256,
    preferredRetention,
    expectedContentSha256,
    maxContentBytes = MAX_ARTIFACT_CONTENT_BYTES,
    userId,
    visibility,
  } = params;
  const plan = callCoreWasm<{
    valid: boolean;
    status?: number;
    code?: 'artifact_expired';
    lookups?: Array<{ key: string; retention: ArtifactRetention }>;
  }>('storage_read_plan', {
    blobSha256: typeof blobSha256 === 'string' ? blobSha256 : '',
    preferredRetention: preferredRetention ?? '',
    userId: userId ?? '',
    visibility: visibility ?? '',
  });
  if (!plan.valid) {
    return { ok: false, status: plan.status ?? 400, error: plan.code ?? 'artifact_expired' };
  }
  for (const { key, retention } of plan.lookups ?? []) {
    const obj = await bucket.get(key);
    if (!obj) continue;
    const read = await readVerifiedObject(obj, expectedContentSha256, maxContentBytes);
    return read.ok ? { ...read, retention } : read;
  }
  return { ok: false, status: 404, error: 'artifact_expired' };
}

/** Wraps a transient R2 stream read error so callers never misclassify I/O failures as corrupt gzip. */
export class R2StreamIoError extends Error {
  override readonly cause: unknown;
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause));
    this.name = 'R2StreamIoError';
    this.cause = cause;
  }
}

/**
 * Wraps an R2 object body stream so transient source stream I/O errors are tracked separately from downstream
 * `DecompressionStream` corruption errors, in O(chunk) memory.
 */
export function wrapR2BodyForIoDetection(body: ReadableStream<Uint8Array>): {
  stream: ReadableStream<Uint8Array>;
  hasIoError: () => boolean;
  getIoError: () => unknown;
} {
  const sourceReader = body.getReader();
  let failed = false;
  let ioError: unknown;
  const stream = new ReadableStream<Uint8Array>({
    async pull(controller) {
      try {
        const { done, value } = await sourceReader.read();
        if (done) {
          controller.close();
          return;
        }
        if (value) controller.enqueue(value);
      } catch (err) {
        failed = true;
        ioError = err;
        controller.error(new R2StreamIoError(err));
      }
    },
    cancel(reason) {
      return sourceReader.cancel(reason).catch(() => undefined);
    },
  });
  return {
    stream,
    hasIoError: () => failed,
    getIoError: () => ioError,
  };
}

/** Unpacks one stored gzip object within `maxContentBytes` and checks its content hash. */
export async function readVerifiedObject(
  obj: R2ObjectBody,
  expectedContentSha256: string | undefined,
  maxContentBytes: number,
): Promise<{ ok: true; bytes: Uint8Array; contentSha256: string } | Extract<ReadArtifactResult, { ok: false }>> {
  const io = wrapR2BodyForIoDetection(obj.body);
  let bytes: Uint8Array;
  try {
    bytes = await readCapped(gunzip(io.stream), maxContentBytes);
  } catch (err) {
    if (io.hasIoError()) throw io.getIoError();
    if (err instanceof R2StreamIoError) throw err.cause;
    return err instanceof TooLarge
      ? { ok: false, status: 413, error: 'decompression_limit_exceeded' }
      : { ok: false, status: 422, error: 'corrupt_gzip' };
  }

  const actualSha = await sha256Hex(bytes);
  const metaSha = expectedContentSha256 ?? obj.customMetadata?.contentSha256;
  if (metaSha && isValidSha256Hex(metaSha) && actualSha !== metaSha) {
    return { ok: false, status: 422, error: 'content_hash_mismatch' };
  }

  return { ok: true, bytes, contentSha256: actualSha };
}
