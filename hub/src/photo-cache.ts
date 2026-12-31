/**
 * Content-hashed R2 cache for image search hits (`cached_photos` in D1 `META`, gzipped objects in R2 `ARTIFACTS`).
 * Revalidates via `If-None-Match` / `If-Modified-Since`, checks `robots.txt` on every hop, verifies header bytes
 * through WASM `photo_inspect`, and skips R2 `PUT` when the photo SHA-256 already exists in the same scope.
 */
import { bytesToBase64, readResponseCapped, sha256Hex } from './bytes';
import { checkRobotsTxt } from './robots';
import {
  type OptionalStorageBindings,
  sanitizeStorageUserId,
  storageKey,
  writeArtifactToR2,
} from './storage';
import { callCoreWasm } from './wasm-bridge';

const PHOTO_CACHE_MAX_HITS = 12;
const PHOTO_CACHE_CONCURRENCY = 4;
const PHOTO_TIMEOUT_MS = 5_000;
const PHOTO_TOTAL_BUDGET_MS = 8_000;
const MAX_PHOTO_BYTES = 8 * 1024 * 1024;
const PHOTO_CACHE_TTL_MS = 24 * 3_600_000;
const MAX_REDIRECTS = 3;
const PHOTO_HEADER_SAMPLE_BYTES = 32 * 1024;
const PHOTO_USER_AGENT = 'EdgeFetch (bot@edgefetch.dev)';
const PHOTO_ACCEPT_HEADER = 'image/avif,image/webp,image/png,image/jpeg,image/gif,*/*;q=0.5';

const REDIRECT_STATUSES = new Set([301, 302, 303, 307, 308]);

type Json = Record<string, unknown>;

interface CachedPhotoRow {
  url_key: string;
  scope_prefix: string;
  image_url: string;
  content_sha256: string;
  blob_sha256: string;
  r2_key: string;
  mime_type: string;
  format: string;
  bytes: number;
  width: number;
  height: number;
  etag: string;
  last_modified: string;
  checked_at: number;
  updated_at: number;
}

interface UrlInspectResult {
  valid: boolean;
  url: string;
}

interface BytesInspectResult {
  valid: boolean;
  mimeType: string;
  format: string;
  width: number;
  height: number;
}

interface StoredPhotoMeta {
  contentSha256: string;
  blobSha256: string;
  r2Key: string;
  mimeType: string;
  format: string;
  bytes: number;
  width: number;
  height: number;
}

export interface CacheSearchPhotosParams {
  results: Json[];
  env: OptionalStorageBindings;
  userId?: string;
  isPrivate: boolean;
  noCache?: boolean;
  cacheMaxAgeMs?: number;
  selfHost?: string;
  fetchFn?: typeof fetch;
}

const initializedPhotoCacheDbs = new WeakSet<D1Database>();

async function ensureCachedPhotosTable(metaDb: D1Database): Promise<void> {
  if (initializedPhotoCacheDbs.has(metaDb)) return;
  await metaDb.batch([
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS cached_photos (
        url_key TEXT PRIMARY KEY,
        scope_prefix TEXT NOT NULL,
        image_url TEXT NOT NULL,
        content_sha256 TEXT NOT NULL,
        blob_sha256 TEXT NOT NULL,
        r2_key TEXT NOT NULL,
        mime_type TEXT NOT NULL,
        format TEXT NOT NULL,
        bytes INTEGER NOT NULL,
        width INTEGER NOT NULL,
        height INTEGER NOT NULL,
        etag TEXT NOT NULL,
        last_modified TEXT NOT NULL,
        checked_at INTEGER NOT NULL,
        updated_at INTEGER NOT NULL
      )`,
    ),
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_cached_photos_scope_sha ON cached_photos(scope_prefix, content_sha256)'),
  ]);
  initializedPhotoCacheDbs.add(metaDb);
}

function photoR2Key(blobSha256: string, safeUserId: string, isPrivate: boolean): string {
  return storageKey({
    kind: 'artifact',
    retention: 'stored',
    sha256: blobSha256,
    ...(isPrivate ? { userId: safeUserId } : {}),
  });
}

function applyPhotoFields(
  hit: Json,
  meta: Pick<StoredPhotoMeta, 'contentSha256' | 'blobSha256' | 'mimeType' | 'format' | 'bytes' | 'width' | 'height'>,
  photoCached: boolean,
  photoR2Updated: boolean,
): void {
  hit.photoSha256 = meta.contentSha256;
  hit.artifactId = meta.blobSha256;
  hit.artifactUrl = `/v1/artifacts/${meta.blobSha256}`;
  hit.imageMimeType = meta.mimeType;
  hit.imageBytes = meta.bytes;
  if (meta.width > 0) hit.imageWidth = meta.width;
  if (meta.height > 0) hit.imageHeight = meta.height;
  if (meta.format) hit.imageFormat = meta.format;
  hit.photoCached = photoCached;
  hit.photoR2Updated = photoR2Updated;
}

async function readCachedPhotoRow(metaDb: D1Database, urlKey: string): Promise<CachedPhotoRow | null> {
  return metaDb
    .prepare(
      `SELECT url_key, scope_prefix, image_url, content_sha256, blob_sha256, r2_key, mime_type, format,
              bytes, width, height, etag, last_modified, checked_at, updated_at
       FROM cached_photos WHERE url_key = ? LIMIT 1`,
    )
    .bind(urlKey)
    .first<CachedPhotoRow>();
}

async function findPhotoByContentSha(
  metaDb: D1Database,
  scopePrefix: string,
  contentSha256: string,
): Promise<Pick<CachedPhotoRow, 'content_sha256' | 'blob_sha256' | 'r2_key' | 'mime_type' | 'format' | 'bytes' | 'width' | 'height'> | null> {
  return metaDb
    .prepare(
      `SELECT content_sha256, blob_sha256, r2_key, mime_type, format, bytes, width, height
       FROM cached_photos WHERE scope_prefix = ? AND content_sha256 = ? LIMIT 1`,
    )
    .bind(scopePrefix, contentSha256)
    .first();
}

async function upsertCachedPhotoRow(metaDb: D1Database, row: CachedPhotoRow): Promise<void> {
  await metaDb
    .prepare(
      `INSERT INTO cached_photos (
        url_key, scope_prefix, image_url, content_sha256, blob_sha256, r2_key, mime_type, format,
        bytes, width, height, etag, last_modified, checked_at, updated_at
      ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
      ON CONFLICT(url_key) DO UPDATE SET
        scope_prefix = excluded.scope_prefix,
        image_url = excluded.image_url,
        content_sha256 = excluded.content_sha256,
        blob_sha256 = excluded.blob_sha256,
        r2_key = excluded.r2_key,
        mime_type = excluded.mime_type,
        format = excluded.format,
        bytes = excluded.bytes,
        width = excluded.width,
        height = excluded.height,
        etag = excluded.etag,
        last_modified = excluded.last_modified,
        checked_at = excluded.checked_at,
        updated_at = excluded.updated_at`,
    )
    .bind(
      row.url_key,
      row.scope_prefix,
      row.image_url,
      row.content_sha256,
      row.blob_sha256,
      row.r2_key,
      row.mime_type,
      row.format,
      row.bytes,
      row.width,
      row.height,
      row.etag,
      row.last_modified,
      row.checked_at,
      row.updated_at,
    )
    .run();
}

async function touchCheckedAt(
  metaDb: D1Database,
  urlKey: string,
  checkedAt: number,
  etag: string,
  lastModified: string,
): Promise<void> {
  await metaDb
    .prepare('UPDATE cached_photos SET checked_at = ?, etag = ?, last_modified = ? WHERE url_key = ?')
    .bind(checkedAt, etag, lastModified, urlKey)
    .run();
}

async function fetchImageWithChecks(params: {
  initialUrl: string;
  prev: CachedPhotoRow | null;
  activeFetch: typeof fetch;
  deadlineAt: number;
  selfHost: string;
}): Promise<Response | null> {
  const { initialUrl, prev, activeFetch, deadlineAt, selfHost } = params;
  let currentUrl = initialUrl;

  for (let hop = 0; hop <= MAX_REDIRECTS; hop++) {
    const remainingMs = deadlineAt - Date.now();
    if (remainingMs <= 0) return null;

    const checked = callCoreWasm<UrlInspectResult>('photo_inspect', {
      mode: 'url',
      url: currentUrl,
      selfHost,
    });
    if (!checked.valid || !checked.url) return null;

    let parsed: URL;
    try {
      parsed = new URL(checked.url);
    } catch {
      return null;
    }

    const hopDeadlineAt = Math.min(deadlineAt, Date.now() + PHOTO_TIMEOUT_MS);
    const verdict = await checkRobotsTxt(parsed, PHOTO_USER_AGENT, activeFetch, hopDeadlineAt, selfHost);
    if (!verdict.allowed) return null;

    const fetchTimeoutMs = hopDeadlineAt - Date.now();
    if (fetchTimeoutMs <= 0) return null;

    const headers: Record<string, string> = {
      'user-agent': PHOTO_USER_AGENT,
      accept: PHOTO_ACCEPT_HEADER,
    };
    if (hop === 0 && prev) {
      if (prev.etag) headers['if-none-match'] = prev.etag;
      if (prev.last_modified) headers['if-modified-since'] = prev.last_modified;
    }

    const resp = await activeFetch(parsed.href, {
      method: 'GET',
      headers,
      redirect: 'manual',
      signal: AbortSignal.timeout(fetchTimeoutMs),
    });

    if (REDIRECT_STATUSES.has(resp.status)) {
      await resp.body?.cancel().catch(() => undefined);
      const location = resp.headers.get('location')?.trim();
      if (!location || hop === MAX_REDIRECTS) return null;
      try {
        currentUrl = new URL(location, parsed.href).href;
      } catch {
        return null;
      }
      continue;
    }

    return resp;
  }

  return null;
}

async function processOnePhoto(params: {
  hit: Json;
  imageUrl: string;
  bucket: R2Bucket;
  metaDb: D1Database;
  scopePrefix: string;
  safeUserId: string;
  isPrivate: boolean;
  noCache: boolean;
  ttlCapMs: number;
  selfHost: string;
  activeFetch: typeof fetch;
  deadlineAt: number;
  inFlightBySha: Map<string, Promise<StoredPhotoMeta>>;
}): Promise<void> {
  const {
    hit,
    imageUrl,
    bucket,
    metaDb,
    scopePrefix,
    safeUserId,
    isPrivate,
    noCache,
    ttlCapMs,
    selfHost,
    activeFetch,
    deadlineAt,
    inFlightBySha,
  } = params;

  if (Date.now() >= deadlineAt) return;

  const urlKey = `${scopePrefix}:${await sha256Hex(imageUrl)}`;
  const prev = await readCachedPhotoRow(metaDb, urlKey);
  const now = Date.now();

  if (!noCache && ttlCapMs > 0 && prev && now - prev.checked_at <= ttlCapMs) {
    if ((await bucket.head(prev.r2_key)) !== null) {
      applyPhotoFields(
        hit,
        {
          contentSha256: prev.content_sha256,
          blobSha256: prev.blob_sha256,
          mimeType: prev.mime_type,
          format: prev.format,
          bytes: prev.bytes,
          width: prev.width,
          height: prev.height,
        },
        true,
        false,
      );
      return;
    }
  }

  const resp = await fetchImageWithChecks({
    initialUrl: imageUrl,
    prev,
    activeFetch,
    deadlineAt,
    selfHost,
  });
  if (!resp) return;

  if (resp.status === 304) {
    await resp.body?.cancel().catch(() => undefined);
    if (prev && (await bucket.head(prev.r2_key)) !== null) {
      const checkedAt = Date.now();
      const nextEtag = resp.headers.get('etag')?.trim() || prev.etag;
      const nextLastMod = resp.headers.get('last-modified')?.trim() || prev.last_modified;
      await touchCheckedAt(metaDb, urlKey, checkedAt, nextEtag, nextLastMod);
      applyPhotoFields(
        hit,
        {
          contentSha256: prev.content_sha256,
          blobSha256: prev.blob_sha256,
          mimeType: prev.mime_type,
          format: prev.format,
          bytes: prev.bytes,
          width: prev.width,
          height: prev.height,
        },
        true,
        false,
      );
    }
    return;
  }

  if (resp.status !== 200) {
    await resp.body?.cancel().catch(() => undefined);
    return;
  }

  const rawBytes = await readResponseCapped(resp, MAX_PHOTO_BYTES);
  if (rawBytes.byteLength === 0) return;

  const info = callCoreWasm<BytesInspectResult>('photo_inspect', {
    mode: 'bytes',
    headBase64: bytesToBase64(rawBytes.subarray(0, PHOTO_HEADER_SAMPLE_BYTES)),
  });
  if (!info.valid) return;

  const newContentSha256 = await sha256Hex(rawBytes);
  const etag = resp.headers.get('etag')?.trim() ?? '';
  const lastModified = resp.headers.get('last-modified')?.trim() ?? '';
  const checkedAt = Date.now();

  if (prev && prev.content_sha256 === newContentSha256 && (await bucket.head(prev.r2_key)) !== null) {
    await touchCheckedAt(metaDb, urlKey, checkedAt, etag || prev.etag, lastModified || prev.last_modified);
    applyPhotoFields(
      hit,
      {
        contentSha256: prev.content_sha256,
        blobSha256: prev.blob_sha256,
        mimeType: info.mimeType || prev.mime_type,
        format: info.format || prev.format,
        bytes: rawBytes.byteLength,
        width: info.width || prev.width,
        height: info.height || prev.height,
      },
      true,
      false,
    );
    return;
  }

  const match = await findPhotoByContentSha(metaDb, scopePrefix, newContentSha256);
  if (match && (await bucket.head(match.r2_key)) !== null) {
    const meta: StoredPhotoMeta = {
      contentSha256: newContentSha256,
      blobSha256: match.blob_sha256,
      r2Key: match.r2_key,
      mimeType: info.mimeType || match.mime_type,
      format: info.format || match.format,
      bytes: rawBytes.byteLength,
      width: info.width || match.width,
      height: info.height || match.height,
    };
    await upsertCachedPhotoRow(metaDb, {
      url_key: urlKey,
      scope_prefix: scopePrefix,
      image_url: imageUrl,
      content_sha256: meta.contentSha256,
      blob_sha256: meta.blobSha256,
      r2_key: meta.r2Key,
      mime_type: meta.mimeType,
      format: meta.format,
      bytes: meta.bytes,
      width: meta.width,
      height: meta.height,
      etag,
      last_modified: lastModified,
      checked_at: checkedAt,
      updated_at: checkedAt,
    });
    applyPhotoFields(hit, meta, true, false);
    return;
  }

  const dedupeKey = `${scopePrefix}:${newContentSha256}`;
  const existingFlight = inFlightBySha.get(dedupeKey);
  if (existingFlight) {
    const shared = await existingFlight;
    await upsertCachedPhotoRow(metaDb, {
      url_key: urlKey,
      scope_prefix: scopePrefix,
      image_url: imageUrl,
      content_sha256: shared.contentSha256,
      blob_sha256: shared.blobSha256,
      r2_key: shared.r2Key,
      mime_type: shared.mimeType,
      format: shared.format,
      bytes: shared.bytes,
      width: shared.width,
      height: shared.height,
      etag,
      last_modified: lastModified,
      checked_at: checkedAt,
      updated_at: checkedAt,
    });
    applyPhotoFields(hit, shared, true, false);
    return;
  }

  const upload = (async (): Promise<StoredPhotoMeta> => {
    const stored = await writeArtifactToR2({
      bucket,
      rawBytes,
      retention: 'stored',
      userId: safeUserId,
      privateOnly: isPrivate,
    });
    return {
      contentSha256: newContentSha256,
      blobSha256: stored.blobSha256,
      r2Key: photoR2Key(stored.blobSha256, safeUserId, isPrivate),
      mimeType: info.mimeType ?? '',
      format: info.format ?? '',
      bytes: rawBytes.byteLength,
      width: info.width ?? 0,
      height: info.height ?? 0,
    };
  })();
  inFlightBySha.set(dedupeKey, upload);

  let meta: StoredPhotoMeta;
  try {
    meta = await upload;
  } catch (err) {
    inFlightBySha.delete(dedupeKey);
    throw err;
  }

  await upsertCachedPhotoRow(metaDb, {
    url_key: urlKey,
    scope_prefix: scopePrefix,
    image_url: imageUrl,
    content_sha256: meta.contentSha256,
    blob_sha256: meta.blobSha256,
    r2_key: meta.r2Key,
    mime_type: meta.mimeType,
    format: meta.format,
    bytes: meta.bytes,
    width: meta.width,
    height: meta.height,
    etag,
    last_modified: lastModified,
    checked_at: checkedAt,
    updated_at: checkedAt,
  });
  applyPhotoFields(hit, meta, false, true);
}

/**
 * Fetches and caches up to 12 image search hits in R2 under SHA-256 content keys.
 * Skips R2 `PUT` on fresh TTL hits, HTTP `304`, and unchanged SHA-256 bytes.
 */
export async function cacheSearchPhotos(params: CacheSearchPhotosParams): Promise<void> {
  const { results, env, userId = 'owner', isPrivate, noCache = false, cacheMaxAgeMs, selfHost = '', fetchFn } = params;
  const bucket = env.ARTIFACTS;
  const metaDb = env.META;
  if (!bucket || !metaDb || results.length === 0) return;

  const candidates: Array<{ hit: Json; imageUrl: string }> = [];
  for (const hit of results) {
    if (candidates.length >= PHOTO_CACHE_MAX_HITS) break;
    const rawUrl = hit.imageUrl;
    if (typeof rawUrl === 'string' && rawUrl.trim() !== '') {
      candidates.push({ hit, imageUrl: rawUrl.trim() });
    }
  }
  if (candidates.length === 0) return;

  await ensureCachedPhotosTable(metaDb);

  const safeUserId = isPrivate ? sanitizeStorageUserId(userId) : 'owner';
  const scopePrefix = isPrivate ? `private:${safeUserId}` : 'public';
  const activeFetch = env.SAFE_PUBLIC_FETCH ?? fetchFn ?? fetch;
  const ttlCapMs = cacheMaxAgeMs !== undefined ? Math.min(cacheMaxAgeMs, PHOTO_CACHE_TTL_MS) : PHOTO_CACHE_TTL_MS;
  const deadlineAt = Date.now() + PHOTO_TOTAL_BUDGET_MS;
  const inFlightBySha = new Map<string, Promise<StoredPhotoMeta>>();

  let cursor = 0;
  const workerCount = Math.min(PHOTO_CACHE_CONCURRENCY, candidates.length);
  await Promise.all(
    Array.from({ length: workerCount }, async () => {
      for (;;) {
        const idx = cursor++;
        if (idx >= candidates.length || Date.now() >= deadlineAt) return;
        const item = candidates[idx]!;
        try {
          await processOnePhoto({
            hit: item.hit,
            imageUrl: item.imageUrl,
            bucket,
            metaDb,
            scopePrefix,
            safeUserId,
            isPrivate,
            noCache,
            ttlCapMs,
            selfHost,
            activeFetch,
            deadlineAt,
            inFlightBySha,
          });
        } catch {
          // Leave individual failed or oversized photos uncached without failing search.
        }
      }
    }),
  );
}
