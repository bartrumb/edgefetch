/**
 * The hub's optional storage: the `ARTIFACTS`, `META` and `SEARCH` bindings, where each stored object lives in R2, and
 * writing and reading them back with their hashes checked. A hub without these bindings works, it only keeps nothing.
 */
import { gunzip, gzip, readCapped, sha256Hex, TooLarge } from './bytes';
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
  kind: 'artifact' | 'derived' | 'manifest' | 'set-block' | 'set-index' | 'catalog';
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

/** The key of the list of results a job hands to `IngestWorkflow`. */
export const r2ManifestKey = (jobId: string): string => storageKey({ kind: 'manifest', jobId });

/** The key of something made from a body, such as its Markdown. */
export const r2DerivedKey = (version: number, format: string, sha256: string): string =>
  storageKey({ kind: 'derived', version, format, sha256 });

export function r2PrivateArtifactKey(userId: string, retention: ArtifactRetention, blobSha256: string): string {
  return storageKey({ kind: 'artifact', retention, sha256: blobSha256, userId });
}

export function r2PrivateDerivedKey(userId: string, pipelineVersion: number, format: string, contentSha256: string): string {
  return storageKey({ kind: 'derived', version: pipelineVersion, format, sha256: contentSha256, userId });
}

/** Where an object of this user goes, and what is recorded with it. What a member reads is always private. */
function placeFor(userId: string, privateOnly: boolean, object: StoredObject): { key: string; owner: Record<string, string> } {
  const user = sanitizeStorageUserId(userId);
  if (!privateOnly && user === 'owner') return { key: storageKey(object), owner: {} };
  return { key: storageKey({ ...object, userId: user }), owner: { userId: user, visibility: 'private' } };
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
  const { key, owner } = placeFor(params.userId, params.privateOnly, page);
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
