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
  stickyHost?: string;
  keepsSession: boolean;
  needsBrowser: boolean;
  browserIfProblem?: string;
  takesCached: boolean;
  readsPages: boolean;
  pageUrls?: unknown[];
  principal?: string;
  allowsSearch: boolean;
  needsRobotsBypass: boolean;
  largeFilesMaxBytes?: number;
  largeFilesOf?: string;
  privateScreenshots: boolean;
  privateFetches: boolean;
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
  caller: { env: OptionalStorageBindings; path: string; userId: string; selfHost?: string | undefined; principal?: string | undefined; hasBucket?: boolean },
): { plan: NodeRequestPlan; part: HubPart | null } {
  const { path, userId, selfHost, principal, hasBucket } = caller;
  const { collectionId, changes, summary, json, ...plan } = callCoreWasm<
    NodeRequestPlan & Pick<HubPart, 'collectionId' | 'changes'> & { summary: boolean; json?: { prompt?: string; schema?: Record<string, unknown> } }
  >('node_request', { payload, caller: { path, userId, selfHost, principal, hasBucket } });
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
  const rawUrl = typeof body.url === 'string' && body.url ? body.url : String(payload.url);
  const urlSha256 = part.changes && env.ARTIFACTS ? await sha256Hex(rawUrl) : '';
  const plan = callCoreWasm<{
    active: boolean;
    deleteText: boolean;
    url: string;
    shouldIndex: boolean;
    indexOwner: string;
    tooLargeWarning?: string;
    comparable: boolean;
    lastVersionKey?: string;
    cutComparisonWarning: string;
    summaryMaxChars: number;
  }>('node_page_plan', {
    bodyOk: body.ok === true,
    hasChanges: Boolean(part.changes),
    keepsText: Boolean(part.changes?.keepsText),
    bodyUrl: typeof body.url === 'string' ? body.url : '',
    payloadUrl: String(payload.url),
    userId: params.userId,
    isPrivate,
    hasCollectionId: Boolean(part.collectionId),
    hasSearch: Boolean(env.SEARCH),
    ephemeral: payload.ephemeral === true,
    hasUrlsArray: Array.isArray(payload.urls),
    hasResultsArray: Array.isArray(body.results),
    resultsCount: Array.isArray(body.results) ? (typeof body.succeeded === 'number' ? body.succeeded : body.results.length) : 0,
    pagesCount: pages.length,
    hasFirstPage: Boolean(pages[0]),
    sendsHeaders: sendsHeaders(payload),
    hasBucket: Boolean(env.ARTIFACTS),
    urlSha256,
    pipelineVersion: SCRAPE_PIPELINE_VERSION,
  });
  if (!plan.active) return;
  if (plan.deleteText) delete body.text;
  if (part.collectionId) {
    body.collectionId = part.collectionId;
    if (plan.shouldIndex) {
      for (const page of pages) await indexPage(env.SEARCH!, { collectionId: part.collectionId, page, owner: plan.indexOwner, now, body });
    }
  }
  if (plan.tooLargeWarning) addWarning(body, plan.tooLargeWarning);
  const page = pages[0];
  if (!page) return;

  if (part.changes) {
    const previous = plan.comparable && plan.lastVersionKey ? await swapLastVersion(env.ARTIFACTS, plan.lastVersionKey, page.markdown) : null;
    const compared = compareVersions(part.changes, previous, page.markdown);
    Object.assign(body, compared.fields);
    if (compared.isCut) addWarning(body, plan.cutComparisonWarning);
  }

  if (part.llm) {
    const { config, summary, json } = part.llm;
    const title = page.title ? { title: page.title } : {};
    if (summary) {
      const out = await summarizeMarkdownWithOptionalLlm({ markdown: page.markdown.slice(0, plan.summaryMaxChars), ...title, llmConfig: config });
      if (out.viaLlm) body.summary = out.summary;
    }
    if (json) {
      const heuristic = body.json && typeof body.json === 'object' && !Array.isArray(body.json) ? (body.json as Record<string, unknown>) : {};
      const out = await extractJsonWithOptionalLlm({ markdown: page.markdown, ...title, url: plan.url, ...json, heuristicFallback: heuristic, llmConfig: config });
      if (out.viaLlm) {
        const finished = callCoreWasm<{ json: unknown; jsonExtractionMode: string; warnings?: unknown[]; deleteWarnings: boolean }>(
          'node_page_llm_json',
          { data: out.data, warnings: Array.isArray(body.warnings) ? body.warnings : [], hasWarnings: Array.isArray(body.warnings) },
        );
        body.json = finished.json;
        body.jsonExtractionMode = finished.jsonExtractionMode;
        if (finished.deleteWarnings) delete body.warnings;
        else if (finished.warnings) body.warnings = finished.warnings;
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
  const check = callCoreWasm<{ indexable: boolean; scope: string; failedWarning: string }>('node_page_index_check', {
    hasMarkdown: page.markdown.trim().length > 0,
    contentState: page.contentState ?? '',
    owner,
  });
  if (!check.indexable) return;
  try {
    const ids = callCoreWasm<{ documentId: string; pageId: string; title: string }>('node_page_index_ids', {
      owner,
      url: page.url,
      title: page.title ?? '',
      markdownSha256: await sha256Hex(check.scope + page.markdown),
      urlSha256: await sha256Hex(check.scope + page.url),
    });
    const indexed = await new D1FtsSearchIndex(db).replacePageChunks({
      collectionId,
      documentId: ids.documentId,
      pageId: ids.pageId,
      url: page.url,
      title: ids.title,
      markdown: page.markdown,
      fetchedAt: now,
    });
    if (indexed.status === 'capacity_reached') {
      console.warn(JSON.stringify({ msg: 'edgefetch.node_page_capacity_reached', collectionId, error: indexed.error }));
      if (body) addWarning(body, 'search_capacity_reached: collection search index is full and this page was not indexed.');
    }
  } catch (err) {
    console.warn(JSON.stringify({ msg: 'edgefetch.node_page_not_indexed', error: err instanceof Error ? err.message : String(err) }));
    if (body) addWarning(body, check.failedWarning);
  }
}

function addWarning(body: Record<string, unknown>, text: string): void {
  body.warnings = [...(Array.isArray(body.warnings) ? body.warnings : []), text];
}

/** Returns the version of the page kept by the last comparison, and keeps this one in its place. */
async function swapLastVersion(bucket: R2Bucket | undefined, key: string, markdown: string): Promise<string | null> {
  if (!bucket) return null;
  const previous = await bucket
    .get(key)
    .then((o) => (o ? o.text() : null))
    .catch(() => null);
  if (previous !== markdown) {
    await bucket.put(key, markdown, { httpMetadata: { contentType: 'text/markdown; charset=utf-8' } }).catch(() => undefined);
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
