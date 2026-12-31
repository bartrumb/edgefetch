/**
 * Web search (`POST /v1/search` and the MCP tool `search`). A search is a Go state machine, `websearch.Search`, stepped
 * through WASM (`search_step`). It picks the sources, the order and the pace, and writes the reply. This file makes the
 * calls it asks for and reports how each one ended. The self-hosted hub runs the same machine.
 */
import { bytesToBase64, sha256Hex } from './bytes';
import { cookiesRefused, isPrivateRequestPayload } from './caller-input';
import { detectPromptInjection } from './markdown-checks';
import type { AskNode, NodeCall } from './node-processing';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { cacheSearchPhotos, type PhotoDispatchFn } from './photo-cache';
import { resolveOperatorUserAgent } from './keyed-fetch';
import { D1FtsSearchIndex } from './search-index';
import {
  forgetMonthSpendForTests,
  type ProviderSpend,
  readCachedList,
  readMonthSpend,
  searchMonthCaps,
  type SearchSummary,
  writeCachedList,
  writeSearchTelemetry,
} from './search-store';
import type { OptionalStorageBindings } from './storage';
import { callCoreWasm, resetWasmReactor, WasmInputBudgetExceededError } from './wasm-bridge';

type Json = Record<string, unknown>;

export interface SearchBindings extends OptionalStorageBindings {
  SERPER_API_KEY?: string;
  BRAVE_API_KEY?: string;
  TAVILY_API_KEY?: string;
  SEARXNG_URL?: string;
  SEARCH_DISABLE_BRAVE?: string;
  /** `waterfall` overrides callers' `defaultMode: 'rrf'` (Serper-first everywhere). */
  SEARCH_DEFAULT_MODE?: string;
  CLOUDFLARE_ACCOUNT_ID?: string;
  /** API token with Account > Workers AI > Read and Account > AI Gateway > Read (REST path). */
  CLOUDFLARE_WEBSEARCH_API_TOKEN?: string;
  CLOUDFLARE_AI_GATEWAY_ID?: string;
  /** `ceramic` (default) | `exa` | `linkup`. */
  CLOUDFLARE_WEBSEARCH_PROVIDER?: string;
  CLOUDFLARE_WEBSEARCH_BYOK_ALIAS?: string;
  /** Ceramic.ai Search API key (direct; https://api.ceramic.ai/search). */
  CERAMIC_API_KEY?: string;
  /** OpenRouter key; also enables search reranking when SEARCH_RERANK_MODEL is set or a caller passes `rerank`. */
  OPENROUTER_API_KEY?: string;
  /** OpenRouter rerank model applied to fused results by default (e.g. `cohere/rerank-5-fast`); unset = off. */
  SEARCH_RERANK_MODEL?: string;
}

/** Provider secrets the manifests may name; anything else is refused. */
const PROVIDER_SECRETS = ['SERPER_API_KEY', 'BRAVE_API_KEY', 'TAVILY_API_KEY', 'CERAMIC_API_KEY', 'CLOUDFLARE_WEBSEARCH_API_TOKEN'] as const;

interface ProviderCall {
  provider: string;
  method: string;
  url?: string;
  headers?: Record<string, string>;
  body?: string;
  secretEnv?: string;
  secretHeader?: string;
  secretPrefix?: string;
  timeoutMs: number;
  binding?: string;
  bindingBody?: Json;
}

/** websearch.SearchCall: one of its parts is set. */
interface Call {
  id: number;
  cache?: { provider: string; key: string; maxAgeMs: number };
  provider?: ProviderCall;
  collection?: { key: string; query: string; limit: number };
  node?: { path: NodeCall['path']; purpose: string; payload: Json; texts?: Record<string, string> };
  rerank?: { endpoint: string; body: string; timeoutMs: number };
}

interface SearchReply {
  status: number;
  via: string;
  body: Json;
}

interface SearchStep {
  state: Json;
  action: {
    calls?: Call[];
    waitMs?: number;
    store?: { key: string; items: unknown[]; ttlMs: number };
    storeFused?: { key: string; snapshot: unknown; ttlMs: number };
    reply?: SearchReply & {
      attributes?: Json;
      telemetry?: SearchSummary;
      query?: string;
      spend?: ProviderSpend[];
      operatorHint?: string;
    };
  };
}

interface SearchParams {
  payload: object;
  env: SearchBindings;
  /**
   * Reads sites for the search: the `site:`/include_domains map, the Wikipedia title guess and include_raw_content.
   * Leave it out for a token that holds crawl:read but not crawl:fetch. The search then answers from stored collections
   * and search providers only, and names the skipped options in `unhonoredOptions`.
   */
  askNode?: AskNode | undefined;
  /** Answers the provider requests in a test. They are then neither paced nor cached. */
  providerFetchFn?: typeof fetch;
  source?: string;
  userId?: string;
  tracer?: RequestTracer | TraceContext;
  /**
   * Strategy when the payload names no `mode`, `federate` or `providers`. Direct search surfaces pass `directSurface: true`
   * (or `defaultMode: 'rrf'`); Go chooses the default mode and honors `SEARCH_DEFAULT_MODE=waterfall`.
   */
  defaultMode?: 'waterfall' | 'rrf';
  directSurface?: boolean;
  /** When set, Go checks `crawl:fetch` before enabling live site fetches. */
  callerScopes?: readonly string[];
  /** Optional Hub hostname excluded from photo fetches. */
  selfHost?: string;
  /** Optional node dispatcher so production photo caching routes outbound image fetches through worker nodes. */
  dispatchFetch?: PhotoDispatchFn;
}

interface SearchHost extends SearchParams {
  source: string;
  userId: string;
  span: RequestTracer | null;
  /** The page texts for `include_raw_content`, by address. They stay here, because they can be large. */
  pages: Map<unknown, Json>;
}

/** Forgets how the providers did, and what they cost this month. */
export function resetSearchProviderPacingForTests(): void {
  resetWasmReactor();
  forgetMonthSpendForTests();
}

export async function executeSearchCall(params: SearchParams): Promise<SearchReply> {
  const { payload, source = 'search', userId = 'owner' } = params;
  const refused = cookiesRefused(payload);
  if (refused) return { status: 400, via: 'hub', body: refused };
  const tracer = getActiveRequestTracer(params.tracer);
  const host: SearchHost = { ...params, source, userId, span: tracer, pages: new Map() };
  try {
    return await (tracer ? tracer.run(() => search(host)) : search(host));
  } catch (err) {
    if (err instanceof WasmInputBudgetExceededError) {
      return { status: 413, via: 'hub', body: { ok: false, error: 'payload_too_large', message: err.message } };
    }
    throw err;
  }
}

const searchStep = (payload: Json) => callCoreWasm<SearchStep>('search_step', payload);

async function searchMixedSources(host: SearchHost, groups: string[]): Promise<SearchReply> {
  const startedAt = Date.now();
  const basePayload = { ...(host.payload as Json) };
  delete basePayload.sources;

  const groupReplies = await Promise.all(
    groups.map(async (group) => {
      const subPayload: Json = { ...basePayload };
      if (group === 'images') {
        subPayload.searchType = 'images';
        delete subPayload.topic;
      } else if (group === 'news') {
        subPayload.topic = 'news';
        subPayload.searchType = 'web';
      } else {
        subPayload.searchType = 'web';
        if (subPayload.topic === 'images' || subPayload.topic === 'news') delete subPayload.topic;
      }
      const reply = await searchSingle({ ...host, payload: subPayload, pages: new Map() });
      return { group, reply };
    }),
  );

  const okReplies = groupReplies.filter((g) => g.reply.status < 400);
  if (okReplies.length === 0) return groupReplies[0]!.reply;

  const via = [...new Set(okReplies.flatMap((g) => g.reply.via.split(',').map((s) => s.trim()).filter(Boolean)))].join(',');
  const firstBody = okReplies[0]!.reply.body;
  const query = typeof firstBody.query === 'string' ? firstBody.query : String(basePayload.query ?? '');
  const mode = typeof firstBody.mode === 'string' ? firstBody.mode : 'rrf';
  const cached = okReplies.every((g) => g.reply.body.cached === true);
  const costUsd = okReplies.reduce((sum, g) => sum + (typeof g.reply.body.costUsd === 'number' ? g.reply.body.costUsd : 0), 0);

  let web: unknown[] | undefined;
  let images: unknown[] | undefined;
  let news: unknown[] | undefined;
  for (const { group, reply } of groupReplies) {
    if (group === 'web') web = Array.isArray(reply.body.results) ? reply.body.results : [];
    if (group === 'images') {
      images = Array.isArray(reply.body.images)
        ? reply.body.images
        : Array.isArray(reply.body.results)
          ? reply.body.results
          : [];
    }
    if (group === 'news') news = Array.isArray(reply.body.results) ? reply.body.results : [];
  }
  const results = [...(web ?? []), ...(images ?? []), ...(news ?? [])];

  return {
    status: 200,
    via,
    body: {
      ok: true,
      query,
      mode,
      cached,
      results,
      ...(web ? { web } : {}),
      ...(images ? { images } : {}),
      ...(news ? { news } : {}),
      costUsd,
      durationMs: Date.now() - startedAt,
    },
  };
}

async function search(host: SearchHost): Promise<SearchReply> {
  const payload = host.payload as Json;
  if (Array.isArray(payload.sources) && payload.sources.length > 0) {
    const { groups } = callCoreWasm<{ groups: string[] }>('photo_inspect', {
      mode: 'groups',
      sources: payload.sources,
    });
    if (Array.isArray(groups) && groups.length >= 2) {
      return searchMixedSources(host, groups);
    }
  }
  return searchSingle(host);
}

async function searchSingle(host: SearchHost): Promise<SearchReply> {
  const { env } = host;
  const payload = host.payload as Json;
  const ephemeral = payload.ephemeral === true;
  let { state, action } = searchStep({ start: await searchInput(host) });
  const open = new Map<number, Promise<Json & { id: number }>>();
  while (!action.reply) {
    for (const call of action.calls ?? []) {
      const ended = perform(call, host).catch((e: unknown) => ({ failure: e instanceof Error ? `${e.name}: ${e.message}` : String(e) }));
      open.set(call.id, ended.then((event) => ({ ...event, id: call.id })));
    }
    let timer: ReturnType<typeof setTimeout> | undefined;
    const { waitMs } = action;
    const waited = waitMs ? [new Promise<{ id: number }>((r) => (timer = setTimeout(r, waitMs, { id: 0 })))] : [];
    const event = await Promise.race([...open.values(), ...waited]);
    clearTimeout(timer);
    open.delete(event.id);
    ({ state, action } = searchStep({ state, event: { ...event, nowMs: Date.now() } }));
    const { store, storeFused } = action;
    if (!ephemeral && store && env.META) await writeCachedList(env.META, await sha256Hex(store.key), store.items, Date.now(), store.ttlMs);
    if (!ephemeral && storeFused && env.META) await writeCachedList(env.META, await sha256Hex(storeFused.key), [storeFused.snapshot], Date.now(), storeFused.ttlMs);
  }

  const { status, via, body, attributes = {}, telemetry, query = '', spend = [], operatorHint } = action.reply;
  for (const [name, value] of Object.entries(attributes)) host.span?.setAttribute(name, value as string | number | boolean);
  if (!ephemeral && env.META) await writeSearchTelemetry(env.META, spend, telemetry && { ...telemetry, queryHash: await sha256Hex(query.toLowerCase()) });
  for (const result of Array.isArray(body.results) ? (body.results as Json[]) : []) {
    const { rawContent, chunks } = host.pages.get(result.url) ?? {};
    if (typeof rawContent === 'string') result.rawContent = rawContent;
    if (Array.isArray(chunks)) result.chunks = chunks;
  }
  const cacheImagesDisabled = payload.cacheImages === false || payload.cache_images === false;
  const canFetchPhotos = !host.callerScopes || host.callerScopes.includes('crawl:fetch');
  if (
    body.searchType === 'images' &&
    !ephemeral &&
    !cacheImagesDisabled &&
    env.ARTIFACTS &&
    env.META &&
    canFetchPhotos &&
    Array.isArray(body.results) &&
    body.results.length > 0
  ) {
    const rawMaxAge = payload.maxAgeMs ?? payload.max_age_ms;
    const cacheMaxAgeMs = typeof rawMaxAge === 'number' && Number.isFinite(rawMaxAge) && rawMaxAge >= 0 ? rawMaxAge : undefined;
    const userAgent = resolveOperatorUserAgent(env);
    await cacheSearchPhotos({
      results: body.results as Json[],
      env,
      userId: host.userId,
      isPrivate: isPrivateRequestPayload(payload, host.userId),
      noCache: payload.noCache === true || payload.no_cache === true,
      ...(cacheMaxAgeMs !== undefined ? { cacheMaxAgeMs } : {}),
      ...(host.selfHost ? { selfHost: host.selfHost } : {}),
      ...(userAgent ? { userAgent } : {}),
      ...(host.providerFetchFn ? { fetchFn: host.providerFetchFn } : {}),
      ...(host.dispatchFetch ? { dispatchFetch: host.dispatchFetch } : {}),
    });
    body.images = body.results;
  }
  if (operatorHint) {
    // The hint is for the operator. The caller only gets the error code.
    console.warn(JSON.stringify({ event: body.error, hint: operatorHint }));
  }
  return { status, via, body };
}

/** websearch.SearchInput: the request, and what this hub has. */
async function searchInput({
  payload,
  env,
  userId,
  askNode,
  defaultMode,
  directSurface,
  callerScopes,
  providerFetchFn,
}: SearchHost): Promise<Json> {
  const has = (value: string | undefined) => Boolean(value?.trim());
  const hasBinding = typeof env.AI?.websearch === 'function';
  const configured = {
    serper: has(env.SERPER_API_KEY),
    brave: has(env.BRAVE_API_KEY),
    tavily: has(env.TAVILY_API_KEY),
    searxng: has(env.SEARXNG_URL),
    ceramic: has(env.CERAMIC_API_KEY),
    cloudflare: hasBinding || (has(env.CLOUDFLARE_ACCOUNT_ID) && has(env.CLOUDFLARE_WEBSEARCH_API_TOKEN)),
  };
  const now = Date.now();
  const monthCaps = searchMonthCaps(env, Object.keys(configured));
  const monthSpent = Object.keys(monthCaps).length > 0 ? await readMonthSpend(env.META, now) : {};
  return {
    payload,
    userId,
    private: isPrivateRequestPayload(payload, userId),
    nowMs: now,
    configured,
    hasBinding,
    vars: {
      baseUrl: env.SEARXNG_URL?.trim() ?? '',
      accountId: env.CLOUDFLARE_ACCOUNT_ID?.trim() ?? '',
      engine: env.CLOUDFLARE_WEBSEARCH_PROVIDER?.trim() ?? '',
      gatewayId: env.CLOUDFLARE_AI_GATEWAY_ID?.trim() ?? '',
      byokAlias: env.CLOUDFLARE_WEBSEARCH_BYOK_ALIAS?.trim() ?? '',
    },
    cloudflareEngine: env.CLOUDFLARE_WEBSEARCH_PROVIDER ?? '',
    envDefaultMode: env.SEARCH_DEFAULT_MODE ?? '',
    envDisableBrave: env.SEARCH_DISABLE_BRAVE ?? '',
    defaultMode: defaultMode ?? '',
    directSurface: Boolean(directSurface),
    allowLiveFetch: askNode !== undefined,
    ...(callerScopes ? { callerScopes: [...callerScopes] } : {}),
    hasCollectionSearch: Boolean(env.SEARCH),
    cacheName: env.META && !providerFetchFn ? 'cache:d1' : '',
    isUnpaced: Boolean(providerFetchFn),
    monthCaps,
    monthSpentUsd: monthSpent ?? {},
    spendKnown: monthSpent !== null,
    rerankModel: env.SEARCH_RERANK_MODEL?.trim() ?? '',
    hasRerankKey: has(env.OPENROUTER_API_KEY),
  };
}

/** Makes one call. Returns the fields of websearch.SearchEvent. */
async function perform(call: Call, host: SearchHost): Promise<Json> {
  const { env, span, providerFetchFn: fetchFn = fetch } = host;
  if (call.cache) return readCache(call.cache, host);
  if (call.provider) return askProvider(call.provider, host);
  if (call.node) return readSites(call.node, host);
  if (call.collection) {
    const { key: collectionId, query, limit } = call.collection;
    const found = await new D1FtsSearchIndex(env.SEARCH!).searchCollection({ collectionId, query, limit, ...(span ? { tracer: span } : {}) });
    return { hits: found.map(({ url, title, heading, snippet, text }) => ({ url, title, heading, snippet, text })) };
  }
  const { endpoint, body, timeoutMs } = call.rerank!;
  try {
    const headers = { Authorization: `Bearer ${env.OPENROUTER_API_KEY?.trim()}`, 'Content-Type': 'application/json' };
    const resp = await fetchFn(endpoint, { method: 'POST', headers, body, redirect: 'manual', signal: AbortSignal.timeout(timeoutMs) });
    return { status: resp.status, body: await readResponseTextCapped(resp, MAX_SEARCH_UPSTREAM_BYTES) };
  } catch (err) {
    return { failure: err instanceof Error && err.name === 'TimeoutError' ? 'timeout' : 'request_failed' };
  }
}

/** Keeps upstream provider/rerank response bodies well below the 4 MiB WASM input budget after JSON state wrapping. */
const MAX_SEARCH_UPSTREAM_BYTES = 2 * 1024 * 1024;
const basicAuthEncoder = new TextEncoder();

async function readResponseTextCapped(resp: Response, maxBytes: number): Promise<string> {
  if (!resp.body) return (await resp.text()).slice(0, maxBytes);
  const reader = resp.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  let reachedEof = false;
  try {
    while (total < maxBytes) {
      const { done, value } = await reader.read();
      if (done) {
        reachedEof = true;
        break;
      }
      if (!value || value.byteLength === 0) continue;
      const keep = Math.min(value.byteLength, maxBytes - total);
      chunks.push(keep === value.byteLength ? value : value.subarray(0, keep));
      total += keep;
      if (keep < value.byteLength) {
        break;
      }
    }
    if (!reachedEof) {
      await reader.cancel().catch(() => undefined);
    }
  } finally {
    reader.releaseLock();
  }
  const merged = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    merged.set(c, offset);
    offset += c.byteLength;
  }
  return new TextDecoder().decode(merged);
}

async function readCache({ provider, key, maxAgeMs }: NonNullable<Call['cache']>, { env, span }: SearchHost): Promise<Json> {
  const startTimeMs = Date.now();
  const stored = await readCachedList(env.META!, await sha256Hex(key), startTimeMs, maxAgeMs);
  if (stored === null) return {};
  const attributes = {
    'db.system': 'sqlite',
    'cache.hit': true,
    'cache.tier': 'd1-search-cache',
    'search.cache.providers': provider,
    'search.hit_count': stored.length,
  };
  const hit = span?.startSpan('edgefetch.search.cache', { kind: 1, startTimeMs, attributes });
  hit?.setStatus(true);
  hit?.end();
  if (provider === '__fused__') {
    const snap = stored[0];
    if (!snap || typeof snap !== 'object') return {};
    return { cacheHit: true, storedFused: snap };
  }
  return { cacheHit: true, stored };
}

/** Sends one request with the provider's secret. */
async function askProvider(call: ProviderCall, { env, span, providerFetchFn: fetchFn = fetch }: SearchHost): Promise<Json> {
  const { provider, method, body, binding, secretHeader } = call;
  let url = call.url ?? '';
  const headers: Record<string, string> = { ...call.headers };
  let hasUrlCreds = false;
  if (!binding && url) {
    try {
      const parsed = new URL(url);
      if (parsed.username || parsed.password) {
        hasUrlCreds = true;
        const user = decodeURIComponent(parsed.username);
        const pass = decodeURIComponent(parsed.password);
        parsed.username = '';
        parsed.password = '';
        url = parsed.toString();
        if (!Object.keys(headers).some((k) => k.toLowerCase() === 'authorization')) {
          headers.Authorization = `Basic ${bytesToBase64(basicAuthEncoder.encode(`${user}:${pass}`))}`;
        }
      }
    } catch {
      // Leave invalid URL to fetch error handling.
    }
  }
  if (call.secretEnv && secretHeader) {
    const name = PROVIDER_SECRETS.find((secret) => secret === call.secretEnv);
    if (!name) throw new Error(`${provider}_secret_not_allowed`);
    headers[secretHeader] = `${call.secretPrefix ?? ''}${env[name]?.trim() ?? ''}`;
  }
  const send = async (): Promise<Json & { status: number }> => {
    const hasSecret =
      Boolean(call.secretEnv && secretHeader) ||
      hasUrlCreds ||
      Object.keys(headers).some((k) => k.toLowerCase() === 'authorization');
    const resp = binding
      ? await env.AI!.websearch!(call.bindingBody ?? {})
      : await fetchFn(url, {
          method,
          headers,
          ...(body ? { body } : {}),
          ...(hasSecret ? { redirect: 'manual' as const } : {}),
          signal: AbortSignal.timeout(call.timeoutMs),
        });
    return { status: resp.status, retryAfter: resp.headers.get('retry-after') ?? '', body: await readResponseTextCapped(resp, MAX_SEARCH_UPSTREAM_BYTES) };
  };
  if (!span) return send();
  const attributes = { 'search.provider': provider, 'http.request.method': method, 'url.full': binding ? `binding:${binding}` : url };
  return span.withSpan(`edgefetch.search.${provider}`, { kind: 3, attributes }, async (request) => {
    const reply = await send();
    request.setAttribute('http.response.status_code', reply.status);
    if (reply.status >= 400) request.setStatus(false, `${provider}_http_${reply.status}`);
    return reply;
  });
}

/** Has a node read a site map, an article or the result pages. */
async function readSites({ path, purpose, payload, texts = {} }: NonNullable<Call['node']>, host: SearchHost): Promise<Json> {
  const { status, via, body } = await host.askNode!({ path, payload, source: `${host.source}:${purpose}`, userId: host.userId });
  const pages: Json[] = [];
  for (const page of path === '/v1/extract' && Array.isArray(body.results) ? (body.results as Json[]) : []) {
    host.pages.set(page.url, page);
    if (typeof page.rawContent !== 'string') continue;
    pages.push({ url: page.url, triggers: detectPromptInjection(`${texts[String(page.url)] ?? ''}\n${page.rawContent}`).triggers });
  }
  const { entries, finalUrl } = body;
  return { status, via, pages, ...(Array.isArray(entries) ? { entries } : {}), ...(typeof finalUrl === 'string' ? { finalUrl } : {}) };
}
