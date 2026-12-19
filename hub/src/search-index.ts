/**
 * Full-text search over collections, in the `SEARCH` D1 database (FTS5), with a warning at 7 GB and a stop at 9 GB.
 *  - A query never reaches `MATCH` as written: Go (`internal/passages`) picks up to 12 words from it, and ranks what they find.
 *  - Indexing a page deletes its old chunks and inserts the first new ones in one `db.batch()`, so no stale hits stay.
 *  - Only verified documents (`isContentVerifiedInMetaD1`) are indexed.
 */

import { getActiveRequestTracer, type ActiveSpanHandle, type RequestTracer, type TraceContext } from './otel';
import { fitOneCall } from './markdown-checks';
import { type ArtifactVisibility } from './storage';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const SEARCH_BATCH_INSERT_LIMIT = 45; // <= 46 statements per db.batch() including initial DELETE
export const WARN_SEARCH_DB_BYTES = 7 * 1024 * 1024 * 1024; // 7 GB warning threshold
export const MAX_SEARCH_DB_BYTES = 9 * 1024 * 1024 * 1024; // 9 GB hard stop for new indexing
/** Whether a key can be one that `resolveUserCollectionId` gave. */
export const isCollectionKey = (key: string): boolean => /^[A-Za-z0-9_.:-]{1,128}$/.test(key);

export { ensureD1ColumnIfMissing } from './d1-schema';

/**
 * Finds the collection a caller names (Go `internal/tenant`). What a member stores, and what the owner stores as private,
 * is kept apart under the user's name.
 */
export function resolveUserCollectionId(
  rawCollectionId: string,
  userId = 'owner',
  visibility: ArtifactVisibility = 'public',
): { ok: true; scopedId: string; displayId: string } | { ok: false; status: number; error: string; message: string } {
  const { collection, refusal } = callCoreWasm<{
    collection: { key: string; name: string };
    refusal: { status: number; error: string; message: string } | null;
  }>('collection_resolve', { name: rawCollectionId, userId, private: visibility === 'private' });
  return refusal ? { ok: false, ...refusal } : { ok: true, scopedId: collection.key, displayId: collection.name };
}

/** The key of a collection by the name or key this hub stored with a job. */
export const collectionKey = (stored: string, userId: string, isPrivate: boolean): string =>
  callCoreWasm<{ key: string }>('collection_key', { key: stored, userId, private: isPrivate }).key;

/** The name a user knows a stored collection by. */
export const collectionName = (key: string, userId: string): string => callCoreWasm<{ name: string }>('collection_name', { key, userId }).name;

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

export interface PageToIndex {
  collectionId: string;
  documentId: string;
  pageId: string;
  url: string;
  title: string;
  markdown: string;
  fetchedAt: number;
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
  return callCoreWasmRaw<{ passages: MarkdownChunk[] | null }>('passages', {}, fitOneCall(markdown)).passages ?? [];
}

export class D1FtsSearchIndex {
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

  async replacePageChunks(params: PageToIndex & { tracer?: RequestTracer | TraceContext }): Promise<ReplacePageChunksResult> {
    const { collectionId } = params;
    if (!isCollectionKey(collectionId)) {
      throw new Error(`invalid collectionId: ${collectionId}`);
    }

    return inSpan(
      params.tracer,
      'edgefetch.fts5.index',
      {
        'db.system': 'sqlite',
        'db.operation': 'replace_page_chunks',
        'edgefetch.collection_id': collectionId,
        'url.full': params.url,
      },
      async (span) => {
        const result = await this.replace(params);
        const isFull = result.status === 'capacity_reached';
        span?.setAttribute('edgefetch.fts5.status', result.status);
        span?.setAttribute('edgefetch.fts5.capacity_warning', isFull || result.capacityWarning);
        if (!isFull) {
          span?.setAttribute('edgefetch.fts5.chunk_count', result.chunkCount);
          span?.setAttribute('edgefetch.fts5.rows_written', result.rowsWritten);
        }
        return result;
      },
    );
  }

  private async replace(page: PageToIndex): Promise<ReplacePageChunksResult> {
    const { collectionId, documentId, pageId, url, fetchedAt } = page;
    if (this.lastKnownDbSizeBytes === 0) {
      await this.observeMeta((await this.db.prepare('SELECT 1 AS ok').run()).meta); // every reply states the size
    }
    const chunks = splitPassages(page.markdown);
    const title = capExtractedTitleLength(page.title, 300);

    let rowsWritten = 0;
    // The first batch also deletes the page's old passages, so that a search never finds both.
    for (let offset = 0; offset === 0 || offset < chunks.length; offset += SEARCH_BATCH_INSERT_LIMIT) {
      if (this.lastKnownDbSizeBytes >= this.maxBytes) {
        return { status: 'capacity_reached', error: 'search_capacity_reached', dbSizeBytes: this.lastKnownDbSizeBytes };
      }
      const statements = chunks.slice(offset, offset + SEARCH_BATCH_INSERT_LIMIT).map((ch) =>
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
          .bind(collectionId, documentId, pageId, ch.ordinal, url, title, ch.heading, ch.text, fetchedAt),
      );
      if (offset === 0) {
        statements.unshift(
          this.db.prepare('DELETE FROM chunks WHERE collection_id = ? AND page_id = ?').bind(collectionId, pageId),
        );
      }
      for (const { meta } of await this.db.batch(statements)) {
        rowsWritten += meta?.rows_written ?? 0;
        await this.observeMeta(meta);
      }
    }
    return {
      status: 'indexed',
      chunkCount: chunks.length,
      rowsWritten,
      dbSizeBytes: this.lastKnownDbSizeBytes,
      capacityWarning: this.lastKnownDbSizeBytes >= this.warnBytes,
    };
  }

  async searchCollection(params: {
    collectionId: string;
    query: string;
    limit?: number;
    tracer?: RequestTracer | TraceContext;
  }): Promise<SearchChunkHit[]> {
    const { collectionId, query, limit = 10, tracer } = params;
    if (!isCollectionKey(collectionId)) return [];
    const terms = callCoreWasm<{ terms: string[] | null }>('collection_terms', { query }).terms ?? [];
    if (terms.length === 0) return [];
    const safeLimit = Math.min(50, Math.max(1, Math.floor(limit)));

    return inSpan(
      tracer,
      'edgefetch.search.fts5',
      {
        'db.system': 'sqlite',
        'db.operation': 'search',
        'edgefetch.collection_id': collectionId,
        'search.collection_id': collectionId,
        'edgefetch.fts5.limit': safeLimit,
        'edgefetch.fts5.term_count': terms.length,
      },
      async (span) => {
        const hits = await this.search(collectionId, terms, safeLimit);
        span?.setAttribute('edgefetch.fts5.hit_count', hits.length);
        span?.setAttribute('search.hit_count', hits.length);
        return hits;
      },
    );
  }

  private async search(collectionId: string, terms: string[], limit: number): Promise<SearchChunkHit[]> {
    const rows = await this.db
      .prepare(
        `SELECT c.page_id, c.document_id, c.ordinal, c.url, c.title, c.heading, c.text, c.fetched_at,
                bm25(chunks_fts, 5.0, 2.0, 1.0) AS rank
         FROM chunks_fts
         JOIN chunks c ON c.id = chunks_fts.rowid
         WHERE chunks_fts MATCH ?
           AND c.collection_id = ?
         ORDER BY rank
         LIMIT ?`,
      )
      // Terms are letters, digits and underscores only, so the quotes hold.
      .bind(terms.map((term) => `"${term}"`).join(' OR '), collectionId, limit)
      .all<FoundRow>();
    await this.observeMeta(rows.meta);
    const found = rows.results ?? [];
    if (found.length === 0) return [];

    const { hits } = callCoreWasm<{ hits: Array<{ index: number; score: number; snippet?: string }> }>('collection_rank', {
      terms,
      found: found.map(({ title, heading, text, ordinal, rank }) => ({ title, heading, text, ordinal, rank })),
    });
    return hits.map(({ index, score, snippet }) => {
      const row = found[index]!;
      return {
        collectionId,
        pageId: row.page_id,
        documentId: row.document_id,
        ordinal: row.ordinal,
        url: row.url,
        title: row.title,
        heading: row.heading,
        ...(snippet ? { snippet } : {}),
        text: row.text,
        score,
        fetchedAt: row.fetched_at,
      };
    });
  }
}

interface FoundRow {
  page_id: string;
  document_id: string;
  ordinal: number;
  url: string;
  title: string;
  heading: string;
  text: string;
  fetched_at: number;
  rank: number;
}

/** Runs work in a span when the request is traced. */
function inSpan<T>(
  tracer: RequestTracer | TraceContext | undefined,
  name: string,
  attributes: Record<string, string | number>,
  work: (span?: ActiveSpanHandle) => Promise<T>,
): Promise<T> {
  const active = getActiveRequestTracer(tracer);
  return active ? active.withSpan(name, { kind: 3, attributes }, work) : work();
}
