/**
 * Firecrawl v2 (`/v2/*` and `/compat/firecrawl/v2/*`) and Tavily (`/compat/tavily/*`) as their SDKs expect them, so that
 * `new Firecrawl({ apiUrl: "https://<hub>" })` works unchanged.
 */

import { MAX_CALL_UTF8_BYTES } from './agent-hub';
import { cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from './agent-runner';
import { isValidSecretMatch } from './auth';
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from './batch-scrape';
import {
  countExtractPayloadUrls,
  MAX_CONCURRENT_EXTRACT_URLS_PER_USER,
  MAX_CONCURRENT_EXTRACTS_PER_USER,
  MAX_CONCURRENT_MAPS_PER_USER,
  tryAcquireUserExtractSlots,
  tryAcquireUserMapSlot,
} from './caller-limits';
import { cancelCrawlJob, createCrawlJob, getCrawlJobStatus, previewCrawlParams, startCrawl } from './crawl-job';
import type { GitHubAuthEnv } from './github-auth';
import type { LlmEnvBindings } from './llm';
import type { McpVaultStore } from './mcp-vault';
import type { AskNode } from './node-processing';
import { authorizeMcpRequest, type OAuthStore } from './oauth';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { readBodyTextCapped, safeDecodeURIComponent } from './safe-input';
import { resolveUserCollectionId } from './search-index';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
  type OptionalStorageBindings,
} from './storage';
import { executeSearchCall, type SearchBindings } from './web-search';

type Json = Record<string, unknown>;

interface CompatParams {
  request: Request;
  url: URL;
  env: OptionalStorageBindings &
    SearchBindings &
    LlmEnvBindings &
    GitHubAuthEnv & {
      MCP_TOKEN?: string;
      WEBHOOK_SECRET?: string;
      VAULT_MASTER_KEY?: string;
      SAFE_PUBLIC_FETCH?: typeof fetch;
      SAFE_FETCH?: typeof fetch;
    };
  oauthStore: OAuthStore;
  vaultStore?: McpVaultStore;
  askNode: AskNode;
  waitUntil?: (p: Promise<unknown>) => void;
  tracer?: RequestTracer | TraceContext;
  preReadBody?: { ok: true; text: string; byteLength: number } | { ok: false; error: 'too_large' | 'read_error' };
}

interface Caller {
  userId: string | undefined;
  principal: string;
  /** Not the owner of the hub: every reply is for this caller alone. */
  isMember: boolean;
  body: Json;
}

interface CompatCall extends Omit<CompatParams, 'tracer'>, Caller {
  tracer: RequestTracer | null;
  /** The request asks for a private result, or comes from a member. */
  isPrivate: boolean;
  /** `/v2` or `/compat/firecrawl/v2`, for the addresses in replies. */
  prefix: string;
  /** The decoded ID in the path. */
  id: string;
}

interface CompatRoute {
  method: 'GET' | 'POST' | 'DELETE';
  path: RegExp;
  /** Where session cookies are refused. Routes that only check the header pass the body to a route that checks it. */
  cookies?: 'header' | 'header and body';
  run: (c: CompatCall) => Promise<Response>;
}

const noStore = (isPrivate: boolean) => ({ 'cache-control': isPrivate ? 'private, no-store' : 'no-store' });
const isMarkedPrivate = (body: unknown) => (body as { visibility?: string }).visibility === 'private';
const retryAfter = (out: { retryAfter?: string }): Record<string, string> => (out.retryAfter ? { 'retry-after': out.retryAfter } : {});
const retrySoon = (status: number): Record<string, string> => (status === 429 ? { 'retry-after': '2' } : {});

function reply(body: object, isPrivate: boolean, status = 200, headers: Record<string, string> = {}): Response {
  return Response.json(
    { ...body, ...(isPrivate ? { visibility: 'private' } : {}) },
    { status, headers: { ...noStore(isPrivate), ...headers } },
  );
}

const fail = (error: string, isPrivate: boolean, status: number) => reply({ success: false, error }, isPrivate, status);

// ── Firecrawl v2 ──

async function scrape(c: CompatCall): Promise<Response> {
  const maxAgeMs = typeof c.body.maxAge === 'number' ? c.body.maxAge : c.body.maxAgeMs;
  const out = await c.askNode({
    path: '/v1/scrape',
    payload: { ...c.body, maxAgeMs },
    userId: c.userId,
    source: 'compat:firecrawl:scrape',
  });
  const body = out.status === 200 ? { success: true, data: out.body } : { success: false, ...out.body };
  return Response.json(body, {
    status: out.status,
    headers: { ...noStore(c.isPrivate || isMarkedPrivate(out.body)), ...retryAfter(out) },
  });
}

async function map(c: CompatCall): Promise<Response> {
  return withMapSlot(c, async () => {
    const out = await c.askNode({ path: '/v1/map', payload: c.body, source: 'compat:firecrawl:map', userId: c.userId });
    const body = out.status === 200 ? { success: true, links: out.body.links, entries: out.body.entries } : { success: false, ...out.body };
    return reply(body, c.isPrivate, out.status);
  });
}

async function withMapSlot(c: CompatCall, run: () => Promise<Response>): Promise<Response> {
  const release = tryAcquireUserMapSlot(c.userId);
  return withSlot(c, release, `Per-user concurrent map limit (${MAX_CONCURRENT_MAPS_PER_USER}) exceeded.`, run);
}

async function withExtractSlots(c: CompatCall, run: () => Promise<Response>): Promise<Response> {
  const { urls } = c.body;
  const isValid = Array.isArray(urls) && urls.length > 0 && urls.length <= 20;
  const release = isValid ? tryAcquireUserExtractSlots(c.userId, countExtractPayloadUrls(c.body)) : () => undefined;
  const limits = `${MAX_CONCURRENT_EXTRACTS_PER_USER} requests / ${MAX_CONCURRENT_EXTRACT_URLS_PER_USER} URLs`;
  return withSlot(c, release, `Per-user concurrent extract limit (${limits}) exceeded.`, run);
}

async function withSlot(
  c: CompatCall,
  release: (() => void) | null,
  message: string,
  run: () => Promise<Response>,
): Promise<Response> {
  if (!release) return reply({ ok: false, success: false, error: 'user_quota_exceeded', message }, c.isPrivate, 429, retrySoon(429));
  try {
    return await run();
  } finally {
    release();
  }
}

async function previewCrawl(c: CompatCall): Promise<Response> {
  const preview = previewCrawlParams(c.body, c.url.hostname);
  return reply(preview.body, c.isPrivate, preview.status);
}

async function crawl(c: CompatCall): Promise<Response> {
  const { env, askNode, isPrivate, userId, waitUntil } = c;
  const selfHost = c.url.hostname;
  const payload: Json = { ...c.body };
  if (typeof payload.collectionId === 'string' && payload.collectionId.trim()) {
    const scoped = resolveUserCollectionId(payload.collectionId, userId, isPrivate ? 'private' : 'public');
    if (!scoped.ok) return fail(scoped.error, isPrivate, scoped.status);
    payload.collectionId = scoped.scopedId;
  }
  if (isPrivate) payload.visibility = 'private';
  const created = await createCrawlJob({ payload, metaDb: env.META, selfHost, userId });
  if (!created.ok) {
    const { error, message, status } = created;
    return reply({ success: false, error, message }, isPrivate, status, retrySoon(status));
  }
  await startCrawl({ crawl: created, userId, env, askNode, selfHost, sync: c.body.sync === true, waitUntil });
  const { crawlId } = created;
  return reply({ success: true, id: crawlId, url: `${c.url.origin}${c.prefix}/crawl/${crawlId}` }, isPrivate);
}

async function crawlStatus(c: CompatCall): Promise<Response> {
  const number = (name: string, fallback: number) => {
    const n = Number(c.url.searchParams.get(name) ?? fallback);
    return Number.isFinite(n) ? n : fallback;
  };
  const st = await getCrawlJobStatus({
    crawlId: c.id,
    metaDb: c.env.META,
    bucket: c.env.ARTIFACTS,
    offset: number('offset', 0),
    limit: number('limit', 25),
    userId: c.userId,
  });
  if (!st.ok) return fail(st.error, c.isMember, st.status);
  return reply({ success: true, ...st.crawl }, c.isMember || isMarkedPrivate(st.crawl));
}

async function cancelCrawl(c: CompatCall): Promise<Response> {
  const del = await cancelCrawlJob(c.id, c.env.META, c.userId);
  return reply({ success: del.ok, status: 'cancelled' }, c.isMember || isMarkedPrivate(del), del.status);
}

async function batchScrape(c: CompatCall): Promise<Response> {
  const out = await startOrExecuteBatchScrape({
    payload: c.body,
    selfHost: c.url.hostname,
    userId: c.userId,
    executeScrape: async (payload) => {
      const res = await c.askNode({ path: '/v1/scrape', payload, userId: c.userId, source: 'compat:firecrawl:batch-scrape' });
      return { status: res.status, body: res.body, ...(res.retryAfter ? { retryAfter: res.retryAfter } : {}) };
    },
    ...(c.waitUntil ? { waitUntil: c.waitUntil } : {}),
    ...(c.tracer ? { tracer: c.tracer } : {}),
  });
  if (!out.ok) {
    return reply({ success: false, error: out.error, message: out.message }, c.isPrivate, out.status, retrySoon(out.status));
  }
  const { id, status, total, completed, data } = out.job;
  const url = `${c.url.origin}${c.prefix}/batch/scrape/${id}`;
  return reply({ success: true, id, url, ...(c.body.sync === true ? { status, total, completed, data } : {}) }, c.isPrivate);
}

async function batchStatus(c: CompatCall): Promise<Response> {
  const job = getBatchScrapeStatus(c.id, c.userId);
  if (!job) return fail('batch_not_found', c.isMember, 404);
  const { status, total, completed, data, errors } = job;
  const expiresAt = new Date(job.expiresAt).toISOString();
  const body = { success: true, status, total, completed, creditsUsed: 0, expiresAt, data, ...(errors.length > 0 ? { errors } : {}) };
  return reply(body, c.isMember || isMarkedPrivate(job));
}

async function cancelBatch(c: CompatCall): Promise<Response> {
  const job = getBatchScrapeStatus(c.id, c.userId);
  const ok = cancelBatchScrape(c.id, c.userId);
  const message = ok ? 'Batch scrape job cancelled' : 'Batch not found';
  return reply({ success: ok, message }, c.isMember || job?.visibility === 'private', ok ? 200 : 404);
}

async function search(c: CompatCall): Promise<Response> {
  const out = await runSearch(c, 'compat:firecrawl:search');
  const body = out.status === 200 ? { success: true, data: out.body.results, ...out.body } : { success: false, ...out.body };
  return reply(body, c.isPrivate || isMarkedPrivate(out.body), out.status);
}

function runSearch(c: CompatCall, source: string) {
  return executeSearchCall({
    payload: c.body,
    env: c.env,
    askNode: c.askNode,
    userId: c.userId,
    source,
    defaultMode: 'rrf',
    ...(c.tracer ? { tracer: c.tracer } : {}),
  });
}

async function extract(c: CompatCall): Promise<Response> {
  return withExtractSlots(c, async () => {
    const { query, prompt } = c.body;
    const payload = typeof query !== 'string' && typeof prompt === 'string' ? { ...c.body, query: prompt } : c.body;
    const out = await c.askNode({ path: '/v1/extract', payload, userId: c.userId, source: 'compat:firecrawl:extract' });
    const body = out.status === 200 ? { success: true, data: out.body, ...out.body } : { success: false, ...out.body };
    return reply(body, c.isPrivate || isMarkedPrivate(out.body), out.status, retryAfter(out));
  });
}

async function agent(c: CompatCall): Promise<Response> {
  const { body } = c;
  const wantSseStream = (c.request.headers.get('accept') ?? '').toLowerCase().includes('text/event-stream');
  // Firecrawl runs an agent in the background unless the call says otherwise.
  const inBackground =
    body.async === undefined && body.sync !== true && body.stream !== true && !wantSseStream && body.zeroDataRetention !== true;
  const out = await startOrExecuteAgentCall({
    payload: inBackground ? { ...body, async: true } : body,
    env: c.env,
    askNode: c.askNode,
    selfHost: c.url.hostname,
    principal: c.principal,
    userId: c.userId,
    ...(c.vaultStore ? { vaultStore: c.vaultStore } : {}),
    wantSseStream,
    ...(c.waitUntil ? { waitUntil: c.waitUntil } : {}),
    ...(c.tracer ? { tracer: c.tracer } : {}),
  });
  if (out.kind === 'sse') return out.response;
  return reply(out.body, c.isPrivate || isMarkedPrivate(out.body), out.status, retrySoon(out.status));
}

async function agentStatus(c: CompatCall): Promise<Response> {
  const run = await loadAgentRun(c.id, c.env.META, c.userId);
  if (!run) return fail('agent_not_found', c.isMember, 404);
  return reply(formatPublicAgentResponse(run, false), c.isMember || isMarkedPrivate(run));
}

async function agentTrace(c: CompatCall): Promise<Response> {
  const run = await loadAgentRun(c.id, c.env.META, c.userId);
  if (!run) return fail('agent_not_found', c.isMember, 404);
  const { id, threadId, status, trace } = run;
  const body = { success: true, id, threadId, status, count: trace.length, spans: trace, trace, events: trace };
  return reply(body, c.isMember || isMarkedPrivate(run));
}

async function cancelAgent(c: CompatCall): Promise<Response> {
  const cancelled = await cancelAgentRun(c.id, c.env.META, c.userId);
  return reply({ success: cancelled.ok }, c.isMember || isMarkedPrivate(cancelled), cancelled.status);
}

// ── Tavily ──

async function tavilySearch(c: CompatCall): Promise<Response> {
  const out = await runSearch(c, 'compat:tavily:search');
  return reply(out.body, c.isPrivate || isMarkedPrivate(out.body), out.status);
}

async function tavilyExtract(c: CompatCall): Promise<Response> {
  return withExtractSlots(c, async () => {
    const out = await c.askNode({ path: '/v1/extract', payload: c.body, userId: c.userId, source: 'compat:tavily:extract' });
    const body = out.status === 200 ? { results: out.body.results, failed_results: out.body.failedResults } : out.body;
    return reply(body, c.isPrivate || isMarkedPrivate(out.body), out.status, retryAfter(out));
  });
}

async function tavilyMap(c: CompatCall): Promise<Response> {
  return withMapSlot(c, async () => {
    const out = await c.askNode({ path: '/v1/map', payload: c.body, source: 'compat:tavily:map', userId: c.userId });
    const body = out.status === 200 ? { base_url: out.body.url, results: out.body.links } : out.body;
    return reply(body, c.isPrivate, out.status);
  });
}

const FIRECRAWL_ROUTES: CompatRoute[] = [
  { method: 'POST', path: /^\/scrape$/, cookies: 'header', run: scrape },
  { method: 'POST', path: /^\/map$/, cookies: 'header and body', run: map },
  { method: 'POST', path: /^\/crawl\/params-preview$/, run: previewCrawl },
  { method: 'POST', path: /^\/crawl$/, cookies: 'header and body', run: crawl },
  { method: 'GET', path: /^\/crawl\/(?!params-preview$)([^/]+)$/, run: crawlStatus },
  { method: 'DELETE', path: /^\/crawl\/(?!params-preview$)([^/]+)$/, run: cancelCrawl },
  { method: 'POST', path: /^\/batch\/scrape$/, cookies: 'header and body', run: batchScrape },
  { method: 'GET', path: /^\/batch\/scrape\/([^/]+)$/, run: batchStatus },
  { method: 'DELETE', path: /^\/batch\/scrape\/([^/]+)$/, run: cancelBatch },
  { method: 'POST', path: /^\/search$/, cookies: 'header and body', run: search },
  { method: 'POST', path: /^\/extract$/, cookies: 'header', run: extract },
  { method: 'POST', path: /^\/agent$/, cookies: 'header and body', run: agent },
  { method: 'GET', path: /^\/agent\/([^/]+)$/, run: agentStatus },
  { method: 'DELETE', path: /^\/agent\/([^/]+)$/, run: cancelAgent },
  { method: 'GET', path: /^\/agent\/([^/]+)\/trace$/, run: agentTrace },
];

const TAVILY_ROUTES: CompatRoute[] = [
  { method: 'POST', path: /^\/search$/, cookies: 'header and body', run: tavilySearch },
  { method: 'POST', path: /^\/extract$/, cookies: 'header', run: tavilyExtract },
  { method: 'POST', path: /^\/map$/, cookies: 'header and body', run: tavilyMap },
];

const SURFACES = [
  { prefix: '/v2', routes: FIRECRAWL_ROUTES },
  { prefix: '/compat/firecrawl/v2', routes: FIRECRAWL_ROUTES },
  { prefix: '/compat/tavily', routes: TAVILY_ROUTES },
];

export async function handleCompatRoutes(params: CompatParams): Promise<Response | null> {
  const surface = SURFACES.find(({ prefix }) => params.url.pathname.startsWith(`${prefix}/`));
  if (!surface) return null;
  const tracer = getActiveRequestTracer(params.tracer);
  const run = async () => {
    const caller = await identifyCaller(params, surface.routes === TAVILY_ROUTES);
    if (caller instanceof Response) return caller;
    return dispatch({ ...params, ...caller, tracer, prefix: surface.prefix }, surface.routes);
  };
  return tracer ? tracer.run(run) : run();
}

async function dispatch(c: Omit<CompatCall, 'isPrivate' | 'id'>, routes: CompatRoute[]): Promise<Response> {
  const path = c.url.pathname.slice(c.prefix.length);
  for (const route of routes) {
    const match = c.request.method === route.method ? route.path.exec(path) : null;
    if (!match) continue;
    const id = safeDecodeURIComponent(match[1] ?? '');
    if (id === null) return fail('bad_request', c.isMember, 400);
    const isPrivate = isPrivateRequestPayload(c.body, c.userId);
    const hasCookies =
      (route.cookies && hasInboundHttpCookieHeader(c.request)) ||
      (route.cookies === 'header and body' && findCallerCookieRejection(c.body).rejected);
    if (hasCookies) return reply({ success: false, ...buildSessionCookieRejectedBody(isPrivate) }, isPrivate, 400);
    return route.run({ ...c, isPrivate, id });
  }
  return fail('not_found', c.isMember, 404);
}

/** Who calls, and the body of the call. The body is read only after the headers are found good. */
async function identifyCaller(params: CompatParams, isTavily: boolean): Promise<Caller | Response> {
  const { request, url, env } = params;
  const auth = await authorizeMcpRequest({
    request,
    origin: url.origin,
    ownerSecret: env.CALLER_TOKEN,
    mcpToken: env.MCP_TOKEN,
    store: params.oauthStore,
  });
  const isMember = auth.ok && sanitizeStorageUserId(auth.userId) !== 'owner';
  const mayFetch = auth.ok && auth.scopes.includes('crawl:fetch');
  const isShortOfScope = auth.ok || auth.error === 'insufficient_scope';
  const refusal = () => (isShortOfScope ? fail('insufficient_scope', isMember, 403) : fail('unauthorized', false, 401));

  // Tavily SDKs send their key in the body. A caller key in the header that lacks the scope is refused all the same.
  const mayHaveKeyInBody = isTavily && (auth.ok || (!isShortOfScope && request.method === 'POST'));
  if (!mayFetch && !mayHaveKeyInBody) {
    void request.body?.cancel().catch(() => undefined);
    return refusal();
  }

  let body: Json = {};
  if (request.method === 'POST') {
    const capped = params.preReadBody ?? (await readBodyTextCapped(request, mayFetch ? MAX_CALL_UTF8_BYTES : 64 * 1024));
    if (!capped.ok && capped.error === 'too_large') return fail('too_large', isMember, 413);
    const parsed = capped.ok ? parseObject(capped.text) : null;
    if (!parsed) return fail('bad_json', isMember, 400);
    body = parsed;
  }
  const key = isTavily && typeof body.api_key === 'string' ? body.api_key.trim() : '';
  if (!mayFetch && !(key && isValidSecretMatch(key, env.CALLER_TOKEN, env.MCP_TOKEN))) return refusal();
  return { userId: auth.ok ? auth.userId : 'owner', principal: auth.ok ? auth.principal : 'compat', isMember, body };
}

function parseObject(text: string): Json | null {
  try {
    const parsed: unknown = JSON.parse(text);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as Json) : null;
  } catch {
    return null;
  }
}
