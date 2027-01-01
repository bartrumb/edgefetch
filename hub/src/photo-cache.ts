/**
 * The pictures of image search results, kept in R2 `ARTIFACTS` with a row each in D1 `META` (`cached_photos`).
 *
 * The Worker never requests a picture from a site. It sends the call Go builds (`websearch.PhotoCall`) to a node, which
 * obeys robots.txt, Crawl-delay and the host's pace on every hop as for any request, and uploads the bytes to
 * `PUT /agent/artifacts/…` (`artifact-upload.ts`). There they are checked to be an image and stored under the SHA-256 of
 * the bytes, so the same picture at two addresses is one object. A row is found by the normalised address, and a copy
 * older than a day is revalidated through a node with `If-None-Match` / `If-Modified-Since`.
 */
import type { AgentDispatchResult, ArtifactDispatchPolicy } from './agent-hub';
import { photoLimits } from './artifact-upload';
import { sha256Hex } from './bytes';
import { type OptionalStorageBindings, r2PhotoKey, sanitizeStorageUserId } from './storage';
import { callCoreWasm } from './wasm-bridge';

/** Sends a call to a node, which may upload what it fetches as `policy` says. */
export type PhotoDispatchFn = (rawBody: string, traceMap: Record<string, string>, policy: ArtifactDispatchPolicy) => Promise<AgentDispatchResult>;

const PHOTO_CACHE_MAX_HITS = 12;
const PHOTO_CACHE_CONCURRENCY = 4;
const PHOTO_TOTAL_BUDGET_MS = 8_000;
const PHOTO_CACHE_TTL_MS = 24 * 3_600_000;
const PHOTO_PRUNE_MAX_AGE_MS = 30 * 24 * 3_600_000;
const PHOTO_PRUNE_MAX_ROWS = 10_000;
/** Rows, and so at most as many objects, removed in one run of the daily cleanup. */
const PHOTO_PRUNE_BATCH = 500;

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

/** What a node's result means for the picture (`websearch.ReadPhotoReply`). */
interface PhotoReply {
  state: 'stored' | 'not_modified' | 'skip';
  reason?: string;
  contentSha256?: string;
  contentBytes?: number;
  etag?: string;
  lastModified?: string;
}

export interface CacheSearchPhotosParams {
  results: Json[];
  env: OptionalStorageBindings;
  userId?: string;
  isPrivate: boolean;
  noCache?: boolean;
  cacheMaxAgeMs?: number;
  selfHost?: string;
  /** Without it no node can be asked, and every picture that is not cached is skipped as `no_node`. */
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
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_cached_photos_r2_key ON cached_photos(r2_key)'),
  ]);
  initializedPhotoCacheDbs.add(metaDb);
}

/**
 * Deletes the pictures among `keys` that no row names any more. Objects from before pictures had a place of their own
 * are left to the bucket's expiry rules.
 */
async function deleteUnreferencedPhotos(metaDb: D1Database, bucket: R2Bucket, keys: Iterable<string>): Promise<number> {
  const { prefix } = photoLimits();
  const unused: string[] = [];
  for (const key of new Set(keys)) {
    if (!key.startsWith(prefix)) continue;
    const named = await metaDb.prepare('SELECT 1 AS named FROM cached_photos WHERE r2_key = ? LIMIT 1').bind(key).first();
    if (!named) unused.push(key);
  }
  if (unused.length > 0) await bucket.delete(unused);
  return unused.length;
}

/**
 * Removes rows that were not checked for 30 days, and the oldest beyond 10,000, a batch at a time, and with each the
 * picture it named unless another row names the same one. Returns how many rows went.
 */
export async function pruneExpiredCachedPhotos(metaDb: D1Database, bucket?: R2Bucket, nowMs = Date.now()): Promise<number> {
  await ensureCachedPhotosTable(metaDb);
  const doomed = await metaDb
    .prepare(
      `SELECT url_key, r2_key FROM cached_photos
       WHERE checked_at < ? OR url_key NOT IN (SELECT url_key FROM cached_photos ORDER BY checked_at DESC LIMIT ?)
       ORDER BY checked_at LIMIT ?`,
    )
    .bind(nowMs - PHOTO_PRUNE_MAX_AGE_MS, PHOTO_PRUNE_MAX_ROWS, PHOTO_PRUNE_BATCH)
    .all<{ url_key: string; r2_key: string }>();
  const rows = doomed.results ?? [];
  for (let i = 0; i < rows.length; i += 50) {
    const part = rows.slice(i, i + 50);
    await metaDb
      .prepare(`DELETE FROM cached_photos WHERE url_key IN (${part.map(() => '?').join(',')})`)
      .bind(...part.map((r) => r.url_key))
      .run();
  }
  if (bucket) await deleteUnreferencedPhotos(metaDb, bucket, rows.map((r) => r.r2_key));
  return rows.length;
}

function applyPhotoFields(
  hit: Json,
  row: Pick<CachedPhotoRow, 'content_sha256' | 'mime_type' | 'format' | 'bytes' | 'width' | 'height'>,
  photoCached: boolean,
  photoR2Updated: boolean,
): void {
  hit.photoSha256 = row.content_sha256;
  hit.artifactId = row.content_sha256;
  hit.artifactUrl = `/v1/artifacts/${row.content_sha256}?format=image`;
  hit.imageMimeType = row.mime_type;
  hit.imageBytes = row.bytes;
  if (row.width > 0) hit.imageWidth = row.width;
  if (row.height > 0) hit.imageHeight = row.height;
  if (row.format) hit.imageFormat = row.format;
  hit.photoCached = photoCached;
  hit.photoR2Updated = photoR2Updated;
  delete hit.photoSkipped;
}

/** Asks a node for the picture. The bytes do not come back here: the node uploads them, and the reply names them. */
async function askNodeForPhoto(params: {
  url: string;
  prev: CachedPhotoRow | null;
  dispatchFetch: PhotoDispatchFn;
  policy: ArtifactDispatchPolicy;
  deadlineAt: number;
}): Promise<PhotoReply> {
  const { url, prev, dispatchFetch, policy, deadlineAt } = params;
  const skip = (reason: string): PhotoReply => ({ state: 'skip', reason });
  const leftMs = deadlineAt - Date.now();
  if (leftMs <= 0) return skip('timeout');
  const { call } = callCoreWasm<{ call: Json }>('photo_inspect', {
    mode: 'call',
    ask: { url, etag: prev?.etag ?? '', lastModified: prev?.last_modified ?? '', maxSeconds: Math.ceil(leftMs / 1000) },
  });
  let dispatched: AgentDispatchResult;
  try {
    dispatched = await dispatchFetch(JSON.stringify(call), {}, policy);
  } catch {
    return skip('node_error');
  }
  if (!dispatched.ok) {
    if (dispatched.error === 'no_nodes' || dispatched.error === 'no_agents') return skip('no_node');
    if (dispatched.status === 429 || dispatched.error === 'rate_limited') return skip('rate_limited');
    if (dispatched.status === 504 || dispatched.error === 'timeout') return skip('timeout');
    return skip('node_error');
  }
  let result: Json | undefined;
  try {
    result = (JSON.parse(dispatched.bodyText) as { results?: Json[] }).results?.[0];
  } catch {
    return skip('node_error');
  }
  if (!result || typeof result !== 'object') return skip('fetch_error');
  const { status, outcome, problem, contentType, etag, lastModified, truncated, artifactError, artifact } = result;
  // Only what Go reads, and of a body only that there is one: a node without uploads sends megabytes here.
  return callCoreWasm<PhotoReply>('photo_inspect', {
    mode: 'reply',
    result: { status, outcome, problem, contentType, etag, lastModified, truncated, artifactError, artifact, body: result.body ? 'inline' : '' },
  });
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
      row.url_key, row.scope_prefix, row.image_url, row.content_sha256, row.blob_sha256, row.r2_key, row.mime_type, row.format,
      row.bytes, row.width, row.height, row.etag, row.last_modified, row.checked_at, row.updated_at,
    )
    .run();
}

interface PhotoScope {
  bucket: R2Bucket;
  metaDb: D1Database;
  /** `public`, or `private:<user>`: rows of one scope are never served to another. */
  scopePrefix: string;
  /** Set when the pictures are private to this user. */
  photoUserId: string | undefined;
  noCache: boolean;
  ttlCapMs: number;
  selfHost: string;
  dispatchFetch: PhotoDispatchFn | undefined;
  deadlineAt: number;
}

async function processOnePhoto(hit: Json, imageUrl: string, scope: PhotoScope): Promise<void> {
  const { bucket, metaDb, scopePrefix, photoUserId, dispatchFetch, deadlineAt } = scope;
  if (Date.now() >= deadlineAt) {
    hit.photoSkipped = 'timeout';
    return;
  }
  // The row is found by the address as Go normalises it, so two spellings of one address share a row.
  const checked = callCoreWasm<{ valid: boolean; url: string }>('photo_inspect', { mode: 'url', url: imageUrl, selfHost: scope.selfHost });
  if (!checked.valid || !checked.url) {
    hit.photoSkipped = 'invalid_url';
    return;
  }
  const urlKey = `${scopePrefix}:${await sha256Hex(checked.url)}`;
  const row = await metaDb
    .prepare(
      `SELECT url_key, scope_prefix, image_url, content_sha256, blob_sha256, r2_key, mime_type, format,
              bytes, width, height, etag, last_modified, checked_at, updated_at
       FROM cached_photos WHERE url_key = ? LIMIT 1`,
    )
    .bind(urlKey)
    .first<CachedPhotoRow>();
  // A row is of use while the picture it names is there. Rows from before pictures had a place of their own name a
  // gzipped artifact, which cannot be served as an image, so those are fetched again.
  const prev =
    row && row.r2_key === r2PhotoKey(row.content_sha256, photoUserId) && (await bucket.head(row.r2_key)) !== null ? row : null;

  if (prev && !scope.noCache && scope.ttlCapMs > 0 && Date.now() - prev.checked_at <= scope.ttlCapMs) {
    applyPhotoFields(hit, prev, true, false);
    return;
  }
  if (!dispatchFetch) {
    hit.photoSkipped = 'no_node';
    return;
  }

  const policy: ArtifactDispatchPolicy = {
    mode: 'r2',
    retention: 'stored',
    maxContentBytes: photoLimits().maxBytes,
    photo: photoUserId ? { userId: photoUserId } : {},
  };
  const reply = await askNodeForPhoto({ url: checked.url, prev, dispatchFetch, policy, deadlineAt });
  const checkedAt = Date.now();

  if (reply.state === 'not_modified') {
    if (!prev) {
      hit.photoSkipped = 'fetch_error';
      return;
    }
    await metaDb
      .prepare('UPDATE cached_photos SET checked_at = ?, etag = ?, last_modified = ? WHERE url_key = ?')
      .bind(checkedAt, reply.etag || prev.etag, reply.lastModified || prev.last_modified, urlKey)
      .run();
    applyPhotoFields(hit, prev, true, false);
    return;
  }
  if (reply.state !== 'stored' || !reply.contentSha256) {
    // A picture the node uploaded but whose result is refused (an error page, a cut body, what the site calls a page) is not kept.
    if (reply.contentSha256) await deleteUnreferencedPhotos(metaDb, bucket, [r2PhotoKey(reply.contentSha256, photoUserId)]).catch(() => 0);
    hit.photoSkipped = reply.reason || 'fetch_error';
    return;
  }

  const contentSha256 = reply.contentSha256;
  const key = r2PhotoKey(contentSha256, photoUserId);
  const stored = await bucket.head(key);
  const mimeType = stored?.httpMetadata?.contentType ?? '';
  if (!stored || stored.size !== reply.contentBytes || !mimeType.startsWith('image/')) {
    hit.photoSkipped = 'storage_error';
    return;
  }
  // The same bytes may be known already, from this address or another.
  const known = await metaDb
    .prepare('SELECT 1 AS known FROM cached_photos WHERE scope_prefix = ? AND content_sha256 = ? AND r2_key = ? LIMIT 1')
    .bind(scopePrefix, contentSha256, key)
    .first();
  const next: CachedPhotoRow = {
    url_key: urlKey,
    scope_prefix: scopePrefix,
    image_url: checked.url,
    content_sha256: contentSha256,
    blob_sha256: contentSha256,
    r2_key: key,
    mime_type: mimeType,
    format: stored.customMetadata?.format ?? '',
    bytes: stored.size,
    width: Number(stored.customMetadata?.width) || 0,
    height: Number(stored.customMetadata?.height) || 0,
    etag: reply.etag ?? '',
    last_modified: reply.lastModified ?? '',
    checked_at: checkedAt,
    updated_at: checkedAt,
  };
  await upsertCachedPhotoRow(metaDb, next);
  // The picture this address had before, if it changed.
  if (row && row.r2_key !== key) await deleteUnreferencedPhotos(metaDb, bucket, [row.r2_key]).catch(() => 0);
  applyPhotoFields(hit, next, Boolean(known), !known);
}

/**
 * Gives up to 12 image search hits a stored picture, or the reason there is none (`photoSkipped`): every hit with an
 * `imageUrl` gets one or the other. Nodes do the fetching; see the top of this file.
 */
export async function cacheSearchPhotos(params: CacheSearchPhotosParams): Promise<void> {
  const { results, env, userId = 'owner', isPrivate, noCache = false, cacheMaxAgeMs, selfHost = '', dispatchFetch } = params;
  const bucket = env.ARTIFACTS;
  const metaDb = env.META;
  if (!bucket || !metaDb || results.length === 0) return;

  const candidates: Array<{ hit: Json; imageUrl: string; host: string }> = [];
  for (const hit of results) {
    const imageUrl = typeof hit.imageUrl === 'string' ? hit.imageUrl.trim() : '';
    if (imageUrl === '') continue;
    delete hit.photoSkipped;
    if (candidates.length >= PHOTO_CACHE_MAX_HITS) {
      hit.photoSkipped = 'over_limit';
      continue;
    }
    const parsed = URL.parse(imageUrl);
    candidates.push({ hit, imageUrl, host: parsed ? parsed.hostname.toLowerCase() : imageUrl });
  }
  if (candidates.length === 0) return;

  await ensureCachedPhotosTable(metaDb);

  const scope: PhotoScope = {
    bucket,
    metaDb,
    scopePrefix: isPrivate ? `private:${sanitizeStorageUserId(userId)}` : 'public',
    photoUserId: isPrivate ? sanitizeStorageUserId(userId) : undefined,
    noCache,
    ttlCapMs: cacheMaxAgeMs !== undefined ? Math.min(cacheMaxAgeMs, PHOTO_CACHE_TTL_MS) : PHOTO_CACHE_TTL_MS,
    selfHost,
    dispatchFetch,
    deadlineAt: Date.now() + PHOTO_TOTAL_BUDGET_MS,
  };

  // One host's pictures are asked for one after the other; the hub's pace for the host holds between searches too.
  const byHost = new Map<string, Array<{ hit: Json; imageUrl: string }>>();
  for (const c of candidates) {
    const queue = byHost.get(c.host);
    if (queue) queue.push(c);
    else byHost.set(c.host, [c]);
  }
  const hostQueues = [...byHost.values()];
  let cursor = 0;
  await Promise.all(
    Array.from({ length: Math.min(PHOTO_CACHE_CONCURRENCY, hostQueues.length) }, async () => {
      for (;;) {
        const queue = hostQueues[cursor++];
        if (!queue) return;
        for (const item of queue) {
          try {
            await processOnePhoto(item.hit, item.imageUrl, scope);
          } catch {
            item.hit.photoSkipped = 'fetch_error';
          }
        }
      }
    }),
  );
}
