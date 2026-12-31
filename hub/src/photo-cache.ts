/**
 * Content-hashed R2 cache for image search hits (`cached_photos` in D1 `META`, gzipped objects in R2 `ARTIFACTS`).
 * Revalidates via `If-None-Match` / `If-Modified-Since`, checks `robots.txt` on every hop, verifies header bytes
 * through WASM `photo_inspect`, and skips R2 `PUT` when the photo SHA-256 already exists in the same scope.
 */
import { base64ToBytes, bytesToBase64, readResponseCapped, sha256Hex } from './bytes';
import type { AgentDispatchResult } from './agent-hub';
import { checkRobotsTxt } from './robots';
import {
  type OptionalStorageBindings,
  sanitizeStorageUserId,
  storageKey,
  writeArtifactToR2,
} from './storage';
import { callCoreWasm } from './wasm-bridge';

export type PhotoDispatchFn = (rawBody: string, traceMap: Record<string, string>) => Promise<AgentDispatchResult>;

const PHOTO_CACHE_MAX_HITS = 12;
const PHOTO_CACHE_CONCURRENCY = 4;
const PHOTO_TIMEOUT_MS = 5_000;
const PHOTO_TOTAL_BUDGET_MS = 8_000;
const PHOTO_HOST_MIN_PAUSE_MS = 1_000;
const MAX_PHOTO_BYTES = 8 * 1024 * 1024;
const PHOTO_CACHE_TTL_MS = 24 * 3_600_000;
const PHOTO_PRUNE_MAX_AGE_MS = 30 * 24 * 3_600_000;
const PHOTO_PRUNE_MAX_ROWS = 10_000;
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
  userAgent?: string;
  fetchFn?: typeof fetch;
  dispatchFetch?: PhotoDispatchFn;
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
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_cached_photos_checked_at ON cached_photos(checked_at)'),
  ]);
  initializedPhotoCacheDbs.add(metaDb);
}

/** Removes stale (>30d) and excess (>10,000) rows from cached_photos. */
export async function pruneExpiredCachedPhotos(metaDb: D1Database, nowMs = Date.now()): Promise<number> {
  await ensureCachedPhotosTable(metaDb);
  const cutoff = nowMs - PHOTO_PRUNE_MAX_AGE_MS;
  const expired = await metaDb.prepare('DELETE FROM cached_photos WHERE checked_at < ?').bind(cutoff).run();
  const excess = await metaDb
    .prepare(
      `DELETE FROM cached_photos WHERE url_key NOT IN (
         SELECT url_key FROM cached_photos ORDER BY checked_at DESC LIMIT ?
       )`,
    )
    .bind(PHOTO_PRUNE_MAX_ROWS)
    .run();
  return (expired.meta?.changes ?? 0) + (excess.meta?.changes ?? 0);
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
  delete hit.photoSkipped;
}

type PhotoFetchOutcome =
  | { kind: 'ok'; bytes: Uint8Array; contentType: string; etag: string; lastModified: string }
  | { kind: 'not_modified'; etag: string; lastModified: string }
  | { kind: 'skip'; reason: string };

const hostNextAllowedByFetch = new WeakMap<typeof fetch, Map<string, number>>();

function getHostPaceMap(fetchFn: typeof fetch): Map<string, number> {
  let m = hostNextAllowedByFetch.get(fetchFn);
  if (!m) {
    m = new Map();
    hostNextAllowedByFetch.set(fetchFn, m);
  }
  return m;
}

async function waitForHostTurn(
  host: string,
  paceMap: Map<string, number>,
  crawlDelayMs: number,
  deadlineAt: number,
): Promise<{ ok: true } | { ok: false; reason: string }> {
  const now = Date.now();
  const minPause = Math.max(PHOTO_HOST_MIN_PAUSE_MS, crawlDelayMs);
  const nextAt = paceMap.get(host) ?? 0;
  if (nextAt > now) {
    const waitMs = nextAt - now;
    if (now + waitMs >= deadlineAt) {
      return { ok: false, reason: crawlDelayMs > PHOTO_HOST_MIN_PAUSE_MS ? 'crawl_delay_exceeds_budget' : 'timeout' };
    }
    await new Promise<void>((resolve) => setTimeout(resolve, waitMs));
  }
  paceMap.set(host, Date.now() + minPause);
  return { ok: true };
}

async function fetchImageViaNode(params: {
  initialUrl: string;
  prev: CachedPhotoRow | null;
  hasPrevBlob: boolean;
  dispatchFetch: PhotoDispatchFn;
  deadlineAt: number;
  selfHost: string;
}): Promise<PhotoFetchOutcome> {
  const { initialUrl, prev, hasPrevBlob, dispatchFetch, deadlineAt, selfHost } = params;
  const remainingSec = Math.max(1, Math.min(8, Math.ceil((deadlineAt - Date.now()) / 1000)));
  if (Date.now() >= deadlineAt) return { kind: 'skip', reason: 'timeout' };

  const checked = callCoreWasm<UrlInspectResult>('photo_inspect', {
    mode: 'url',
    url: initialUrl,
    selfHost,
  });
  if (!checked.valid || !checked.url) return { kind: 'skip', reason: 'invalid_url' };

  const reqItem: Json = {
    id: 'photo-1',
    url: checked.url,
    kind: 'text',
    accept: PHOTO_ACCEPT_HEADER,
  };
  if (prev && hasPrevBlob) {
    if (prev.etag) reqItem.ifNoneMatch = prev.etag;
    if (prev.last_modified) reqItem.ifModifiedSince = prev.last_modified;
  }
  const callBody = JSON.stringify({
    requests: [reqItem],
    options: {
      includeBody: true,
      respectRobots: true,
      maxBytes: MAX_PHOTO_BYTES,
      pauseMs: PHOTO_HOST_MIN_PAUSE_MS,
      timeoutMs: PHOTO_TIMEOUT_MS,
      retries: 0,
    },
    maxSeconds: remainingSec,
  });
  let dispatched: AgentDispatchResult;
  try {
    dispatched = await dispatchFetch(callBody, {});
  } catch {
    return { kind: 'skip', reason: 'node_error' };
  }
  if (!dispatched.ok) {
    if (dispatched.error === 'no_nodes' || dispatched.error === 'no_agents') return { kind: 'skip', reason: 'no_nodes' };
    if (dispatched.status === 429 || dispatched.error === 'rate_limited') return { kind: 'skip', reason: 'rate_limited' };
    if (dispatched.status === 504 || dispatched.error === 'timeout') return { kind: 'skip', reason: 'timeout' };
    return { kind: 'skip', reason: 'node_error' };
  }
  let parsed: { results?: Json[] };
  try {
    parsed = JSON.parse(dispatched.bodyText) as { results?: Json[] };
  } catch {
    return { kind: 'skip', reason: 'node_error' };
  }
  const res = parsed.results?.[0];
  if (!res) return { kind: 'skip', reason: 'fetch_error' };
  const status = typeof res.status === 'number' ? res.status : 0;
  const outcome = typeof res.outcome === 'string' ? res.outcome : '';
  const problem = typeof res.problem === 'string' ? res.problem.toLowerCase() : '';
  const respHeaders =
    res.responseHeaders && typeof res.responseHeaders === 'object' ? (res.responseHeaders as Record<string, string>) : {};
  const etag = (typeof res.etag === 'string' ? res.etag : respHeaders.etag ?? '').trim();
  const lastModified = (typeof res.lastModified === 'string' ? res.lastModified : respHeaders['last-modified'] ?? '').trim();
  const contentType = typeof res.contentType === 'string' ? res.contentType : respHeaders['content-type'] ?? '';

  if (status === 304) return { kind: 'not_modified', etag, lastModified };
  if (outcome === 'skip' && problem.includes('robots')) return { kind: 'skip', reason: 'robots_disallowed' };
  if (outcome === 'too_large' || res.truncated === true) return { kind: 'skip', reason: 'too_large' };
  if (status === 429 || outcome === 'stop' || outcome === 'rate_limited') return { kind: 'skip', reason: 'rate_limited' };
  if (outcome === 'timeout') return { kind: 'skip', reason: 'timeout' };
  if (outcome !== 'ok' || status !== 200) return { kind: 'skip', reason: status >= 400 ? 'http_error' : 'fetch_error' };

  const body = typeof res.body === 'string' ? res.body : '';
  if (!body) return { kind: 'skip', reason: 'empty_body' };
  let rawBytes: Uint8Array;
  try {
    rawBytes =
      res.bodyEncoding === 'base64' ? base64ToBytes(body) : new TextEncoder().encode(body);
  } catch {
    return { kind: 'skip', reason: 'fetch_error' };
  }
  return { kind: 'ok', bytes: rawBytes, contentType, etag, lastModified };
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
  hasPrevBlob: boolean;
  activeFetch: typeof fetch;
  userAgent: string;
  paceMap: Map<string, number>;
  deadlineAt: number;
  selfHost: string;
}): Promise<PhotoFetchOutcome> {
  const { initialUrl, prev, hasPrevBlob, activeFetch, userAgent, paceMap, deadlineAt, selfHost } = params;
  let currentUrl = initialUrl;

  for (let hop = 0; hop <= MAX_REDIRECTS; hop++) {
    const remainingMs = deadlineAt - Date.now();
    if (remainingMs <= 0) return { kind: 'skip', reason: 'timeout' };

    const checked = callCoreWasm<UrlInspectResult>('photo_inspect', {
      mode: 'url',
      url: currentUrl,
      selfHost,
    });
    if (!checked.valid || !checked.url) return { kind: 'skip', reason: 'invalid_url' };

    let parsed: URL;
    try {
      parsed = new URL(checked.url);
    } catch {
      return { kind: 'skip', reason: 'invalid_url' };
    }

    const hopDeadlineAt = Math.min(deadlineAt, Date.now() + PHOTO_TIMEOUT_MS);
    const verdict = await checkRobotsTxt(parsed, userAgent, activeFetch, hopDeadlineAt, selfHost);
    if (!verdict.allowed) {
      return {
        kind: 'skip',
        reason: verdict.reason.includes('deadline') ? 'timeout' : 'robots_disallowed',
      };
    }

    const turn = await waitForHostTurn(parsed.hostname.toLowerCase(), paceMap, verdict.crawlDelayMs ?? 0, deadlineAt);
    if (!turn.ok) return { kind: 'skip', reason: turn.reason };

    const fetchTimeoutMs = Math.min(PHOTO_TIMEOUT_MS, deadlineAt - Date.now());
    if (fetchTimeoutMs <= 0) return { kind: 'skip', reason: 'timeout' };

    const headers: Record<string, string> = {
      'user-agent': userAgent,
      accept: PHOTO_ACCEPT_HEADER,
    };
    if (hop === 0 && prev && hasPrevBlob) {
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
      if (!location || hop === MAX_REDIRECTS) return { kind: 'skip', reason: 'too_many_redirects' };
      try {
        currentUrl = new URL(location, parsed.href).href;
      } catch {
        return { kind: 'skip', reason: 'invalid_url' };
      }
      continue;
    }

    if (resp.status === 304) {
      await resp.body?.cancel().catch(() => undefined);
      return {
        kind: 'not_modified',
        etag: resp.headers.get('etag')?.trim() ?? '',
        lastModified: resp.headers.get('last-modified')?.trim() ?? '',
      };
    }
    if (resp.status === 429 || resp.status === 503) {
      await resp.body?.cancel().catch(() => undefined);
      return { kind: 'skip', reason: 'rate_limited' };
    }
    if (resp.status !== 200) {
      await resp.body?.cancel().catch(() => undefined);
      return { kind: 'skip', reason: 'http_error' };
    }
    const rawBytes = await readResponseCapped(resp, MAX_PHOTO_BYTES);
    if (rawBytes.byteLength === 0) return { kind: 'skip', reason: 'empty_body' };
    return {
      kind: 'ok',
      bytes: rawBytes,
      contentType: resp.headers.get('content-type') ?? '',
      etag: resp.headers.get('etag')?.trim() ?? '',
      lastModified: resp.headers.get('last-modified')?.trim() ?? '',
    };
  }

  return { kind: 'skip', reason: 'too_many_redirects' };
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
  userAgent: string;
  paceMap: Map<string, number>;
  activeFetch: typeof fetch;
  dispatchFetch?: PhotoDispatchFn;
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
    userAgent,
    paceMap,
    activeFetch,
    dispatchFetch,
    deadlineAt,
    inFlightBySha,
  } = params;

  if (Date.now() >= deadlineAt) {
    hit.photoSkipped = 'timeout';
    return;
  }

  const urlKey = `${scopePrefix}:${await sha256Hex(imageUrl)}`;
  const prev = await readCachedPhotoRow(metaDb, urlKey);
  const hasPrevBlob = prev ? (await bucket.head(prev.r2_key)) !== null : false;
  const now = Date.now();

  if (!noCache && ttlCapMs > 0 && prev && hasPrevBlob && now - prev.checked_at <= ttlCapMs) {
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

  const fetched = dispatchFetch
    ? await fetchImageViaNode({ initialUrl: imageUrl, prev, hasPrevBlob, dispatchFetch, deadlineAt, selfHost })
    : await fetchImageWithChecks({ initialUrl: imageUrl, prev, hasPrevBlob, activeFetch, userAgent, paceMap, deadlineAt, selfHost });

  if (fetched.kind === 'skip') {
    hit.photoSkipped = fetched.reason;
    return;
  }

  if (fetched.kind === 'not_modified') {
    if (prev && hasPrevBlob) {
      const checkedAt = Date.now();
      const nextEtag = fetched.etag || prev.etag;
      const nextLastMod = fetched.lastModified || prev.last_modified;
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
      return;
    }
    hit.photoSkipped = 'fetch_error';
    return;
  }

  const rawBytes = fetched.bytes;
  if (rawBytes.byteLength === 0) {
    hit.photoSkipped = 'empty_body';
    return;
  }

  const info = callCoreWasm<BytesInspectResult>('photo_inspect', {
    mode: 'bytes',
    headBase64: bytesToBase64(rawBytes.subarray(0, PHOTO_HEADER_SAMPLE_BYTES)),
    contentType: fetched.contentType,
  });
  if (!info.valid) {
    hit.photoSkipped = 'not_image';
    return;
  }

  const newContentSha256 = await sha256Hex(rawBytes);
  const etag = fetched.etag;
  const lastModified = fetched.lastModified;
  const checkedAt = Date.now();

  if (prev && prev.content_sha256 === newContentSha256 && hasPrevBlob) {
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
  const {
    results,
    env,
    userId = 'owner',
    isPrivate,
    noCache = false,
    cacheMaxAgeMs,
    selfHost = '',
    userAgent = PHOTO_USER_AGENT,
    fetchFn,
    dispatchFetch,
  } = params;
  const bucket = env.ARTIFACTS;
  const metaDb = env.META;
  if (!bucket || !metaDb || results.length === 0) return;

  const candidates: Array<{ hit: Json; imageUrl: string; host: string }> = [];
  for (const hit of results) {
    if (candidates.length >= PHOTO_CACHE_MAX_HITS) break;
    const rawUrl = hit.imageUrl;
    if (typeof rawUrl === 'string' && rawUrl.trim() !== '') {
      const trimmed = rawUrl.trim();
      const parsed = URL.canParse(trimmed) ? new URL(trimmed) : null;
      candidates.push({ hit, imageUrl: trimmed, host: parsed ? parsed.hostname.toLowerCase() : trimmed });
    }
  }
  if (candidates.length === 0) return;

  await ensureCachedPhotosTable(metaDb);

  const safeUserId = isPrivate ? sanitizeStorageUserId(userId) : 'owner';
  const scopePrefix = isPrivate ? `private:${safeUserId}` : 'public';
  const hasTestFetch = Boolean(env.SAFE_PUBLIC_FETCH || fetchFn);
  const activeFetch = env.SAFE_PUBLIC_FETCH ?? fetchFn ?? fetch;
  const useNodeDispatch = !hasTestFetch && dispatchFetch !== undefined;
  const paceMap = getHostPaceMap(activeFetch);
  const ttlCapMs = cacheMaxAgeMs !== undefined ? Math.min(cacheMaxAgeMs, PHOTO_CACHE_TTL_MS) : PHOTO_CACHE_TTL_MS;
  const deadlineAt = Date.now() + PHOTO_TOTAL_BUDGET_MS;
  const inFlightBySha = new Map<string, Promise<StoredPhotoMeta>>();

  const byHost = new Map<string, Array<{ hit: Json; imageUrl: string }>>();
  for (const c of candidates) {
    const bucketList = byHost.get(c.host);
    if (bucketList) bucketList.push(c);
    else byHost.set(c.host, [c]);
  }
  const hostQueues = [...byHost.values()];
  let cursor = 0;
  const workerCount = Math.min(PHOTO_CACHE_CONCURRENCY, hostQueues.length);
  await Promise.all(
    Array.from({ length: workerCount }, async () => {
      for (;;) {
        const qIdx = cursor++;
        if (qIdx >= hostQueues.length || Date.now() >= deadlineAt) return;
        for (const item of hostQueues[qIdx]!) {
          if (Date.now() >= deadlineAt) {
            item.hit.photoSkipped = 'timeout';
            continue;
          }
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
              userAgent,
              paceMap,
              activeFetch,
              ...(useNodeDispatch ? { dispatchFetch } : {}),
              deadlineAt,
              inFlightBySha,
            });
          } catch {
            item.hit.photoSkipped = 'fetch_error';
          }
        }
      }
    }),
  );
}
