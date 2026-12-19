/**
 * What this hub does with a page that a node read (node-processing.ts): index it in a collection, compare it with the
 * version seen before, and run the language model on it. Those need the hub's storage or keys, so the hub takes them out
 * of the request before a node gets it, and does them on the whole page the node sends back.
 */
import { sha256Hex } from './bytes';
import { sendsHeaders } from './caller-input';
import { extractJsonWithOptionalLlm, resolveLlmConfig, type ResolvedLlmConfig, summarizeMarkdownWithOptionalLlm } from './llm';
import type { NodePage } from './node-relay';
import { D1FtsSearchIndex } from './search-index';
import {
  type OptionalStorageBindings,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
} from './storage';
import { callCoreWasm, callCoreWasmRaw, MAX_WASM_INPUT_BYTES } from './wasm-bridge';

/** The parts of a scrape or extract that the hub does itself. */
export interface HubPart {
  collectionId?: string;
  changes?: { keepsText: boolean };
  llm?: { config: ResolvedLlmConfig; summary: boolean; json?: { prompt?: string; schema?: Record<string, unknown> } };
}

/** What Go makes of a caller's request (`internal/noderequest`). */
export interface NodeRequestPlan {
  refusal: { status: number; body: Record<string, unknown> } | null;
  forNode: Record<string, unknown>;
  private: boolean;
  site: string;
  keepsSession: boolean;
  needsBrowser: boolean;
  takesCached: boolean;
}

/** Whether an answer with this content state is the page itself. A login wall, for one, is not indexed. */
export const isPage = (state: string | undefined): boolean =>
  !state || callCoreWasm<{ isPage: boolean }>('page_indexable', { state }).isPage;

/**
 * Splits a request into what a node answers and what the hub adds to that answer. `part` is null when the node's answer is
 * complete.
 */
export function splitPayload(
  payload: Record<string, unknown>,
  caller: { env: OptionalStorageBindings; path: string; userId: string; selfHost?: string | undefined },
): { plan: NodeRequestPlan; part: HubPart | null } {
  const { path, userId, selfHost } = caller;
  const { collectionId, changes, summary, json, ...plan } = callCoreWasm<
    NodeRequestPlan & Pick<HubPart, 'collectionId' | 'changes'> & { summary: boolean; json?: { prompt?: string; schema?: Record<string, unknown> } }
  >('node_request', { payload, caller: { path, userId, selfHost } });
  const part: HubPart = { ...(collectionId ? { collectionId } : {}), ...(changes ? { changes } : {}) };
  if (summary || json) {
    const resolved = resolveLlmConfig({ env: caller.env, requestLlm: payload.llm, ...(selfHost ? { selfHost } : {}) });
    if (resolved.ok && resolved.config) part.llm = { config: resolved.config, summary, ...(json ? { json } : {}) };
  }
  return { plan, part: part.collectionId || part.changes || part.llm ? part : null };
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
  if (part.changes && !part.changes.keepsText) delete body.text;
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
    const previous = comparable ? await swapLastVersion(env.ARTIFACTS, { url, userId, isPrivate, markdown: page.markdown }) : null;
    const compared = compareVersions(part.changes, previous, page.markdown);
    Object.assign(body, compared.fields);
    if (compared.isCut) addWarning(body, 'Only the start of the page was compared with its previous version.');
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
        body.json = callCoreWasm<{ value: unknown }>('encode_urls', { value: out.data }).value;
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
  if (!page.markdown.trim() || !isPage(page.contentState)) return;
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

const MAX_COMPARED_BYTES = MAX_WASM_INPUT_BYTES / 2;

/** The comparison of two versions of a page, as fields of the answer (Go `internal/pagechange`). Both go in one call. */
function compareVersions(
  tracking: NonNullable<HubPart['changes']>,
  previous: string | null,
  next: string,
): { fields: Record<string, unknown>; isCut: boolean } {
  const before = utf8Start(previous ?? '', MAX_COMPARED_BYTES);
  const after = utf8Start(next, MAX_COMPARED_BYTES);
  const both = new Uint8Array(before.bytes.byteLength + after.bytes.byteLength);
  both.set(before.bytes);
  both.set(after.bytes, before.bytes.byteLength);
  const { fields } = callCoreWasmRaw<{ fields: Record<string, unknown> }>(
    'page_changes', { tracking, hasPrevious: previous !== null, previousBytes: before.bytes.byteLength }, both,
  );
  return { fields, isCut: before.isCut || after.isCut };
}

function utf8Start(text: string, maxBytes: number): { bytes: Uint8Array; isCut: boolean } {
  if (text.length * 3 <= maxBytes) return { bytes: new TextEncoder().encode(text), isCut: false };
  const buffer = new Uint8Array(maxBytes);
  const { read, written } = new TextEncoder().encodeInto(text, buffer);
  return { bytes: buffer.subarray(0, written), isCut: read < text.length };
}
