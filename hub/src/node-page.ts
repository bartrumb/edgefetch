/**
 * What this hub does with a page that a node read (node-processing.ts): index it in a collection, compare it with the
 * version seen before, and run the language model on it. Those need the hub's storage or keys, so the hub takes them out
 * of the request before a node gets it, and does them on the whole page the node sends back.
 */
import { sha256Hex } from './bytes';
import { sendsHeaders } from './caller-input';
import { extractJsonWithOptionalLlm, resolveLlmConfig, type ResolvedLlmConfig, summarizeMarkdownWithOptionalLlm } from './llm';
import type { NodePage } from './node-relay';
import { D1FtsSearchIndex, resolveUserCollectionId } from './search-index';
import {
  type OptionalStorageBindings,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
} from './storage';

/** The parts of a scrape or extract that the hub does itself. */
export interface HubPart {
  collectionId?: string;
  changes?: { tag?: string; asFormat: boolean };
  llm?: { config: ResolvedLlmConfig; summary: boolean; json?: { prompt?: string; schema?: Record<string, unknown> } };
}

/** Content states of an answer that is not the page itself, so it is not indexed. */
export const NOT_A_PAGE = new Set(['soft_404', 'login_wall', 'temporarily_unavailable']);

function formatName(f: unknown): unknown {
  return typeof f === 'string' ? f : (f as { type?: unknown } | null)?.type;
}

/**
 * Splits a scrape or extract into what a node answers and what the hub adds to that answer. `part` is null when the node's
 * answer is complete. A collection the caller may not write to is an error.
 */
export function splitPayload(
  payload: Record<string, unknown>,
  caller: { env: OptionalStorageBindings; userId: string; isPrivate: boolean; selfHost: string | undefined },
): { ok: true; forNode: Record<string, unknown>; part: HubPart | null } | { ok: false; status: number; error: string } {
  const { collectionId, llm, ...forNode } = payload;
  const part: HubPart = {};
  if (typeof collectionId === 'string' && collectionId.trim()) {
    const resolved = resolveUserCollectionId(collectionId, caller.userId, caller.isPrivate ? 'private' : 'public');
    if (!resolved.ok) return { ok: false, status: resolved.status, error: resolved.error };
    part.collectionId = resolved.scopedId;
  }

  const formats = Array.isArray(payload.formats) ? payload.formats : [];
  const tracking = formats.filter((f) => formatName(f) === 'changes' || formatName(f) === 'changeTracking');
  if (tracking.length > 0) {
    const tag = (tracking.find((f) => typeof f === 'object') as { tag?: unknown } | undefined)?.tag;
    part.changes = { asFormat: tracking.some((f) => f !== 'changes'), ...(typeof tag === 'string' ? { tag } : {}) };
    const rest = formats.filter((f) => !tracking.includes(f));
    forNode.formats = rest.length > 0 ? rest : ['text']; // some format must be named, or the node returns Markdown
  }

  const jsonFormat = formats.find((f) => typeof f === 'object' && formatName(f) === 'json') as Record<string, unknown> | undefined;
  const prompt = typeof jsonFormat?.prompt === 'string' ? jsonFormat.prompt.trim() : '';
  const schema = jsonFormat?.schema && typeof jsonFormat.schema === 'object' ? (jsonFormat.schema as Record<string, unknown>) : undefined;
  const summary = formats.includes('summary');
  if (summary || prompt || schema) {
    const resolved = resolveLlmConfig({ env: caller.env, requestLlm: llm, ...(caller.selfHost ? { selfHost: caller.selfHost } : {}) });
    if (resolved.ok && resolved.config) {
      part.llm = {
        config: resolved.config,
        summary,
        ...(prompt || schema ? { json: { ...(prompt ? { prompt } : {}), ...(schema ? { schema } : {}) } } : {}),
      };
    }
  }
  return { ok: true, forNode, part: part.collectionId || part.changes || part.llm ? part : null };
}

/** Adds the hub's part to the answer of a node, in place. */
export async function addHubPart(params: {
  part: HubPart;
  payload: Record<string, unknown>;
  body: Record<string, unknown>;
  pages: NodePage[];
  env: OptionalStorageBindings;
  userId: string;
  isPrivate: boolean;
  now?: number;
}): Promise<void> {
  const { part, payload, body, pages, env, isPrivate, now = Date.now() } = params;
  if (body.ok !== true) return;
  const askedForText = Array.isArray(payload.formats) && payload.formats.includes('text');
  if (part.changes && !askedForText) delete body.text;
  const url = typeof body.url === 'string' ? body.url : String(payload.url);
  const userId = sanitizeStorageUserId(params.userId);
  const kept = payload.ephemeral !== true;
  if (part.collectionId) {
    body.collectionId = part.collectionId;
    if (env.SEARCH && (kept || Array.isArray(payload.urls))) {
      for (const page of pages) await indexPage(env.SEARCH, { collectionId: part.collectionId, page, owner: isPrivate ? userId : '', now, body });
    }
  }
  const page = pages[0];
  if (Array.isArray(body.results) ? body.results.length > pages.length : !page) {
    addWarning(body, 'A page was too large to index, compare with its previous version or send to the language model.');
  }
  if (!page) return;

  if (part.changes) {
    const comparable = kept && !sendsHeaders(payload);
    const changes = computeMarkdownChanges(
      comparable ? await swapLastVersion(env.ARTIFACTS, { url, userId, isPrivate, markdown: page.markdown }) : null,
      page.markdown,
    );
    body.changes = changes;
    if (part.changes.asFormat) {
      body.changeTracking = {
        changeStatus: changes.status,
        ...(part.changes.tag ? { tag: part.changes.tag } : {}),
        ...(changes.diffPreview ? { diff: { text: changes.diffPreview } } : {}),
      };
    }
  }

  if (part.llm) {
    const { config, summary, json } = part.llm;
    const title = page.title ? { title: page.title } : {};
    if (summary) {
      const out = await summarizeMarkdownWithOptionalLlm({ markdown: page.markdown.slice(0, 32_768), ...title, llmConfig: config });
      if (out.viaLlm) body.summary = out.summary;
    }
    if (json) {
      const heuristic = body.json && typeof body.json === 'object' && !Array.isArray(body.json) ? (body.json as Record<string, unknown>) : {};
      const out = await extractJsonWithOptionalLlm({ markdown: page.markdown, ...title, url, ...json, heuristicFallback: heuristic, llmConfig: config });
      if (out.viaLlm) {
        body.json = encodeUrls(out.data);
        body.jsonExtractionMode = 'llm';
        // The node's note that its own extraction missed some fields no longer applies.
        if (Array.isArray(body.warnings)) {
          body.warnings = body.warnings.filter((w) => !String(w).startsWith('Keyless heuristic schema extraction'));
          if ((body.warnings as unknown[]).length === 0) delete body.warnings;
        }
      }
    }
  }
}

/** Adds a page to a collection. `owner` is set for a page only that user may find. */
export async function indexPage(
  db: D1Database,
  params: { collectionId: string; page: NodePage; owner: string; now: number; body?: Record<string, unknown> },
): Promise<void> {
  const { collectionId, page, owner, now, body } = params;
  if (!page.markdown.trim() || NOT_A_PAGE.has(String(page.contentState))) return;
  const scope = owner ? `${owner}:` : '';
  try {
    await new D1FtsSearchIndex(db).replacePageChunks({
      collectionId,
      documentId: `${owner ? 'pdoc' : 'doc'}_${(await sha256Hex(scope + page.markdown)).slice(0, 32)}`,
      pageId: `pg_${(await sha256Hex(scope + page.url)).slice(0, 32)}`,
      url: page.url,
      title: page.title || page.url,
      markdown: page.markdown,
      fetchedAt: now,
    });
  } catch (err) {
    console.warn(JSON.stringify({ msg: 'edgefetch.node_page_not_indexed', error: err instanceof Error ? err.message : String(err) }));
    if (body) addWarning(body, 'The page could not be added to the collection.');
  }
}

function addWarning(body: Record<string, unknown>, text: string): void {
  body.warnings = [...(Array.isArray(body.warnings) ? body.warnings : []), text];
}

/** Returns the version of the page kept by the last comparison, and keeps this one in its place. */
async function swapLastVersion(
  bucket: R2Bucket | undefined,
  page: { url: string; userId: string; isPrivate: boolean; markdown: string },
): Promise<string | null> {
  if (!bucket) return null;
  const urlSha = await sha256Hex(page.url);
  const key = page.isPrivate
    ? r2PrivateDerivedKey(page.userId, SCRAPE_PIPELINE_VERSION, 'last-version', urlSha)
    : r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'last-version', urlSha);
  const previous = await bucket
    .get(key)
    .then((o) => (o ? o.text() : null))
    .catch(() => null);
  if (previous !== page.markdown) {
    await bucket.put(key, page.markdown, { httpMetadata: { contentType: 'text/markdown; charset=utf-8' } }).catch(() => undefined);
  }
  return previous;
}

/** Compares the lines of two versions of a page. */
export function computeMarkdownChanges(prevMarkdown: string | null, nextMarkdown: string): {
  status: 'new' | 'same' | 'changed';
  addedCount: number;
  removedCount: number;
  diffPreview: string;
} {
  if (prevMarkdown === null) {
    return { status: 'new', addedCount: nextMarkdown.split('\n').length, removedCount: 0, diffPreview: '' };
  }
  const prevClean = prevMarkdown.replace(/\r\n/g, '\n').trim();
  const nextClean = nextMarkdown.replace(/\r\n/g, '\n').trim();
  if (prevClean === nextClean) {
    return { status: 'same', addedCount: 0, removedCount: 0, diffPreview: '' };
  }

  const prevSet = new Set(prevClean.split('\n').map((l) => l.trim()).filter(Boolean));
  const nextSet = new Set(nextClean.split('\n').map((l) => l.trim()).filter(Boolean));
  const added = [...nextSet].filter((l) => !prevSet.has(l));
  const removed = [...prevSet].filter((l) => !nextSet.has(l));
  const previewLines = [
    ...removed.slice(0, 15).map((l) => `- ${l}`),
    ...added.slice(0, 15).map((l) => `+ ${l}`),
  ];
  return {
    status: 'changed',
    addedCount: added.length,
    removedCount: removed.length,
    diffPreview: previewLines.join('\n').slice(0, 4_000),
  };
}

/** Escapes what would end a Markdown link in the URLs of a language model's answer. */
export function encodeUrls(value: unknown, depth = 0): unknown {
  if (depth > 16) return value;
  if (typeof value === 'string') {
    const url = value.trim();
    return /^https?:\/\/\S+$/i.test(url) ? url.replace(/[()[\]<>\\]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`) : value;
  }
  if (Array.isArray(value)) return value.map((v) => encodeUrls(v, depth + 1));
  if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, encodeUrls(v, depth + 1)]));
  return value;
}
