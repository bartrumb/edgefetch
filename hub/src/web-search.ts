/**
 * Web search (`POST /v1/search` and the MCP tool `search`) on the Cloudflare hub.
 *
 * Everything that is not I/O lives once, in Go (package `internal/websearch`, reached through the WASM engine): the
 * search plan, the shaping of hits, rank fusion and the final scores. The self-hosted Go hub runs the same code. This
 * module asks the sources: stored collections, the maps of named sites, the search providers (`search-providers.ts`),
 * one Wikipedia page, the optional rerank model, and the nodes for page text.
 */

import { sha256Hex } from './bytes';
import { cookiesRefused, isPrivateRequestPayload } from './caller-input';
import type { AskNode } from './node-processing';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { detectPromptInjection } from './markdown-checks';
import { D1FtsSearchIndex } from './search-index';
import {
  breakerStates,
  callSearchProvider,
  configuredSearchProviders,
  forgetProviderStateForTests,
  keepBreakerStates,
  recordProviderCall,
  type BreakerState,
  type CallRecord,
  type ProviderInput,
  type SearchBindings,
  type SearchItem,
} from './search-providers';
import { forgetMonthSpendForTests, readCachedList, readMonthSpend, searchMonthCaps, writeCachedList, writeSearchTelemetry, type SearchSummary } from './search-store';
import { callCoreWasm } from './wasm-bridge';
import { parseWikipediaArticleUrl } from './wikipedia';

export type { SearchBindings } from './search-providers';

/** How long a site map may still take once the search providers have found enough. */
const SITE_MAP_GRACE_MS = 2_500;

/** Time for `include_raw_content`. Pages that miss it keep their snippet and have no `rawContent`. */
const SEARCH_ENRICH_BUDGET_MS = 15_000;

/**
 * Pages of one host fetched for `include_raw_content`. Nodes fetch a host's pages one after the other, so more of them
 * would use up the time of the other hosts. Further results of the host come from the scrape cache, or keep their snippet.
 */
const SEARCH_ENRICH_MAX_FETCH_PER_HOST = 2;

interface SearchResultEntry {
  title: string;
  url: string;
  content: string;
  score: number;
  provider: string;
  providers: string[];
  canonicalTitle?: string;
  lang?: string;
  rawContent?: string;
  chunks?: unknown[];
  /** Set when the title, snippet or page text carries instructions aimed at an agent. */
  promptInjection?: { detected: true; triggers: string[] };
}

export interface SearchRequestPayload {
  /** When true, results flagged for prompt injection are dropped instead of only annotated. */
  checkPromptInjection?: unknown;
  /** `false` disables reranking, `true` uses the operator default model, a string names an allowed rerank model. */
  rerank?: unknown;
  query?: unknown;
  q?: unknown;
  wikipedia?: unknown;
  lang?: unknown;
  max_results?: unknown;
  maxResults?: unknown;
  limit?: unknown;
  mode?: unknown;
  providers?: unknown;
  federate?: unknown;
  max_age_ms?: unknown;
  maxAgeMs?: unknown;
  noCache?: unknown;
  include_domains?: unknown;
  includeDomains?: unknown;
  exclude_domains?: unknown;
  excludeDomains?: unknown;
  time_range?: unknown;
  timeRange?: unknown;
  include_raw_content?: unknown;
  includeRawContent?: unknown;
  chunks_per_source?: unknown;
  chunksPerSource?: unknown;
  include_answer?: unknown;
  includeAnswer?: unknown;
  collections?: unknown;
  collectionId?: unknown;
  collection?: unknown;
  target?: unknown;
  site?: unknown;
}

interface SearchList {
  provider: string;
  items: SearchItem[];
}

interface SearchFilters {
  includeDomains: string[];
  excludeDomains: string[];
  sitePrefixes: string[];
}

/** websearch.Plan (see internal/websearch/plan.go). */
interface SearchPlan {
  ok: boolean;
  status?: number;
  error?: string;
  message?: string;
  retryable?: boolean;
  query: string;
  maxResults: number;
  excludeDomains: string[];
  mode: 'waterfall' | 'rrf';
  phases: string[][];
  fallback: string[];
  skipCloudflareUnlessCeramicFailed?: boolean;
  minSatisfiedHits: number;
  hasExternal: boolean;
  inputs: Record<string, ProviderInput>;
  wikipedia: { resolver: boolean; lang: string; host: string; guessUrl?: string };
  effectiveIncludeDomains: string[];
  serpQuery: string;
  edgeMap: { domains: string[]; siteDomains: string[]; siteUrls: string[]; sitePrefixes: string[]; filterTerms: string };
  canEdgeMap: boolean;
  timeRange: string;
  cacheMaxAgeMs: number;
  cacheTtlMs: number;
  cacheKeys?: Record<string, string>;
  class: string;
  diversity: boolean;
  detail: string;
  unhonored?: string[];
  skipped?: CallRecord[];
  breakers?: Record<string, BreakerState>;
  budgetUsd?: number;
  timeoutMs?: number;
}

/** websearch.Entry: one fused candidate. */
interface FusedEntry {
  url: string;
  fetchUrl?: string;
  title: string;
  content: string;
  rrfScore: number;
  providers: string[];
  isFiller?: boolean;
}

interface RerankInfo {
  model: string;
  applied: boolean;
  candidates: number;
  latencyMs: number;
  fallback?: string;
}

interface SearchReply {
  status: number;
  via: string;
  body: Record<string, unknown>;
}

interface SearchCall {
  payload: SearchRequestPayload;
  env: SearchBindings;
  /**
   * Reads sites for the search: the `site:`/include_domains map, the Wikipedia title guess and include_raw_content.
   * Leave it out for a token that holds crawl:read but not crawl:fetch. The search then answers from stored collections
   * and search providers only, and names the skipped options in `unhonoredOptions`.
   */
  askNode?: AskNode | undefined;
  providerFetchFn?: typeof fetch;
  source?: string;
  userId?: string;
  tracer?: RequestTracer | TraceContext;
  /**
   * Strategy when the payload names no `mode`, `federate` or `providers`. Direct search surfaces (MCP `search`,
   * `/v1/search`, compat search) pass `'rrf'`: Serper and Brave in parallel, fused. Internal fan-out (agent loop, jobs)
   * keeps the Serper-first waterfall so it never queues behind Brave's 1 req/s pacing. `SEARCH_DEFAULT_MODE=waterfall`
   * forces the waterfall everywhere. The policy itself lives in Go (websearch.MakePlan).
   */
  defaultMode?: 'waterfall' | 'rrf';
}

/** The stored collections one search reads. */
interface Collections {
  collections: Array<{ key: string; name: string }>;
  /** The caller chose them, so a collection without hits is named too. */
  areChosen: boolean;
}

/** One search while it runs. */
interface SearchRun {
  payload: SearchRequestPayload;
  env: SearchBindings;
  askNode: AskNode | undefined;
  source: string;
  userId: string;
  isPrivate: boolean;
  tracer: RequestTracer | null;
  fetchFn: typeof fetch;
  /** False when a test sends the provider requests itself: no pacing and no cache. */
  isPaced: boolean;
  collections: Collections;
  plan: SearchPlan;
  filters: SearchFilters;
  startedAt: number;
  /** When the caller's `timeoutMs` ends (ms epoch); 0 means never. */
  deadline: number;
  calls: CallRecord[];
  errors: Array<{ provider: string; error: string }>;
  unhonored: string[];
}

/** What the sources found, and the names of those that helped. */
interface Gathered {
  lists: SearchList[];
  via: string[];
  cache: string;
  cached: boolean;
}

const markOf = (isPrivate: boolean) => (isPrivate ? { visibility: 'private' as const } : {});
const isOver = (run: SearchRun) => run.deadline > 0 && Date.now() >= run.deadline;

/** Whether enough hits pass the filters, and how many hits are Wikipedia articles. */
function countHits(lists: SearchList[], filters: SearchFilters, maxResults = 0) {
  return callCoreWasm<{ isEnough: boolean; wikipediaArticles: number }>('search_count', { lists, filters, maxResults });
}

export function resetSearchProviderPacingForTests(): void {
  forgetProviderStateForTests();
  forgetMonthSpendForTests();
}

export async function executeSearchCall(call: SearchCall): Promise<SearchReply> {
  const tracer = getActiveRequestTracer(call.tracer);
  return tracer ? tracer.run(() => search(call, tracer)) : search(call, null);
}

async function search(call: SearchCall, tracer: RequestTracer | null): Promise<SearchReply> {
  const run = await startSearch(call, tracer);
  if ('status' in run) return run;
  const { plan, isPrivate } = run;

  const gathered = await gatherHits(run);
  await addGuessedWikipediaArticle(run, gathered);
  const pool = callCoreWasm<{ pool: FusedEntry[] }>('search_fuse', {
    lists: gathered.lists,
    filters: run.filters,
    query: plan.query,
    wikipediaResolver: plan.wikipedia.resolver,
    maxResults: plan.maxResults,
  }).pool;
  const reranked = await rerank(run, pool);
  const { results } = callCoreWasm<{ results: SearchResultEntry[] }>('search_finalize', {
    pool,
    maxResults: plan.maxResults,
    order: reranked.order,
    scores: reranked.scores,
    diversity: plan.diversity,
    detail: plan.detail,
  });

  const via = gathered.via.join('+') || gathered.lists.map((l) => l.provider).join('+') || 'search';
  const textVia = await addPageText(run, results);
  const flagged = flagPromptInjection(results);
  const isDropping = run.payload.checkPromptInjection === true;
  const returned = isDropping ? results.filter((r) => !r.promptInjection) : results;
  const { cached } = gathered;
  const summary = await summarize(run, gathered.cache, reranked.info, returned.length);
  tracer?.setAttribute('search.prompt_injection_flagged', flagged);
  tracer?.setAttribute('search.mode', plan.mode);
  tracer?.setAttribute('search.query_length', plan.query.length);
  tracer?.setAttribute('search.cached', cached);
  tracer?.setAttribute('search.result_count', results.length);

  return {
    status: 200,
    via: textVia ? `${via}+${textVia}` : via,
    body: {
      ok: true,
      ...markOf(isPrivate),
      query: plan.query,
      cached,
      results: returned,
      ...(flagged > 0 ? { promptInjection: { flagged, ...(isDropping ? { dropped: flagged } : {}) } } : {}),
      ...(run.unhonored.length > 0 ? { unhonoredOptions: run.unhonored } : {}),
      ...(run.errors.length > 0 ? { providerErrors: run.errors } : {}),
      ...(reranked.info ? { rerank: reranked.info } : {}),
      class: plan.class,
      costUsd: summary.costUsd,
      trace: summary.trace,
    },
  };
}

/** Checks the call and has Go plan it. Returns the reply instead when the search is refused. */
async function startSearch(call: SearchCall, tracer: RequestTracer | null): Promise<SearchRun | SearchReply> {
  const { payload, env, askNode, source = 'search', userId = 'owner' } = call;
  const isPrivate = isPrivateRequestPayload(payload as Record<string, unknown>, userId);
  const refusal = cookiesRefused(payload);
  if (refusal) return { status: 400, via: 'hub', body: refusal };
  const { collectionId, collection, collections: list } = payload;
  const collections = callCoreWasm<Collections & { refusal?: { status: number; error: string; message: string } }>('collections_choose', {
    payload: { collectionId, collection, collections: list },
    userId,
    private: isPrivate,
  });
  if (collections.refusal) {
    const { status, error, message } = collections.refusal;
    return { status, via: 'hub', body: { ok: false, ...markOf(isPrivate), error, message } };
  }

  const startedAt = Date.now();
  const plan = await planSearch(call, collections, startedAt);
  if (!plan.ok) return refuse(plan, isPrivate);
  keepBreakerStates(plan.breakers ?? {});
  return {
    payload,
    env,
    askNode,
    source,
    userId,
    isPrivate,
    tracer,
    fetchFn: call.providerFetchFn ?? fetch,
    isPaced: call.providerFetchFn === undefined,
    collections,
    plan,
    filters: {
      includeDomains: plan.effectiveIncludeDomains,
      excludeDomains: plan.excludeDomains,
      sitePrefixes: plan.edgeMap.sitePrefixes,
    },
    startedAt,
    deadline: plan.timeoutMs ? startedAt + plan.timeoutMs : 0,
    calls: [...(plan.skipped ?? [])],
    errors: [],
    unhonored: [...(plan.unhonored ?? [])],
  };
}

async function planSearch(call: SearchCall, collections: Collections, now: number): Promise<SearchPlan> {
  const { env } = call;
  const configured = configuredSearchProviders(env);
  const monthCaps = searchMonthCaps(env, Object.keys(configured));
  const monthSpent = Object.keys(monthCaps).length > 0 ? await readMonthSpend(env.META, now) : {};
  return callCoreWasm<SearchPlan>('search_plan', {
    breakers: breakerStates(),
    nowMs: now,
    monthCaps,
    monthSpentUsd: monthSpent ?? {},
    spendKnown: monthSpent !== null,
    payload: call.payload,
    configured,
    cloudflareEngine: env.CLOUDFLARE_WEBSEARCH_PROVIDER ?? '',
    envDefaultMode: env.SEARCH_DEFAULT_MODE ?? '',
    braveDisabled: ['true', '1'].includes((env.SEARCH_DISABLE_BRAVE ?? '').trim()),
    defaultMode: call.defaultMode ?? '',
    allowLiveFetch: call.askNode !== undefined,
    collectionsRequested: env.SEARCH ? collections.collections.length : 0,
    hasCollectionSearch: Boolean(env.SEARCH),
  });
}

function refuse(plan: SearchPlan, isPrivate: boolean): SearchReply {
  const { status = 400, error, message, retryable } = plan;
  if (retryable) {
    // The hint is for the operator. The caller only gets the error code.
    const hint = 'web search has no provider: set SERPER_API_KEY, BRAVE_API_KEY, TAVILY_API_KEY or SEARXNG_URL, or bind the SEARCH D1 index';
    console.warn(JSON.stringify({ event: error, hint }));
  }
  const body = { ok: false, ...markOf(isPrivate && plan.status === 400), error, message, ...(retryable ? { retryable: true } : {}) };
  return { status, via: 'hub', body };
}

// ── Sources ──

/** Asks all sources at once. A slow site map is not waited for when the search providers already found enough. */
async function gatherHits(run: SearchRun): Promise<Gathered> {
  const { plan, filters } = run;
  const maps: SearchList[] = [];
  const mapsDone = searchSiteMaps(run, maps);
  const [collections, external] = await Promise.all([searchCollections(run), searchProviders(run)]);
  const isEnough = plan.hasExternal && countHits(external.answers.filter((a) => !a.failed), filters, plan.maxResults).isEnough;
  await (isEnough ? Promise.race([mapsDone, new Promise<void>((r) => setTimeout(r, SITE_MAP_GRACE_MS))]) : mapsDone);

  const sources = callCoreWasm<Pick<Gathered, 'via' | 'cache' | 'cached'>>('search_sources', {
    plan,
    filters,
    answers: external.answers,
    maps: maps.map((l) => l.provider),
    collections: collections.filter((l) => l.items.length > 0).map((l) => l.provider),
    caching: external.isCaching,
    cacheName: 'cache:d1',
  });
  const found = external.answers.filter((a) => !a.failed).map(({ provider, items }) => ({ provider, items }));
  return { lists: [...maps, ...found, ...collections], ...sources };
}

/** Pages that nodes stored in D1. */
async function searchCollections(run: SearchRun): Promise<SearchList[]> {
  const { env, collections, plan, filters, tracer } = run;
  if (!env.SEARCH) return [];
  const index = new D1FtsSearchIndex(env.SEARCH);
  const lists: SearchList[] = [];
  const searchOne = async ({ key: collectionId, name }: { key: string; name: string }) => {
    try {
      const hits = await index.searchCollection({
        collectionId,
        query: plan.edgeMap.filterTerms || plan.query,
        limit: plan.maxResults * 3,
        ...(tracer ? { tracer } : {}),
      });
      const { items } = callCoreWasm<{ items: SearchItem[] }>('search_shape_collection', {
        hits: hits.map(({ url, title, heading, snippet, text }) => ({ url, title, heading, snippet, text })),
        filters,
      });
      if (items.length === 0 && !collections.areChosen) return;
      lists.push({ provider: `collection:${name}`, items });
    } catch {
      // A collection that was never written to has no tables yet.
    }
  };
  await Promise.all(collections.collections.map(searchOne));
  return lists;
}

/** The llms.txt and sitemap of the one or two sites the search names. Fills `found` as the sites answer. */
async function searchSiteMaps(run: SearchRun, found: SearchList[]): Promise<void> {
  const { plan, payload, askNode } = run;
  if (!plan.canEdgeMap || !askNode) return;
  const { siteUrls, domains, filterTerms } = plan.edgeMap;
  const searchOne = async (url: string) => {
    const domain = URL.canParse(url) ? new URL(url).hostname : url;
    try {
      const out = await askNode({
        path: '/v1/map',
        payload: {
          url,
          ...(filterTerms ? { search: filterTerms } : {}),
          limit: Math.max(10, plan.maxResults * 2),
          fastEdgeMap: plan.hasExternal,
          target: payload.target ?? 'auto',
          ...(payload.site !== undefined ? { site: payload.site } : {}),
        },
        source: `${run.source}:edge-map`,
        userId: run.userId,
      });
      const { entries } = out.body;
      if (out.status !== 200 || !Array.isArray(entries) || entries.length === 0) return;
      const { items } = callCoreWasm<{ items: SearchItem[] }>('search_shape_edgemap', {
        entries,
        spec: plan.edgeMap,
        hasExternal: plan.hasExternal,
        domain,
      });
      if (items.length > 0) found.push({ provider: `edge-map:${out.via}`, items });
    } catch {
      run.errors.push({ provider: `edge-map:${domain}`, error: 'unavailable' });
    }
  };
  await Promise.all((siteUrls.length > 0 ? siteUrls : domains.map((d) => `https://${d}/`)).map(searchOne));
}

/** websearch.Answer */
interface ProviderAnswer extends SearchList {
  cached: boolean;
  failed: boolean;
}

/** The search providers, in the order Go gives (`websearch.Plan.Next`). */
async function searchProviders(run: SearchRun): Promise<{ answers: ProviderAnswer[]; isCaching: boolean }> {
  const { plan, filters } = run;
  const answers: ProviderAnswer[] = [];
  if (!plan.hasExternal) return { answers, isCaching: false };
  const startedAt = Date.now();
  const isCaching = !run.isPrivate && Boolean(run.env.META) && plan.cacheMaxAgeMs > 0 && run.isPaced;
  for (let step = 0; !isOver(run); ) {
    const next = callCoreWasm<{ ids: string[]; step: number }>('search_next', { plan, step, answers, filters });
    if (next.ids.length === 0) break;
    answers.push(...(await Promise.all(next.ids.map((id) => askProvider(run, id, isCaching)))));
    step = next.step;
  }
  const cached = answers.filter((a) => a.cached);
  if (cached.length > 0) traceCacheHit(run, cached, startedAt);
  return { answers, isCaching };
}

/** One provider's hits: the stored ones when they are fresh enough, else new ones, which are then stored. */
async function askProvider(run: SearchRun, id: string, isCaching: boolean): Promise<ProviderAnswer> {
  const { env, plan } = run;
  const material = isCaching ? plan.cacheKeys?.[id] : undefined;
  const cacheKey = material ? await sha256Hex(material) : '';
  const stored = cacheKey ? await readCachedList(env.META!, cacheKey, Date.now(), plan.cacheMaxAgeMs) : null;
  if (stored) {
    run.calls.push({ provider: id, ms: 0, hits: stored.length, cached: true });
    return { provider: id, items: stored, cached: true, failed: false };
  }

  const startedAt = Date.now();
  let items: SearchItem[] = [];
  let failure = '';
  try {
    items = await callSearchProvider({
      id,
      input: plan.inputs[id]!,
      env,
      fetchFn: run.fetchFn,
      isPaced: run.isPaced,
      tracer: run.tracer,
      deadline: run.deadline,
    });
  } catch (e) {
    failure = e instanceof Error ? `${e.name}: ${e.message}` : String(e);
  }
  const record = recordProviderCall({ provider: id, ms: Date.now() - startedAt, hits: items.length, ...(failure ? { code: failure } : {}) });
  run.calls.push(record);
  if (failure) run.errors.push({ provider: id, error: record.code ?? 'unavailable' });
  else if (cacheKey && items.length > 0) await writeCachedList(env.META!, cacheKey, items, Date.now(), plan.cacheTtlMs);
  return { provider: id, items, cached: false, failed: Boolean(failure) };
}

function traceCacheHit(run: SearchRun, cached: ProviderAnswer[], startTimeMs: number): void {
  const span = run.tracer?.startSpan('edgefetch.search.cache', {
    kind: 1,
    startTimeMs,
    attributes: {
      'db.system': 'sqlite',
      'cache.hit': true,
      'cache.tier': 'd1-search-cache',
      'search.cache.providers': cached.map((a) => a.provider).join(','),
      'search.hit_count': cached.reduce((sum, a) => sum + a.items.length, 0),
    },
  });
  span?.setStatus(true);
  span?.end();
}

/** When no source found a Wikipedia article, tries the one page whose title Go derived from the query. */
async function addGuessedWikipediaArticle(run: SearchRun, gathered: Gathered): Promise<void> {
  const { plan, payload, askNode } = run;
  const { resolver, guessUrl } = plan.wikipedia;
  if (!resolver || !guessUrl || !askNode) return;
  const searched = gathered.lists.filter((l) => !l.provider.startsWith('edge-map:'));
  if (countHits(searched, { includeDomains: [], excludeDomains: [], sitePrefixes: [] }).wikipediaArticles > 0) return;
  try {
    const guess = await askNode({
      path: '/v1/scrape',
      payload: {
        url: guessUrl,
        ephemeral: true,
        target: payload.target ?? 'auto',
        ...markOf(run.isPrivate),
        ...(payload.site !== undefined ? { site: payload.site } : {}),
      },
      source: `${run.source}:wiki-direct`,
      userId: run.userId,
    });
    const article = guess.status === 200 ? parseWikipediaArticleUrl(String(guess.body.finalUrl ?? guessUrl)) : null;
    if (!article) return;
    const { canonicalUrl: url, canonicalTitle, lang } = article;
    const provider = `wikipedia-direct:${guess.via}`;
    const title = `${canonicalTitle} — Wikipedia`;
    gathered.lists.push({ provider, items: [{ url, title, snippet: `Wikipedia (${lang}) article: ${canonicalTitle}` }] });
    gathered.via.push(provider);
  } catch {
    // The search goes on without the article.
  }
}

// ── Results ──

interface Reranked {
  order: number[];
  scores: number[];
  info?: RerankInfo;
}

/** Has a model reorder the best hits when that is asked for and paid for (`rerank.Decide`). Any failure keeps the order. */
async function rerank(run: SearchRun, pool: FusedEntry[]): Promise<Reranked> {
  const { env, plan, tracer } = run;
  const operatorDefault = env.SEARCH_RERANK_MODEL?.trim() ?? '';
  const option = run.payload.rerank;
  if (option === undefined && !operatorDefault) return { order: [], scores: [] };
  const key = env.OPENROUTER_API_KEY?.trim() ?? '';
  const startedAt = Date.now();
  const { request, info, unhonored } = callCoreWasm<{ request?: RerankRequest; info?: RerankInfo; unhonored?: boolean }>('rerank_decide', {
    option,
    operatorDefault,
    hasKey: key !== '',
    spentUsd: run.calls.reduce((sum, c) => sum + (c.costUsd ?? 0), 0),
    budgetUsd: plan.budgetUsd,
    query: plan.query,
    candidates: pool.map((e) => ({ title: e.title, url: e.url, snippet: e.content })),
  });
  if (unhonored) run.unhonored.push('rerank');
  if (!request) return { order: [], scores: [], ...(info ? { info } : {}) };

  const { failure, order = [], scores = [] } = await askRerankModel(run.fetchFn, key, request);
  const done: RerankInfo = {
    model: request.model,
    applied: !failure,
    candidates: request.n,
    latencyMs: Date.now() - startedAt,
    ...(failure ? { fallback: failure } : {}),
  };
  tracer?.setAttribute('search.rerank.model', done.model);
  tracer?.setAttribute('search.rerank.applied', done.applied);
  tracer?.setAttribute('search.rerank.latency_ms', done.latencyMs);
  tracer?.setAttribute('search.rerank.fallback', done.fallback);
  return { order, scores, info: done };
}

interface RerankRequest {
  model: string;
  endpoint: string;
  body: string;
  n: number;
  timeoutMs: number;
}

async function askRerankModel(
  fetchFn: typeof fetch,
  key: string,
  { endpoint, body, n, timeoutMs }: RerankRequest,
): Promise<{ order?: number[]; scores?: number[]; failure?: string }> {
  try {
    const resp = await fetchFn(endpoint, {
      method: 'POST',
      headers: { Authorization: `Bearer ${key}`, 'Content-Type': 'application/json' },
      body,
      signal: AbortSignal.timeout(timeoutMs),
    });
    return callCoreWasm('rerank_reply', { n, status: resp.status, body: await resp.text() });
  } catch (err) {
    return { failure: err instanceof Error && err.name === 'TimeoutError' ? 'timeout' : 'request_failed' };
  }
}

/** Adds the text of the result pages (`include_raw_content`). Returns what read them. */
async function addPageText(run: SearchRun, results: SearchResultEntry[]): Promise<string | null> {
  const { payload, askNode } = run;
  if (!(payload.include_raw_content ?? payload.includeRawContent) || !askNode || results.length === 0) return null;
  const chunks = payload.chunks_per_source ?? payload.chunksPerSource;
  const out = await askNode({
    path: '/v1/extract',
    payload: {
      urls: results.map((r) => r.url),
      query: run.plan.query,
      chunksPerSource: typeof chunks === 'number' && Number.isFinite(chunks) ? Math.min(10, Math.max(1, Math.floor(chunks))) : 3,
      includeRawContent: true,
      maxAgeMs: 3_600_000,
      ephemeral: true,
      ...markOf(run.isPrivate),
      target: payload.target ?? 'auto',
      site: payload.site,
      budgetMs: SEARCH_ENRICH_BUDGET_MS,
      maxPerHost: SEARCH_ENRICH_MAX_FETCH_PER_HOST,
    },
    source: `${run.source}:enrich`,
    userId: run.userId,
  });
  if (out.status !== 200 || !Array.isArray(out.body.results)) return null;
  const pages = new Map((out.body.results as Array<Record<string, unknown>>).map((page) => [page.url, page]));
  for (const result of results) {
    const page = pages.get(result.url);
    if (typeof page?.rawContent === 'string') result.rawContent = page.rawContent;
    if (Array.isArray(page?.chunks)) result.chunks = page.chunks;
  }
  return out.via;
}

/** Marks the results whose text carries instructions aimed at the agent that will read them. */
function flagPromptInjection(results: SearchResultEntry[]): number {
  let flagged = 0;
  for (const r of results) {
    const markdown = [r.title, r.content, r.rawContent].filter(Boolean).join('\n');
    const found = markdown ? detectPromptInjection(markdown) : null;
    if (!found?.detected) continue;
    r.promptInjection = { detected: true, triggers: found.triggers };
    flagged++;
  }
  return flagged;
}

async function summarize(run: SearchRun, cache: string, reranked: RerankInfo | undefined, resultCount: number) {
  const { plan, env } = run;
  const summary = callCoreWasm<SearchSummary & { trace: Array<Record<string, unknown>> }>('search_summarize', {
    mode: plan.mode,
    class: plan.class,
    cache,
    calls: run.calls,
    ...(reranked ? { rerankModel: reranked.model, rerankMs: reranked.latencyMs, rerankApplied: reranked.applied } : {}),
    totalMs: Date.now() - run.startedAt,
    resultCount,
  });
  if (env.META && !run.isPrivate) {
    await writeSearchTelemetry(env.META, await sha256Hex(plan.query.toLowerCase()), summary);
  }
  return summary;
}
