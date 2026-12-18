/** `read_artifact`, `search_artifact` and `GET /v1/artifacts/<id>`: stored bodies and Markdown, one page or match at a time. */
import {
  type ArtifactSetLookup,
  artifactSetSha,
  MAX_ARTIFACT_SET_BYTES,
  readArtifactSetText,
  scanArtifactSet,
} from './artifact-set';
import { encodeBodyForWire } from './bytes';
import { cleanMarkdown } from './clean-markdown';
import { type Checkpoint, cleanPage } from './markdown-checks';
import { getActiveCallerAuthContext } from './oauth';
import {
  type ArtifactRetention,
  type ArtifactVisibility,
  isValidRetention,
  isValidSha256Hex,
  r2DerivedKey,
  r2PrivateDerivedKey,
  readVerifiedArtifactFromR2,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
} from './storage';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const DEFAULT_PAGE_LIMIT = 65_536;
const MAX_PAGE_LIMIT = 1 << 20;

interface ArtifactLookup {
  bucket: R2Bucket;
  metaDb?: D1Database;
  blobSha256: string;
  retention?: ArtifactRetention;
  format?: 'raw' | 'markdown';
  userId?: string;
  visibility?: ArtifactVisibility;
}

type ReadFailure = { ok: false; status: number; via?: 'hub'; error: string; message?: string };

const INVALID_ID: ReadFailure = {
  ok: false,
  status: 400,
  error: 'invalid_artifact_id',
  message: 'artifactId must be a 64-character lowercase hex SHA-256 (or md:<sha256> for derived Markdown, set:<sha256> for a large download).',
};
const NOT_FOUND: ReadFailure = {
  ok: false,
  status: 404,
  via: 'hub',
  error: 'artifact_not_found',
  message: 'Artifact was not found or has expired.',
};

/** A stored artifact as text. Offsets are UTF-16 units, as pages and search results count them. */
interface ArtifactDocument {
  blobSha256: string;
  contentSha256: string;
  retention: ArtifactRetention;
  format: 'raw' | 'markdown';
  text: string;
  totalBytes: number;
  bodyEncoding: 'utf-8' | 'base64';
  checkpoints?: Checkpoint[];
  /** Only the first 4 MB of the stored Markdown are in `text`. */
  sourceTruncated?: true;
}

/** The text at `[start, end)` as callers may see it: a page that starts inside a Markdown fence opens it again. */
function sliceOf(doc: ArtifactDocument, start: number, end: number): string {
  const slice = doc.text.slice(start, end);
  return doc.format === 'markdown' ? cleanPage({ text: doc.text, checkpoints: doc.checkpoints ?? [] }, start, slice) : slice;
}

interface Access {
  userId?: string;
  privateOnly: boolean;
}

/**
 * Whose artifacts a caller may read: their own private ones first, and public ones unless they are a member or asked
 * for private only. Every reader goes through here.
 */
function accessOf(params: Pick<ArtifactLookup, 'userId' | 'visibility'>): Access {
  const auth = getActiveCallerAuthContext();
  const userId = params.userId ?? auth?.userId;
  const isMember = Boolean(userId && sanitizeStorageUserId(userId) !== 'owner' && auth?.role !== 'owner');
  return { ...(userId ? { userId } : {}), privateOnly: params.visibility === 'private' || isMember };
}

/** The lookup for a `set:` ID, null for any other ID. */
function setLookupOf(params: ArtifactLookup): ArtifactSetLookup | ReadFailure | null {
  const sha = artifactSetSha(params.blobSha256.trim().toLowerCase());
  if (sha === null) return null;
  if (!sha) return INVALID_ID;
  return { bucket: params.bucket, sha, ...(params.retention ? { retention: params.retention } : {}), ...accessOf(params) };
}

/** Markdown the hub stored under the hash of its content, or of the page it was made from. */
async function findMarkdown(
  bucket: R2Bucket,
  contentSha256: string,
  { userId, privateOnly }: Access,
): Promise<Omit<ArtifactDocument, 'blobSha256'> | null> {
  const obj =
    (userId && (await bucket.get(r2PrivateDerivedKey(userId, SCRAPE_PIPELINE_VERSION, 'markdown', contentSha256)))) ||
    (!privateOnly && (await bucket.get(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', contentSha256)))) ||
    null;
  if (!obj) return null;
  const clean = await cleanMarkdown(new Uint8Array(await obj.arrayBuffer()), {
    key: contentSha256,
    cleaned: Number(obj.customMetadata?.pipelineVersion) >= SCRAPE_PIPELINE_VERSION,
    userId,
    isPrivate: privateOnly,
  });
  return {
    contentSha256,
    retention: 'stored',
    format: 'markdown',
    text: clean.text,
    totalBytes: clean.byteLength,
    bodyEncoding: 'utf-8',
    checkpoints: clean.checkpoints,
    ...(clean.sourceTruncated ? { sourceTruncated: true } : {}),
  };
}

/** What META recorded about a public artifact. */
async function recordedArtifact(metaDb: D1Database, sha: string): Promise<{ contentSha256?: string; retention?: ArtifactRetention }> {
  const row = await metaDb
    .prepare('SELECT content_sha256, retention FROM artifacts WHERE blob_sha256 = ? LIMIT 1')
    .bind(sha)
    .first<{ content_sha256: string; retention?: string }>()
    .catch(() => null);
  return {
    ...(isValidSha256Hex(row?.content_sha256) ? { contentSha256: row.content_sha256 } : {}),
    ...(isValidRetention(row?.retention) ? { retention: row.retention } : {}),
  };
}

/** Resolves an ordinary artifact ID to its text for one caller. */
async function loadDocument(params: ArtifactLookup): Promise<{ ok: true; doc: ArtifactDocument } | ReadFailure> {
  const { bucket, metaDb } = params;
  const id = params.blobSha256.trim().toLowerCase();
  const isMarkdownId = id.startsWith('md:');
  const sha = isMarkdownId ? id.slice(3) : id;
  if (!isValidSha256Hex(sha)) return INVALID_ID;
  const access = accessOf(params);
  const wantsMarkdown = isMarkdownId || params.format === 'markdown';

  if (isMarkdownId) {
    const doc = await findMarkdown(bucket, sha, access);
    if (doc) return { ok: true, doc: { blobSha256: id, ...doc } };
  }
  const recorded = metaDb && !access.privateOnly ? await recordedArtifact(metaDb, sha) : {};
  if (wantsMarkdown && recorded.contentSha256) {
    const doc = await findMarkdown(bucket, recorded.contentSha256, access);
    if (doc) return { ok: true, doc: { blobSha256: id, ...doc } };
  }

  const raw = await readVerifiedArtifactFromR2({
    bucket,
    blobSha256: sha,
    preferredRetention: params.retention ?? recorded.retention,
    expectedContentSha256: recorded.contentSha256,
    userId: access.userId,
    visibility: access.privateOnly ? 'private' : params.visibility,
  });
  if (wantsMarkdown && raw.ok && raw.contentSha256 !== recorded.contentSha256) {
    const doc = await findMarkdown(bucket, raw.contentSha256, access);
    if (doc) return { ok: true, doc: { blobSha256: id, ...doc } };
  }
  if (isMarkdownId || (!raw.ok && raw.error === 'artifact_expired')) return NOT_FOUND;
  if (!raw.ok) return { ok: false, status: raw.status, via: 'hub', error: raw.error };

  const { body: text, bodyEncoding } = encodeBodyForWire(raw.bytes);
  const { contentSha256, retention } = raw;
  return { ok: true, doc: { blobSha256: sha, contentSha256, retention, format: 'raw', text, totalBytes: raw.bytes.byteLength, bodyEncoding } };
}

interface ArtifactPage {
  blobSha256: string;
  contentSha256: string;
  retention: ArtifactRetention;
  format: 'raw' | 'markdown';
  totalChars: number;
  totalBytes: number;
  offset: number;
  limit: number;
  nextOffset: number | null;
  hasMore: boolean;
  bodyEncoding: 'utf-8' | 'base64';
  sourceTruncated?: true;
  content: string;
}

export async function readArtifactPage(
  params: ArtifactLookup & { offset?: number; limit?: number },
): Promise<{ ok: true; page: ArtifactPage } | ReadFailure> {
  const whole = (n: number | undefined, fallback: number): number => (typeof n === 'number' && Number.isFinite(n) ? Math.floor(n) : fallback);
  const offset = Math.max(0, whole(params.offset, 0));
  const limit = Math.min(MAX_PAGE_LIMIT, Math.max(1, whole(params.limit, DEFAULT_PAGE_LIMIT)));

  const setLookup = setLookupOf(params);
  if (setLookup) {
    if ('ok' in setLookup) return setLookup;
    const set = await readArtifactSetText({ ...setLookup, offset: Math.min(offset, MAX_ARTIFACT_SET_BYTES), limit });
    if (!set.ok) return set;
    const { base, text, totalChars, totalBytes, contentSha256, retention } = set;
    const { start, end, ...place } = pageBounds(text, base, totalChars, offset, limit);
    const content = text.slice(start - base, end - base);
    const kind = { format: 'raw', bodyEncoding: 'utf-8' } as const;
    return { ok: true, page: { blobSha256: `set:${setLookup.sha}`, contentSha256, retention, ...kind, totalChars, totalBytes, ...place, content } };
  }

  const found = await loadDocument(params);
  if (!found.ok) return found;
  const { text, checkpoints: _, ...about } = found.doc;
  const { start, end, ...place } = pageBounds(text, 0, text.length, offset, limit);
  return { ok: true, page: { ...about, totalChars: text.length, ...place, content: sliceOf(found.doc, start, end) } };
}

/** Page limits that never split a surrogate pair. `text` holds the document from `base` on, at least up to the page. */
function pageBounds(text: string, base: number, totalChars: number, offset: number, limit: number) {
  let start = Math.min(totalChars, offset);
  if (start < totalChars && isLowSurrogateAt(text, start - base)) start--;
  let end = Math.min(totalChars, start + limit);
  if (end < totalChars && isLowSurrogateAt(text, end - base)) end += end - 1 > start ? -1 : 1;
  const hasMore = end < totalChars;
  return { start, end, offset: start, limit, nextOffset: hasMore ? end : null, hasMore };
}

/** Whether a cut before `index` would separate the halves of one character. */
function isLowSurrogateAt(text: string, index: number): boolean {
  if (index <= 0 || index >= text.length) return false;
  const code = text.charCodeAt(index);
  return code >= 0xdc00 && code <= 0xdfff;
}

/** Characters per `artifact_search_feed` call: with the state it carries, one call stays under the WASM input limit. */
const SEARCH_CHUNK_CHARS = 512 * 1024;

/** `search_artifact`. Go does the matching, limits and paging (`internal/artifactsearch`); `args` is the caller's own input. */
export async function searchArtifact(
  params: ArtifactLookup & { args: Record<string, unknown>; forAgent?: boolean },
): Promise<{ ok: true; result: Record<string, unknown> } | ReadFailure> {
  const { args, forAgent = false, ...lookup } = params;
  const id = params.blobSha256.trim().toLowerCase();
  const setLookup = setLookupOf(lookup);
  // A set has one form, so its cursors work whatever `format` says.
  const scope = setLookup ? id : `${id}|${params.format ?? ''}`;
  const start = callCoreWasm<{ ok: true; state: unknown } | ReadFailure>('artifact_search_start', { args, scope });
  if (!start.ok) return start;
  if (setLookup) {
    if ('ok' in setLookup) return setLookup;
    const scan = await scanArtifactSet({ ...setLookup, args, scope });
    if (!scan.ok) return scan;
    return finishSearch({ state: scan.state, artifactId: id, format: 'raw', totalChars: scan.totalChars, agent: forAgent });
  }
  const found = await loadDocument(lookup);
  if (!found.ok) return found;
  const { doc } = found;
  if (doc.bodyEncoding === 'base64') {
    return {
      ok: false,
      status: 422,
      via: 'hub',
      error: 'artifact_not_text',
      message: 'This artifact is binary; search works on text, Markdown and JSON artifacts.',
    };
  }

  type Fed = { ok: true; state: unknown; done: boolean; windows?: Array<{ offset: number; length: number }> };
  let { state } = start;
  let windows: Array<{ offset: number; length: number }> = [];
  for (let off = 0, done = false; !done; off += SEARCH_CHUNK_CHARS) {
    let from = off;
    let to = off + SEARCH_CHUNK_CHARS;
    if (isLowSurrogateAt(doc.text, from)) from++;
    if (isLowSurrogateAt(doc.text, to)) to++;
    const input = { state, final: to >= doc.text.length };
    const fed: Fed | ReadFailure = callCoreWasmRaw<Fed | ReadFailure>('artifact_search_feed', input, doc.text.slice(from, to));
    if (!fed.ok) return fed;
    ({ state, done } = fed);
    windows = fed.windows ?? windows;
  }
  const searched = finishSearch({
    state,
    artifactId: doc.blobSha256,
    format: doc.format,
    totalChars: doc.text.length,
    agent: forAgent,
    ...(doc.format === 'markdown' ? { texts: windows.map((w) => sliceOf(doc, w.offset, w.offset + w.length)) } : {}),
  });
  if (searched.ok && doc.sourceTruncated) searched.result.sourceTruncated = true;
  return searched;
}

function finishSearch(params: Record<string, unknown>): { ok: true; result: Record<string, unknown> } | ReadFailure {
  const result = callCoreWasm<({ ok: true } & Record<string, unknown>) | ReadFailure>('artifact_search_finish', params);
  return result.ok ? { ok: true, result } : (result as ReadFailure);
}

/**
 * `GET /v1/artifacts/<id>?offset=&limit=&format=text|json|markdown`, and `/search` below it. What was crawled is served as
 * a plain text download in a sandbox, never as a page of this hub.
 */
export async function handleArtifactGetRequest(params: {
  request: Request;
  url: URL;
  blobSha256: string;
  bucket?: R2Bucket;
  metaDb?: D1Database;
  userId?: string;
  search?: boolean;
}): Promise<Response> {
  const { request, url, blobSha256, bucket, metaDb, userId } = params;
  const query = url.searchParams;
  const oneOf = <T extends string>(name: string, ...values: T[]): T | undefined => values.find((v) => v === query.get(name));
  const visibility = oneOf('visibility', 'private', 'public');
  const isPrivate = Boolean((userId && sanitizeStorageUserId(userId) !== 'owner') || visibility === 'private');
  const cacheControl = isPrivate ? 'private, no-store' : 'no-store';
  const json = (status: number, body: object): Response =>
    Response.json({ ...body, ...(isPrivate ? { visibility: 'private' } : {}) }, { status, headers: { 'cache-control': cacheControl } });
  const fail = ({ status, error, message }: ReadFailure): Response =>
    json(status, { ok: false, status, via: 'hub', error, ...(message ? { message } : {}) });

  if (!bucket) return json(503, { error: 'artifacts_not_configured' });
  if (!isValidSha256Hex(blobSha256.replace(/^(?:md|set):/, ''))) return json(400, { error: 'invalid_blob_sha256' });

  const retention = oneOf('retention', 'stored', 'transient');
  const format = oneOf('content', 'markdown') ?? oneOf('format', 'markdown');
  const lookup: ArtifactLookup = {
    bucket,
    ...(metaDb ? { metaDb } : {}),
    blobSha256,
    ...(retention ? { retention } : {}),
    ...(format ? { format } : {}),
    ...(userId ? { userId } : {}),
    ...(visibility ? { visibility } : {}),
  };
  if (params.search) {
    const found = await searchArtifact({ ...lookup, args: Object.fromEntries(query) });
    return found.ok ? json(200, found.result) : fail(found);
  }

  const numberOf = (name: string): number | undefined => (query.has(name) ? Number(query.get(name)) : undefined);
  const out = await readArtifactPage({ ...lookup, offset: numberOf('offset'), limit: numberOf('limit') });
  if (!out.ok) return fail(out);
  const { page } = out;
  if (query.get('format') === 'json' || request.headers.get('accept')?.toLowerCase().includes('application/json')) return json(200, page);
  return new Response(page.content, {
    status: 200,
    headers: {
      'content-type': 'text/plain; charset=utf-8',
      'cache-control': cacheControl,
      'x-content-type-options': 'nosniff',
      'content-security-policy': 'sandbox',
      'content-disposition': `attachment; filename="${blobSha256.replace(':', '-').slice(0, 16)}.txt"`,
      'x-artifact-total-bytes': String(page.totalBytes),
      'x-artifact-total-chars': String(page.totalChars),
      'x-artifact-has-more': String(page.hasMore),
      ...(page.sourceTruncated ? { 'x-artifact-source-truncated': 'true' } : {}),
      ...(page.nextOffset !== null ? { 'x-artifact-next-offset': String(page.nextOffset) } : {}),
    },
  });
}
