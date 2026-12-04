/**
 * Web search (`POST /v1/search` + MCP `search`) on the Cloudflare hub.
 *
 * Everything that is not I/O lives once, in Go (package `internal/websearch`, reached through the WASM engine): the
 * provider manifests (request building and reply parsing for Serper, Brave, Tavily, SearXNG, Ceramic and Cloudflare
 * Web Search), the search plan (waterfall or parallel phases, Tavily as the paid fallback, Wikipedia and site: rules),
 * edge-map and collection hit shaping, reciprocal-rank fusion and final scoring. The self-hosted Go hub runs the same
 * code. This module only does the Worker's I/O: sending provider requests with their secrets (or calling the Workers
 * AI binding), per-isolate pacing, the 24 h D1 SERP cache, stored-collection and edge-map lookups, the Wikipedia
 * title-guess fetch, the optional rerank call and `include_raw_content` enrichment.
 */

import { sha256HexString } from './ingest';
import { executeMapCall, type HubFetchExecutor } from './map-crawl';
import {
  getActiveRequestTracer,
  sanitizeErrorMessageForSpan,
  sanitizeUrlForSpan,
  setActiveSpanAttribute,
  type ActiveSpanHandle,
  type RequestTracer,
  type TraceContext,
} from './otel';
import { detectPromptInjection } from './scrape-advanced';
import { D1FtsSearchIndex, executeExtractCall, resolveUserCollectionId } from './search-index';
import { callCoreWasm } from './wasm-bridge';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  isPrivateRequestPayload,
  type OptionalStorageBindings,
} from './storage';
import { parseWikipediaArticleUrl } from './wikipedia';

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

/** Wall-clock cap for the rerank call (matches Go rerank.Timeout); past it search keeps the fused order. */
const SEARCH_RERANK_TIMEOUT_MS = 2_500;

/**
 * Resolves the rerank model for one search through Go (`rerank.Choose`): absent uses SEARCH_RERANK_MODEL, false or
 * "false"/"off" disables it, true or "true" uses the operator default, and any other string names a model. Returns
 * null when reranking is off.
 */
function resolveSearchRerankModel(raw: unknown, env: SearchBindings): { model: string; explicit: boolean } | null {
  const operatorDefault = env.SEARCH_RERANK_MODEL?.trim() ?? '';
  if (raw === undefined && !operatorDefault) return null;
  const choice = callCoreWasm<{ model?: string; explicit?: boolean }>('rerank_choose', { option: raw, operatorDefault });
  return choice.model ? { model: choice.model, explicit: choice.explicit === true } : null;
}

export interface SearchResultEntry {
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
  /** Set when the title, snippet or fetched page text carries a prompt-injection directive (Go detector via WASM). */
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
  target?: unknown;
  site?: unknown;
}

/** One hit in a source list, as Go (package websearch) shapes and fuses it. */
interface SearchItem {
  url: string;
  fetchUrl?: string;
  title: string;
  snippet: string;
  isFiller?: boolean;
  rrfWeight?: number;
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

/** websearch.Input: one provider call (secrets never included). */
interface ProviderInput {
  query: string;
  count: number;
  timeRange?: string;
  includeDomains?: string[];
  excludeDomains?: string[];
  country?: string;
  language?: string;
  category?: string;
  vars?: Record<string, string>;
  useBinding?: boolean;
}

/** websearch.Request: a ready-to-send provider call without its secret. */
interface ProviderRequest {
  method: 'GET' | 'POST';
  url?: string;
  headers?: Record<string, string>;
  body?: string;
  retryUrl?: string;
  retryBody?: string;
  retryOn?: number[];
  secretEnv?: string;
  secretHeader?: string;
  secretPrefix?: string;
  timeoutMs: number;
  minGapMs: number;
  binding?: string;
  bindingBody?: Record<string, unknown>;
  skip?: boolean;
  htmlUrl?: string;
  replicas?: Array<{ url: string; body?: string; retryUrl?: string; retryBody?: string; htmlUrl?: string }>;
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

/** Provider secrets the manifests may name; anything else is refused. */
const PROVIDER_SECRET_ENVS = new Set([
  'SERPER_API_KEY',
  'BRAVE_API_KEY',
  'TAVILY_API_KEY',
  'CERAMIC_API_KEY',
  'CLOUDFLARE_WEBSEARCH_API_TOKEN',
]);

class SearchProviderRateLimitError extends Error {
  readonly retryAfterMs: number;
  constructor(provider: string, retryAfterMs: number) {
    super(`${provider}_http_429`);
    this.name = 'SearchProviderRateLimitError';
    this.retryAfterMs = retryAfterMs;
  }
}

const providerLocks = new Map<string, Promise<void>>();
const providerNextAllowedAt = new Map<string, number>();

export function resetSearchProviderPacingForTests(): void {
  providerLocks.clear();
  providerNextAllowedAt.clear();
  resetSearchHealthForTests();
}

/** Serializes calls per provider in this isolate, keeps `minGapMs` between them, and honors 429 cooldowns. */
async function runWithProviderPoliteness<T>(
  provider: string,
  minGapMs: number,
  enforcePacing: boolean,
  fn: () => Promise<T>,
): Promise<T> {
  const activeTracer = getActiveRequestTracer();
  const runInTrace = () => (activeTracer ? activeTracer.run(fn) : fn());
  if (!enforcePacing) {
    return runInTrace();
  }
  const nowCheck = Date.now();
  const cooldownUntil = providerNextAllowedAt.get(`${provider}:cooldown`) ?? 0;
  if (cooldownUntil > nowCheck) {
    throw new Error(`${provider}_cooldown_${Math.ceil((cooldownUntil - nowCheck) / 1_000)}s`);
  }

  const prev = providerLocks.get(provider) ?? Promise.resolve();
  let release!: () => void;
  const gate = new Promise<void>((r) => {
    release = r;
  });
  const tail = prev.then(() => gate);
  providerLocks.set(provider, tail);

  await prev;
  try {
    const now = Date.now();
    const cd = providerNextAllowedAt.get(`${provider}:cooldown`) ?? 0;
    if (cd > now) {
      throw new Error(`${provider}_cooldown_${Math.ceil((cd - now) / 1_000)}s`);
    }
    const nextAt = providerNextAllowedAt.get(provider) ?? 0;
    if (nextAt - now > MAX_PACING_WAIT_MS) {
      throw new Error(`${provider}_pacing_wait`);
    }
    if (nextAt > now) {
      await new Promise((r) => setTimeout(r, nextAt - now));
    }
    providerNextAllowedAt.set(provider, Date.now() + minGapMs);
    try {
      return await runInTrace();
    } catch (e) {
      if (e instanceof SearchProviderRateLimitError) {
        providerNextAllowedAt.set(`${provider}:cooldown`, Date.now() + e.retryAfterMs);
      }
      throw e;
    }
  } finally {
    release();
    if (providerLocks.get(provider) === tail) {
      providerLocks.delete(provider);
    }
  }
}

/** True when the Cloudflare Web Search API is configured (Workers AI binding, or account id + API token for REST). */
export function hasCloudflareWebSearch(env: SearchBindings): boolean {
  return (
    typeof env.AI?.websearch === 'function' ||
    Boolean(env.CLOUDFLARE_ACCOUNT_ID?.trim() && env.CLOUDFLARE_WEBSEARCH_API_TOKEN?.trim())
  );
}

/** websearch.BreakerState / CallRecord (internal/websearch/health.go). */
interface BreakerState {
  failures: number;
  openUntil?: number;
  probing?: boolean;
}
interface CallRecord {
  provider: string;
  code?: string;
  ms: number;
  hits: number;
  costUsd?: number;
  breaker?: string;
  skipped?: boolean;
  cached?: boolean;
}

/** Provider circuits for this isolate (the policy is Go: websearch.BreakerAllow / BreakerRecord). */
const providerBreakers = new Map<string, BreakerState>();
/** Longest wait in a provider's pacing queue (websearch.MaxPacingWaitMs); past it the provider is skipped. */
const MAX_PACING_WAIT_MS = 30_000;

export function resetSearchHealthForTests(): void {
  providerBreakers.clear();
  monthSpendCache = null;
}

/** SEARCH_BUDGET_<PROVIDER>_USD_MONTH caps by provider id. */
function searchMonthCaps(env: SearchBindings): Record<string, number> {
  const out: Record<string, number> = {};
  const vars = env as unknown as Record<string, string | undefined>;
  for (const id of Object.keys(configuredSearchProviders(env))) {
    const v = Number(vars[`SEARCH_BUDGET_${id.toUpperCase()}_USD_MONTH`]?.trim());
    if (Number.isFinite(v) && v > 0) out[id] = v;
  }
  return out;
}

const initializedSearchTelemetryDbs = new WeakSet<D1Database>();
async function ensureSearchTelemetryTables(metaDb: D1Database): Promise<void> {
  if (initializedSearchTelemetryDbs.has(metaDb)) return;
  await metaDb.batch([
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS search_events (
        ts INTEGER NOT NULL, query_hash TEXT NOT NULL, mode TEXT, class TEXT, cache TEXT, providers_json TEXT,
        rerank_model TEXT, rerank_ms INTEGER, total_ms INTEGER, cost_usd REAL, result_count INTEGER
      )`,
    ),
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_search_events_ts ON search_events(ts)'),
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS search_spend (
        day TEXT NOT NULL, provider TEXT NOT NULL, calls INTEGER NOT NULL, cost_usd REAL NOT NULL,
        PRIMARY KEY (day, provider)
      )`,
    ),
  ]);
  initializedSearchTelemetryDbs.add(metaDb);
}

let monthSpendCache: { month: string; at: number; spent: Record<string, number> } | null = null;

/** This month's spend by provider from D1 (cached 60 s per isolate); null when it cannot be read. */
async function readMonthSpend(metaDb: D1Database | undefined, now: number): Promise<Record<string, number> | null> {
  if (!metaDb) return null;
  const month = new Date(now).toISOString().slice(0, 7);
  if (monthSpendCache && monthSpendCache.month === month && now - monthSpendCache.at < 60_000) return monthSpendCache.spent;
  try {
    await ensureSearchTelemetryTables(metaDb);
    const rows = await metaDb
      .prepare('SELECT provider, SUM(cost_usd) AS spent FROM search_spend WHERE day >= ? GROUP BY provider')
      .bind(`${month}-01`)
      .all<{ provider: string; spent: number }>();
    const spent: Record<string, number> = {};
    for (const r of rows.results ?? []) spent[r.provider] = Number(r.spent) || 0;
    monthSpendCache = { month, at: now, spent };
    return spent;
  } catch {
    return null;
  }
}

/** Search-provider spend per provider per day (owner endpoint GET /v1/search/spend). */
export async function readSearchSpend(
  metaDb: D1Database,
  days: number,
): Promise<Array<{ day: string; provider: string; calls: number; costUsd: number }>> {
  await ensureSearchTelemetryTables(metaDb);
  const since = new Date(Date.now() - (days - 1) * 86_400_000).toISOString().slice(0, 10);
  const rows = await metaDb
    .prepare('SELECT day, provider, calls, cost_usd FROM search_spend WHERE day >= ? ORDER BY day DESC, provider')
    .bind(since)
    .all<{ day: string; provider: string; calls: number; cost_usd: number }>();
  return (rows.results ?? []).map((r) => ({ day: r.day, provider: r.provider, calls: r.calls, costUsd: r.cost_usd }));
}

/** Stores one search's telemetry row (query hash only) and adds its provider calls to the daily spend. */
async function writeSearchTelemetry(
  metaDb: D1Database,
  queryHash: string,
  summary: { mode: string; class?: string; cache: string; providers: CallRecord[]; rerankModel?: string; rerankMs?: number; totalMs: number; costUsd: number; resultCount: number },
): Promise<void> {
  try {
    await ensureSearchTelemetryTables(metaDb);
    const now = Date.now();
    const day = new Date(now).toISOString().slice(0, 10);
    const stmts = [
      metaDb
        .prepare(
          `INSERT INTO search_events (ts, query_hash, mode, class, cache, providers_json, rerank_model, rerank_ms, total_ms, cost_usd, result_count)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        )
        .bind(now, queryHash, summary.mode, summary.class ?? null, summary.cache, JSON.stringify(summary.providers),
          summary.rerankModel ?? null, summary.rerankMs ?? null, summary.totalMs, summary.costUsd, summary.resultCount),
    ];
    for (const c of summary.providers) {
      if (c.skipped) continue;
      stmts.push(
        metaDb
          .prepare(
            `INSERT INTO search_spend (day, provider, calls, cost_usd) VALUES (?, ?, 1, ?)
             ON CONFLICT(day, provider) DO UPDATE SET calls = calls + 1, cost_usd = cost_usd + excluded.cost_usd`,
          )
          .bind(day, c.provider, c.costUsd ?? 0),
      );
    }
    await metaDb.batch(stmts);
    if (monthSpendCache) {
      for (const c of summary.providers) {
        if (!c.skipped) monthSpendCache.spent[c.provider] = (monthSpendCache.spent[c.provider] ?? 0) + (c.costUsd ?? 0);
      }
    }
  } catch {
    // Telemetry is best-effort and never fails a search.
  }
}

function configuredSearchProviders(env: SearchBindings): Record<string, boolean> {
  return {
    serper: Boolean(env.SERPER_API_KEY?.trim()),
    brave: Boolean(env.BRAVE_API_KEY?.trim()),
    tavily: Boolean(env.TAVILY_API_KEY?.trim()),
    searxng: Boolean(env.SEARXNG_URL?.trim()),
    ceramic: Boolean(env.CERAMIC_API_KEY?.trim()),
    cloudflare: hasCloudflareWebSearch(env),
  };
}

/**
 * Calls one search provider. Go builds the request from the provider's manifest and parses the reply; this only adds
 * the secret, sends it (or calls the Workers AI binding), and applies the isolate's pacing.
 */
async function callSearchProvider(params: {
  id: string;
  input: ProviderInput;
  env: SearchBindings;
  fetchFn: typeof fetch;
  enforcePacing: boolean;
  tracer?: RequestTracer | null;
  /** Absolute deadline (ms epoch) from the request's timeoutMs; 0 = none. */
  deadline?: number;
}): Promise<SearchItem[]> {
  const { id, env, fetchFn, enforcePacing, tracer } = params;
  const deadline = params.deadline ?? 0;
  const input: ProviderInput = {
    ...params.input,
    vars: {
      baseUrl: env.SEARXNG_URL?.trim() ?? '',
      accountId: env.CLOUDFLARE_ACCOUNT_ID?.trim() ?? '',
      engine: env.CLOUDFLARE_WEBSEARCH_PROVIDER?.trim() ?? '',
      gatewayId: env.CLOUDFLARE_AI_GATEWAY_ID?.trim() ?? '',
      byokAlias: env.CLOUDFLARE_WEBSEARCH_BYOK_ALIAS?.trim() ?? '',
    },
    useBinding: id === 'cloudflare' && typeof env.AI?.websearch === 'function',
  };
  const prep = callCoreWasm<{ ok: boolean; request?: ProviderRequest; error?: string }>('search_provider_request', {
    provider: id,
    input,
  });
  if (!prep.ok || !prep.request) throw new Error(prep.error ?? `${id}_request_build_error`);
  const req = prep.request;
  if (req.skip) return [];
  const requestUrl = req.binding ? `binding:${req.binding}` : (req.url ?? '');
  return runWithProviderPoliteness(id, req.minGapMs, enforcePacing, async () => {
    const run = async (span?: ActiveSpanHandle): Promise<SearchItem[]> => {
      let resp: Response;
      if (req.binding) {
        resp = await env.AI!.websearch!(req.bindingBody ?? {});
      } else {
        const headers: Record<string, string> = { ...(req.headers ?? {}) };
        if (req.secretEnv && req.secretHeader) {
          if (!PROVIDER_SECRET_ENVS.has(req.secretEnv)) throw new Error(`${id}_secret_not_allowed`);
          const secret = (env as unknown as Record<string, string | undefined>)[req.secretEnv]?.trim() ?? '';
          headers[req.secretHeader] = `${req.secretPrefix ?? ''}${secret}`;
        }
        const send = (u: string, body?: string) =>
          fetchFn(u, {
            method: req.method,
            headers,
            ...(body ? { body } : {}),
            signal: AbortSignal.timeout(
              deadline > 0 ? Math.max(1, Math.min(req.timeoutMs, deadline - Date.now())) : req.timeoutMs,
            ),
          });
        // Replicas (SEARXNG_URL "a;b") in order: a transport error or 5xx moves on to the next one.
        const replicas = req.replicas ?? [{ url: req.url!, body: req.body, retryUrl: req.retryUrl, retryBody: req.retryBody, htmlUrl: req.htmlUrl }];
        let lastErr: unknown;
        let got: { resp: Response; htmlUrl?: string } | null = null;
        for (const rep of replicas) {
          try {
            let r = await send(rep.url, rep.body);
            if (rep.retryUrl && req.retryOn?.includes(r.status)) {
              await r.body?.cancel().catch(() => undefined);
              r = await send(rep.retryUrl, rep.retryBody);
            }
            if (r.status >= 500 && replicas.length > 1) {
              await r.body?.cancel().catch(() => undefined);
              lastErr = new Error(`${id}_http_${r.status}`);
              continue;
            }
            got = { resp: r, ...(rep.htmlUrl ? { htmlUrl: rep.htmlUrl } : {}) };
            break;
          } catch (e) {
            lastErr = e;
          }
        }
        if (!got) throw lastErr instanceof Error ? lastErr : new Error(`${id}_unavailable`);
        resp = got.resp;
        if (got.htmlUrl) {
          const text = await resp.text();
          let reply = callCoreWasm<{ hits?: SearchItem[]; failure?: string; rateLimited?: boolean; retryAfterMs?: number }>(
            'search_provider_reply',
            { provider: id, input, status: resp.status, retryAfter: resp.headers.get('retry-after') ?? '', body: text },
          );
          if (reply.failure === `${id}_parse_error` || resp.status === 403 || resp.status === 406) {
            // JSON output disabled on this instance: read its HTML results page instead.
            const htmlResp = await send(got.htmlUrl);
            const html = callCoreWasm<{ hits?: SearchItem[]; failure?: string }>('search_provider_html_reply', {
              provider: id,
              input,
              status: htmlResp.status,
              body: await htmlResp.text(),
            });
            if (!html.failure) reply = html;
          }
          span?.setAttribute('http.response.status_code', resp.status);
          if (reply.rateLimited) throw new SearchProviderRateLimitError(id, reply.retryAfterMs ?? 15_000);
          if (reply.failure) throw new Error(reply.failure);
          span?.setAttribute('search.result_count', reply.hits?.length ?? 0);
          return reply.hits ?? [];
        }
      }
      span?.setAttribute('http.response.status_code', resp.status);
      const reply = callCoreWasm<{ hits?: SearchItem[]; failure?: string; rateLimited?: boolean; retryAfterMs?: number }>(
        'search_provider_reply',
        { provider: id, input, status: resp.status, retryAfter: resp.headers.get('retry-after') ?? '', body: await resp.text() },
      );
      if (reply.rateLimited) throw new SearchProviderRateLimitError(id, reply.retryAfterMs ?? 15_000);
      if (reply.failure) throw new Error(reply.failure);
      span?.setAttribute('search.result_count', reply.hits?.length ?? 0);
      return reply.hits ?? [];
    };
    if (!tracer) return run();
    return tracer.withSpan(
      `edgefetch.search.${id}`,
      { kind: 3, attributes: { 'search.provider': id, 'http.request.method': req.method, 'url.full': sanitizeUrlForSpan(requestUrl) } },
      async (span) => {
        try {
          return await run(span);
        } catch (err) {
          span.setStatus(false, sanitizeErrorMessageForSpan(err, `${id}_error`));
          throw err;
        }
      },
    );
  });
}

function countMatching(lists: SearchList[], filters: SearchFilters): number {
  return callCoreWasm<{ matching: number }>('search_count', { lists, filters }).matching;
}

const initializedSearchCacheDbs = new WeakSet<D1Database>();
let searchCacheWriteCounter = 0;

async function ensureSearchCacheTable(metaDb: D1Database): Promise<void> {
  if (initializedSearchCacheDbs.has(metaDb)) return;
  await metaDb.batch([
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS search_cache (
        cache_key TEXT PRIMARY KEY,
        payload_json TEXT NOT NULL,
        created_at INTEGER NOT NULL,
        expires_at INTEGER NOT NULL
      )`,
    ),
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_search_cache_expires ON search_cache(expires_at)'),
  ]);
  initializedSearchCacheDbs.add(metaDb);
}

/** One provider's cached list, if no older than maxAgeMs and not expired. */
async function readCachedList(metaDb: D1Database, cacheKey: string, now: number, maxAgeMs: number): Promise<SearchItem[] | null> {
  try {
    await ensureSearchCacheTable(metaDb);
    const row = await metaDb
      .prepare('SELECT payload_json FROM search_cache WHERE cache_key = ? AND expires_at > ? AND created_at >= ? LIMIT 1')
      .bind(cacheKey, now, now - maxAgeMs)
      .first<{ payload_json: string }>();
    if (!row?.payload_json) return null;
    const parsed = JSON.parse(row.payload_json) as unknown;
    return Array.isArray(parsed) ? (parsed as SearchItem[]) : null;
  } catch {
    return null;
  }
}

/** Stores one provider's list for ttlMs (the query class's lifetime from Go). */
async function writeCachedList(metaDb: D1Database, cacheKey: string, items: SearchItem[], now: number, ttlMs: number): Promise<void> {
  if (ttlMs <= 0) return;
  try {
    await ensureSearchCacheTable(metaDb);
    const shouldPruneExpired = (++searchCacheWriteCounter & 15) === 1;
    const upsertStmt = metaDb
      .prepare(
        `INSERT INTO search_cache (cache_key, payload_json, created_at, expires_at)
         VALUES (?, ?, ?, ?)
         ON CONFLICT(cache_key) DO UPDATE SET
           payload_json = excluded.payload_json,
           created_at = excluded.created_at,
           expires_at = excluded.expires_at`,
      )
      .bind(cacheKey, JSON.stringify(items), now, now + ttlMs);
    if (shouldPruneExpired) {
      await metaDb.batch([metaDb.prepare('DELETE FROM search_cache WHERE expires_at <= ?').bind(now), upsertStmt]);
    } else {
      await upsertStmt.run();
    }
  } catch {
    // Cache persistence is best-effort and never fails a search call.
  }
}

/**
 * Wall-clock budget for `include_raw_content` enrichment. Live traces showed the unbounded extract fan-out (35 s batch,
 * 25 s HTML retry, then serial 40 s browser-auto renders per thin page) holding `search` calls open for 11-79 s while
 * the SERP itself returned in ~1 s. Pages that miss the budget keep their SERP snippet and simply omit `rawContent`.
 */
export const SEARCH_ENRICH_BUDGET_MS = 15_000;

/**
 * Live pages fetched per host during `include_raw_content` enrichment. Nodes fetch same-host URLs serially behind the
 * 2 s per-host politeness floor (measured ~2.5-4 s per page), so four results from one docs site consumed the whole
 * budget and three still came back empty. Further same-host results are served from the 1 h scrape cache when fresh,
 * and otherwise keep their SERP snippet, leaving the budget for distinct hosts that the nodes fetch in parallel.
 */
export const SEARCH_ENRICH_MAX_FETCH_PER_HOST = 2;

export async function executeSearchCall(params: {
  payload: SearchRequestPayload;
  env: SearchBindings;
  executeHubFetch: HubFetchExecutor;
  providerFetchFn?: typeof fetch;
  source?: string;
  userId?: string;
  tracer?: RequestTracer | TraceContext;
  /**
   * Whether this caller may make the hub fetch caller-chosen sites: the `site:`/include_domains edge-map crawl, the
   * Wikipedia direct-title guess and include_raw_content extraction. Pass false for a token holding crawl:read but
   * not crawl:fetch; search then answers from stored collections and external SERP providers only, and names the
   * skipped options in `unhonoredOptions`. Default true (callers already behind crawl:fetch).
   */
  allowLiveFetch?: boolean;
  /**
   * Strategy when the payload names no `mode`, `federate` or `providers`. Direct search surfaces (MCP `search`,
   * `/v1/search`, compat search) pass `'rrf'`: Serper and Brave in parallel, fused. Internal fan-out (agent loop, jobs)
   * keeps the Serper-first waterfall so it never queues behind Brave's 1 req/s pacing. `SEARCH_DEFAULT_MODE=waterfall`
   * forces the waterfall everywhere. The policy itself lives in Go (websearch.MakePlan).
   */
  defaultMode?: 'waterfall' | 'rrf';
}): Promise<{ status: number; via: string; body: Record<string, unknown> }> {
  const activeTracer = getActiveRequestTracer(params.tracer);
  const runSearchCall = async (): Promise<{ status: number; via: string; body: Record<string, unknown> }> => {
  const { payload, env, executeHubFetch, source = 'search', userId = 'owner' } = params;
  const isPrivateSearch = isPrivateRequestPayload(payload as Record<string, unknown>, userId);
  if (findCallerCookieRejection(payload).rejected) {
    return { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivateSearch) };
  }
  const allowLiveFetch = params.allowLiveFetch !== false;
  const providerFetchFn = params.providerFetchFn ?? fetch;
  const enforcePacing = params.providerFetchFn === undefined;
  const includeRawContent = Boolean(payload.include_raw_content ?? payload.includeRawContent);
  const dropPromptInjection = payload.checkPromptInjection === true;
  const rawChunksPer = payload.chunks_per_source ?? payload.chunksPerSource ?? 3;
  const chunksPerSource =
    typeof rawChunksPer === 'number' && Number.isFinite(rawChunksPer) ? Math.min(10, Math.max(1, Math.floor(rawChunksPer))) : 3;
  const visibilityMark = isPrivateSearch ? { visibility: 'private' as const } : {};

  // Stored collections the caller may read (auth scoping stays at the edge).
  const explicitCollectionsPassed = payload.collectionId !== undefined || Array.isArray(payload.collections) || payload.collections === false;
  const requestedCollections: string[] = [];
  const collectionDisplayMap = new Map<string, string>();
  const searchVisibility = isPrivateSearch ? 'private' : 'public';
  const collectionCandidates = [
    ...(typeof payload.collectionId === 'string' && payload.collectionId.trim() ? [payload.collectionId] : []),
    ...(Array.isArray(payload.collections) ? payload.collections : []),
  ];
  for (const c of collectionCandidates) {
    if (typeof c !== 'string' || !c.trim()) continue;
    const resolved = resolveUserCollectionId(c, userId, searchVisibility);
    if (!resolved.ok && resolved.status === 403) {
      return {
        status: 403,
        via: 'hub',
        body: { ok: false, ...visibilityMark, error: 'forbidden_collection', message: 'Unauthorized collectionId' },
      };
    }
    if (resolved.ok && !requestedCollections.includes(resolved.scopedId)) {
      requestedCollections.push(resolved.scopedId);
      collectionDisplayMap.set(resolved.scopedId, resolved.displayId);
    }
  }
  const hasD1Search = Boolean(env.SEARCH);
  // Always consult the edge-crawled default collection ($0) when SEARCH D1 is bound, unless the caller chose collections.
  if (hasD1Search && !explicitCollectionsPassed) {
    const defColl = resolveUserCollectionId('default', userId, searchVisibility);
    if (defColl.ok) {
      requestedCollections.push(defColl.scopedId);
      collectionDisplayMap.set(defColl.scopedId, defColl.displayId);
    }
  }

  const braveFlag = (env.SEARCH_DISABLE_BRAVE ?? '').trim();
  const searchStarted = Date.now();
  const monthCaps = searchMonthCaps(env);
  const monthSpent = Object.keys(monthCaps).length > 0 ? await readMonthSpend(env.META, searchStarted) : {};
  const plan = callCoreWasm<SearchPlan>('search_plan', {
    breakers: Object.fromEntries(providerBreakers),
    nowMs: searchStarted,
    monthCapUsd: monthCaps,
    monthSpentUsd: monthSpent ?? {},
    spendKnown: monthSpent !== null,
    payload,
    configured: configuredSearchProviders(env),
    cloudflareEngine: env.CLOUDFLARE_WEBSEARCH_PROVIDER ?? '',
    envDefaultMode: env.SEARCH_DEFAULT_MODE ?? '',
    braveDisabled: braveFlag === 'true' || braveFlag === '1',
    defaultMode: params.defaultMode ?? '',
    allowLiveFetch,
    collectionsRequested: hasD1Search ? requestedCollections.length : 0,
    hasCollectionSearch: hasD1Search,
  });
  if (!plan.ok) {
    if (plan.retryable) {
      // Operator hint stays in the Worker log; the client body only carries the stable error code.
      console.warn(
        JSON.stringify({
          event: plan.error,
          hint: 'web search has no provider: set SERPER_API_KEY, BRAVE_API_KEY, TAVILY_API_KEY or SEARXNG_URL, or bind the SEARCH D1 index',
        }),
      );
    }
    return {
      status: plan.status ?? 400,
      via: 'hub',
      body: {
        ok: false,
        ...(plan.status === 400 ? visibilityMark : {}),
        error: plan.error,
        message: plan.message,
        ...(plan.retryable ? { retryable: true } : {}),
      },
    };
  }
  for (const [id, st] of Object.entries(plan.breakers ?? {})) providerBreakers.set(id, st);
  const deadline = plan.timeoutMs ? searchStarted + plan.timeoutMs : 0;
  const callRecords: CallRecord[] = [...(plan.skipped ?? [])];
  let cacheOutcome = 'bypass';
  const query = plan.query;
  const maxResults = plan.maxResults;
  const unhonoredOptions: string[] = [...(plan.unhonored ?? [])];
  const filters: SearchFilters = {
    includeDomains: plan.effectiveIncludeDomains,
    excludeDomains: plan.excludeDomains,
    sitePrefixes: plan.edgeMap.sitePrefixes,
  };

  const collectionLists: SearchList[] = [];
  const edgeMapLists: SearchList[] = [];
  const edgeMapVia: string[] = [];
  const externalLists: SearchList[] = [];
  const externalVia: string[] = [];
  const providerErrors: Array<{ provider: string; error: string }> = [];
  const viaParts: string[] = [];

  // Tier 0a ($0): stored D1 FTS5 collections populated by EdgeFetch nodes.
  const runCollectionSearch = async () => {
    if (!hasD1Search || requestedCollections.length === 0) return;
    const idx = new D1FtsSearchIndex(env.SEARCH!);
    const ftsQuery = plan.edgeMap.filterTerms || query;
    const collTracer = getActiveRequestTracer() ?? activeTracer;
    await Promise.all(
      requestedCollections.slice(0, 5).map((coll) => {
        const execColl = async () => {
          try {
            const hits = await idx.searchCollection({
              collectionId: coll,
              query: ftsQuery,
              limit: maxResults * 3,
              ...(collTracer ? { tracer: collTracer } : {}),
            });
            const items = callCoreWasm<{ items: SearchItem[] }>('search_shape_collection', {
              hits: hits.map((h) => ({ url: h.url, title: h.title, heading: h.heading, snippet: h.snippet, text: h.text })),
              filters,
            }).items;
            if (items.length > 0 || explicitCollectionsPassed) {
              collectionLists.push({ provider: `collection:${collectionDisplayMap.get(coll) ?? coll}`, items });
            }
          } catch {
            // Ignore empty/uninitialized collection tables
          }
        };
        return collTracer ? collTracer.run(execColl) : execColl();
      }),
    );
  };

  // Tier 0b ($0): the target site's /llms.txt + sitemap when 1-2 domains are targeted.
  const runEdgeMapSearch = async () => {
    if (!plan.canEdgeMap) return;
    const mapTracer = getActiveRequestTracer() ?? activeTracer;
    const mapTargets = plan.edgeMap.siteUrls.length > 0 ? plan.edgeMap.siteUrls : plan.edgeMap.domains.map((d) => `https://${d}/`);
    await Promise.all(
      mapTargets.map((targetMapUrl) => {
        const execMap = async () => {
          let domain = targetMapUrl;
          try {
            domain = new URL(targetMapUrl).hostname;
          } catch {
            // keep the raw target
          }
          try {
            const mapOut = await executeMapCall({
              payload: {
                url: targetMapUrl,
                ...(plan.edgeMap.filterTerms ? { search: plan.edgeMap.filterTerms } : {}),
                limit: Math.max(10, maxResults * 2),
                fastEdgeMap: plan.hasExternal,
                target: payload.target ?? 'auto',
                ...(payload.site !== undefined ? { site: payload.site } : {}),
              },
              executeHubFetch,
              source: `${source}:edge-map`,
              ...(mapTracer ? { tracer: mapTracer } : {}),
            });
            if (mapOut.status === 200 && Array.isArray(mapOut.body.entries) && mapOut.body.entries.length > 0) {
              const items = callCoreWasm<{ items: SearchItem[] }>('search_shape_edgemap', {
                entries: mapOut.body.entries,
                spec: plan.edgeMap,
                hasExternal: plan.hasExternal,
                domain,
              }).items;
              if (items.length > 0) {
                edgeMapLists.push({ provider: `edge-map:${mapOut.via}`, items });
                edgeMapVia.push(`edge-map:${mapOut.via}`);
              }
            }
          } catch (e) {
            void e;
            providerErrors.push({ provider: `edge-map:${domain}`, error: 'unavailable' });
          }
        };
        return mapTracer ? mapTracer.run(execMap) : execMap();
      }),
    );
  };

  // Tier 1+: external search providers, in the plan's phases. Each provider's list is cached on its own (key: Go
  // websearch.CacheMaterial, hashed here) for the query class's lifetime; isolate pacing; Tavily as the fallback.
  const runExternalSearch = async () => {
    if (!plan.hasExternal) return;
    const useCache = !isPrivateSearch && Boolean(env.META) && plan.cacheMaxAgeMs > 0 && enforcePacing;
    const cacheStartMs = Date.now();
    let cacheHits = 0;
    let cacheMisses = 0;
    const freshExternal: SearchList[] = [];
    const providerTracer = getActiveRequestTracer() ?? activeTracer;
    const failed = new Set<string>();
    const runPhase = async (ids: string[]) => {
      const lists = await Promise.all(
        ids.map(async (id) => {
          const material = plan.cacheKeys?.[id];
          const cacheKey = useCache && material ? await sha256HexString(material) : '';
          if (cacheKey) {
            const cachedItems = await readCachedList(env.META!, cacheKey, Date.now(), plan.cacheMaxAgeMs);
            if (cachedItems) {
              cacheHits++;
              callRecords.push({ provider: id, ms: 0, hits: cachedItems.length, cached: true });
              return { provider: id, items: cachedItems, cached: true };
            }
          }
          const callStart = Date.now();
          let items: SearchItem[] = [];
          let raw = '';
          try {
            items = await callSearchProvider({
              id,
              input: plan.inputs[id]!,
              env,
              fetchFn: providerFetchFn,
              enforcePacing,
              tracer: providerTracer,
              deadline,
            });
          } catch (e) {
            failed.add(id);
            raw = e instanceof Error ? `${e.name}: ${e.message}` : String(e);
          }
          if (cacheKey) cacheMisses++;
          const rec: CallRecord = { provider: id, ms: Date.now() - callStart, hits: items.length, ...(raw ? { code: raw } : {}) };
          const health = callCoreWasm<{ state: BreakerState; breaker: string; code: string }>('search_record', {
            state: providerBreakers.get(id) ?? { failures: 0 },
            call: rec,
            nowMs: Date.now(),
          });
          providerBreakers.set(id, health.state);
          rec.breaker = health.breaker;
          if (raw) {
            rec.code = health.code;
            providerErrors.push({ provider: id, error: health.code });
          }
          callRecords.push(rec);
          if (!raw && cacheKey && items.length > 0) {
            await writeCachedList(env.META!, cacheKey, items, Date.now(), plan.cacheTtlMs);
          }
          return raw ? null : { provider: id, items, cached: false };
        }),
      );
      for (const l of lists) {
        if (!l) continue;
        freshExternal.push({ provider: l.provider, items: l.items });
        if (l.cached) cachedProviders.add(l.provider);
      }
    };
    const cachedProviders = new Set<string>();
    const thin = () => countMatching(freshExternal, filters) < plan.minSatisfiedHits;
    let calledAny = false;
    for (const phase of plan.phases) {
      if (plan.mode === 'waterfall' && calledAny && !thin()) break;
      if (deadline > 0 && Date.now() >= deadline) break;
      const ids = phase.filter(
        (id) => !(id === 'cloudflare' && plan.skipCloudflareUnlessCeramicFailed && !failed.has('ceramic')),
      );
      if (ids.length === 0) continue;
      calledAny = true;
      await runPhase(ids);
    }
    if (plan.fallback.length > 0 && thin() && !(deadline > 0 && Date.now() >= deadline)) await runPhase(plan.fallback);

    if (useCache) cacheOutcome = cacheHits > 0 && cacheMisses === 0 ? 'hit' : cacheHits > 0 ? 'partial' : 'miss';
    const cachedNames = freshExternal.filter((l) => cachedProviders.has(l.provider)).map((l) => l.provider);
    if (cachedNames.length > 0) {
      externalVia.push(`cache:d1(${cachedNames.join('+')})`);
      const extTracer = getActiveRequestTracer() ?? activeTracer;
      if (extTracer) {
        const cacheSpan = extTracer.startSpan('edgefetch.search.cache', {
          kind: 1,
          startTimeMs: cacheStartMs,
          attributes: {
            'db.system': 'sqlite',
            'cache.hit': true,
            'cache.tier': 'd1-search-cache',
            'search.cache.providers': cachedNames.join(','),
            'search.hit_count': freshExternal.filter((l) => cachedProviders.has(l.provider)).reduce((a, l) => a + l.items.length, 0),
          },
        });
        cacheSpan.setStatus(true);
        cacheSpan.end();
      }
    }
    for (const list of freshExternal) {
      externalLists.push(list);
      if (cachedProviders.has(list.provider)) continue;
      if (countMatching([list], filters) > 0 || !plan.canEdgeMap) externalVia.push(list.provider);
    }
  };

  // Run all tiers concurrently so edge-map (~1.5 s) and the SERP providers (~0.6 s) overlap. Once external providers
  // satisfy the plan, a still-running edge-map probe gets a 2.5 s grace window (Crawl-delay origins never stall search).
  const edgeMapPromise = runEdgeMapSearch();
  await Promise.all([runCollectionSearch(), runExternalSearch()]);
  const satisfiedExternalCount = countMatching(externalLists, filters);
  if (plan.hasExternal && satisfiedExternalCount >= Math.min(3, maxResults)) {
    await Promise.race([edgeMapPromise, new Promise<void>((r) => setTimeout(r, 2_500))]);
  } else {
    await edgeMapPromise;
  }

  const providerLists: SearchList[] = [...edgeMapLists, ...externalLists];
  for (const v of edgeMapVia) viaParts.push(v);
  if (satisfiedExternalCount > 0) for (const v of externalVia) viaParts.push(v);
  for (const cl of collectionLists) {
    providerLists.push(cl);
    if (cl.items.length > 0) viaParts.push(cl.provider);
  }
  if (viaParts.length === 0) {
    for (const v of externalVia) viaParts.push(v);
    if (viaParts.length === 0) for (const ext of externalLists) viaParts.push(ext.provider);
  }

  // Wikipedia: when no source returned an article, try the one /wiki/<Title> page Go derived from the query (never
  // Special:, /w/ or /api/).
  if (plan.wikipedia.resolver && allowLiveFetch && plan.wikipedia.guessUrl) {
    const preWiki = callCoreWasm<{ wikipediaArticles: number }>('search_count', {
      lists: [...externalLists, ...collectionLists],
      filters: { includeDomains: [], excludeDomains: [], sitePrefixes: [] },
    }).wikipediaArticles;
    if (preWiki === 0) {
      const guessUrl = plan.wikipedia.guessUrl;
      try {
        const guessRes = await executeHubFetch(
          payload.target === 'agent' || payload.target === 'container' ? payload.target : 'auto',
          JSON.stringify({
            maxSeconds: 20,
            options: { includeBody: true, respectRobots: true },
            requests: [{ id: 'wiki-guess-1', url: guessUrl, kind: 'page' }],
          }),
          typeof payload.site === 'string' && payload.site.trim() ? payload.site.trim() : undefined,
          `${source}:wiki-direct`,
          'off',
          false,
        );
        if (guessRes.status === 200) {
          const parsedGuess = JSON.parse(guessRes.bodyText) as { results?: Array<Record<string, unknown>> };
          const gItem = parsedGuess.results?.[0];
          if (gItem?.outcome === 'ok' && (typeof gItem.status !== 'number' || (gItem.status >= 200 && gItem.status < 300))) {
            const finalStr = typeof gItem.finalUrl === 'string' && gItem.finalUrl ? gItem.finalUrl : guessUrl;
            const parsedArt = parseWikipediaArticleUrl(finalStr);
            if (parsedArt) {
              providerLists.push({
                provider: `wikipedia-direct:${guessRes.via}`,
                items: [
                  {
                    url: parsedArt.canonicalUrl,
                    title: `${parsedArt.canonicalTitle} — Wikipedia`,
                    snippet: `Wikipedia (${parsedArt.lang}) article: ${parsedArt.canonicalTitle}`,
                  },
                ],
              });
              viaParts.push(`wikipedia-direct:${guessRes.via}`);
            }
          }
        }
      } catch {
        // Non-fatal fallback
      }
    }
  }

  // Reciprocal-rank fusion, filtering, snippet merging and locale dedupe (Go: websearch.Fuse).
  const pool = callCoreWasm<{ pool: FusedEntry[] }>('search_fuse', {
    lists: providerLists,
    filters,
    query,
    wikipediaResolver: plan.wikipedia.resolver,
    maxResults,
  }).pool;

  // Optional cross-encoder rerank of the fused head (Go builds the request and blends the reply; this only sends it).
  // Any failure keeps the fused order and is reported in `rerank.fallback`.
  const spentUsd = callRecords.reduce((acc, c) => acc + (typeof c.costUsd === 'number' && Number.isFinite(c.costUsd) ? c.costUsd : 0), 0);
  const budgetBlocksRerank = typeof plan.budgetUsd === 'number' && plan.budgetUsd > 0 && spentUsd + 0.0005 > plan.budgetUsd + 1e-12;
  const requestedRerank = resolveSearchRerankModel(payload.rerank, env);
  const rerankChoice = env.OPENROUTER_API_KEY?.trim() && !budgetBlocksRerank ? requestedRerank : null;
  let rerankInfo: { model: string; applied: boolean; candidates: number; latencyMs: number; fallback?: string } | undefined;
  let rerankOrder: number[] | undefined;
  let rerankScores: number[] | undefined;
  if (requestedRerank?.explicit && !rerankChoice) unhonoredOptions.push('rerank');
  if (requestedRerank?.explicit && budgetBlocksRerank) {
    rerankInfo = { model: requestedRerank.model, applied: false, candidates: 0, latencyMs: 0, fallback: 'budget_exhausted' };
  }
  if (rerankChoice && pool.length >= 2) {
    const rerankStarted = Date.now();
    let fallback: string | undefined;
    let candidateCount = 0;
    const prep = callCoreWasm<{ ok: boolean; body?: string; n?: number; endpoint?: string; error?: string }>('rerank_prepare', {
      model: rerankChoice.model,
      query,
      candidates: pool.slice(0, 25).map((e) => ({ title: e.title, url: e.url, snippet: e.content })),
    });
    if (prep.ok && prep.body && prep.n && prep.endpoint) {
      candidateCount = prep.n;
      try {
        const resp = await providerFetchFn(prep.endpoint, {
          method: 'POST',
          headers: { Authorization: `Bearer ${env.OPENROUTER_API_KEY!.trim()}`, 'Content-Type': 'application/json' },
          body: prep.body,
          signal: AbortSignal.timeout(SEARCH_RERANK_TIMEOUT_MS),
        });
        if (resp.ok) {
          const blend = callCoreWasm<{ ok: boolean; order?: number[]; scores?: number[]; error?: string }>('rerank_blend', {
            n: prep.n,
            reply: await resp.text(),
            weight: 0,
          });
          if (blend.ok && blend.order && blend.scores && blend.order.length === prep.n) {
            rerankOrder = blend.order;
            rerankScores = blend.scores;
          } else {
            fallback = blend.error ?? 'invalid_reply';
          }
        } else {
          fallback = `http_${resp.status}`;
        }
      } catch (err) {
        fallback = err instanceof Error && err.name === 'TimeoutError' ? 'timeout' : 'request_failed';
      }
    } else {
      fallback = prep.error ?? 'prepare_failed';
      if (rerankChoice.explicit) unhonoredOptions.push('rerank');
    }
    rerankInfo = {
      model: rerankChoice.model,
      applied: rerankOrder !== undefined,
      candidates: candidateCount,
      latencyMs: Date.now() - rerankStarted,
      ...(fallback ? { fallback } : {}),
    };
    setActiveSpanAttribute('search.rerank.model', rerankChoice.model, activeTracer ?? undefined);
    setActiveSpanAttribute('search.rerank.applied', rerankInfo.applied, activeTracer ?? undefined);
    setActiveSpanAttribute('search.rerank.latency_ms', rerankInfo.latencyMs, activeTracer ?? undefined);
    if (fallback) setActiveSpanAttribute('search.rerank.fallback', fallback, activeTracer ?? undefined);
  }

  // Top results with scores (blended when reranked, else RRF normalized to 0.95 at the top) — Go: websearch.Finalize.
  const results = callCoreWasm<{ results: SearchResultEntry[] }>('search_finalize', {
    pool,
    maxResults,
    order: rerankOrder ?? [],
    scores: rerankScores ?? [],
    diversity: plan.diversity,
    detail: plan.detail,
  }).results;
  const waterfallMode = plan.mode === 'waterfall';

  let via = viaParts.join('+') || providerLists.map((p) => p.provider).join('+') || 'search';

  // Optional live page fetch + BM25 chunk reranking — ALWAYS prioritizing HAOS EdgeFetch nodes (`target: "auto"` -> `agent:site-*` first!).
  if (includeRawContent && allowLiveFetch && results.length > 0) {
    const extractOut = await executeExtractCall({
      payload: {
        urls: results.map((r) => r.url),
        query,
        chunksPerSource,
        includeRawContent: true,
        maxAgeMs: 3_600_000,
        ephemeral: true,
        ...(isPrivateSearch ? { visibility: 'private' as const } : {}),
        target: payload.target ?? 'auto',
        site: payload.site,
      },
      env,
      executeHubFetch,
      source: `${source}:enrich`,
      budgetMs: SEARCH_ENRICH_BUDGET_MS,
      maxFetchPerHost: SEARCH_ENRICH_MAX_FETCH_PER_HOST,
      userId,
      ...(activeTracer ? { tracer: activeTracer } : {}),
    });
    if (extractOut.status === 200 && Array.isArray(extractOut.body.results)) {
      via = `${via}+${extractOut.via}`;
      const extByUrl = new Map<string, Record<string, unknown>>();
      for (const er of extractOut.body.results as Array<Record<string, unknown>>) {
        if (typeof er.url === 'string') extByUrl.set(er.url, er);
      }
      for (const resItem of results) {
        const enriched = extByUrl.get(resItem.url);
        if (enriched) {
          if (typeof enriched.rawContent === 'string') resItem.rawContent = enriched.rawContent;
          if (Array.isArray(enriched.chunks)) resItem.chunks = enriched.chunks;
        }
      }
    }
  }

  // Search results are third-party text an agent will read. Flag the ones carrying prompt-injection directives
  // (title, snippet and any fetched page text, scanned by the Go detector via WASM); drop them on request.
  let promptInjectionFlagged = 0;
  for (const r of results) {
    const scanText = [r.title, r.content, r.rawContent ?? ''].filter(Boolean).join('\n');
    if (!scanText) continue;
    const pi = detectPromptInjection({ markdown: scanText });
    if (pi.detected) {
      r.promptInjection = { detected: true, triggers: pi.triggers };
      promptInjectionFlagged++;
    }
  }
  const returnedResults = dropPromptInjection ? results.filter((r) => !r.promptInjection) : results;
  setActiveSpanAttribute('search.prompt_injection_flagged', promptInjectionFlagged, activeTracer ?? undefined);

  const cachedFlag = Boolean(viaParts.some((v) => v.startsWith('cache:d1')));
  const summary = callCoreWasm<{
    mode: string;
    class?: string;
    cache: string;
    providers: CallRecord[];
    rerankModel?: string;
    rerankMs?: number;
    totalMs: number;
    costUsd: number;
    resultCount: number;
    trace: Array<Record<string, unknown>>;
  }>('search_summarize', {
    mode: plan.mode,
    class: plan.class,
    cache: cacheOutcome,
    calls: callRecords,
    ...(rerankInfo ? { rerankModel: rerankInfo.model, rerankMs: rerankInfo.latencyMs, rerankApplied: rerankInfo.applied } : {}),
    totalMs: Date.now() - searchStarted,
    resultCount: returnedResults.length,
  });
  if (env.META && !isPrivateSearch) {
    await writeSearchTelemetry(env.META, await sha256HexString(query.toLowerCase()), summary);
  }
  setActiveSpanAttribute('search.mode', waterfallMode ? 'waterfall' : 'rrf', activeTracer ?? undefined);
  setActiveSpanAttribute('search.query_length', query.length, activeTracer ?? undefined);
  setActiveSpanAttribute('search.cached', cachedFlag, activeTracer ?? undefined);
  setActiveSpanAttribute('search.result_count', results.length, activeTracer ?? undefined);

  return {
    status: 200,
    via,
    body: {
      ok: true,
      ...(isPrivateSearch ? { visibility: 'private' as const } : {}),
      query,
      cached: cachedFlag,
      results: returnedResults,
      ...(promptInjectionFlagged > 0
        ? {
            promptInjection: {
              flagged: promptInjectionFlagged,
              ...(dropPromptInjection ? { dropped: promptInjectionFlagged } : {}),
            },
          }
        : {}),
      ...(unhonoredOptions.length > 0 ? { unhonoredOptions } : {}),
      ...(providerErrors.length > 0 ? { providerErrors } : {}),
      ...(rerankInfo ? { rerank: rerankInfo } : {}),
      class: plan.class,
      costUsd: summary.costUsd,
      trace: summary.trace,
    },
  };
  };
  return activeTracer ? activeTracer.run(runSearchCall) : runSearchCall();
}
