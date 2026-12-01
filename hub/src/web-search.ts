/**
 * Unified Edge-First & Multi-Provider Web Search (`POST /v1/search` + MCP `search`).
 *
 * Politeness & Edge-First Priority Policy (strictly enforced):
 *  1. Search-engine HTML SERP scraping is NEVER routed through HAOS residential agents (preserving residential IP
 *     reputation and respecting search-engine ToS). Open-web discovery uses official JSON APIs ONLY:
 *     - Serper.dev Google SERP API (`SERPER_API_KEY`, capped at `num: 10` = 1 credit)
 *     - Brave Search API (`BRAVE_API_KEY`, politely paced + Retry-After aware)
 *     - Tavily Search API (`TAVILY_API_KEY`, `search_depth: "basic"` = 1 credit automatic fallback)
 *     - Optional self-hosted SearXNG JSON endpoint (`SEARXNG_URL`)
 *  2. Edge & Local Zero-Cost Priority Tiers ALWAYS run first when applicable:
 *     - Private `SEARCH` D1 FTS5 corpus (`collection:default` + requested collections) indexed from pages/PDFs crawled
 *       by EdgeFetch HAOS nodes ($0).
 *     - Direct HAOS Edge-Node Domain Map (`edge-map` via `executeMapCall` over `/llms.txt` + `/sitemap.xml`, $0) when
 *       a query scopes to 1-2 specific domains (`site:example.com` or `include_domains`).
 *     - 24-hour `META` D1 external SERP cache (`search_cache`, $0) so repeated queries never burn duplicate API credits.
 *  3. Results across active sources are canonicalized (`utm_*`/`gclid`/`fbclid` stripped), merged with Reciprocal Rank
 *     Fusion (RRF, `k = 60`), filtered by `include_domains` / `exclude_domains`, and optionally enriched with live page
 *     & PDF content (`include_raw_content`) fetched politely through HAOS EdgeFetch nodes first (`target: "auto"`).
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
import { decodeHtmlEntities } from './scrape';
import { detectPromptInjection } from './scrape-advanced';
import { D1FtsSearchIndex, executeExtractCall, resolveUserCollectionId } from './search-index';
import { callCoreWasm } from './wasm-bridge';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  isPrivateRequestPayload,
  type OptionalStorageBindings,
} from './storage';
import {
  buildWikipediaDirectTitleGuessUrl,
  extractWikipediaLangFromHost,
  isWikipediaHost,
  normalizeWikipediaLang,
  parseWikipediaArticleUrl,
} from './wikipedia';

const RRF_K = 60;
const DEFAULT_SEARCH_CACHE_MAX_AGE_MS = 24 * 60 * 60 * 1_000; // 24h SERP cache
const BRAVE_MIN_GAP_MS = 1_050; // Polite 1 req/s pacing for Brave Search API
const DEFAULT_PROVIDER_GAP_MS = 50;
const DEFAULT_429_COOLDOWN_MS = 15_000;
const MAX_429_COOLDOWN_MS = 300_000;

const TRACKING_QUERY_PARAMS = new Set([
  'utm_source',
  'utm_medium',
  'utm_campaign',
  'utm_term',
  'utm_content',
  'utm_id',
  'gclid',
  'fbclid',
  'msclkid',
  'mc_cid',
  'mc_eid',
  '_hsenc',
  '_hsmi',
]);

const SAFE_DOMAIN_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/i;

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
 * Resolves the rerank model for one search: `rerank: false` disables it, a string names a model (validated by Go
 * against the allowlist), `true` uses the operator default (or Go's default model), and an omitted option uses
 * SEARCH_RERANK_MODEL. Returns null when reranking is off or no OpenRouter key is bound.
 */
function resolveSearchRerankModel(raw: unknown, env: SearchBindings): { model: string; explicit: boolean } | null {
  if (raw === false || !env.OPENROUTER_API_KEY?.trim()) return null;
  const operatorDefault = env.SEARCH_RERANK_MODEL?.trim() ?? '';
  if (typeof raw === 'string' && raw.trim()) return { model: raw.trim(), explicit: true };
  if (raw === true) return { model: operatorDefault || 'cohere/rerank-5-fast', explicit: true };
  return operatorDefault ? { model: operatorDefault, explicit: false } : null;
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

interface RawSearchHit {
  url: string;
  /** Provider's own URL when canonicalization changed its path (see `searchResultFetchUrl`); `url` stays the dedupe key. */
  fetchUrl?: string;
  title: string;
  snippet: string;
  isFiller?: boolean;
  rrfWeight?: number;
}

const EDGE_MAP_QUERY_STOPWORDS = new Set([
  'the',
  'and',
  'for',
  'with',
  'from',
  'into',
  'that',
  'this',
  'how',
  'what',
  'when',
  'where',
  'using',
]);

function safeDecodeURIComponent(raw: string): string {
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

function stripProviderInlineTagsLinear(raw: string): string {
  if (!raw.includes('<')) return raw;
  let out = '';
  let i = 0;
  while (i < raw.length) {
    const lt = raw.indexOf('<', i);
    if (lt < 0) {
      out += raw.slice(i);
      break;
    }
    out += raw.slice(i, lt);
    const gt = raw.indexOf('>', lt + 1);
    if (gt < 0) {
      out += raw.slice(lt);
      break;
    }
    out += ' ';
    i = gt + 1;
  }
  return out;
}

function cleanProviderText(raw: string | undefined): string {
  if (!raw) return '';
  return decodeHtmlEntities(stripProviderInlineTagsLinear(raw))
    .replace(/[\u200b\u200e\u200f\ufeff]/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

/**
 * Per-result snippet ceiling. Upstream engines return ~150-char descriptions; one more excerpt and a date give an
 * answer extractor the context it lacked (currency, round type, "latest") while staying far below full-page text.
 */
export const SEARCH_SNIPPET_MAX_CHARS = 1_200;

function capSnippetChars(text: string): string {
  if (text.length <= SEARCH_SNIPPET_MAX_CHARS) return text;
  const cut = text.lastIndexOf(' ', SEARCH_SNIPPET_MAX_CHARS - 1);
  return `${text.slice(0, cut > SEARCH_SNIPPET_MAX_CHARS * 0.6 ? cut : SEARCH_SNIPPET_MAX_CHARS - 1).trimEnd()}…`;
}

/**
 * Appends the excerpts of `extra` (joined with " … ") that `base` does not already contain, then caps the result.
 * Excerpt-level dedupe matters when two engines quote the same sentence among different ones.
 */
export function mergeSnippetText(base: string, extra: string): string {
  const b = base.trim();
  const e = extra.trim();
  if (!e) return b;
  if (!b) return capSnippetChars(e);
  const el = e.toLowerCase();
  if (el.includes(b.toLowerCase())) return capSnippetChars(e);
  let out = b;
  for (const seg of e.split(' … ')) {
    const s = seg.trim();
    if (!s || out.toLowerCase().includes(s.toLowerCase())) continue;
    if (out.length >= SEARCH_SNIPPET_MAX_CHARS) break;
    out = `${out} … ${s}`;
  }
  return capSnippetChars(out);
}

/**
 * Builds a result snippet from a provider's description plus any extra excerpts, prefixed with the publication date
 * when the provider gives an absolute one. Relative ages ("2 days ago") are dropped: they go stale in caches.
 */
export function composeSnippet(date: string | undefined, parts: Array<string | undefined>): string {
  let text = '';
  for (const p of parts) {
    if (p) text = mergeSnippetText(text, p);
  }
  const d = (date ?? '').trim();
  if (!text || !d || !/\b(?:19|20)\d{2}\b/.test(d)) return text;
  return capSnippetChars(`${d} — ${text}`);
}

/** Brave's `page_age` is ISO 8601; keep the calendar date only. */
function braveAbsoluteDate(pageAge: unknown, age: unknown): string | undefined {
  if (typeof pageAge === 'string' && /^\d{4}-\d{2}-\d{2}/.test(pageAge)) return pageAge.slice(0, 10);
  if (typeof age === 'string' && /\b(?:19|20)\d{2}\b/.test(age)) return cleanProviderText(age);
  return undefined;
}

function humanizeUrlTitle(urlStr: string): string {
  try {
    const u = new URL(urlStr);
    const segments = u.pathname
      .split('/')
      .map((s) => safeDecodeURIComponent(s).trim())
      .filter((s) => s && !/^index\.[a-z0-9]+$/i.test(s))
      .slice(-4)
      .map((seg) =>
        seg
          .replace(/\.[a-z0-9]{1,5}$/i, '')
          .replace(/[-_]+/g, ' ')
          .replace(/\b[a-z]/g, (ch) => ch.toUpperCase()),
      );
    if (segments.length === 0) return u.hostname;
    return `${segments.join(' › ')} — ${u.hostname}`;
  } catch {
    return urlStr;
  }
}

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
}

function parseRetryAfterHeaderMs(raw: string | null): number {
  if (!raw) return DEFAULT_429_COOLDOWN_MS;
  const trimmed = raw.trim();
  const secs = Number(trimmed);
  if (Number.isFinite(secs) && secs > 0) {
    return Math.min(MAX_429_COOLDOWN_MS, Math.max(2_000, Math.ceil(secs * 1_000)));
  }
  const parsedDate = Date.parse(trimmed);
  if (Number.isFinite(parsedDate)) {
    const delta = parsedDate - Date.now();
    if (delta > 0) return Math.min(MAX_429_COOLDOWN_MS, Math.max(2_000, delta));
  }
  return DEFAULT_429_COOLDOWN_MS;
}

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

async function runWithProviderSpan<T>(params: {
  tracer?: RequestTracer | null;
  provider: 'serper' | 'brave' | 'tavily' | 'searxng' | 'cloudflare' | 'ceramic';
  method: 'GET' | 'POST';
  requestUrl: string;
  fn: (span?: ActiveSpanHandle) => Promise<T>;
}): Promise<T> {
  const { tracer, provider, method, requestUrl, fn } = params;
  if (!tracer) return fn();
  return tracer.withSpan(
    `edgefetch.search.${provider}`,
    {
      kind: 3,
      attributes: {
        'search.provider': provider,
        'http.request.method': method,
        'url.full': sanitizeUrlForSpan(requestUrl),
      },
    },
    async (span) => {
      try {
        return await fn(span);
      } catch (err) {
        span.setStatus(false, sanitizeErrorMessageForSpan(err, `${provider}_error`));
        throw err;
      }
    },
  );
}

export function canonicalizeSearchResultUrl(rawUrl: string): string | null {
  try {
    const parsed = new URL(rawUrl.trim());
    if (parsed.protocol !== 'https:') return null;
    if (parsed.username || parsed.password) return null;
    parsed.hash = '';
    parsed.hostname = parsed.hostname.toLowerCase().replace(/\.+$/, '');
    for (const key of [...parsed.searchParams.keys()]) {
      if (TRACKING_QUERY_PARAMS.has(key.toLowerCase()) || key.toLowerCase().startsWith('utm_')) {
        parsed.searchParams.delete(key);
      }
    }
    if (parsed.pathname.length > 1 && parsed.pathname.endsWith('/')) {
      parsed.pathname = parsed.pathname.replace(/\/+$/, '');
    }
    return parsed.toString();
  } catch {
    return null;
  }
}

/**
 * The URL to fetch/return for a provider hit whose canonical dedupe key dropped a trailing slash. Docs sites commonly
 * serve `/page/` and 301 `/page` to it; fetching the slashless key costs a redirect plus a full same-host politeness
 * pause (~2-4 s live per page) before the first real byte. Returns `undefined` when the canonical URL is already exact.
 */
export function searchResultFetchUrl(rawUrl: string, canon: string): string | undefined {
  try {
    const raw = new URL(rawUrl.trim());
    if (raw.pathname.length <= 1 || !raw.pathname.endsWith('/')) return undefined;
    const fetchUrl = new URL(canon);
    if (fetchUrl.pathname.endsWith('/')) return undefined;
    fetchUrl.pathname = `${fetchUrl.pathname}/`;
    return fetchUrl.toString();
  } catch {
    return undefined;
  }
}

function normalizeDomainList(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .map((d) => (typeof d === 'string' ? d.trim().toLowerCase().replace(/^\*\./, '').replace(/\.+$/, '') : ''))
    .filter((d) => SAFE_DOMAIN_RE.test(d))
    .slice(0, 30);
}

function hostMatchesDomainRule(hostname: string, domains: string[]): boolean {
  const h = hostname.toLowerCase().replace(/\.+$/, '');
  return domains.some((d) => h === d || h.endsWith(`.${d}`));
}

function urlMatchesSitePrefixes(urlStr: string, sitePrefixes: string[]): boolean {
  if (sitePrefixes.length === 0) return true;
  const lower = urlStr.toLowerCase();
  return sitePrefixes.some(
    (p) => lower === p || lower.startsWith(`${p}/`) || lower.startsWith(`${p}?`) || lower.startsWith(`${p}.`),
  );
}

export function extractEdgeMapDomains(
  query: string,
  includeDomains: string[],
): { domains: string[]; siteDomains: string[]; siteUrls: string[]; sitePrefixes: string[]; filterTerms: string } {
  const siteMatches: string[] = [];
  const siteUrls: string[] = [];
  const sitePrefixes: string[] = [];
  const stripped = query
    .replace(/\bsite:([A-Za-z0-9.-]+\.[A-Za-z]{2,})((?:\/[^\s"')]*)?)/gi, (_m, dom: string, rawPath = '') => {
      const clean = dom.toLowerCase().replace(/^\*\./, '').replace(/\.+$/, '');
      if (SAFE_DOMAIN_RE.test(clean)) {
        if (!siteMatches.includes(clean)) siteMatches.push(clean);
        const cleanPath = rawPath.replace(/[.,;:!?]+$/, '').replace(/\/+$/, '');
        const targetUrl = cleanPath ? `https://${clean}${cleanPath}/` : `https://${clean}/`;
        if (!siteUrls.includes(targetUrl)) siteUrls.push(targetUrl);
        if (cleanPath) {
          const prefix = `https://${clean}${cleanPath}`.toLowerCase();
          if (!sitePrefixes.includes(prefix)) sitePrefixes.push(prefix);
        }
      }
      return ' ';
    })
    .replace(/\s+/g, ' ')
    .trim();

  const combined = [...new Set([...siteMatches, ...includeDomains])];
  if (combined.length === 0 || combined.length > 2) {
    return { domains: [], siteDomains: siteMatches, siteUrls: [], sitePrefixes, filterTerms: stripped };
  }
  const mapUrls = [
    ...siteUrls,
    ...includeDomains.filter((d) => !siteMatches.includes(d)).map((d) => `https://${d}/`),
  ].slice(0, 2);
  return { domains: combined, siteDomains: siteMatches, siteUrls: mapUrls, sitePrefixes, filterTerms: stripped };
}

function mapBraveFreshness(timeRange: string): string | undefined {
  switch (timeRange) {
    case 'day':
    case 'd':
      return 'pd';
    case 'week':
    case 'w':
      return 'pw';
    case 'month':
    case 'm':
      return 'pm';
    case 'year':
    case 'y':
      return 'py';
    default:
      return undefined;
  }
}

function mapSerperTbs(timeRange: string): string | undefined {
  switch (timeRange) {
    case 'day':
    case 'd':
      return 'qdr:d';
    case 'week':
    case 'w':
      return 'qdr:w';
    case 'month':
    case 'm':
      return 'qdr:m';
    case 'year':
    case 'y':
      return 'qdr:y';
    default:
      return undefined;
  }
}

function mapStandardTimeRange(timeRange: string): 'day' | 'week' | 'month' | 'year' | undefined {
  switch (timeRange) {
    case 'day':
    case 'd':
      return 'day';
    case 'week':
    case 'w':
      return 'week';
    case 'month':
    case 'm':
      return 'month';
    case 'year':
    case 'y':
      return 'year';
    default:
      return undefined;
  }
}

async function querySerperWebSearch(params: {
  apiKey: string;
  query: string;
  includeDomains: string[];
  timeRange: string;
  fetchFn: typeof fetch;
  tracer?: RequestTracer | null;
}): Promise<RawSearchHit[]> {
  const { apiKey, query, includeDomains, timeRange, fetchFn, tracer } = params;
  const hasInlineSite = /\bsite:/i.test(query);
  const effectiveQuery =
    !hasInlineSite && includeDomains.length === 1 ? `site:${includeDomains[0]} ${query}` : query;
  const tbs = mapSerperTbs(timeRange);
  const endpoint = 'https://google.serper.dev/search';

  return runWithProviderSpan({
    tracer,
    provider: 'serper',
    method: 'POST',
    requestUrl: endpoint,
    fn: async (span) => {
      const resp = await fetchFn(endpoint, {
        method: 'POST',
        headers: {
          accept: 'application/json',
          'content-type': 'application/json',
          'x-api-key': apiKey,
        },
        // Strictly cap `num: 10` so every Serper query consumes 1 credit ($0.001) instead of 2 credits!
        body: JSON.stringify({
          q: effectiveQuery,
          num: 10,
          ...(tbs ? { tbs } : {}),
        }),
        signal: AbortSignal.timeout(12_000),
      });
      span?.setAttribute('http.response.status_code', resp.status);
      if (resp.status === 429) {
        const retryMs = parseRetryAfterHeaderMs(resp.headers.get('retry-after'));
        await resp.body?.cancel().catch(() => undefined);
        throw new SearchProviderRateLimitError('serper', retryMs);
      }
      if (!resp.ok) {
        await resp.body?.cancel().catch(() => undefined);
        throw new Error(`serper_http_${resp.status}`);
      }

      const json = (await resp.json()) as {
        knowledgeGraph?: { title?: string; website?: string; description?: string };
        organic?: Array<{ link?: string; title?: string; snippet?: string; date?: string }>;
      };
      const out: RawSearchHit[] = [];
      if (typeof json.knowledgeGraph?.website === 'string') {
        const canon = canonicalizeSearchResultUrl(json.knowledgeGraph.website);
        if (canon) {
          out.push({
            url: canon,
            title: cleanProviderText(json.knowledgeGraph.title) || humanizeUrlTitle(canon),
            snippet: cleanProviderText(json.knowledgeGraph.description),
          });
        }
      }
      for (const r of json.organic ?? []) {
        if (typeof r.link !== 'string') continue;
        const canon = canonicalizeSearchResultUrl(r.link);
        if (!canon) continue;
        const fetchUrl = searchResultFetchUrl(r.link, canon);
        out.push({
          url: canon,
          ...(fetchUrl ? { fetchUrl } : {}),
          title: cleanProviderText(r.title) || humanizeUrlTitle(canon),
          snippet: composeSnippet(cleanProviderText(r.date), [cleanProviderText(r.snippet)]),
        });
      }
      span?.setAttribute('search.result_count', out.length);
      return out;
    },
  });
}

async function queryBraveWebSearch(params: {
  apiKey: string;
  query: string;
  count: number;
  timeRange: string;
  fetchFn: typeof fetch;
  tracer?: RequestTracer | null;
}): Promise<RawSearchHit[]> {
  const { apiKey, query, count, timeRange, fetchFn, tracer } = params;
  const u = new URL('https://api.search.brave.com/res/v1/web/search');
  u.searchParams.set('q', query);
  u.searchParams.set('count', String(Math.min(20, Math.max(1, count))));
  const freshness = mapBraveFreshness(timeRange);
  if (freshness) u.searchParams.set('freshness', freshness);
  const plainRequestUrl = u.toString();
  // Up to 5 extra excerpts per result. Plans without the feature ignore it; a 400/422 retries without it below.
  u.searchParams.set('extra_snippets', 'true');
  const requestUrl = u.toString();

  return runWithProviderSpan({
    tracer,
    provider: 'brave',
    method: 'GET',
    requestUrl,
    fn: async (span) => {
      const braveGet = (target: string) =>
        fetchFn(target, {
          method: 'GET',
          headers: {
            accept: 'application/json',
            'x-subscription-token': apiKey,
          },
          signal: AbortSignal.timeout(12_000),
        });
      let resp = await braveGet(requestUrl);
      if (resp.status === 400 || resp.status === 422) {
        await resp.body?.cancel().catch(() => undefined);
        resp = await braveGet(plainRequestUrl);
      }
      span?.setAttribute('http.response.status_code', resp.status);
      if (resp.status === 429) {
        const retryMs = parseRetryAfterHeaderMs(resp.headers.get('retry-after'));
        await resp.body?.cancel().catch(() => undefined);
        throw new SearchProviderRateLimitError('brave', retryMs);
      }
      if (!resp.ok) {
        await resp.body?.cancel().catch(() => undefined);
        throw new Error(`brave_http_${resp.status}`);
      }
      const json = (await resp.json()) as {
        web?: {
          results?: Array<{
            url?: string;
            title?: string;
            description?: string;
            extra_snippets?: unknown;
            page_age?: unknown;
            age?: unknown;
          }>;
        };
      };
      const out: RawSearchHit[] = [];
      for (const r of json.web?.results ?? []) {
        if (typeof r.url !== 'string') continue;
        const canon = canonicalizeSearchResultUrl(r.url);
        if (!canon) continue;
        const fetchUrl = searchResultFetchUrl(r.url, canon);
        const extras = Array.isArray(r.extra_snippets)
          ? r.extra_snippets
              .filter((s): s is string => typeof s === 'string')
              .slice(0, 5)
              .map((s) => cleanProviderText(s))
          : [];
        out.push({
          url: canon,
          ...(fetchUrl ? { fetchUrl } : {}),
          title: cleanProviderText(r.title) || humanizeUrlTitle(canon),
          snippet: composeSnippet(braveAbsoluteDate(r.page_age, r.age), [cleanProviderText(r.description), ...extras]),
        });
      }
      span?.setAttribute('search.result_count', out.length);
      return out;
    },
  });
}

async function queryTavilyWebSearch(params: {
  apiKey: string;
  query: string;
  count: number;
  includeDomains: string[];
  excludeDomains: string[];
  timeRange: string;
  fetchFn: typeof fetch;
  tracer?: RequestTracer | null;
}): Promise<RawSearchHit[]> {
  const { apiKey, query, count, includeDomains, excludeDomains, timeRange, fetchFn, tracer } = params;
  const tr = mapStandardTimeRange(timeRange);
  const endpoint = 'https://api.tavily.com/search';

  return runWithProviderSpan({
    tracer,
    provider: 'tavily',
    method: 'POST',
    requestUrl: endpoint,
    fn: async (span) => {
      const resp = await fetchFn(endpoint, {
        method: 'POST',
        headers: {
          accept: 'application/json',
          authorization: `Bearer ${apiKey}`,
          'content-type': 'application/json',
        },
        // Strictly `search_depth: "basic"` (1 credit) so fallback queries cost half of `advanced` (2 credits).
        body: JSON.stringify({
          query,
          max_results: Math.min(10, Math.max(1, count)),
          search_depth: 'basic',
          ...(includeDomains.length > 0 ? { include_domains: includeDomains } : {}),
          ...(excludeDomains.length > 0 ? { exclude_domains: excludeDomains } : {}),
          ...(tr ? { time_range: tr } : {}),
        }),
        signal: AbortSignal.timeout(15_000),
      });
      span?.setAttribute('http.response.status_code', resp.status);
      if (resp.status === 429) {
        const retryMs = parseRetryAfterHeaderMs(resp.headers.get('retry-after'));
        await resp.body?.cancel().catch(() => undefined);
        throw new SearchProviderRateLimitError('tavily', retryMs);
      }
      if (!resp.ok) {
        await resp.body?.cancel().catch(() => undefined);
        throw new Error(`tavily_http_${resp.status}`);
      }
      const json = (await resp.json()) as {
        results?: Array<{ url?: string; title?: string; content?: string }>;
      };
      const out: RawSearchHit[] = [];
      for (const r of json.results ?? []) {
        if (typeof r.url !== 'string') continue;
        const canon = canonicalizeSearchResultUrl(r.url);
        if (!canon) continue;
        const fetchUrl = searchResultFetchUrl(r.url, canon);
        out.push({
          url: canon,
          ...(fetchUrl ? { fetchUrl } : {}),
          title: cleanProviderText(r.title) || humanizeUrlTitle(canon),
          snippet: cleanProviderText(r.content),
        });
      }
      span?.setAttribute('search.result_count', out.length);
      return out;
    },
  });
}

const CF_WEBSEARCH_PROVIDERS = new Set(['ceramic', 'exa', 'linkup']);

/** True when the Cloudflare Web Search API is configured (Workers AI binding, or account id + API token for REST). */
export function hasCloudflareWebSearch(env: SearchBindings): boolean {
  return (
    typeof env.AI?.websearch === 'function' ||
    Boolean(env.CLOUDFLARE_ACCOUNT_ID?.trim() && env.CLOUDFLARE_WEBSEARCH_API_TOKEN?.trim())
  );
}

/**
 * Cloudflare Web Search API (AI Gateway; Ceramic.ai by default, or Exa / Linkup). Returns at most 10 results with
 * `{url, title, description}`; it documents no domain filter, date filter or `site:` operator support, so callers only
 * use it for unscoped queries. Billed via AI Gateway credits unless a BYOK alias is configured on the gateway.
 */
export async function queryCloudflareWebSearch(params: {
  env: SearchBindings;
  query: string;
  count: number;
  fetchFn: typeof fetch;
  tracer?: RequestTracer | null;
}): Promise<RawSearchHit[]> {
  const { env, query, count, fetchFn, tracer } = params;
  const rawProvider = (env.CLOUDFLARE_WEBSEARCH_PROVIDER ?? '').trim().toLowerCase();
  const provider = CF_WEBSEARCH_PROVIDERS.has(rawProvider) ? rawProvider : 'ceramic';
  const gatewayId = (env.CLOUDFLARE_AI_GATEWAY_ID ?? '').trim() || 'default';
  const byokAlias = (env.CLOUDFLARE_WEBSEARCH_BYOK_ALIAS ?? '').trim();
  const body: Record<string, unknown> = {
    query: query.slice(0, 1024),
    provider,
    limit: Math.min(10, Math.max(1, count)),
    ...(byokAlias && /^[A-Za-z0-9_-]{1,64}$/.test(byokAlias) ? { byokAlias } : {}),
  };
  const accountId = (env.CLOUDFLARE_ACCOUNT_ID ?? '').trim();
  const useBinding = typeof env.AI?.websearch === 'function';
  if (!useBinding && !/^[0-9a-f]{32}$/i.test(accountId)) throw new Error('cloudflare_websearch_invalid_account_id');
  const endpoint = useBinding
    ? 'binding:AI.websearch'
    : `https://api.cloudflare.com/client/v4/accounts/${accountId}/ai/websearch/`;

  return runWithProviderSpan({
    tracer,
    provider: 'cloudflare',
    method: 'POST',
    requestUrl: endpoint,
    fn: async (span) => {
      const resp = useBinding
        ? await env.AI!.websearch!({ ...body, gatewayId })
        : await fetchFn(endpoint, {
            method: 'POST',
            headers: {
              accept: 'application/json',
              authorization: `Bearer ${env.CLOUDFLARE_WEBSEARCH_API_TOKEN!.trim()}`,
              'content-type': 'application/json',
            },
            body: JSON.stringify({ ...body, options: { gateway: { id: gatewayId } } }),
            signal: AbortSignal.timeout(15_000),
          });
      span?.setAttribute('http.response.status_code', resp.status);
      span?.setAttribute('search.cloudflare.provider', provider);
      if (resp.status === 429) {
        const retryMs = parseRetryAfterHeaderMs(resp.headers.get('retry-after'));
        await resp.body?.cancel().catch(() => undefined);
        throw new SearchProviderRateLimitError('cloudflare', retryMs);
      }
      if (!resp.ok) {
        await resp.body?.cancel().catch(() => undefined);
        throw new Error(`cloudflare_websearch_http_${resp.status}`);
      }
      const json = (await resp.json()) as {
        items?: Array<{ url?: string; title?: string; description?: string }>;
        result?: { items?: Array<{ url?: string; title?: string; description?: string }> };
      };
      const items = json.items ?? json.result?.items ?? [];
      const out: RawSearchHit[] = [];
      for (const r of items) {
        if (typeof r.url !== 'string') continue;
        const canon = canonicalizeSearchResultUrl(r.url);
        if (!canon) continue;
        const fetchUrl = searchResultFetchUrl(r.url, canon);
        out.push({
          url: canon,
          ...(fetchUrl ? { fetchUrl } : {}),
          title: cleanProviderText(r.title) || humanizeUrlTitle(canon),
          // Ceramic descriptions run to ~8,000 chars; keep snippets bounded like other providers.
          snippet: cleanProviderText(typeof r.description === 'string' ? r.description.slice(0, 2_000) : undefined),
        });
      }
      span?.setAttribute('search.result_count', out.length);
      return out;
    },
  });
}

/** Ceramic accepts 1–50 words per query (whitespace-separated). */
export function clampCeramicQueryWords(query: string): string {
  return query.trim().split(/\s+/).filter(Boolean).slice(0, 50).join(' ');
}

/**
 * Ceramic.ai Search API (direct). Own index of 40B+ pages built for agents; up to 20 results with long descriptions.
 * Documents no domain/date filters or `site:` support (request schema rejects unknown fields), so callers only use it
 * for unscoped queries. Billed per query on the caller's Ceramic account.
 */
export async function queryCeramicSearch(params: {
  apiKey: string;
  query: string;
  count: number;
  fetchFn: typeof fetch;
  tracer?: RequestTracer | null;
}): Promise<RawSearchHit[]> {
  const { apiKey, query, count, fetchFn, tracer } = params;
  const endpoint = 'https://api.ceramic.ai/search';
  const q = clampCeramicQueryWords(query);
  if (!q) return [];
  return runWithProviderSpan({
    tracer,
    provider: 'ceramic',
    method: 'POST',
    requestUrl: endpoint,
    fn: async (span) => {
      const resp = await fetchFn(endpoint, {
        method: 'POST',
        headers: {
          accept: 'application/json',
          authorization: `Bearer ${apiKey}`,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ query: q, maxResults: Math.min(20, Math.max(1, count)), maxDescriptionLength: 2000 }),
        signal: AbortSignal.timeout(15_000),
      });
      span?.setAttribute('http.response.status_code', resp.status);
      if (resp.status === 429) {
        let retryMs = parseRetryAfterHeaderMs(resp.headers.get('retry-after'));
        try {
          const errBody = (await resp.json()) as { retry_after_seconds?: unknown };
          if (typeof errBody.retry_after_seconds === 'number' && errBody.retry_after_seconds > 0) {
            retryMs = Math.min(300_000, Math.round(errBody.retry_after_seconds * 1000));
          }
        } catch {
          // keep header-derived value
        }
        throw new SearchProviderRateLimitError('ceramic', retryMs);
      }
      if (!resp.ok) {
        await resp.body?.cancel().catch(() => undefined);
        throw new Error(`ceramic_http_${resp.status}`);
      }
      const json = (await resp.json()) as {
        result?: { results?: Array<{ url?: string; title?: string; description?: string }> };
      };
      const out: RawSearchHit[] = [];
      for (const r of json.result?.results ?? []) {
        if (typeof r.url !== 'string') continue;
        const canon = canonicalizeSearchResultUrl(r.url);
        if (!canon) continue;
        const fetchUrl = searchResultFetchUrl(r.url, canon);
        out.push({
          url: canon,
          ...(fetchUrl ? { fetchUrl } : {}),
          title: cleanProviderText(r.title) || humanizeUrlTitle(canon),
          snippet: cleanProviderText(typeof r.description === 'string' ? r.description.slice(0, 2_000) : undefined),
        });
      }
      span?.setAttribute('search.result_count', out.length);
      return out;
    },
  });
}

async function querySearxngSearch(params: {
  searxngBaseUrl: string;
  query: string;
  count: number;
  timeRange: string;
  fetchFn: typeof fetch;
  tracer?: RequestTracer | null;
}): Promise<RawSearchHit[]> {
  const { searxngBaseUrl, query, count, timeRange, fetchFn, tracer } = params;
  const base = new URL(searxngBaseUrl);
  if (base.protocol !== 'https:' && base.protocol !== 'http:') {
    throw new Error('invalid_searxng_url');
  }
  const searchUrl = new URL('/search', base);
  searchUrl.searchParams.set('q', query);
  searchUrl.searchParams.set('format', 'json');
  const tr = mapStandardTimeRange(timeRange);
  if (tr) searchUrl.searchParams.set('time_range', tr);
  const requestUrl = searchUrl.toString();

  return runWithProviderSpan({
    tracer,
    provider: 'searxng',
    method: 'GET',
    requestUrl,
    fn: async (span) => {
      const resp = await fetchFn(requestUrl, {
        method: 'GET',
        headers: { accept: 'application/json' },
        signal: AbortSignal.timeout(12_000),
      });
      span?.setAttribute('http.response.status_code', resp.status);
      if (resp.status === 429) {
        const retryMs = parseRetryAfterHeaderMs(resp.headers.get('retry-after'));
        await resp.body?.cancel().catch(() => undefined);
        throw new SearchProviderRateLimitError('searxng', retryMs);
      }
      if (!resp.ok) {
        await resp.body?.cancel().catch(() => undefined);
        throw new Error(`searxng_http_${resp.status}`);
      }
      const json = (await resp.json()) as {
        results?: Array<{ url?: string; title?: string; content?: string }>;
      };
      const out: RawSearchHit[] = [];
      for (const r of (json.results ?? []).slice(0, count * 2)) {
        if (typeof r.url !== 'string') continue;
        const canon = canonicalizeSearchResultUrl(r.url);
        if (!canon) continue;
        const fetchUrl = searchResultFetchUrl(r.url, canon);
        out.push({
          url: canon,
          ...(fetchUrl ? { fetchUrl } : {}),
          title: cleanProviderText(r.title) || humanizeUrlTitle(canon),
          snippet: cleanProviderText(r.content),
        });
      }
      span?.setAttribute('search.result_count', out.length);
      return out;
    },
  });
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

async function readCachedExternalLists(
  metaDb: D1Database,
  cacheKey: string,
  now: number,
): Promise<Array<{ provider: string; items: RawSearchHit[] }> | null> {
  try {
    await ensureSearchCacheTable(metaDb);
    const row = await metaDb
      .prepare('SELECT payload_json FROM search_cache WHERE cache_key = ? AND expires_at > ? LIMIT 1')
      .bind(cacheKey, now)
      .first<{ payload_json: string }>();
    if (!row?.payload_json) return null;
    const parsed = JSON.parse(row.payload_json) as unknown;
    return Array.isArray(parsed) ? (parsed as Array<{ provider: string; items: RawSearchHit[] }>) : null;
  } catch {
    return null;
  }
}

async function writeCachedExternalLists(
  metaDb: D1Database,
  cacheKey: string,
  lists: Array<{ provider: string; items: RawSearchHit[] }>,
  now: number,
  ttlMs: number,
): Promise<void> {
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
      .bind(cacheKey, JSON.stringify(lists), now, now + ttlMs);
    if (shouldPruneExpired) {
      await metaDb.batch([metaDb.prepare('DELETE FROM search_cache WHERE expires_at <= ?').bind(now), upsertStmt]);
    } else {
      await upsertStmt.run();
    }
  } catch {
    // Cache persistence is best-effort and never fails a search call.
  }
}

function countDomainFilteredHits(
  lists: Array<{ provider: string; items: RawSearchHit[] }>,
  includeDomains: string[],
  excludeDomains: string[],
  sitePrefixes: string[] = [],
): number {
  const seen = new Set<string>();
  for (const { items } of lists) {
    for (const item of items) {
      try {
        const host = new URL(item.url).hostname;
        if (includeDomains.length > 0 && !hostMatchesDomainRule(host, includeDomains)) continue;
        if (excludeDomains.length > 0 && hostMatchesDomainRule(host, excludeDomains)) continue;
        if (!urlMatchesSitePrefixes(item.url, sitePrefixes)) continue;
        seen.add(item.url);
      } catch {
        // ignore
      }
    }
  }
  return seen.size;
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
   * skipped options in `unhonoredOptions`. Default true (callers already behind crawl:fetch). Without this, a
   * crawl:read token reached the same fetches /v1/map refuses without crawl:fetch.
   */
  allowLiveFetch?: boolean;
  /**
   * Strategy when the payload names no `mode`, `federate` or `providers`. Direct search surfaces (MCP `search`,
   * `/v1/search`, compat search) pass `'rrf'`: Serper and Brave in parallel, fused, which scored best in a live
   * head-to-head. Internal fan-out (agent loop, jobs) keeps the Serper-first waterfall so it never queues behind
   * Brave's 1 req/s pacing. `SEARCH_DEFAULT_MODE=waterfall` forces the waterfall everywhere.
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

  const rawQuery = typeof payload.query === 'string' ? payload.query : typeof payload.q === 'string' ? payload.q : '';
  const query = rawQuery.trim();
  if (!query || query.length > 500) {
    return {
      status: 400,
      via: 'hub',
      body: {
        ok: false,
        ...(isPrivateSearch ? { visibility: 'private' as const } : {}),
        error: 'invalid_query',
        message: 'query must be 1..500 characters',
      },
    };
  }

  const rawMax = payload.max_results ?? payload.maxResults ?? payload.limit ?? 5;
  const maxResults = typeof rawMax === 'number' && Number.isFinite(rawMax) ? Math.min(20, Math.max(1, Math.floor(rawMax))) : 5;
  const includeDomains = normalizeDomainList(payload.include_domains ?? payload.includeDomains);
  const excludeDomains = normalizeDomainList(payload.exclude_domains ?? payload.excludeDomains);
  const rawTimeRange = payload.time_range ?? payload.timeRange;
  const timeRange = typeof rawTimeRange === 'string' ? rawTimeRange.trim().toLowerCase() : '';
  const includeRawContent = Boolean(payload.include_raw_content ?? payload.includeRawContent);
  const dropPromptInjection = payload.checkPromptInjection === true;
  const rawChunksPer = payload.chunks_per_source ?? payload.chunksPerSource ?? 3;
  const chunksPerSource =
    typeof rawChunksPer === 'number' && Number.isFinite(rawChunksPer) ? Math.min(10, Math.max(1, Math.floor(rawChunksPer))) : 3;
  const wantsAnswer = Boolean(payload.include_answer ?? payload.includeAnswer);

  const requestedMode = typeof payload.mode === 'string' ? payload.mode.trim().toLowerCase() : '';
  const explicitProviders: Set<string> | null = Array.isArray(payload.providers)
    ? new Set(
        payload.providers
          .filter((p): p is string => typeof p === 'string')
          .map((p) => p.trim().toLowerCase())
          .filter(Boolean),
      )
    : null;
  // Without an explicit strategy, direct search surfaces fuse Serper + Brave (`defaultMode: 'rrf'`) when both are
  // configured; everything else uses `'waterfall'` (Serper alone first; Brave only when Serper returns <3 hits).
  // Pass `mode: "rrf"` (or `federate: true`) to fuse providers in parallel, or `mode: "serper"` / `providers: ["serper"]` to skip Brave completely.
  const rrfDefaultApplies =
    requestedMode === '' &&
    payload.federate === undefined &&
    explicitProviders === null &&
    params.defaultMode === 'rrf' &&
    (env.SEARCH_DEFAULT_MODE ?? '').trim().toLowerCase() !== 'waterfall' &&
    Boolean(env.SERPER_API_KEY?.trim()) &&
    Boolean(env.BRAVE_API_KEY?.trim()) &&
    env.SEARCH_DISABLE_BRAVE !== 'true' &&
    env.SEARCH_DISABLE_BRAVE !== '1';
  const rawMode = rrfDefaultApplies ? 'rrf' : requestedMode;
  const waterfallMode = payload.federate !== true && rawMode !== 'rrf';
  const braveDisabled =
    env.SEARCH_DISABLE_BRAVE === 'true' ||
    env.SEARCH_DISABLE_BRAVE === '1' ||
    rawMode === 'serper' ||
    (explicitProviders !== null && !explicitProviders.has('brave'));

  const rawMaxAge = payload.max_age_ms ?? payload.maxAgeMs;
  const cacheMaxAgeMs =
    payload.noCache === true
      ? 0
      : typeof rawMaxAge === 'number' && Number.isFinite(rawMaxAge)
        ? Math.max(0, Math.floor(rawMaxAge))
        : DEFAULT_SEARCH_CACHE_MAX_AGE_MS;

  const explicitCollectionsPassed = payload.collectionId !== undefined || Array.isArray(payload.collections) || payload.collections === false;
  const requestedCollections: string[] = [];
  const collectionDisplayMap = new Map<string, string>();
  const searchVisibility = isPrivateSearch ? 'private' : 'public';
  if (typeof payload.collectionId === 'string' && payload.collectionId.trim()) {
    const resolved = resolveUserCollectionId(payload.collectionId, userId, searchVisibility);
    if (!resolved.ok && resolved.status === 403) {
      return {
        status: 403,
        via: 'hub',
        body: {
          ok: false,
          ...(isPrivateSearch ? { visibility: 'private' as const } : {}),
          error: 'forbidden_collection',
          message: 'Unauthorized collectionId',
        },
      };
    }
    if (resolved.ok) {
      requestedCollections.push(resolved.scopedId);
      collectionDisplayMap.set(resolved.scopedId, resolved.displayId);
    }
  }
  if (Array.isArray(payload.collections)) {
    for (const c of payload.collections) {
      if (typeof c === 'string' && c.trim()) {
        const resolved = resolveUserCollectionId(c, userId, searchVisibility);
        if (!resolved.ok && resolved.status === 403) {
          return {
            status: 403,
            via: 'hub',
            body: {
              ok: false,
              ...(isPrivateSearch ? { visibility: 'private' as const } : {}),
              error: 'forbidden_collection',
              message: 'Unauthorized collectionId',
            },
          };
        }
        if (resolved.ok && !requestedCollections.includes(resolved.scopedId)) {
          requestedCollections.push(resolved.scopedId);
          collectionDisplayMap.set(resolved.scopedId, resolved.displayId);
        }
      }
    }
  }

  const hasSerper = Boolean(env.SERPER_API_KEY?.trim()) && (explicitProviders === null || explicitProviders.has('serper'));
  const hasBrave = Boolean(env.BRAVE_API_KEY?.trim()) && !braveDisabled;
  const hasTavily =
    Boolean(env.TAVILY_API_KEY?.trim()) &&
    rawMode !== 'serper' &&
    (explicitProviders === null || explicitProviders.has('tavily'));
  const hasSearxng = Boolean(env.SEARXNG_URL?.trim()) && (explicitProviders === null || explicitProviders.has('searxng'));
  // Cloudflare Web Search documents no domain/date filters or `site:` support: only offer it for unscoped queries.
  // With its default Ceramic engine it is opt-in only (`providers: ["cloudflare"]`), like direct Ceramic below. An
  // operator-chosen engine (CLOUDFLARE_WEBSEARCH_PROVIDER=exa / linkup) stays in the default fallback chain.
  const cloudflareEngine = (env.CLOUDFLARE_WEBSEARCH_PROVIDER ?? '').trim().toLowerCase() || 'ceramic';
  const hasCloudflare =
    hasCloudflareWebSearch(env) &&
    (explicitProviders === null ? cloudflareEngine !== 'ceramic' : explicitProviders.has('cloudflare')) &&
    rawMode !== 'serper' &&
    includeDomains.length === 0 &&
    !/\bsite:/i.test(query) &&
    !timeRange;
  // Ceramic.ai direct: opt-in only (`providers: ["ceramic"]`). In a head-to-head on recent, how-to, local and news
  // queries its index was stale and it returned confident off-topic hits, which the sparse-results waterfall never
  // falls back from. Same unscoped-only rule as Cloudflare Web Search (no documented domain/date filters).
  const hasCeramic =
    Boolean(env.CERAMIC_API_KEY?.trim()) &&
    explicitProviders !== null &&
    explicitProviders.has('ceramic') &&
    rawMode !== 'serper' &&
    includeDomains.length === 0 &&
    !/\bsite:/i.test(query) &&
    !timeRange;
  // Cloudflare Web Search defaults to the Ceramic engine; skip it when Ceramic is called directly unless it is set to
  // a different engine (Exa / Linkup) or the direct call fails.
  const cloudflareDuplicatesCeramic = hasCeramic && cloudflareEngine === 'ceramic';
  const hasExternalProvider = hasSerper || hasBrave || hasTavily || hasSearxng || hasCloudflare || hasCeramic;
  const hasD1Search = Boolean(env.SEARCH);

  // Always consult the Edge-crawled default D1 FTS5 collection at $0 when SEARCH D1 is bound unless disabled/overridden.
  if (hasD1Search && !explicitCollectionsPassed) {
    const defColl = resolveUserCollectionId('default', userId, searchVisibility);
    if (defColl.ok) {
      requestedCollections.push(defColl.scopedId);
      collectionDisplayMap.set(defColl.scopedId, defColl.displayId);
    }
  }

  const edgeMapSpec = extractEdgeMapDomains(query, includeDomains);
  const explicitWikipediaMode = payload.wikipedia === true;
  const implicitWikipediaDomain =
    (edgeMapSpec.domains.length > 0 && edgeMapSpec.domains.every((d) => isWikipediaHost(d))) ||
    (includeDomains.length > 0 && includeDomains.every((d) => isWikipediaHost(d)));
  const isWikipediaResolver = explicitWikipediaMode || implicitWikipediaDomain;
  const resolvedWikiLang = normalizeWikipediaLang(
    payload.lang,
    extractWikipediaLangFromHost(edgeMapSpec.domains[0] ?? includeDomains[0] ?? '') ?? 'en',
  );
  const resolvedWikiHost = `${resolvedWikiLang}.wikipedia.org`;
  // Never run `edge-map` on Wikipedia during `search` (never fetch sitemap, `/llms.txt`, `Special:`, `/w/`, or `/api/` on article discovery).
  const canEdgeMap =
    allowLiveFetch && edgeMapSpec.domains.length > 0 && !isWikipediaResolver && !edgeMapSpec.domains.some((d) => isWikipediaHost(d));
  const effectiveIncludeDomains = isWikipediaResolver
    ? explicitWikipediaMode && includeDomains.length === 0 && edgeMapSpec.siteDomains.length === 0
      ? [resolvedWikiHost]
      : includeDomains.length > 0
        ? includeDomains
        : edgeMapSpec.siteDomains.length > 0
          ? edgeMapSpec.siteDomains.map((d) => (d === 'wikipedia.org' ? resolvedWikiHost : d))
          : [resolvedWikiHost]
    : includeDomains.length > 0
      ? includeDomains
      : edgeMapSpec.siteDomains;
  const effectiveSerpQuery =
    isWikipediaResolver && !/\bsite:/i.test(query) ? `site:${resolvedWikiHost} ${query}` : query;

  const unhonoredOptions: string[] = [];
  if (wantsAnswer) {
    unhonoredOptions.push('include_answer');
  }
  if (!allowLiveFetch) {
    // crawl:read only: no hub fetch of caller-chosen sites. Say which requested behaviours were skipped.
    if (includeRawContent) unhonoredOptions.push('include_raw_content');
    if (edgeMapSpec.domains.length > 0 && !isWikipediaResolver) unhonoredOptions.push('site_crawl');
  }
  if (timeRange && requestedCollections.length > 0 && !hasExternalProvider) {
    unhonoredOptions.push('time_range');
  }

  if (!hasExternalProvider && !canEdgeMap && !isWikipediaResolver && (!hasD1Search || requestedCollections.length === 0)) {
    return {
      status: 503,
      via: 'hub',
      body: {
        ok: false,
        error: 'search_providers_not_configured',
        message: 'Configure SERPER_API_KEY, BRAVE_API_KEY, TAVILY_API_KEY, SEARXNG_URL, or bind SEARCH D1 to enable /v1/search.',
      },
    };
  }

  const providerLists: Array<{ provider: string; items: RawSearchHit[] }> = [];
  const collectionLists: Array<{ provider: string; items: RawSearchHit[] }> = [];
  const edgeMapLists: Array<{ provider: string; items: RawSearchHit[] }> = [];
  const edgeMapVia: string[] = [];
  const externalLists: Array<{ provider: string; items: RawSearchHit[] }> = [];
  const externalVia: string[] = [];
  const providerErrors: Array<{ provider: string; error: string }> = [];
  const viaParts: string[] = [];

  // Tier 0a ($0): Private SEARCH D1 FTS5 corpus populated by EdgeFetch HAOS nodes.
  const runCollectionSearch = async () => {
    if (!hasD1Search || requestedCollections.length === 0) return;
    const idx = new D1FtsSearchIndex(env.SEARCH!);
    const ftsQuery = edgeMapSpec.filterTerms || query;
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
          const seenCollUrls = new Set<string>();
          const filteredItems: RawSearchHit[] = [];
          for (const h of hits) {
            const canon = canonicalizeSearchResultUrl(h.url);
            if (!canon || seenCollUrls.has(canon)) continue;
            try {
              const host = new URL(canon).hostname;
              if (effectiveIncludeDomains.length > 0 && !hostMatchesDomainRule(host, effectiveIncludeDomains)) continue;
              if (excludeDomains.length > 0 && hostMatchesDomainRule(host, excludeDomains)) continue;
              if (!urlMatchesSitePrefixes(canon, edgeMapSpec.sitePrefixes)) continue;
            } catch {
              continue;
            }
            seenCollUrls.add(canon);
            filteredItems.push({
              url: canon,
              title: cleanProviderText(h.title || h.heading) || humanizeUrlTitle(canon),
              snippet: cleanProviderText(h.snippet || h.text.slice(0, 320)),
            });
          }
          if (filteredItems.length > 0 || explicitCollectionsPassed) {
            const displayColl = collectionDisplayMap.get(coll) ?? coll;
            collectionLists.push({
              provider: `collection:${displayColl}`,
              items: filteredItems,
            });
          }
        } catch {
          // Ignore empty/uninitialized collection tables
        }
        };
        return collTracer ? collTracer.run(execColl) : execColl();
      }),
    );
  };

  // Tier 0b ($0): Direct HAOS Edge-Node Domain Map (`/llms.txt` + `/sitemap.xml`) when 1-2 domains are targeted!
  const runEdgeMapSearch = async () => {
    if (!canEdgeMap) return;
    const mapTracer = getActiveRequestTracer() ?? activeTracer;
    const mapTargets = edgeMapSpec.siteUrls.length > 0 ? edgeMapSpec.siteUrls : edgeMapSpec.domains.map((d) => `https://${d}/`);
    await Promise.all(
      mapTargets.map((targetMapUrl) => {
        const execMap = async () => {
        const domain = (() => {
          try {
            return new URL(targetMapUrl).hostname;
          } catch {
            return targetMapUrl;
          }
        })();
        try {
          const mapOut = await executeMapCall({
            payload: {
              url: targetMapUrl,
              ...(edgeMapSpec.filterTerms ? { search: edgeMapSpec.filterTerms } : {}),
              limit: Math.max(10, maxResults * 2),
              fastEdgeMap: hasExternalProvider,
              target: payload.target ?? 'auto',
              ...(payload.site !== undefined ? { site: payload.site } : {}),
            },
            executeHubFetch,
            source: `${source}:edge-map`,
            ...(mapTracer ? { tracer: mapTracer } : {}),
          });
          if (mapOut.status === 200 && Array.isArray(mapOut.body.entries) && mapOut.body.entries.length > 0) {
            const queryTokens = [
              ...new Set(
                (edgeMapSpec.filterTerms.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? []).filter(
                  (t) => t.length >= 2 && !EDGE_MAP_QUERY_STOPWORDS.has(t),
                ),
              ),
            ];
            const mappedItems: RawSearchHit[] = [];
            for (const rawEntry of mapOut.body.entries as Array<{ url?: string; title?: string; description?: string; source?: string }>) {
              if (typeof rawEntry.url !== 'string') continue;
              const entrySource = rawEntry.source ?? 'sitemap';
              const cleanTitle = cleanProviderText(rawEntry.title);
              const cleanDesc = cleanProviderText(rawEntry.description);
              // Skip bare homepage/seed filler that carries neither a curated title nor keyword signal.
              if (entrySource === 'seed' || (entrySource === 'homepage' && !cleanTitle && !edgeMapSpec.filterTerms)) {
                continue;
              }
              const canon = canonicalizeSearchResultUrl(rawEntry.url);
              if (!canon || !urlMatchesSitePrefixes(canon, edgeMapSpec.sitePrefixes)) continue;
              const hayLower = `${canon} ${cleanTitle} ${cleanDesc}`.toLowerCase();
              const matchedTokens = queryTokens.filter((t) => hayLower.includes(t)).length;
              const coverage = queryTokens.length > 0 ? matchedTokens / queryTokens.length : 1;
              // Sitemap entries matching only 1 generic word out of a 3+ term technical query (e.g. "storage" on `/plans`)
              // are marked weak filler (`rrfWeight: 0.2`) so full-text Serper/Brave/FTS5 hits always outrank them.
              const isWeakMultiTermMatch = queryTokens.length >= 3 && coverage < 0.5;
              const isUntitledMapHit = !cleanTitle;
              const rrfWeight = isWeakMultiTermMatch
                ? 0.2
                : hasExternalProvider && entrySource !== 'llms.txt'
                  ? 0.8
                  : 1.0;
              mappedItems.push({
                url: canon,
                title: cleanTitle || humanizeUrlTitle(canon),
                snippet: cleanDesc || (cleanTitle ? `Listed in ${entrySource} on ${domain}` : ''),
                isFiller: isUntitledMapHit || isWeakMultiTermMatch,
                rrfWeight,
              });
            }
            if (mappedItems.length > 0) {
              edgeMapLists.push({ provider: `edge-map:${mapOut.via}`, items: mappedItems });
              edgeMapVia.push(`edge-map:${mapOut.via}`);
            }
          }
        } catch (e) {
          providerErrors.push({ provider: `edge-map:${domain}`, error: e instanceof Error ? e.message : String(e) });
        }
        };
        return mapTracer ? mapTracer.run(execMap) : execMap();
      }),
    );
  };

  // Tier 1+: External JSON Search APIs (with 24h META D1 cache + polite QPS pacing + Tavily basic fallback).
  const runExternalSearch = async () => {
    if (!hasExternalProvider) return;
    const now = Date.now();
    const activeProviderSig = [
      hasCeramic ? 'ceramic' : '',
      hasCloudflare ? 'cloudflare' : '',
      hasSerper ? 'serper' : '',
      hasBrave ? 'brave' : '',
      hasSearxng ? 'searxng' : '',
      hasTavily ? 'tavily' : '',
      waterfallMode ? 'wf' : 'fed',
    ]
      .filter(Boolean)
      .join(',');
    const cacheKey =
      !isPrivateSearch && env.META && cacheMaxAgeMs > 0 && enforcePacing
        ? await sha256HexString(
            JSON.stringify({
              v: 2,
              p: activeProviderSig,
              q: effectiveSerpQuery.toLowerCase(),
              tr: timeRange,
              inc: effectiveIncludeDomains,
              exc: excludeDomains,
            }),
          )
        : '';

    const cacheStartMs = Date.now();
    const cachedExternal = cacheKey && env.META ? await readCachedExternalLists(env.META, cacheKey, now) : null;
    if (cachedExternal && cachedExternal.length > 0) {
      for (const list of cachedExternal) {
        externalLists.push(list);
      }
      externalVia.push(`cache:d1(${cachedExternal.map((c) => c.provider).join('+')})`);
      const extTracer = getActiveRequestTracer() ?? activeTracer;
      if (extTracer) {
        const cacheSpan = extTracer.startSpan('edgefetch.search.cache', {
          kind: 1,
          startTimeMs: cacheStartMs,
          attributes: {
            'db.system': 'sqlite',
            'cache.hit': true,
            'cache.tier': 'd1-search-cache',
            'search.cache.providers': cachedExternal.map((c) => c.provider).join(','),
            'search.hit_count': cachedExternal.reduce((acc, c) => acc + c.items.length, 0),
          },
        });
        cacheSpan.setStatus(true);
        cacheSpan.end();
      }
      return;
    }

    const freshExternal: Array<{ provider: string; items: RawSearchHit[] }> = [];
    const minSatisfiedHits = Math.min(3, maxResults);
    const providerTracer = getActiveRequestTracer() ?? activeTracer;

    let ceramicFailed = false;
    const callCeramic = async () => {
      if (!hasCeramic || isWikipediaResolver) return;
      try {
        const items = await runWithProviderPoliteness('ceramic', DEFAULT_PROVIDER_GAP_MS, enforcePacing, () =>
          queryCeramicSearch({
            apiKey: env.CERAMIC_API_KEY!.trim(),
            query: effectiveSerpQuery,
            count: maxResults * 2,
            fetchFn: providerFetchFn,
            tracer: providerTracer,
          }),
        );
        freshExternal.push({ provider: 'ceramic', items });
      } catch (e) {
        ceramicFailed = true;
        providerErrors.push({ provider: 'ceramic', error: e instanceof Error ? e.message : String(e) });
      }
    };

    const callCloudflare = async () => {
      if (!hasCloudflare || isWikipediaResolver) return;
      if (cloudflareDuplicatesCeramic && !ceramicFailed) return;
      try {
        const items = await runWithProviderPoliteness('cloudflare', DEFAULT_PROVIDER_GAP_MS, enforcePacing, () =>
          queryCloudflareWebSearch({
            env,
            query: effectiveSerpQuery,
            count: maxResults * 2,
            fetchFn: providerFetchFn,
            tracer: providerTracer,
          }),
        );
        freshExternal.push({ provider: 'cloudflare', items });
      } catch (e) {
        providerErrors.push({ provider: 'cloudflare', error: e instanceof Error ? e.message : String(e) });
      }
    };

    const callSerper = async () => {
      if (!hasSerper) return;
      try {
        const items = await runWithProviderPoliteness('serper', DEFAULT_PROVIDER_GAP_MS, enforcePacing, () =>
          querySerperWebSearch({
            apiKey: env.SERPER_API_KEY!.trim(),
            query: effectiveSerpQuery,
            includeDomains: isWikipediaResolver ? [] : includeDomains,
            timeRange,
            fetchFn: providerFetchFn,
            tracer: providerTracer,
          }),
        );
        freshExternal.push({ provider: 'serper', items });
      } catch (e) {
        providerErrors.push({ provider: 'serper', error: e instanceof Error ? e.message : String(e) });
      }
    };

    const callBrave = async () => {
      if (!hasBrave) return;
      try {
        const items = await runWithProviderPoliteness('brave', BRAVE_MIN_GAP_MS, enforcePacing, () =>
          queryBraveWebSearch({
            apiKey: env.BRAVE_API_KEY!.trim(),
            query: effectiveSerpQuery,
            count: maxResults * 2,
            timeRange,
            fetchFn: providerFetchFn,
            tracer: providerTracer,
          }),
        );
        freshExternal.push({ provider: 'brave', items });
      } catch (e) {
        providerErrors.push({ provider: 'brave', error: e instanceof Error ? e.message : String(e) });
      }
    };

    const callSearxng = async () => {
      if (!hasSearxng) return;
      try {
        const items = await runWithProviderPoliteness('searxng', DEFAULT_PROVIDER_GAP_MS, enforcePacing, () =>
          querySearxngSearch({
            searxngBaseUrl: env.SEARXNG_URL!.trim(),
            query: effectiveSerpQuery,
            count: maxResults * 2,
            timeRange,
            fetchFn: providerFetchFn,
            tracer: providerTracer,
          }),
        );
        freshExternal.push({ provider: 'searxng', items });
      } catch (e) {
        providerErrors.push({ provider: 'searxng', error: e instanceof Error ? e.message : String(e) });
      }
    };

    if (waterfallMode) {
      // Quality first: Serper (freshest, best on news), then Brave (close second, richer snippets), then the opt-in
      // Ceramic / Cloudflare engines and SearXNG, each only when results are still thin.
      const thin = () =>
        countDomainFilteredHits(freshExternal, effectiveIncludeDomains, excludeDomains, edgeMapSpec.sitePrefixes) < minSatisfiedHits;
      await callSerper();
      if (thin()) await callBrave();
      if (thin()) await callCeramic();
      if (thin()) await callCloudflare();
      if (thin()) await callSearxng();
    } else {
      await Promise.all([callCeramic(), callSerper(), callBrave(), callSearxng()]);
      await callCloudflare();
    }

    // Tavily (`basic` = 1 credit) acts as automatic fallback when primary APIs are unconfigured or return thin/failed hits!
    if (
      hasTavily &&
      countDomainFilteredHits(freshExternal, effectiveIncludeDomains, excludeDomains, edgeMapSpec.sitePrefixes) < minSatisfiedHits
    ) {
      try {
        const items = await runWithProviderPoliteness('tavily', DEFAULT_PROVIDER_GAP_MS, enforcePacing, () =>
          queryTavilyWebSearch({
            apiKey: env.TAVILY_API_KEY!.trim(),
            query: effectiveSerpQuery,
            count: maxResults * 2,
            includeDomains: isWikipediaResolver ? effectiveIncludeDomains : includeDomains,
            excludeDomains,
            timeRange,
            fetchFn: providerFetchFn,
            tracer: providerTracer,
          }),
        );
        freshExternal.push({ provider: 'tavily', items });
      } catch (e) {
        providerErrors.push({ provider: 'tavily', error: e instanceof Error ? e.message : String(e) });
      }
    }

    for (const list of freshExternal) {
      externalLists.push(list);
      const matchingFresh = countDomainFilteredHits(
        [list],
        effectiveIncludeDomains,
        excludeDomains,
        edgeMapSpec.sitePrefixes,
      );
      if (matchingFresh > 0 || !canEdgeMap) {
        externalVia.push(list.provider);
      }
    }

    if (!isPrivateSearch && cacheKey && env.META && countDomainFilteredHits(freshExternal, effectiveIncludeDomains, excludeDomains) > 0) {
      await writeCachedExternalLists(env.META, cacheKey, freshExternal, now, cacheMaxAgeMs);
    }
  };

  // Execute all active discovery tiers concurrently so `edge-map` (~1.5s) and `Serper` (~0.6s) overlap instead of serializing!
  // When an external SERP provider already satisfied `minSatisfiedHits`, cap any still-running `edge-map` probe to a 2.5s
  // grace window so `Crawl-delay: 10` origins (e.g. `docs.python.org`) never stall `search` for 50s+.
  const edgeMapPromise = runEdgeMapSearch();
  await Promise.all([runCollectionSearch(), runExternalSearch()]);
  const satisfiedExternalCount = countDomainFilteredHits(
    externalLists,
    effectiveIncludeDomains,
    excludeDomains,
    edgeMapSpec.sitePrefixes,
  );
  if (hasExternalProvider && satisfiedExternalCount >= Math.min(3, maxResults)) {
    await Promise.race([edgeMapPromise, new Promise<void>((r) => setTimeout(r, 2_500))]);
  } else {
    await edgeMapPromise;
  }

  for (const em of edgeMapLists) providerLists.push(em);
  for (const v of edgeMapVia) viaParts.push(v);
  for (const ext of externalLists) {
    providerLists.push(ext);
  }
  if (satisfiedExternalCount > 0) {
    for (const v of externalVia) viaParts.push(v);
  }
  for (const cl of collectionLists) {
    providerLists.push(cl);
    if (cl.items.length > 0) viaParts.push(cl.provider);
  }
  if (viaParts.length === 0) {
    for (const v of externalVia) viaParts.push(v);
    if (viaParts.length === 0) {
      for (const ext of externalLists) viaParts.push(ext.provider);
    }
  }

  const foreignLocaleSegRe =
    /^\/(ja|ko|zh(?:-[a-z]{2,4})?|es(?:-[a-z]{2})?|fr(?:-[a-z]{2})?|de(?:-[a-z]{2})?|pt(?:-[a-z]{2})?|ru|uk|pl|it|tr|vi|id|ar|nl|sv|cs|hu|th|he|hi|ro|el|da|fi|no)(?=\/)/i;
  const enLocaleSegRe = /^\/en(?:-[a-z]{2})?(?=\/)/i;
  const preferEnglishCanonical =
    !/[^\x00-\x7f]/.test(query) &&
    !foreignLocaleSegRe.test(query) &&
    !edgeMapSpec.sitePrefixes.some((p) => {
      try {
        return foreignLocaleSegRe.test(new URL(p).pathname);
      } catch {
        return false;
      }
    });

  const analyzeResultLocale = (urlStr: string): { isForeignLocale: boolean; canonicalKey: string } => {
    try {
      const u = new URL(urlStr);
      let p = u.pathname;
      let isForeignLocale = false;
      if (foreignLocaleSegRe.test(p)) {
        isForeignLocale = true;
        p = p.replace(foreignLocaleSegRe, '');
      } else if (enLocaleSegRe.test(p)) {
        p = p.replace(enLocaleSegRe, '');
      }
      const unversioned = p.replace(/^\/(?:dev|latest|stable|main|v?\d+(?:\.\d+){0,2})(?=\/)/i, '').replace(/\/+$/, '');
      return {
        isForeignLocale,
        canonicalKey: `${u.hostname.toLowerCase()}${unversioned.toLowerCase() || '/'}${u.search}`,
      };
    } catch {
      return { isForeignLocale: false, canonicalKey: urlStr.toLowerCase() };
    }
  };

  // Reciprocal Rank Fusion (RRF, k = 60) across all active providers + domain allow/block filtering.
  // Tier 2 Wikipedia Direct-Title Guess fallback: if targeting Wikipedia and SERP/collections returned 0 valid `/wiki/<Title>`
  // article hits (e.g. keyless self-hosted Hub), try at most ONE `/wiki/<Title_Cased_Query>` fetch (never touching Special:, /w/, or /api/).
  if (isWikipediaResolver && allowLiveFetch) {
    const preWikiArticles = [...externalLists, ...collectionLists].reduce(
      (acc, l) => acc + l.items.filter((it) => parseWikipediaArticleUrl(it.url) !== null).length,
      0,
    );
    if (preWikiArticles === 0) {
      const bareTerms = edgeMapSpec.filterTerms || query.replace(/\bsite:\S+/gi, '').trim();
      const guessUrl = buildWikipediaDirectTitleGuessUrl(bareTerms, resolvedWikiLang);
      if (guessUrl) {
        try {
          const guessRes = await executeHubFetch(
            (payload.target === 'agent' || payload.target === 'container' ? payload.target : 'auto'),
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
  }

  const fused = new Map<
    string,
    {
      url: string;
      fetchUrl?: string;
      title: string;
      content: string;
      rrfScore: number;
      providers: string[];
      isFiller: boolean;
      canonicalTitle?: string;
      lang?: string;
    }
  >();

  for (const { provider, items } of providerLists) {
    items.forEach((item, rankIdx) => {
      let itemUrl = item.url;
      let wikiMeta: ReturnType<typeof parseWikipediaArticleUrl> = null;
      let host = '';
      try {
        host = new URL(itemUrl).hostname;
      } catch {
        return;
      }
      if (isWikipediaHost(host)) {
        wikiMeta = parseWikipediaArticleUrl(itemUrl);
        // Strictly drop Special:, Talk:, User:, Wikipedia:, File:, /w/*, /api/*, and non-article paths on Wikipedia!
        if (!wikiMeta) {
          if (isWikipediaResolver) return;
        } else {
          itemUrl = wikiMeta.canonicalUrl;
          host = wikiMeta.host;
        }
      } else if (isWikipediaResolver) {
        return;
      }
      if (effectiveIncludeDomains.length > 0 && !hostMatchesDomainRule(host, effectiveIncludeDomains)) return;
      if (excludeDomains.length > 0 && hostMatchesDomainRule(host, excludeDomains)) return;
      if (!urlMatchesSitePrefixes(itemUrl, edgeMapSpec.sitePrefixes)) return;

      const isSyntheticMapSnippet = (s: string) => /^Listed in \S+ on \S+$/i.test(s);
      const rrfAdd = (item.rrfWeight ?? 1) / (RRF_K + rankIdx + 1);
      const existing = fused.get(itemUrl);
      if (existing) {
        existing.rrfScore += rrfAdd;
        if (!existing.fetchUrl && item.fetchUrl && itemUrl === item.url) existing.fetchUrl = item.fetchUrl;
        if (!existing.providers.includes(provider)) existing.providers.push(provider);
        if (
          item.snippet &&
          (!existing.content || (isSyntheticMapSnippet(existing.content) && !isSyntheticMapSnippet(item.snippet)))
        ) {
          existing.content = item.snippet;
        } else if (item.snippet && !isSyntheticMapSnippet(item.snippet) && !isSyntheticMapSnippet(existing.content)) {
          // Two engines returned this URL: keep both excerpts (deduplicated, capped) instead of only the first.
          existing.content = mergeSnippetText(existing.content, item.snippet);
        }
        if (!item.isFiller) {
          existing.isFiller = false;
          if (item.title) existing.title = item.title;
        }
      } else {
        fused.set(itemUrl, {
          url: itemUrl,
          ...(item.fetchUrl && itemUrl === item.url ? { fetchUrl: item.fetchUrl } : {}),
          title: item.title || (wikiMeta ? `${wikiMeta.canonicalTitle} — Wikipedia` : ''),
          content: item.snippet,
          rrfScore: rrfAdd,
          providers: [provider],
          isFiller: Boolean(item.isFiller),
          ...(wikiMeta ? { canonicalTitle: wikiMeta.canonicalTitle, lang: wikiMeta.lang } : {}),
        });
      }
    });
  }

  let fusedEntries = [...fused.values()];
  if (preferEnglishCanonical && fusedEntries.length > 1) {
    const englishCanonicalKeys = new Set<string>();
    const annotated = fusedEntries.map((entry) => {
      const loc = analyzeResultLocale(entry.url);
      if (!loc.isForeignLocale) {
        englishCanonicalKeys.add(loc.canonicalKey);
      } else {
        entry.rrfScore *= 0.6;
      }
      return { entry, ...loc };
    });
    const primary = annotated
      .filter((a) => !a.isForeignLocale || !englishCanonicalKeys.has(a.canonicalKey))
      .map((a) => a.entry);
    const duplicateMirrors = annotated
      .filter((a) => a.isForeignLocale && englishCanonicalKeys.has(a.canonicalKey))
      .map((a) => ({ ...a.entry, isFiller: true }));
    fusedEntries = [...primary, ...duplicateMirrors];
  }

  const sortedAll = fusedEntries.sort((a, b) => b.rrfScore - a.rrfScore || a.url.localeCompare(b.url));
  const nonFiller = sortedAll.filter((r) => !r.isFiller);
  const pool = nonFiller.length >= maxResults ? nonFiller : sortedAll;
  let ranked = pool.slice(0, maxResults);

  // Optional cross-encoder rerank of the fused head (Go builds the request and blends the reply via WASM; this only
  // sends it). Any failure keeps the fused order and is reported in `rerank.fallback`.
  const rerankChoice = resolveSearchRerankModel(payload.rerank, env);
  let rerankInfo: { model: string; applied: boolean; candidates: number; latencyMs: number; fallback?: string } | undefined;
  let blendedScores: Map<(typeof pool)[number], number> | undefined;
  if (payload.rerank !== undefined && payload.rerank !== false && !env.OPENROUTER_API_KEY?.trim()) {
    unhonoredOptions.push('rerank');
  }
  if (rerankChoice && pool.length >= 2) {
    const rerankStarted = Date.now();
    const head = pool.slice(0, 25);
    let fallback: string | undefined;
    let candidateCount = 0;
    const prep = callCoreWasm<{ ok: boolean; body?: string; n?: number; endpoint?: string; error?: string }>(
      'rerank_prepare',
      { model: rerankChoice.model, query, candidates: head.map((e) => ({ title: e.title, url: e.url, snippet: e.content })) },
    );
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
            const reordered = blend.order.map((i) => head[i]!);
            blendedScores = new Map(reordered.map((e, j) => [e, blend.scores![blend.order![j]!]!]));
            ranked = [...reordered, ...pool.slice(prep.n)].slice(0, maxResults);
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
      applied: blendedScores !== undefined,
      candidates: candidateCount,
      latencyMs: Date.now() - rerankStarted,
      ...(fallback ? { fallback } : {}),
    };
    setActiveSpanAttribute('search.rerank.model', rerankChoice.model, activeTracer ?? undefined);
    setActiveSpanAttribute('search.rerank.applied', rerankInfo.applied, activeTracer ?? undefined);
    setActiveSpanAttribute('search.rerank.latency_ms', rerankInfo.latencyMs, activeTracer ?? undefined);
    if (fallback) setActiveSpanAttribute('search.rerank.fallback', fallback, activeTracer ?? undefined);
  }

  // Normalize top RRF score into clean (0, 1] range while preserving relative ordering (reranked hits carry their
  // blended score instead).
  const maxRrf = ranked[0]?.rrfScore ?? 1;
  const results: SearchResultEntry[] = ranked.map((r) => ({
    title: r.title,
    // The provider's real URL (e.g. with its trailing slash) so clients and enrichment skip a redirect + politeness pause.
    url: r.fetchUrl ?? r.url,
    content: r.content,
    score: Number(
      (blendedScores?.has(r)
        ? Math.min(1, blendedScores.get(r)!)
        : Math.min(1, (r.rrfScore / Math.max(maxRrf, 1e-6)) * 0.95)
      ).toFixed(4),
    ),
    provider: r.providers[0]!,
    providers: r.providers,
    ...(r.canonicalTitle ? { canonicalTitle: r.canonicalTitle } : {}),
    ...(r.lang ? { lang: r.lang } : {}),
  }));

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
    },
  };
  };
  return activeTracer ? activeTracer.run(runSearchCall) : runSearchCall();
}
