/**
 * The hub's optional storage: the `ARTIFACTS`, `META` and `SEARCH` bindings, where each stored object lives in R2, and
 * writing and reading them back with their hashes checked. A hub without these bindings works, it only keeps nothing.
 */
import { gunzip, gzip, readCapped, sha256Hex, TooLarge } from './bytes';
import type { LlmEnvBindings } from './llm';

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
export const SCRAPE_PIPELINE_VERSION = 51;
/** How long the bucket's lifecycle rules keep what is under `tmp/` and `raw/`. */
export const TRANSIENT_RETENTION_MS = 24 * 60 * 60_000;
export const STORED_RETENTION_MS = 30 * 24 * 60 * 60_000;
export const MAX_ARTIFACT_CONTENT_BYTES = 16 << 20;

export function isValidSha256Hex(raw: unknown): raw is string {
  return typeof raw === 'string' && /^[0-9a-f]{64}$/.test(raw);
}

export function isValidRetention(raw: unknown): raw is ArtifactRetention {
  return raw === 'transient' || raw === 'stored';
}

export function sanitizeStorageUserId(userId?: string): string {
  const trimmed = typeof userId === 'string' ? userId.trim() : '';
  return trimmed.replace(/[^A-Za-z0-9_-]/g, '_').slice(0, 64) || 'owner';
}

/** The key of a gzipped body, by the hash of its gzip bytes. */
export function r2ArtifactKey(retention: ArtifactRetention, blobSha256: string): string {
  if (!isValidSha256Hex(blobSha256)) throw new Error('invalid blobSha256 (expected 64 lowercase hex characters)');
  return `${retention === 'stored' ? 'raw' : 'tmp'}/sha256/${blobSha256.slice(0, 2)}/${blobSha256}.gz`;
}

/** The key of the list of results a job hands to `IngestWorkflow`. */
export function r2ManifestKey(jobId: string): string {
  if (!/^[A-Za-z0-9_-]{1,64}$/.test(jobId)) throw new Error('invalid jobId');
  return `tmp/manifests/${jobId}.json`;
}

/** The key of something made from a body, such as its Markdown. */
export function r2DerivedKey(pipelineVersion: number, format: string, contentSha256: string): string {
  if (!Number.isInteger(pipelineVersion) || pipelineVersion < 1) throw new Error('invalid pipelineVersion');
  if (!/^[a-z0-9_-]{1,24}$/.test(format)) throw new Error('invalid derived format');
  if (!isValidSha256Hex(contentSha256)) throw new Error('invalid contentSha256');
  return `derived/${pipelineVersion}/${format}/${contentSha256}`;
}

const privateKey = (userId: string, key: string): string => `private/${sanitizeStorageUserId(userId)}/${key}`;

export function r2PrivateArtifactKey(userId: string, retention: ArtifactRetention, blobSha256: string): string {
  return privateKey(userId, r2ArtifactKey(retention, blobSha256));
}

export function r2PrivateDerivedKey(userId: string, pipelineVersion: number, format: string, contentSha256: string): string {
  return privateKey(userId, r2DerivedKey(pipelineVersion, format, contentSha256));
}

/** Where an object of this user goes, and what is recorded with it. What a member reads is always private. */
function placeFor(userId: string, privateOnly: boolean, key: string): { key: string; owner: Record<string, string> } {
  const user = sanitizeStorageUserId(userId);
  if (!privateOnly && user === 'owner') return { key, owner: {} };
  return { key: privateKey(user, key), owner: { userId: user, visibility: 'private' } };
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
  const { key, owner } = placeFor(userId, privateOnly, r2ArtifactKey(retention, blobSha256));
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
  const { key, owner } = placeFor(params.userId, params.privateOnly, r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', sha));
  await params.bucket.put(key, bytes, {
    httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
    customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION), ...owner },
  });
  return `md:${sha}`;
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
  if (!isValidSha256Hex(blobSha256)) {
    return { ok: false, status: 400, error: 'artifact_expired' };
  }

  const keyOf = [
    ...(userId ? [(retention: ArtifactRetention) => r2PrivateArtifactKey(userId, retention, blobSha256)] : []),
    ...(visibility !== 'private' ? [(retention: ArtifactRetention) => r2ArtifactKey(retention, blobSha256)] : []),
  ];
  const order: ArtifactRetention[] = preferredRetention === 'stored' ? ['stored', 'transient'] : ['transient', 'stored'];
  for (const key of keyOf) {
    for (const retention of order) {
      const obj = await bucket.get(key(retention));
      if (!obj) continue;
      const read = await readVerifiedObject(obj, expectedContentSha256, maxContentBytes);
      return read.ok ? { ...read, retention } : read;
    }
  }
  return { ok: false, status: 404, error: 'artifact_expired' };
}

/** Unpacks one stored gzip object within `maxContentBytes` and checks its content hash. */
export async function readVerifiedObject(
  obj: R2ObjectBody,
  expectedContentSha256: string | undefined,
  maxContentBytes: number,
): Promise<{ ok: true; bytes: Uint8Array; contentSha256: string } | Extract<ReadArtifactResult, { ok: false }>> {
  let bytes: Uint8Array;
  try {
    bytes = await readCapped(gunzip(obj.body), maxContentBytes);
  } catch (err) {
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
