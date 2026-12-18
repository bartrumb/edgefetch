/**
 * What this hub does with a page that a node read (node-processing.ts): index it in a collection, compare it with the
 * version seen before, and run the language model on it. Those need the hub's storage or keys, so the hub takes them out
 * of the request before a node gets it, and does them on the whole page the node sends back.
 */
import { sha256HexString } from './ingest';
import { extractJsonWithOptionalLlm, resolveLlmConfig, type ResolvedLlmConfig, summarizeMarkdownWithOptionalLlm } from './llm';
import { computeMarkdownChanges } from './map-crawl';
import { sanitizeRecordUrlsDeep } from './scrape';
import { D1FtsSearchIndex, resolveUserCollectionId } from './search-index';
import {
  hasAnyCallerHeader,
  type OptionalStorageBindings,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
} from './storage';

/** The whole page a scrape read: after redaction, before the query and maxChars. */
export interface NodePage {
  title?: string;
  markdown: string;
}

/** The parts of a scrape request that the hub does itself. */
export interface HubPart {
  collectionId?: string;
  changes?: { tag?: string; asFormat: boolean };
  llm?: { config: ResolvedLlmConfig; summary: boolean; json?: { prompt?: string; schema?: Record<string, unknown> } };
}

const NOT_A_PAGE = new Set(['soft_404', 'login_wall', 'temporarily_unavailable']);

function formatName(f: unknown): unknown {
  return typeof f === 'string' ? f : (f as { type?: unknown } | null)?.type;
}

/**
 * Splits a scrape request into what a node answers and what the hub adds to that answer. `part` is null when the node's
 * answer is complete. A collection the caller may not write to is an error.
 */
export function splitScrapePayload(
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
  page: NodePage | undefined;
  env: OptionalStorageBindings;
  userId: string;
  isPrivate: boolean;
  now?: number;
}): Promise<void> {
  const { part, payload, body, page, env, isPrivate, now = Date.now() } = params;
  if (body.ok !== true) return;
  const askedForText = Array.isArray(payload.formats) && payload.formats.includes('text');
  if (part.changes && !askedForText) delete body.text;
  if (!page) {
    addWarning(body, 'The page was too large to index, compare with its previous version or send to the language model.');
    return;
  }
  const url = typeof body.url === 'string' ? body.url : String(payload.url);
  const userId = sanitizeStorageUserId(params.userId);
  const kept = payload.ephemeral !== true;

  if (part.changes) {
    const comparable = kept && !hasAnyCallerHeader(payload.headers);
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
        body.json = sanitizeRecordUrlsDeep(out.data);
        body.jsonExtractionMode = 'llm';
        // The node's note that its own extraction missed some fields no longer applies.
        if (Array.isArray(body.warnings)) {
          body.warnings = body.warnings.filter((w) => !String(w).startsWith('Keyless heuristic schema extraction'));
          if ((body.warnings as unknown[]).length === 0) delete body.warnings;
        }
      }
    }
  }

  if (part.collectionId && env.SEARCH && kept && page.markdown.trim() && !NOT_A_PAGE.has(String(body.contentState))) {
    const owner = isPrivate ? `${userId}:` : '';
    try {
      await new D1FtsSearchIndex(env.SEARCH).replacePageChunks({
        collectionId: part.collectionId,
        documentId: `${isPrivate ? 'pdoc' : 'doc'}_${(await sha256HexString(owner + page.markdown)).slice(0, 32)}`,
        pageId: `pg_${(await sha256HexString(owner + url)).slice(0, 32)}`,
        url,
        title: page.title || url,
        markdown: page.markdown,
        fetchedAt: now,
      });
    } catch (err) {
      console.warn(JSON.stringify({ msg: 'edgefetch.node_page_not_indexed', error: err instanceof Error ? err.message : String(err) }));
      addWarning(body, 'The page could not be added to the collection.');
    }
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
  const urlSha = await sha256HexString(page.url);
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
