/** Scrape caches: the verified public page cache, the options-scoped cache, the private cache and revalidation. */

import { discoverPlatformCompanionTwin } from '../extractors/twin-companions';
import { isContentVerifiedInMetaD1 } from '../ingest';
import { sha256HexString } from '../storage';
import {
  primeSanitizedMarkdownCache,
  r2DerivedKey,
  r2PrivateDerivedKey,
  r2PrivateScrapeCacheKey,
  readVerifiedArtifactFromR2,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  writePrivateArtifactToR2,
} from '../storage';
import type { ScrapeRequest } from './request';
import type { ScrapedImage } from './types';

async function cachedEntryHasPageKeyCompanion(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  url: string;
  contentSha256: string;
  docCustomMetadata?: Record<string, string>;
  selfHost?: string;
}): Promise<boolean> {
  if (params.docCustomMetadata?.hasPageKeyCompanion === '1') return true;
  if (params.docCustomMetadata?.hasPageKeyCompanion === '0') return false;
  const artRow = await params.metaDb
    .prepare(
      `SELECT blob_sha256, content_type, retention
       FROM artifacts
       WHERE content_sha256 = ? AND verified_at IS NOT NULL
       ORDER BY last_seen_at DESC
       LIMIT 1`,
    )
    .bind(params.contentSha256)
    .first<{ blob_sha256: string; content_type: string | null; retention: string | null }>()
    .catch(() => null);
  if (!artRow?.blob_sha256) return false;
  const ct = (artRow.content_type ?? '').toLowerCase();
  if (ct && !ct.includes('html') && !ct.includes('xhtml')) {
    return false;
  }
  const loaded = await readVerifiedArtifactFromR2({
    bucket: params.bucket,
    blobSha256: artRow.blob_sha256,
    preferredRetention: artRow.retention === 'stored' ? 'stored' : 'transient',
    expectedContentSha256: params.contentSha256,
  });
  if (!loaded.ok) return false;
  const previewBytes = loaded.bytes.byteLength > 512 * 1024 ? loaded.bytes.subarray(0, 512 * 1024) : loaded.bytes;
  const rawHtml = new TextDecoder('utf-8', { fatal: false }).decode(previewBytes);
  if (!rawHtml.includes('<')) return false;
  const comp = discoverPlatformCompanionTwin({
    rawHtml,
    pageUrl: params.url,
    allowPageKeyTwins: true,
    ...(params.selfHost ? { selfHost: params.selfHost } : {}),
  });
  return Boolean(comp.matched && comp.requiresPageKeyOptIn);
}

export async function lookupCachedScrape(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  url: string;
  maxAgeMs: number;
  pipelineVersion?: number;
  now?: number;
  allowPageKeyTwins?: boolean;
  selfHost?: string;
}): Promise<{
  markdown: string;
  contentSha256: string;
  documentId: string;
  pipelineVersion: number;
  title?: string;
  language?: string;
  status: number;
  lastFetchedAt: number;
} | null> {
  const { bucket, metaDb, url, maxAgeMs, pipelineVersion = SCRAPE_PIPELINE_VERSION, now = Date.now(), selfHost } = params;
  const allowPageKeyTwins = params.allowPageKeyTwins !== false;
  if (!(maxAgeMs > 0)) return null;

  const pageRow = await metaDb
    .prepare(
      `SELECT p.id, p.latest_status, p.latest_outcome, p.latest_content_sha256, p.last_fetched_at, p.latest_fetch_id, f.content_sha256 AS fetch_content_sha256
       FROM pages p
       LEFT JOIN fetches f ON f.id = p.latest_fetch_id
       WHERE p.url = ?
       LIMIT 1`,
    )
    .bind(url)
    .first<{
      id: string;
      latest_status: number | null;
      latest_outcome: string | null;
      latest_content_sha256: string | null;
      last_fetched_at: number | null;
      latest_fetch_id: string | null;
      fetch_content_sha256: string | null;
    }>();

  if (
    !pageRow ||
    pageRow.latest_outcome !== 'ok' ||
    !pageRow.latest_content_sha256 ||
    !pageRow.last_fetched_at ||
    now - pageRow.last_fetched_at > maxAgeMs ||
    (pageRow.latest_fetch_id && pageRow.latest_status !== 304 && pageRow.fetch_content_sha256 !== pageRow.latest_content_sha256)
  ) {
    return null;
  }

  if (pageRow.latest_status === 304 && pageRow.latest_fetch_id) {
    const latestNon304 = await metaDb
      .prepare(
        `SELECT content_sha256
         FROM fetches
         WHERE page_id = ? AND status != 304
         ORDER BY fetched_at DESC, rowid DESC
         LIMIT 1`,
      )
      .bind(pageRow.id)
      .first<{ content_sha256: string | null }>();
    if (latestNon304 && latestNon304.content_sha256 !== pageRow.latest_content_sha256) {
      return null;
    }
  }

  const [verified, docRow] = await Promise.all([
    isContentVerifiedInMetaD1(metaDb, pageRow.latest_content_sha256),
    metaDb
      .prepare(
        `SELECT id, r2_key, title, language
         FROM documents
         WHERE content_sha256 = ? AND format = 'markdown' AND pipeline_version = ?
         LIMIT 1`,
      )
      .bind(pageRow.latest_content_sha256, pipelineVersion)
      .first<{ id: string; r2_key: string; title: string | null; language: string | null }>(),
  ]);

  if (!verified || !docRow) return null;
  const obj = await bucket.get(docRow.r2_key);
  if (!obj) return null;
  if (
    allowPageKeyTwins &&
    (await cachedEntryHasPageKeyCompanion({
      bucket,
      metaDb,
      url,
      contentSha256: pageRow.latest_content_sha256,
      docCustomMetadata: obj.customMetadata,
      ...(selfHost ? { selfHost } : {}),
    }))
  ) {
    return null;
  }
  const markdown = await obj.text();

  return {
    markdown,
    contentSha256: pageRow.latest_content_sha256,
    documentId: docRow.id,
    pipelineVersion,
    ...(docRow.title ? { title: docRow.title } : {}),
    ...(docRow.language ? { language: docRow.language } : {}),
    status: pageRow.latest_status ?? 200,
    lastFetchedAt: pageRow.last_fetched_at,
  };
}

export interface PrivateCachedScrapeRecord {
  url: string;
  finalUrl?: string;
  markdown: string;
  contentSha256: string;
  rawContentSha256?: string;
  blobSha256?: string;
  documentId: string;
  pipelineVersion: number;
  title?: string;
  description?: string;
  language?: string;
  favicon?: string;
  canonicalUrl?: string;
  contentType?: string;
  wordCount?: number;
  rendered?: boolean;
  renderedVia?: string;
  blockedTrackers?: number;
  contentState?: string;
  extractorId?: string;
  detected?: Record<string, unknown>;
  etag?: string;
  lastModified?: string;
  links?: string[];
  images?: ScrapedImage[];
  pages?: string[];
  status: number;
  lastFetchedAt: number;
  optionsHash?: string;
}

function canonicalizeCookiesValue(val: unknown): unknown {
  if (val === null || val === undefined) return val;
  if (typeof val === 'string') return val.trim();
  if (Array.isArray(val)) return val.map((item) => canonicalizeCookiesValue(item));
  if (typeof val === 'object') {
    const entries = Object.entries(val as Record<string, unknown>)
      .filter(([, v]) => v !== undefined)
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .map(([k, v]) => [k, canonicalizeCookiesValue(v)] as const);
    return Object.fromEntries(entries);
  }
  return val;
}

export async function hashCallerCookies(cookies: unknown): Promise<string> {
  return sha256HexString(JSON.stringify(canonicalizeCookiesValue(cookies)));
}

function r2PublicOptionsScrapeCacheKey(pipelineVersion: number, cacheKeySha256: string): string {
  return `derived/${pipelineVersion}/scrape-cache/${cacheKeySha256}.json`;
}

// Public options-cache index in META D1. A lookup checks this row before reading R2, because a blind GET on a missing key
// is an R2 `NoSuchKey`, which Workers Observability logs as an error-level `r2_get` span on every cold scrape. Writes
// upsert the row. `pages` cannot be the gate: inline (non-artifact) scrapes write this cache without a `pages` row.
const SCRAPE_CACHE_INDEX_DDL =
  'CREATE TABLE IF NOT EXISTS scrape_cache_index (r2_key TEXT PRIMARY KEY, last_fetched_at INTEGER NOT NULL)';
const scrapeCacheIndexReady = new WeakSet<object>();
async function ensureScrapeCacheIndex(metaDb: D1Database): Promise<boolean> {
  const key = metaDb as unknown as object;
  if (scrapeCacheIndexReady.has(key)) return true;
  try {
    await metaDb.prepare(SCRAPE_CACHE_INDEX_DDL).run();
    scrapeCacheIndexReady.add(key);
    return true;
  } catch {
    return false;
  }
}

export async function lookupOptionsScrapeCache(params: {
  bucket: R2Bucket;
  isPrivate: boolean;
  userId: string;
  url: string;
  optionsHash: string;
  maxAgeMs: number;
  pipelineVersion: number;
  metaDb?: D1Database;
  now: number;
}): Promise<PrivateCachedScrapeRecord | null> {
  const { bucket, isPrivate, userId, url, optionsHash, maxAgeMs, pipelineVersion, metaDb, now } = params;
  if (!(maxAgeMs > 0)) return null;
  const combinedHash = await sha256HexString(`${url}|${optionsHash}`);
  const r2Key = isPrivate
    ? r2PrivateScrapeCacheKey(userId, pipelineVersion, combinedHash)
    : r2PublicOptionsScrapeCacheKey(pipelineVersion, combinedHash);
  if (!isPrivate && metaDb && (await ensureScrapeCacheIndex(metaDb))) {
    const indexRow = await metaDb
      .prepare('SELECT last_fetched_at FROM scrape_cache_index WHERE r2_key = ? LIMIT 1')
      .bind(r2Key)
      .first<{ last_fetched_at: number | null }>()
      .catch(() => undefined);
    // `null` = no index row, so no entry was written: skip R2. `undefined` (query failed) falls through to the R2 read.
    if (indexRow === null) return null;
    if (indexRow && typeof indexRow.last_fetched_at === 'number' && now - indexRow.last_fetched_at > maxAgeMs) return null;
  }
  const obj = await bucket.get(r2Key).catch(() => null);
  if (!obj) return null;
  try {
    const parsed = (await obj.json()) as PrivateCachedScrapeRecord;
    if (
      !parsed ||
      parsed.url !== url ||
      parsed.optionsHash !== optionsHash ||
      typeof parsed.markdown !== 'string' ||
      typeof parsed.lastFetchedAt !== 'number' ||
      now - parsed.lastFetchedAt > maxAgeMs
    ) {
      return null;
    }
    if (!isPrivate && metaDb) {
      const pageRow = await metaDb
        .prepare(
          `SELECT p.id, p.last_fetched_at, p.latest_outcome, p.latest_status, p.latest_content_sha256, p.latest_fetch_id, f.content_sha256 AS fetch_content_sha256
           FROM pages p
           LEFT JOIN fetches f ON f.id = p.latest_fetch_id
           WHERE p.url = ?
           LIMIT 1`,
        )
        .bind(url)
        .first<{
          id: string;
          last_fetched_at: number | null;
          latest_outcome: string | null;
          latest_status: number | null;
          latest_content_sha256: string | null;
          latest_fetch_id: string | null;
          fetch_content_sha256: string | null;
        }>()
        .catch(() => null);
      let effectivePageSha =
        pageRow?.latest_fetch_id && pageRow.latest_status !== 304
          ? pageRow.fetch_content_sha256
          : (pageRow?.fetch_content_sha256 ?? pageRow?.latest_content_sha256);
      if (pageRow && pageRow.latest_status === 304 && pageRow.latest_fetch_id && !pageRow.fetch_content_sha256) {
        const latestNon304 = await metaDb
          .prepare(
            `SELECT content_sha256
             FROM fetches
             WHERE page_id = ? AND status != 304
             ORDER BY fetched_at DESC, rowid DESC
             LIMIT 1`,
          )
          .bind(pageRow.id)
          .first<{ content_sha256: string | null }>()
          .catch(() => null);
        if (latestNon304) {
          effectivePageSha = latestNon304.content_sha256 ?? null;
        }
      }
      const hasPageSha = typeof effectivePageSha === 'string' && effectivePageSha.length > 0;
      const hasCachedRawSha =
        typeof parsed.rawContentSha256 === 'string' && parsed.rawContentSha256.length > 0;
      if (pageRow) {
        if (hasPageSha && hasCachedRawSha && effectivePageSha !== parsed.rawContentSha256) {
          return null;
        }
        if (hasCachedRawSha) {
          if (
            typeof pageRow.last_fetched_at === 'number' &&
            pageRow.last_fetched_at >= parsed.lastFetchedAt &&
            (pageRow.latest_outcome !== 'ok' || !hasPageSha)
          ) {
            return null;
          }
        } else if (
          typeof pageRow.last_fetched_at === 'number' &&
          (pageRow.last_fetched_at > parsed.lastFetchedAt + 50 ||
            (pageRow.last_fetched_at >= parsed.lastFetchedAt &&
              (pageRow.latest_outcome !== 'ok' || !hasPageSha)))
        ) {
          return null;
        }
      }
    }
    return parsed;
  } catch {
    return null;
  }
}

export async function writeOptionsScrapeCache(params: {
  bucket: R2Bucket;
  isPrivate: boolean;
  userId: string;
  optionsHash: string;
  record: PrivateCachedScrapeRecord;
  metaDb?: D1Database;
}): Promise<void> {
  const { bucket, isPrivate, userId, optionsHash, record, metaDb } = params;
  const combinedHash = await sha256HexString(`${record.url}|${optionsHash}`);
  const r2Key = isPrivate
    ? r2PrivateScrapeCacheKey(userId, record.pipelineVersion, combinedHash)
    : r2PublicOptionsScrapeCacheKey(record.pipelineVersion, combinedHash);
  await bucket.put(r2Key, JSON.stringify({ ...record, optionsHash }), {
    httpMetadata: { contentType: 'application/json' },
    ...(isPrivate
      ? {
          customMetadata: {
            userId: sanitizeStorageUserId(userId),
            visibility: 'private',
          },
        }
      : {}),
  });
  if (!isPrivate && metaDb && (await ensureScrapeCacheIndex(metaDb))) {
    await metaDb
      .prepare(
        `INSERT INTO scrape_cache_index (r2_key, last_fetched_at) VALUES (?, ?)
         ON CONFLICT(r2_key) DO UPDATE SET last_fetched_at = excluded.last_fetched_at`,
      )
      .bind(r2Key, record.lastFetchedAt)
      .run()
      .catch(() => undefined);
  }
}

export async function deleteOptionsScrapeCache(params: {
  bucket: R2Bucket;
  isPrivate: boolean;
  userId: string;
  url: string;
  optionsHash: string;
  pipelineVersion: number;
}): Promise<void> {
  const { bucket, isPrivate, userId, url, optionsHash, pipelineVersion } = params;
  const combinedHash = await sha256HexString(`${url}|${optionsHash}`);
  const r2Key = isPrivate
    ? r2PrivateScrapeCacheKey(userId, pipelineVersion, combinedHash)
    : r2PublicOptionsScrapeCacheKey(pipelineVersion, combinedHash);
  await bucket.delete(r2Key);
}

export async function lookupPrivateCachedScrape(params: {
  bucket: R2Bucket;
  userId: string;
  url: string;
  maxAgeMs: number;
  pipelineVersion?: number;
  now?: number;
}): Promise<PrivateCachedScrapeRecord | null> {
  const { bucket, userId, url, maxAgeMs, pipelineVersion = SCRAPE_PIPELINE_VERSION, now = Date.now() } = params;
  if (!(maxAgeMs > 0) || !userId) return null;
  const urlSha = await sha256HexString(url);
  const key = r2PrivateScrapeCacheKey(userId, pipelineVersion, urlSha);
  const obj = await bucket.get(key).catch(() => null);
  if (!obj) return null;
  try {
    const parsed = (await obj.json()) as PrivateCachedScrapeRecord;
    if (
      !parsed ||
      parsed.url !== url ||
      typeof parsed.markdown !== 'string' ||
      typeof parsed.lastFetchedAt !== 'number' ||
      now - parsed.lastFetchedAt > maxAgeMs
    ) {
      return null;
    }
    return parsed;
  } catch {
    return null;
  }
}

export async function writePrivateCachedScrape(params: {
  bucket: R2Bucket;
  userId: string;
  url: string;
  markdown: string;
  rawBytes?: Uint8Array;
  title?: string;
  language?: string;
  status?: number;
  pipelineVersion?: number;
  optionsHash?: string;
  writeUrlCache?: boolean;
  now?: number;
}): Promise<{ blobSha256?: string; contentSha256: string; markdownSha256: string; documentId: string }> {
  const {
    bucket,
    userId,
    url,
    markdown,
    rawBytes,
    title,
    language,
    status = 200,
    pipelineVersion = SCRAPE_PIPELINE_VERSION,
    optionsHash,
    writeUrlCache = true,
    now = Date.now(),
  } = params;
  const markdownSha256 = await sha256HexString(markdown);
  let blobSha256: string | undefined;
  let contentSha256 = markdownSha256;
  if (rawBytes && rawBytes.byteLength > 0) {
    const writtenRaw = await writePrivateArtifactToR2({
      bucket,
      userId,
      rawBytes,
      retention: 'stored',
    });
    blobSha256 = writtenRaw.blobSha256;
    contentSha256 = writtenRaw.contentSha256;
  }
  await bucket.put(r2PrivateDerivedKey(userId, pipelineVersion, 'markdown', markdownSha256), markdown, {
    httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
    customMetadata: {
      pipelineVersion: String(pipelineVersion),
      userId: sanitizeStorageUserId(userId),
      visibility: 'private',
    },
  });
  if (contentSha256 !== markdownSha256) {
    await bucket.put(r2PrivateDerivedKey(userId, pipelineVersion, 'markdown', contentSha256), markdown, {
      httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
      customMetadata: {
        pipelineVersion: String(pipelineVersion),
        userId: sanitizeStorageUserId(userId),
        visibility: 'private',
      },
    });
  }
  const safeUser = sanitizeStorageUserId(userId);
  const documentId = `pdoc_${(await sha256HexString(`${safeUser}:${contentSha256}:${pipelineVersion}`)).slice(0, 32)}`;
  if (writeUrlCache) {
    const urlSha = await sha256HexString(url);
    const cacheEntry: PrivateCachedScrapeRecord = {
      url,
      markdown,
      contentSha256,
      ...(blobSha256 ? { blobSha256 } : {}),
      documentId,
      pipelineVersion,
      ...(title ? { title } : {}),
      ...(language ? { language } : {}),
      status,
      lastFetchedAt: now,
      ...(optionsHash ? { optionsHash } : {}),
    };
    await bucket.put(r2PrivateScrapeCacheKey(userId, pipelineVersion, urlSha), JSON.stringify(cacheEntry), {
      httpMetadata: { contentType: 'application/json' },
      customMetadata: {
        userId: safeUser,
        visibility: 'private',
      },
    });
  }
  return { ...(blobSha256 ? { blobSha256 } : {}), contentSha256, markdownSha256, documentId };
}

/**
 * Looks up stored `etag` / `last_modified` + verified derived Markdown in `META` D1 + `ARTIFACTS` R2 when
 * `maxAgeMs` has expired (or `maxAgeMs === 0`), enabling `If-None-Match` / `If-Modified-Since` -> `304 Not Modified`
 * millisecond revalidation without re-downloading or re-chunking unchanged pages.
 */
export async function lookupRevalidationCandidate(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  url: string;
  pipelineVersion?: number;
  allowPageKeyTwins?: boolean;
  selfHost?: string;
}): Promise<{
  etag?: string;
  lastModified?: string;
  markdown: string;
  contentSha256: string;
  documentId: string;
  pipelineVersion: number;
  title?: string;
  language?: string;
} | null> {
  const { bucket, metaDb, url, pipelineVersion = SCRAPE_PIPELINE_VERSION, selfHost } = params;
  const allowPageKeyTwins = params.allowPageKeyTwins !== false;
  const pageRow = await metaDb
    .prepare(
      `SELECT p.id, p.latest_outcome, p.latest_status, p.latest_content_sha256, p.etag, p.last_modified, p.latest_fetch_id, f.via AS fetch_via, f.content_sha256 AS fetch_content_sha256
       FROM pages p
       LEFT JOIN fetches f ON f.id = p.latest_fetch_id
       WHERE p.url = ?
       LIMIT 1`,
    )
    .bind(url)
    .first<{
      id: string;
      latest_outcome: string | null;
      latest_status: number | null;
      latest_content_sha256: string | null;
      etag: string | null;
      last_modified: string | null;
      latest_fetch_id: string | null;
      fetch_via: string | null;
      fetch_content_sha256: string | null;
    }>();

  if (
    !pageRow ||
    pageRow.latest_outcome !== 'ok' ||
    !pageRow.latest_content_sha256 ||
    (!pageRow.etag && !pageRow.last_modified) ||
    (pageRow.latest_fetch_id &&
      pageRow.latest_status !== 304 &&
      pageRow.fetch_via === 'container' &&
      pageRow.fetch_content_sha256 !== pageRow.latest_content_sha256)
  ) {
    return null;
  }

  if (pageRow.latest_status === 304 && pageRow.latest_fetch_id) {
    const latestNon304 = await metaDb
      .prepare(
        `SELECT via, content_sha256
         FROM fetches
         WHERE page_id = ? AND status != 304
         ORDER BY fetched_at DESC, rowid DESC
         LIMIT 1`,
      )
      .bind(pageRow.id)
      .first<{ via: string | null; content_sha256: string | null }>();
    if (
      latestNon304 &&
      latestNon304.via === 'container' &&
      latestNon304.content_sha256 !== pageRow.latest_content_sha256
    ) {
      return null;
    }
  }

  const [verified, docRow] = await Promise.all([
    isContentVerifiedInMetaD1(metaDb, pageRow.latest_content_sha256),
    metaDb
      .prepare(
        `SELECT id, r2_key, title, language
         FROM documents
         WHERE content_sha256 = ? AND format = 'markdown' AND pipeline_version = ?
         LIMIT 1`,
      )
      .bind(pageRow.latest_content_sha256, pipelineVersion)
      .first<{ id: string; r2_key: string; title: string | null; language: string | null }>(),
  ]);
  if (!verified || !docRow) return null;
  const obj = await bucket.get(docRow.r2_key);
  if (!obj) return null;
  if (
    allowPageKeyTwins &&
    (await cachedEntryHasPageKeyCompanion({
      bucket,
      metaDb,
      url,
      contentSha256: pageRow.latest_content_sha256,
      docCustomMetadata: obj.customMetadata,
      ...(selfHost ? { selfHost } : {}),
    }))
  ) {
    return null;
  }
  const markdown = await obj.text();
  // An empty derivation (a shell page) must never be replayed as an active 304 hit; fetch the page fresh instead.
  if (!markdown.trim()) return null;

  return {
    ...(pageRow.etag ? { etag: pageRow.etag } : {}),
    ...(pageRow.last_modified ? { lastModified: pageRow.last_modified } : {}),
    markdown,
    contentSha256: pageRow.latest_content_sha256,
    documentId: docRow.id,
    pipelineVersion,
    ...(docRow.title ? { title: docRow.title } : {}),
    ...(docRow.language ? { language: docRow.language } : {}),
  };
}

export async function touchRevalidatedPage(metaDb: D1Database, url: string, now = Date.now()): Promise<void> {
  await metaDb
    .prepare('UPDATE pages SET last_fetched_at = ? WHERE url = ?')
    .bind(now, url)
    .run()
    .catch(() => undefined);
}

export type RevalidationCandidate = NonNullable<Awaited<ReturnType<typeof lookupRevalidationCandidate>>>;

export async function deleteOptionsScrapeCacheIfNoCache(
  request: ScrapeRequest,
  opts?: { force?: boolean },
): Promise<void> {
  const {
    baseOptionsCacheEligible,
    payload,
    env,
    isPrivateScrape,
    userId,
    normalizedUrl,
    scrapeOptionsHash,
    hasCallerHeadersOrCookies,
    needsLiveHtmlForHashedOptions,
    hasNonDefaultCacheOptionsWithoutRedact,
  } = request;
  if (baseOptionsCacheEligible && payload.ephemeral !== true && (Boolean(payload.noCache) || opts?.force === true) && env.ARTIFACTS) {
    await deleteOptionsScrapeCache({
      bucket: env.ARTIFACTS,
      isPrivate: isPrivateScrape,
      userId,
      url: normalizedUrl,
      optionsHash: scrapeOptionsHash,
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
    }).catch(() => undefined);
    if (isPrivateScrape && !hasCallerHeadersOrCookies && !needsLiveHtmlForHashedOptions && !hasNonDefaultCacheOptionsWithoutRedact) {
      const urlSha = await sha256HexString(normalizedUrl);
      await env.ARTIFACTS.delete(r2PrivateScrapeCacheKey(userId, SCRAPE_PIPELINE_VERSION, urlSha)).catch(() => undefined);
    }
  }
}

export async function putDerivedMarkdownForScrape(
  request: ScrapeRequest,
  mdSha: string,
  mdContent: string,
  ver = SCRAPE_PIPELINE_VERSION,
): Promise<void> {
  const { env, payload, userId, isPrivateScrape } = request;
  if (!env.ARTIFACTS || payload.ephemeral === true) return;
  await primeSanitizedMarkdownCache(mdSha, mdContent, {
    userId,
    privateOnly: isPrivateScrape,
    pipelineVersion: ver,
  });
  const derivedKey = isPrivateScrape
    ? r2PrivateDerivedKey(userId, ver, 'markdown', mdSha)
    : r2DerivedKey(ver, 'markdown', mdSha);
  await env.ARTIFACTS
    .put(derivedKey, mdContent, {
      httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
      customMetadata: {
        pipelineVersion: String(ver),
        ...(isPrivateScrape
          ? {
              userId: sanitizeStorageUserId(userId),
              visibility: 'private',
            }
          : {}),
      },
    })
    .catch(() => undefined);
}

/** The last stored Markdown of this page, which the `changes` format compares against. */
export async function loadPreviousMarkdown(request: ScrapeRequest): Promise<string | null> {
  const {
    callerRespectRobots,
    stringFormats,
    hasCallerHeaders,
    hasCallerCookies,
    env,
    isPrivateScrape,
    userId,
    normalizedUrl,
    now,
  } = request;
  let prevMarkdownForChanges: string | null = null;
  if (
    callerRespectRobots &&
    stringFormats.has('changes') &&
    !hasCallerHeaders &&
    !hasCallerCookies &&
    env.ARTIFACTS &&
    (isPrivateScrape || env.META)
  ) {
    const prevHit = isPrivateScrape
      ? await lookupPrivateCachedScrape({
          bucket: env.ARTIFACTS,
          userId,
          url: normalizedUrl,
          maxAgeMs: 365 * 24 * 60 * 60_000,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          now,
        })
      : await lookupCachedScrape({
          bucket: env.ARTIFACTS,
          metaDb: env.META!,
          url: normalizedUrl,
          maxAgeMs: 365 * 24 * 60 * 60_000,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          now,
          allowPageKeyTwins: false,
        });
    if (prevHit) {
      prevMarkdownForChanges = prevHit.markdown;
    }
  }
  return prevMarkdownForChanges;
}
