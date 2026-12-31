/**
 * Full-text search over collections, in the `SEARCH` D1 database (FTS5), with a warning at 7 GB and a stop at 9 GB.
 *  - A query never reaches `MATCH` as written: Go (`internal/passages`) picks up to 12 words from it, and ranks what they find.
 *  - Indexing a page deletes its old chunks and inserts the first new ones in one `db.batch()`, so no stale hits stay.
 *  - Only verified documents (`isContentVerifiedInMetaD1`) are indexed.
 */

import { getActiveRequestTracer, type ActiveSpanHandle, type RequestTracer, type TraceContext } from './otel';
import { fitOneCall } from './markdown-checks';
import { oauthLimits } from './oauth/rules';
import { type ArtifactVisibility } from './storage';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const SEARCH_BATCH_INSERT_LIMIT = 45; // <= 46 statements per db.batch() including initial DELETE
export const WARN_SEARCH_DB_BYTES = 7 * 1024 * 1024 * 1024; // 7 GB warning threshold
export const MAX_SEARCH_DB_BYTES = 9 * 1024 * 1024 * 1024; // 9 GB hard stop for new indexing
/** Whether a key can be one that `resolveUserCollectionId` gave (Go `internal/tenant`). */
export const isCollectionKey = (key: string): boolean =>
  key.length > 0 && key.length <= 128 && callCoreWasm<{ valid: boolean }>('collection_key_valid', { key }).valid;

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

/** Splits Markdown into passages at headings, blocks and sentences, and shortens the title (Go `internal/passages`). */
export function splitPassages(markdown: string, title = ''): { passages: MarkdownChunk[]; title: string } {
  if (!markdown.trim()) return { passages: [], title };
  const found = callCoreWasmRaw<{ passages: MarkdownChunk[] | null; title: string }>('passages', { title }, fitOneCall(markdown));
  return { passages: found.passages ?? [], title: found.title };
}

function memberCollectionLikePattern(collectionId: string): string | null {
  if (!collectionId.startsWith('private:')) return null;
  const secondColon = collectionId.indexOf(':', 8);
  if (secondColon <= 8) return null;
  const user = collectionId.slice(8, secondColon);
  if (!user || user === 'owner') return null;
  const escaped = `private:${user}:`.replaceAll('\\', '\\\\').replaceAll('%', '\\%').replaceAll('_', '\\_');
  return `${escaped}%`;
}

/** The sizes of the database at which a trace warns, and at which no more is stored. */
export interface SearchIndexOptions {
  warnBytes?: number;
  maxBytes?: number;
  initialSizeBytes?: number;
}

export class D1FtsSearchIndex {
  private lastKnownDbSizeBytes = 0;
  private readonly warnBytes: number;
  private readonly maxBytes: number;

  constructor(
    private readonly db: D1Database,
    options: SearchIndexOptions = {},
  ) {
    this.warnBytes = options.warnBytes ?? WARN_SEARCH_DB_BYTES;
    this.maxBytes = options.maxBytes ?? MAX_SEARCH_DB_BYTES;
    this.lastKnownDbSizeBytes = options.initialSizeBytes ?? 0;
  }

  private observeMeta(meta?: D1Meta): void {
    const sizeAfter = (meta as { size_after?: number } | undefined)?.size_after;
    if (typeof sizeAfter === 'number' && Number.isFinite(sizeAfter) && sizeAfter >= 0) {
      this.lastKnownDbSizeBytes = sizeAfter;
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

  /** Checks whether adding chunks/bytes to a member's `private:<user>:%` collections would exceed the per-member quota. */
  async checkMemberQuota(collectionId: string, addChunks: number, addBytes: number): Promise<boolean> {
    const pattern = memberCollectionLikePattern(collectionId);
    if (!pattern) return true;
    const { maxMemberSearchChunks, maxMemberSearchBytes } = oauthLimits().callerLimits;
    const row = await this.db
      .prepare(
        "SELECT COUNT(*) AS cnt, COALESCE(SUM(LENGTH(text)), 0) AS bytes FROM chunks WHERE collection_id LIKE ? ESCAPE '\\'",
      )
      .bind(pattern)
      .first<{ cnt: number; bytes: number }>();
    const cnt = Number(row?.cnt ?? 0);
    const bytes = Number(row?.bytes ?? 0);
    return cnt + addChunks <= maxMemberSearchChunks && bytes + addBytes <= maxMemberSearchBytes;
  }

  private async replace(page: PageToIndex): Promise<ReplacePageChunksResult> {
    const { collectionId, documentId, pageId, url, fetchedAt } = page;
    if (this.lastKnownDbSizeBytes === 0) {
      this.observeMeta((await this.db.prepare('SELECT 1 AS ok').run()).meta); // every reply states the size
    }
    const { passages: chunks, title } = splitPassages(page.markdown, page.title);
    const addBytes = chunks.reduce((sum, ch) => sum + ch.text.length, 0);
    if (!(await this.checkMemberQuota(collectionId, chunks.length, addBytes))) {
      return { status: 'capacity_reached', error: 'search_capacity_reached', dbSizeBytes: this.lastKnownDbSizeBytes };
    }

    let rowsWritten = 0;
    // The first batch also deletes the page's old passages, so that a search never finds both.
    for (let offset = 0; offset === 0 || offset < chunks.length; offset += SEARCH_BATCH_INSERT_LIMIT) {
      if (this.lastKnownDbSizeBytes >= this.maxBytes) {
        if (offset > 0) {
          // Roll back partial chunks written in earlier batches so a multi-batch page is never left half-indexed.
          await this.db
            .prepare('DELETE FROM chunks WHERE collection_id = ? AND page_id = ?')
            .bind(collectionId, pageId)
            .run()
            .catch(() => undefined);
        }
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
        this.observeMeta(meta);
      }
      // Re-check capacity immediately after each non-final batch in a multi-batch write.
      if (offset + SEARCH_BATCH_INSERT_LIMIT < chunks.length && this.lastKnownDbSizeBytes >= this.maxBytes) {
        await this.db
          .prepare('DELETE FROM chunks WHERE collection_id = ? AND page_id = ?')
          .bind(collectionId, pageId)
          .run()
          .catch(() => undefined);
        return { status: 'capacity_reached', error: 'search_capacity_reached', dbSizeBytes: this.lastKnownDbSizeBytes };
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
    const { collectionId, query, limit, tracer } = params;
    if (!collectionId || collectionId.length > 128) return [];
    const prepared = callCoreWasm<{
      validKey: boolean;
      terms: string[] | null;
      matchQuery: string;
      limit: number;
    }>('collection_terms', {
      collectionId,
      query,
      ...(limit !== undefined && Number.isFinite(limit) ? { limit } : {}),
    });
    const terms = prepared.terms ?? [];
    if (!prepared.validKey || !prepared.matchQuery || terms.length === 0) return [];
    const safeLimit = prepared.limit;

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
        const hits = await this.search(collectionId, terms, prepared.matchQuery, safeLimit);
        span?.setAttribute('edgefetch.fts5.hit_count', hits.length);
        span?.setAttribute('search.hit_count', hits.length);
        return hits;
      },
    );
  }

  private async search(collectionId: string, terms: string[], matchQuery: string, limit: number): Promise<SearchChunkHit[]> {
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
      .bind(matchQuery, collectionId, limit)
      .all<FoundRow>();
    this.observeMeta(rows.meta);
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
