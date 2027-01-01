/** `read_artifact`, `search_artifact` and `GET /v1/artifacts/<id>`: stored bodies and Markdown, one page or match at a time. */
import {
  type ArtifactSetLookup,
  readArtifactSetText,
  scanArtifactSet,
} from './artifact-set';
import { bytesToBase64, encodeBodyForWire, readCapped } from './bytes';
import { cleanMarkdown } from './clean-markdown';
import { type Checkpoint, cleanPage } from './markdown-checks';
import { getActiveCallerAuthContext } from './oauth';
import {
  type ArtifactRetention,
  type ArtifactVisibility,
  MAX_ARTIFACT_CONTENT_BYTES,
  r2DerivedKey,
  r2PhotoKey,
  r2PrivateDerivedKey,
  readVerifiedArtifactFromR2,
  SCRAPE_PIPELINE_VERSION,
} from './storage';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

interface ArtifactLookup {
  bucket: R2Bucket;
  metaDb?: D1Database;
  blobSha256: string;
  retention?: ArtifactRetention;
  format?: 'raw' | 'markdown' | 'image';
  userId?: string;
  visibility?: ArtifactVisibility;
  /** When true (MCP read_artifact), image artifacts can return native MCP image content blocks. */
  allowImageBlock?: boolean;
}

const MAX_AUTO_IMAGE_BYTES = 4 * 1024 * 1024;
const MAX_EXPLICIT_IMAGE_BYTES = 4 * 1024 * 1024;

function sniffImageMime(bytes: Uint8Array): string | null {
  if (bytes.byteLength >= 8 && bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47 && bytes[4] === 0x0d && bytes[5] === 0x0a && bytes[6] === 0x1a && bytes[7] === 0x0a) {
    return 'image/png';
  }
  if (bytes.byteLength >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) {
    return 'image/jpeg';
  }
  if (bytes.byteLength >= 6 && bytes[0] === 0x47 && bytes[1] === 0x49 && bytes[2] === 0x46 && bytes[3] === 0x38 && (bytes[4] === 0x37 || bytes[4] === 0x39) && bytes[5] === 0x61) {
    return 'image/gif';
  }
  if (bytes.byteLength >= 12 && bytes[0] === 0x52 && bytes[1] === 0x49 && bytes[2] === 0x46 && bytes[3] === 0x46 && bytes[8] === 0x57 && bytes[9] === 0x45 && bytes[10] === 0x42 && bytes[11] === 0x50) {
    return 'image/webp';
  }
  if (bytes.byteLength >= 12 && bytes[4] === 0x66 && bytes[5] === 0x74 && bytes[6] === 0x79 && bytes[7] === 0x70) {
    const info = callCoreWasm<{ valid: boolean; mimeType?: string }>('photo_inspect', {
      mode: 'bytes',
      headBase64: bytesToBase64(bytes.subarray(0, Math.min(bytes.byteLength, 32 * 1024))),
    });
    return info.valid && info.mimeType ? info.mimeType : null;
  }
  return null;
}

type ReadFailure = { ok: false; status: number; via?: 'hub'; error: string; message?: string };

/** A stored artifact as text. Offsets are UTF-16 units, as pages and search results count them. */
interface ArtifactDocument {
  blobSha256: string;
  contentSha256: string;
  retention: ArtifactRetention;
  format: 'raw' | 'markdown';
  text: string;
  totalBytes: number;
  bodyEncoding: 'utf-8' | 'base64';
  imageMimeType?: string;
  imageBase64?: string;
  checkpoints?: Checkpoint[];
  /** Only the first 4 MB of the stored Markdown are in `text`. */
  sourceTruncated?: true;
}

/** The text at `[start, end)` as callers may see it: a page that starts inside a Markdown fence opens it again. */
function sliceOf(doc: ArtifactDocument, start: number, end: number): string {
  const slice = doc.text.slice(start, end);
  return doc.format === 'markdown' ? cleanPage({ text: doc.text, checkpoints: doc.checkpoints ?? [], isCutShort: doc.sourceTruncated }, start, slice) : slice;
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
  const { privateOnly } = callCoreWasm<{ privateOnly: boolean }>('artifact_access', { userId, role: auth?.role, visibility: params.visibility });
  return { ...(userId ? { userId } : {}), privateOnly };
}

interface ArtifactRequest {
  kind: 'body' | 'markdown' | 'set';
  sha: string;
  offset: number;
  limit: number;
  notFound: ReadFailure;
}

/** What an ID names, and the page asked for (`internal/artifactpage`). */
function readRequest(id: string, page: { offset?: number | undefined; limit?: number | undefined } = {}): ArtifactRequest | ReadFailure {
  const out = callCoreWasm<ArtifactRequest & { refusal?: Omit<ReadFailure, 'ok'> }>('artifact_request', { id, ...page });
  return out.refusal ? { ok: false, ...out.refusal } : out;
}

/**
 * A search result's picture (`photo-cache.ts`): the caller's own first, and one that everybody may read unless they may
 * not. `options` are R2's, for a part of the object or a copy the caller may already have.
 */
async function findPhoto(bucket: R2Bucket, sha: string, { userId, privateOnly }: Access, options?: R2GetOptions): Promise<R2Object | R2ObjectBody | null> {
  const keys = [...(userId ? [r2PhotoKey(sha, userId)] : []), ...(privateOnly ? [] : [r2PhotoKey(sha)])];
  for (const key of keys) {
    const found = await bucket.get(key, options);
    if (found) return found;
  }
  return null;
}

const PHOTO_TYPES: Record<string, string> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/gif': 'gif', 'image/webp': 'webp', 'image/avif': 'avif' };

/**
 * The one range a `Range` header asks for, as the bucket takes it. Anything else (several ranges, another unit) is no
 * range, and the caller gets the whole picture, which a server may always answer.
 */
function askedRange(header: string | null): R2Range | undefined {
  const asked = /^bytes=(\d{0,15})-(\d{0,15})$/.exec((header ?? '').trim());
  if (!asked || (asked[1] === '' && asked[2] === '')) return undefined;
  if (asked[1] === '') return Number(asked[2]) > 0 ? { suffix: Number(asked[2]) } : undefined;
  const offset = Number(asked[1]);
  if (asked[2] === '') return { offset };
  return Number(asked[2]) >= offset ? { offset, length: Number(asked[2]) - offset + 1 } : undefined;
}

/**
 * `GET /v1/artifacts/<sha256>?format=image`: a search result's picture, as the site sent it. The bytes go from the bucket
 * to the caller as they are read; nothing is held here. `If-None-Match` is the bucket's to answer. The range is read
 * here, so that a part is never sent as if it were the whole picture, whatever the bucket reports back.
 */
export async function servePhoto(params: { request: Request; sha256: string; bucket?: R2Bucket; userId?: string }): Promise<Response> {
  const { request, sha256, bucket, userId } = params;
  const access = accessOf({ ...(userId ? { userId } : {}) });
  const cacheControl = 'private, max-age=86400, immutable';
  const missing = (): Response =>
    Response.json({ ok: false, status: 404, via: 'hub', error: 'artifact_not_found', message: 'Picture was not found or has expired.' }, { status: 404, headers: { 'cache-control': 'no-store' } });
  if (!bucket || !callCoreWasm<{ valid: boolean }>('storage_is_sha256', { sha256 }).valid) return missing();

  let range = askedRange(request.headers.get('range'));
  let found: R2Object | R2ObjectBody | null;
  try {
    found = await findPhoto(bucket, sha256, access, { onlyIf: request.headers, ...(range ? { range } : {}) });
  } catch {
    // A range that the object does not have.
    range = undefined;
    found = await findPhoto(bucket, sha256, access, { onlyIf: request.headers });
  }
  if (!found) return missing();
  const contentType = found.httpMetadata?.contentType ?? '';
  const headers = new Headers({
    'content-type': Object.hasOwn(PHOTO_TYPES, contentType) ? contentType : 'application/octet-stream',
    etag: found.httpEtag,
    'accept-ranges': 'bytes',
    'cache-control': cacheControl,
    'x-content-type-options': 'nosniff',
    'content-security-policy': "default-src 'none'; sandbox",
    'content-disposition': `inline; filename="${sha256}.${PHOTO_TYPES[contentType] ?? 'bin'}"`,
  });
  // No body: the caller's copy is current (304), or a condition that it set for getting one does not hold (412).
  if (!('body' in found) || !found.body) {
    const mustMatch = request.headers.has('if-match') || request.headers.has('if-unmodified-since');
    const hasCopy = request.headers.has('if-none-match') || request.headers.has('if-modified-since');
    return new Response(null, { status: hasCopy && !mustMatch ? 304 : 412, headers });
  }
  let offset = 0;
  let length = found.size;
  if (range && 'suffix' in range) {
    length = Math.min(range.suffix, found.size);
    offset = found.size - length;
  } else if (range) {
    offset = Math.min(range.offset ?? 0, found.size);
    length = Math.min(range.length ?? found.size - offset, found.size - offset);
  }
  if (range && length <= 0) {
    await found.body.cancel().catch(() => undefined);
    headers.set('content-range', `bytes */${found.size}`);
    return new Response(null, { status: 416, headers });
  }
  const isPart = range !== undefined && length < found.size;
  headers.set('content-length', String(length));
  if (isPart) headers.set('content-range', `bytes ${offset}-${offset + length - 1}/${found.size}`);
  return new Response(found.body, { status: isPart ? 206 : 200, headers });
}

const setLookupOf = (params: ArtifactLookup, sha: string): ArtifactSetLookup => ({
  bucket: params.bucket,
  sha,
  ...(params.retention ? { retention: params.retention } : {}),
  ...accessOf(params),
});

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
  if (typeof obj.size === 'number' && obj.size > MAX_ARTIFACT_CONTENT_BYTES) {
    await obj.body?.cancel().catch(() => undefined);
    return null;
  }
  let rawBytes: Uint8Array;
  if (obj.body) {
    try {
      rawBytes = await readCapped(obj.body, MAX_ARTIFACT_CONTENT_BYTES);
    } catch {
      return null;
    }
  } else {
    const buf = await obj.arrayBuffer();
    if (buf.byteLength > MAX_ARTIFACT_CONTENT_BYTES) return null;
    rawBytes = new Uint8Array(buf);
  }
  const clean = await cleanMarkdown(rawBytes, {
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
  return callCoreWasm('storage_recorded', { contentSha256: row?.content_sha256 ?? '', retention: row?.retention ?? '' });
}

/** Resolves an ordinary artifact ID to its text for one caller. */
async function loadDocument(params: ArtifactLookup, { kind, sha, notFound }: ArtifactRequest): Promise<{ ok: true; doc: ArtifactDocument } | ReadFailure> {
  const { bucket, metaDb } = params;
  const isMarkdownId = kind === 'markdown';
  const id = isMarkdownId ? `md:${sha}` : sha;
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
  if (isMarkdownId) return notFound;
  if (!raw.ok) {
    // A search result's picture has the hash of its bytes for an ID, and is not gzipped.
    const photo = await findPhoto(bucket, sha, access);
    if (photo && 'body' in photo && photo.size <= MAX_ARTIFACT_CONTENT_BYTES) {
      const bytes = await readCapped(photo.body, MAX_ARTIFACT_CONTENT_BYTES).catch(() => null);
      if (bytes) return { ok: true, doc: rawDocument(sha, sha, 'stored', bytes) };
    } else if (photo && 'body' in photo) {
      await photo.body.cancel().catch(() => undefined);
    }
    if (raw.error === 'artifact_expired') return notFound;
    return { ok: false, status: raw.status, via: 'hub', error: raw.error };
  }
  return { ok: true, doc: rawDocument(sha, raw.contentSha256, raw.retention, raw.bytes) };
}

/** A stored body as the text of a document, with the picture it is, if it is one. */
function rawDocument(blobSha256: string, contentSha256: string, retention: ArtifactRetention, bytes: Uint8Array): ArtifactDocument {
  const { body: text, bodyEncoding } = encodeBodyForWire(bytes);
  const imageMimeType = sniffImageMime(bytes) ?? undefined;
  const imageBase64 = imageMimeType ? (bodyEncoding === 'base64' ? text : bytesToBase64(bytes)) : undefined;
  return {
    blobSha256,
    contentSha256,
    retention,
    format: 'raw',
    text,
    totalBytes: bytes.byteLength,
    bodyEncoding,
    ...(imageMimeType ? { imageMimeType, imageBase64 } : {}),
  };
}

interface ArtifactPage {
  blobSha256: string;
  contentSha256: string;
  retention: ArtifactRetention;
  format: 'raw' | 'markdown' | 'image';
  requestedFormat?: 'markdown';
  formatFallback?: 'raw_no_derived_markdown';
  totalChars: number;
  totalBytes: number;
  offset: number;
  requestedOffset?: number;
  offsetClamped?: true;
  limit: number;
  nextOffset: number | null;
  hasMore: boolean;
  bodyEncoding: 'utf-8' | 'base64';
  mimeType?: string;
  note?: string;
  sourceTruncated?: true;
  syntheticFences?: true;
  content?: string;
  _mcpImageData?: string;
  _mcpImageMimeType?: string;
}

export async function readArtifactPage(
  params: ArtifactLookup & { offset?: number; limit?: number },
): Promise<{ ok: true; page: ArtifactPage } | ReadFailure> {
  const asked = readRequest(params.blobSha256, { offset: params.offset, limit: params.limit });
  if ('ok' in asked) return asked;
  const { offset, limit } = asked;
  if (asked.kind === 'set') {
    if (params.format === 'image') {
      return { ok: false, status: 400, via: 'hub', error: 'not_an_image', message: 'Artifact set cannot be returned as an image block.' };
    }
    const set = await readArtifactSetText({ ...setLookupOf(params, asked.sha), offset, limit });
    if (!set.ok) return set;
    const { base, text, totalChars, totalBytes, contentSha256, retention } = set;
    const { start, end, ...place } = pageBounds(text, base, totalChars, offset, limit);
    const content = text.slice(start - base, end - base);
    const kind = {
      format: 'raw' as const,
      bodyEncoding: 'utf-8' as const,
      ...(params.format === 'markdown'
        ? { requestedFormat: 'markdown' as const, formatFallback: 'raw_no_derived_markdown' as const }
        : {}),
    };
    const clamp = offset > totalChars ? { requestedOffset: offset, offsetClamped: true as const } : {};
    return { ok: true, page: { blobSha256: `set:${asked.sha}`, contentSha256, retention, ...kind, totalChars, totalBytes, ...place, ...clamp, content } };
  }

  const found = await loadDocument(params, asked);
  if (!found.ok) return found;
  const { text, checkpoints: _, imageMimeType, imageBase64, ...about } = found.doc;
  if (params.allowImageBlock) {
    if (params.format === 'image') {
      if (!imageMimeType || !imageBase64 || found.doc.totalBytes > MAX_EXPLICIT_IMAGE_BYTES) {
        return {
          ok: false,
          status: 400,
          via: 'hub',
          error: 'not_an_image',
          message: 'Artifact is not a supported image (PNG, JPEG, GIF, WebP, AVIF) or exceeds the 4 MiB inline image limit.',
        };
      }
      return {
        ok: true,
        page: {
          ...about,
          format: 'image',
          mimeType: imageMimeType,
          totalChars: text.length,
          offset: 0,
          limit,
          nextOffset: null,
          hasMore: false,
          note: 'Returned as a native MCP image content block; pass format:"raw" to inspect raw base64 text.',
          _mcpImageData: imageBase64,
          _mcpImageMimeType: imageMimeType,
        },
      };
    }
    if (params.format === undefined && offset === 0 && imageMimeType && imageBase64 && found.doc.totalBytes <= MAX_AUTO_IMAGE_BYTES) {
      return {
        ok: true,
        page: {
          ...about,
          format: 'image',
          mimeType: imageMimeType,
          totalChars: text.length,
          offset: 0,
          limit,
          nextOffset: null,
          hasMore: false,
          note: 'Returned as a native MCP image content block; pass format:"raw" to inspect raw base64 text.',
          _mcpImageData: imageBase64,
          _mcpImageMimeType: imageMimeType,
        },
      };
    }
  }
  const { start, end, ...place } = pageBounds(text, 0, text.length, offset, limit);
  const rawSlice = text.slice(start, end);
  const wantsRawOnMarkdown = params.format === 'raw' && found.doc.format === 'markdown';
  const content = wantsRawOnMarkdown ? rawSlice : sliceOf(found.doc, start, end);
  const format = wantsRawOnMarkdown ? ('raw' as const) : about.format;
  const syntheticFences =
    !wantsRawOnMarkdown && found.doc.format === 'markdown' && hasSyntheticFences(rawSlice, content)
      ? { syntheticFences: true as const }
      : {};
  const fallback =
    params.format === 'markdown' && asked.kind !== 'markdown' && found.doc.format === 'raw'
      ? { requestedFormat: 'markdown' as const, formatFallback: 'raw_no_derived_markdown' as const }
      : {};
  const clamp = offset > text.length ? { requestedOffset: offset, offsetClamped: true as const } : {};
  return {
    ok: true,
    page: {
      ...about,
      format,
      ...fallback,
      ...syntheticFences,
      totalChars: text.length,
      ...place,
      ...clamp,
      ...(imageMimeType ? { mimeType: imageMimeType } : {}),
      content,
    },
  };
}

function countMarkdownFenceLines(text: string): number {
  let count = 0;
  let start = 0;
  while (start <= text.length) {
    const nl = text.indexOf('\n', start);
    const end = nl === -1 ? text.length : nl;
    let p = start;
    let spaces = 0;
    while (p < end && spaces < 3 && text.charCodeAt(p) === 0x20) {
      p++;
      spaces++;
    }
    if (p + 3 <= end) {
      const ch = text.charCodeAt(p);
      if ((ch === 0x60 || ch === 0x7e) && text.charCodeAt(p + 1) === ch && text.charCodeAt(p + 2) === ch) {
        count++;
      }
    }
    if (nl === -1) break;
    start = nl + 1;
  }
  return count;
}

function hasSyntheticFences(rawSlice: string, content: string): boolean {
  return content !== rawSlice && countMarkdownFenceLines(content) > countMarkdownFenceLines(rawSlice);
}

/** The page's place in the document, never inside a surrogate pair. `text` holds the document from `base` on, at least up to the page. */
function pageBounds(text: string, base: number, total: number, offset: number, limit: number) {
  // A page starts at `offset` or one before it.
  const splits = [offset, offset + limit - 1, offset + limit].filter((i) => isLowSurrogateAt(text, i - base));
  const { start, end, next } = callCoreWasm<{ start: number; end: number; next: number | null }>('artifact_page', { total, offset, limit, splits });
  return { start, end, offset: start, limit, nextOffset: next, hasMore: next !== null };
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
  const rawId = typeof params.blobSha256 === 'string' ? params.blobSha256 : '';
  const asked = readRequest(rawId);
  if ('ok' in asked) return asked;

  if (asked.kind === 'set') {
    const start = callCoreWasm<
      | { ok: true; state: unknown; id: string; isSet: boolean; kind: 'body' | 'markdown' | 'set'; sha: string; scope: string; notFound: ReadFailure; notTextRefusal: ReadFailure }
      | ReadFailure
    >('artifact_search_start', { args, id: rawId, format: '' });
    if (!start.ok) return start;
    const scan = await scanArtifactSet({ ...setLookupOf(lookup, start.sha), args, scope: start.scope });
    if (!scan.ok) return scan;
    return finishSearch({ state: scan.state, artifactId: start.id, format: 'raw', totalChars: scan.totalChars, agent: forAgent });
  }

  // Load the document before `artifact_search_start` so cursor scoping uses the actual resolved `doc.format`
  // (e.g. fallback to `raw` when no derived markdown exists) and binary/missing artifacts fail fast.
  const found = await loadDocument(lookup, asked);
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

  const start = callCoreWasm<
    | { ok: true; state: unknown; id: string; isSet: boolean; kind: 'body' | 'markdown' | 'set'; sha: string; scope: string; notFound: ReadFailure; notTextRefusal: ReadFailure }
    | ReadFailure
  >('artifact_search_start', { args, id: doc.blobSha256, format: doc.format });
  if (!start.ok) return start;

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
  const query: Record<string, string> = {};
  for (const [k, v] of url.searchParams) {
    if (!Object.hasOwn(query, k)) query[k] = v;
  }
  const opened = callCoreWasm<{
    ok: boolean;
    status?: number;
    body?: Record<string, unknown>;
    isPrivate: boolean;
    cacheControl: string;
    visibility?: ArtifactVisibility;
    retention?: ArtifactRetention;
    format?: 'markdown' | 'raw';
    wantsJson: boolean;
    offset?: number;
    limit?: number;
  }>('artifact_http_open', {
    blobSha256,
    query,
    accept: request.headers.get('accept') ?? '',
    userId: userId ?? '',
    hasBucket: Boolean(bucket),
  });
  const json = (status: number, body: object): Response =>
    Response.json({ ...body, ...(opened.isPrivate ? { visibility: 'private' } : {}) }, { status, headers: { 'cache-control': opened.cacheControl } });
  const fail = ({ status, error, message }: ReadFailure): Response =>
    json(status, { ok: false, status, via: 'hub', error, ...(message ? { message } : {}) });

  if (!opened.ok) return Response.json(opened.body, { status: opened.status!, headers: { 'cache-control': opened.cacheControl } });

  const lookup: ArtifactLookup = {
    bucket: bucket!,
    ...(metaDb ? { metaDb } : {}),
    blobSha256,
    ...(opened.retention ? { retention: opened.retention } : {}),
    ...(opened.format ? { format: opened.format } : {}),
    ...(userId ? { userId } : {}),
    ...(opened.visibility ? { visibility: opened.visibility } : {}),
  };
  if (params.search) {
    const found = await searchArtifact({ ...lookup, args: query });
    return found.ok ? json(200, found.result) : fail(found);
  }

  const out = await readArtifactPage({
    ...lookup,
    ...(opened.offset !== undefined ? { offset: opened.offset } : {}),
    ...(opened.limit !== undefined ? { limit: opened.limit } : {}),
  });
  if (!out.ok) return fail(out);
  const { page } = out;
  if (opened.wantsJson) return json(200, { ok: true, ...page });
  const { headers } = callCoreWasm<{ headers: Record<string, string> }>('artifact_http_headers', {
    blobSha256,
    cacheControl: opened.cacheControl,
    totalBytes: page.totalBytes,
    totalChars: page.totalChars,
    hasMore: page.hasMore,
    sourceTruncated: Boolean(page.sourceTruncated),
    nextOffset: page.nextOffset,
  });
  return new Response(page.content ?? '', { status: 200, headers });
}
