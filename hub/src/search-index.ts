/**
 * Full-text search over collections, in the `SEARCH` D1 database (FTS5), with a warning at 7 GB and a stop at 9 GB.
 *  - A query never reaches `MATCH` as written: `sanitizeFtsQuery()` keeps up to 12 alphanumeric terms.
 *  - Indexing a page deletes its old chunks and inserts the first new ones in one `db.batch()`, so no stale hits stay.
 *  - Only verified documents (`isContentVerifiedInMetaD1`) are indexed.
 */

import {
  getActiveRequestTracer,
  sanitizeUrlForSpan,
  type ActiveSpanHandle,
  type RequestTracer,
  type TraceContext,
} from './otel';
import { cutMarkdownToSanitizerBudget } from './scrape-advanced';
import { sanitizeStorageUserId, type ArtifactVisibility } from './storage';
import { callCoreWasmRaw } from './wasm-bridge';

export const SEARCH_BATCH_INSERT_LIMIT = 45; // <= 46 statements per db.batch() including initial DELETE
export const WARN_SEARCH_DB_BYTES = 7 * 1024 * 1024 * 1024; // 7 GB warning threshold
export const MAX_SEARCH_DB_BYTES = 9 * 1024 * 1024 * 1024; // 9 GB hard stop for new indexing
export const COLLECTION_ID_RE = /^[A-Za-z0-9_.:-]{1,64}$/;
export const INTERNAL_COLLECTION_ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;

export { ensureD1ColumnIfMissing } from './d1-schema';

/**
 * Resolves a caller-supplied collection name into a tenant-isolated FTS5 `collection_id`:
 *  - Explicit `private:<targetUserId>:<name>` is allowed ONLY when `<targetUserId>` matches `userId` (`403` otherwise).
 *  - Non-owner users (`gh_<id>`) or `visibility === 'private'` automatically namespace `<name>` to `private:<userId>:<name>`.
 *  - Single-owner `userId === 'owner'` with `visibility === 'public'` preserves `<name>` unchanged for backward compatibility.
 */
export function resolveUserCollectionId(
  rawCollectionId: string,
  userId = 'owner',
  visibility: ArtifactVisibility = 'public',
): { ok: true; scopedId: string; displayId: string } | { ok: false; status: number; error: string; message: string } {
  const trimmed = rawCollectionId.trim();
  const safeUser = sanitizeStorageUserId(userId);
  if (trimmed.startsWith('private:')) {
    const m = /^private:([A-Za-z0-9_-]{1,64}):([A-Za-z0-9_.:-]{1,64})$/.exec(trimmed);
    if (!m) {
      return { ok: false, status: 400, error: 'invalid_collection_id', message: 'Invalid private collection identifier' };
    }
    if (m[1] !== safeUser) {
      return { ok: false, status: 403, error: 'forbidden_collection', message: 'Access to another user private collection is forbidden' };
    }
    const scopedId = `private:${safeUser}:${m[2]}`;
    return { ok: true, scopedId, displayId: trimmed };
  }
  if (!COLLECTION_ID_RE.test(trimmed)) {
    return { ok: false, status: 400, error: 'invalid_collection_id', message: 'Invalid collection identifier' };
  }
  if (safeUser !== 'owner' || visibility === 'private') {
    const scopedId = `private:${safeUser}:${trimmed}`;
    if (!INTERNAL_COLLECTION_ID_RE.test(scopedId)) {
      return { ok: false, status: 400, error: 'invalid_collection_id', message: 'Collection identifier exceeds maximum length' };
    }
    return { ok: true, scopedId, displayId: trimmed };
  }
  return { ok: true, scopedId: trimmed, displayId: trimmed };
}

export interface MarkdownChunk {
  ordinal: number;
  heading: string;
  text: string;
}

export interface SearchChunkHit {
  collectionId: string;
  pageId: string;
  documentId: string;
  ordinal: number;
  url: string;
  title: string;
  heading: string;
  snippet?: string;
  text: string;
  score: number;
  fetchedAt: number;
}

export type ReplacePageChunksResult =
  | {
      status: 'indexed';
      chunkCount: number;
      rowsWritten: number;
      dbSizeBytes: number;
      capacityWarning: boolean;
    }
  | {
      status: 'capacity_reached';
      error: 'search_capacity_reached';
      dbSizeBytes: number;
    };

export interface SearchIndex {
  replacePageChunks(params: {
    collectionId: string;
    documentId: string;
    pageId: string;
    url: string;
    title: string;
    markdown: string;
    fetchedAt: number;
  }): Promise<ReplacePageChunksResult>;

  searchCollection(params: {
    collectionId: string;
    query: string;
    limit?: number;
  }): Promise<SearchChunkHit[]>;
}

/** Shortens a title without cutting a character or an HTML entity in half. */
export function capExtractedTitleLength(title: string, maxChars: number): string {
  if (title.length <= maxChars) return title;
  let cut = maxChars;
  if (cut > 0) {
    const prevCode = title.charCodeAt(cut - 1);
    if (prevCode >= 0xd800 && prevCode <= 0xdbff) {
      cut--;
    }
  }
  const sliced = title
    .slice(0, cut)
    .replace(/&(?:#x[0-9a-fA-F]*|#\d*|[A-Za-z][A-Za-z0-9]*)?$/, '');
  return sliced.trim();
}

/** Splits Markdown into passages at headings, blocks and sentences (Go `internal/passages`). */
export function splitPassages(markdown: string): MarkdownChunk[] {
  if (!markdown.trim()) return [];
  const { text } = cutMarkdownToSanitizerBudget(markdown);
  return callCoreWasmRaw<{ passages: MarkdownChunk[] | null }>('passages', {}, text).passages ?? [];
}

function buildCompactQuerySnippet(text: string, queryTerms: readonly string[], maxLen = 200): string | undefined {
  const clean = text.replace(/\s+/g, ' ').trim();
  if (clean.length <= 280) return undefined;
  const lower = clean.toLowerCase();
  let bestIdx = -1;
  for (const term of queryTerms) {
    if (!term) continue;
    const idx = lower.indexOf(term.toLowerCase());
    if (idx !== -1 && (bestIdx === -1 || idx < bestIdx)) {
      bestIdx = idx;
    }
  }
  if (bestIdx === -1) {
    return `${clean.slice(0, maxLen - 3).trimEnd()}...`;
  }
  const half = Math.floor((maxLen - 6) / 2);
  let start = Math.max(0, bestIdx - half);
  if (start > 0) {
    const sp = clean.indexOf(' ', start);
    if (sp !== -1 && sp - start < 24) start = sp + 1;
  }
  let end = Math.min(clean.length, start + (maxLen - 6));
  if (end < clean.length) {
    const sp = clean.lastIndexOf(' ', end);
    if (sp > start + 40) end = sp;
  }
  const prefix = start > 0 ? '...' : '';
  const suffix = end < clean.length ? '...' : '';
  const slice = `${prefix}${clean.slice(start, end).trim()}${suffix}`;
  return slice.length > maxLen ? `${slice.slice(0, maxLen - 3).trimEnd()}...` : slice;
}

/** Sanitizes free-form user search text into a safe FTS5 `MATCH` expression (`"term1" OR "term2"`, max 12 Unicode terms). */
export function sanitizeFtsQuery(rawQuery: string): string {
  if (typeof rawQuery !== 'string') return '';
  const terms = rawQuery.match(/[\p{L}\p{N}_]+/gu);
  if (!terms || terms.length === 0) return '';
  const unique: string[] = [];
  const seen = new Set<string>();
  for (const t of terms) {
    const lower = t.toLowerCase();
    if (!seen.has(lower)) {
      seen.add(lower);
      unique.push(`"${t}"`);
      if (unique.length >= 12) break;
    }
  }
  return unique.join(' OR ');
}

export class D1FtsSearchIndex implements SearchIndex {
  private lastKnownDbSizeBytes = 0;
  private readonly warnBytes: number;
  private readonly maxBytes: number;
  private readonly onCapacityWarning?: (sizeBytes: number) => Promise<void> | void;

  constructor(
    private readonly db: D1Database,
    options: {
      warnBytes?: number;
      maxBytes?: number;
      initialSizeBytes?: number;
      onCapacityWarning?: (sizeBytes: number) => Promise<void> | void;
    } = {},
  ) {
    this.warnBytes = options.warnBytes ?? WARN_SEARCH_DB_BYTES;
    this.maxBytes = options.maxBytes ?? MAX_SEARCH_DB_BYTES;
    this.lastKnownDbSizeBytes = options.initialSizeBytes ?? 0;
    this.onCapacityWarning = options.onCapacityWarning;
  }

  private async observeMeta(meta?: D1Meta): Promise<void> {
    const sizeAfter = (meta as { size_after?: number } | undefined)?.size_after;
    if (typeof sizeAfter === 'number' && Number.isFinite(sizeAfter) && sizeAfter >= 0) {
      this.lastKnownDbSizeBytes = sizeAfter;
      if (sizeAfter >= this.warnBytes && this.onCapacityWarning) {
        await this.onCapacityWarning(sizeAfter);
      }
    }
  }

  async replacePageChunks(params: {
    collectionId: string;
    documentId: string;
    pageId: string;
    url: string;
    title: string;
    markdown: string;
    fetchedAt: number;
    tracer?: RequestTracer | TraceContext;
  }): Promise<ReplacePageChunksResult> {
    const { collectionId, documentId, pageId, url, title, markdown, fetchedAt } = params;
    if (!INTERNAL_COLLECTION_ID_RE.test(collectionId)) {
      throw new Error(`invalid collectionId: ${collectionId}`);
    }

    const activeTracer = getActiveRequestTracer(params.tracer);
    const runReplace = async (span?: ActiveSpanHandle): Promise<ReplacePageChunksResult> => {
    // Probe current D1 database size via a lightweight no-op metadata read if unknown, and enforce the 9 GB stop ceiling.
    if (this.lastKnownDbSizeBytes === 0) {
      const probe = await this.db.prepare('SELECT 1 AS ok').run();
      await this.observeMeta(probe.meta);
    }
    if (this.lastKnownDbSizeBytes >= this.maxBytes) {
      span?.setAttribute('edgefetch.fts5.status', 'capacity_reached');
      span?.setAttribute('edgefetch.fts5.capacity_warning', true);
      return {
        status: 'capacity_reached',
        error: 'search_capacity_reached',
        dbSizeBytes: this.lastKnownDbSizeBytes,
      };
    }

    const chunks = splitPassages(markdown);
    const safeTitle = capExtractedTitleLength(title, 300);

    // Batch 0 ALWAYS starts with `DELETE FROM chunks WHERE collection_id = ? AND page_id = ?` so old FTS tokens are purged atomically.
    const firstSlice = chunks.slice(0, SEARCH_BATCH_INSERT_LIMIT);
    const firstStmts: D1PreparedStatement[] = [
      this.db.prepare('DELETE FROM chunks WHERE collection_id = ? AND page_id = ?').bind(collectionId, pageId),
    ];
    for (const ch of firstSlice) {
      firstStmts.push(
        this.db
          .prepare(
            `INSERT INTO chunks (collection_id, document_id, page_id, ordinal, url, title, heading, text, fetched_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
          )
          .bind(collectionId, documentId, pageId, ch.ordinal, url, safeTitle, ch.heading, ch.text, fetchedAt),
      );
    }

    let rowsWritten = 0;
    const firstRes = await this.db.batch(firstStmts);
    for (const r of firstRes) {
      rowsWritten += r.meta?.rows_written ?? 0;
      await this.observeMeta(r.meta);
    }

    for (let offset = SEARCH_BATCH_INSERT_LIMIT; offset < chunks.length; offset += SEARCH_BATCH_INSERT_LIMIT) {
      if (this.lastKnownDbSizeBytes >= this.maxBytes) {
        span?.setAttribute('edgefetch.fts5.status', 'capacity_reached');
        span?.setAttribute('edgefetch.fts5.capacity_warning', true);
        return {
          status: 'capacity_reached',
          error: 'search_capacity_reached',
          dbSizeBytes: this.lastKnownDbSizeBytes,
        };
      }
      const slice = chunks.slice(offset, offset + SEARCH_BATCH_INSERT_LIMIT);
      const stmts = slice.map((ch) =>
        this.db
          .prepare(
            `INSERT INTO chunks (collection_id, document_id, page_id, ordinal, url, title, heading, text, fetched_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(collection_id, page_id, ordinal) DO UPDATE SET
               document_id = excluded.document_id,
               url = excluded.url,
               title = excluded.title,
               heading = excluded.heading,
               text = excluded.text,
               fetched_at = excluded.fetched_at`,
          )
          .bind(collectionId, documentId, pageId, ch.ordinal, url, safeTitle, ch.heading, ch.text, fetchedAt),
      );
      const res = await this.db.batch(stmts);
      for (const r of res) {
        rowsWritten += r.meta?.rows_written ?? 0;
        await this.observeMeta(r.meta);
      }
    }

    const capacityWarning = this.lastKnownDbSizeBytes >= this.warnBytes;
    span?.setAttribute('edgefetch.fts5.status', 'indexed');
    span?.setAttribute('edgefetch.fts5.chunk_count', chunks.length);
    span?.setAttribute('edgefetch.fts5.rows_written', rowsWritten);
    span?.setAttribute('edgefetch.fts5.capacity_warning', capacityWarning);
    return {
      status: 'indexed',
      chunkCount: chunks.length,
      rowsWritten,
      dbSizeBytes: this.lastKnownDbSizeBytes,
      capacityWarning,
    };
    };

    if (!activeTracer) return runReplace();
    return activeTracer.withSpan(
      'edgefetch.fts5.index',
      {
        kind: 3,
        attributes: {
          'db.system': 'sqlite',
          'db.operation': 'replace_page_chunks',
          'edgefetch.collection_id': collectionId,
          'url.full': sanitizeUrlForSpan(url),
        },
      },
      (span) => runReplace(span),
    );
  }

  async searchCollection(params: {
    collectionId: string;
    query: string;
    limit?: number;
    tracer?: RequestTracer | TraceContext;
  }): Promise<SearchChunkHit[]> {
    const { collectionId, query, limit = 10 } = params;
    if (!INTERNAL_COLLECTION_ID_RE.test(collectionId)) return [];
    const rawWords = typeof query === 'string' ? query.match(/[\p{L}\p{N}_]+/gu) ?? [] : [];
    const hasBooleanSyntaxChars = typeof query === 'string' && /[()"^*:]/.test(query);
    const cleanedWords = rawWords.filter((w) => {
      if (/^(?:AND|OR|NOT|NEAR)$/.test(w)) return false;
      if ((rawWords.length > 1 || hasBooleanSyntaxChars) && /^(?:and|or|not|near)$/i.test(w)) return false;
      return true;
    });
    const safeMatch = cleanedWords.length > 0 ? sanitizeFtsQuery(cleanedWords.join(' ')) : '';
    if (!safeMatch) return [];
    const queryTerms = [...safeMatch.matchAll(/"([^"]+)"/g)].map((m) => m[1]!.toLowerCase()).filter(Boolean);
    if (queryTerms.length === 0) return [];

    const safeLimit = Math.min(50, Math.max(1, Math.floor(limit)));
    const activeTracer = getActiveRequestTracer(params.tracer);
    const runSearch = async (span?: ActiveSpanHandle): Promise<SearchChunkHit[]> => {
    const rows = await this.db
      .prepare(
        `SELECT c.page_id,
                c.document_id,
                c.ordinal,
                c.url,
                c.title,
                c.heading,
                c.text,
                c.fetched_at,
                bm25(chunks_fts, 5.0, 2.0, 1.0) AS rank,
                snippet(chunks_fts, 2, '', '', '...', 32) AS snippet
         FROM chunks_fts
         JOIN chunks c ON c.id = chunks_fts.rowid
         WHERE chunks_fts MATCH ?
           AND c.collection_id = ?
         ORDER BY rank
         LIMIT ?`,
      )
      .bind(safeMatch, collectionId, safeLimit)
      .all<{
        page_id: string;
        document_id: string;
        ordinal: number;
        url: string;
        title: string;
        heading: string;
        text: string;
        fetched_at: number;
        rank: number;
        snippet: string;
      }>();

    await this.observeMeta(rows.meta);
    const rawRows = rows.results ?? [];
    if (rawRows.length === 0) {
      span?.setAttribute('edgefetch.fts5.hit_count', 0);
      span?.setAttribute('search.hit_count', 0);
      return [];
    }

    const rowTokens = rawRows.map((r) => {
      const rRec = r as Record<string, unknown>;
      const safeTitle = typeof r.title === 'string' ? r.title : '';
      const safeHeading = typeof r.heading === 'string' ? r.heading : typeof rRec.heading_path === 'string' ? rRec.heading_path : '';
      const safeText = typeof r.text === 'string' ? r.text : typeof rRec.content === 'string' ? rRec.content : '';
      const titleToks = safeTitle.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [];
      const headingToks = safeHeading.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [];
      const textToks = safeText.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [];
      const allToks = [...titleToks, ...headingToks, ...textToks];
      return { safeTitle, safeHeading, safeText, titleToks, headingToks, textToks, allToks };
    });

    const avgLen = Math.max(
      1,
      rowTokens.reduce((sum, rt) => sum + rt.allToks.length, 0) / Math.max(1, rowTokens.length),
    );
    const df = new Map<string, number>();
    for (const qt of queryTerms) {
      let c = 0;
      for (const rt of rowTokens) {
        if (rt.allToks.includes(qt)) c++;
      }
      df.set(qt, c);
    }

    const scoredCandidates: Array<{ hit: SearchChunkHit; rawRank: number }> = [];
    const k1 = 1.5;
    const b = 0.75;
    for (let i = 0; i < rawRows.length; i++) {
      const r = rawRows[i]!;
      const rt = rowTokens[i]!;
      const tfAll = new Map<string, number>();
      for (const tok of rt.allToks) tfAll.set(tok, (tfAll.get(tok) ?? 0) + 1);
      const titleSet = new Set(rt.titleToks);
      const headingSet = new Set(rt.headingToks);

      let matchedTerms = 0;
      let bm25Local = 0;
      for (const qt of queryTerms) {
        const freq = tfAll.get(qt) ?? 0;
        if (freq === 0) continue;
        matchedTerms++;
        const docFreq = df.get(qt) ?? 1;
        const idf = Math.log(1 + (rawRows.length - docFreq + 0.5) / (docFreq + 0.5) + 0.35);
        const tfNorm = (freq * (k1 + 1)) / (freq + k1 * (1 - b + (b * rt.allToks.length) / avgLen));
        const fieldBoost = (titleSet.has(qt) ? 1.55 : 1.0) * (headingSet.has(qt) ? 1.35 : 1.0);
        bm25Local += idf * tfNorm * fieldBoost;
      }
      if (matchedTerms === 0) continue;

      const coverageBoost = (matchedTerms / queryTerms.length) * 0.65;
      const ftsSignal = Number.isFinite(r.rank) && r.rank < 0 ? Math.min(4, Math.abs(r.rank) * 0.25) : 0;
      const densityBoost = Math.min(0.45, (matchedTerms / Math.sqrt(Math.max(8, rt.textToks.length))) * 0.5);
      const rawScore = Math.max(0.12, bm25Local + coverageBoost + ftsSignal + densityBoost);
      const roundedScore = Number(rawScore.toFixed(2));
      const compactSnippet = buildCompactQuerySnippet(rt.safeText, queryTerms, 200);

      scoredCandidates.push({
        rawRank: Number.isFinite(r.rank) ? r.rank : 0,
        hit: {
          collectionId,
          pageId: r.page_id,
          documentId: r.document_id,
          ordinal: r.ordinal,
          url: r.url,
          title: rt.safeTitle,
          heading: rt.safeHeading,
          ...(compactSnippet !== undefined ? { snippet: compactSnippet } : {}),
          text: rt.safeText,
          score: roundedScore,
          fetchedAt: r.fetched_at,
        },
      });
    }

    scoredCandidates.sort((a, b2) =>
      b2.hit.score !== a.hit.score
        ? b2.hit.score - a.hit.score
        : a.rawRank !== b2.rawRank
          ? a.rawRank - b2.rawRank
          : a.hit.ordinal - b2.hit.ordinal,
    );
    const hits = scoredCandidates.map((c) => c.hit);
    span?.setAttribute('edgefetch.fts5.hit_count', hits.length);
    span?.setAttribute('search.hit_count', hits.length);
    return hits;
    };

    if (!activeTracer) return runSearch();
    return activeTracer.withSpan(
      'edgefetch.search.fts5',
      {
        kind: 3,
        attributes: {
          'db.system': 'sqlite',
          'db.operation': 'search',
          'edgefetch.collection_id': collectionId,
          'search.collection_id': collectionId,
          'edgefetch.fts5.limit': safeLimit,
          'edgefetch.fts5.term_count': safeMatch.split(' OR ').length,
        },
      },
      (span) => runSearch(span),
    );
  }
}
