/**
 * Calls to the search providers. Go builds each request from the provider's manifest and reads the reply (package
 * `internal/websearch`). This module adds the secret, sends the request or calls the Workers AI binding, keeps calls to
 * one provider apart, and remembers which providers fail.
 */

import type { ActiveSpanHandle, RequestTracer } from './otel';
import { sanitizeErrorMessageForSpan, sanitizeUrlForSpan } from './span-redaction';
import type { OptionalStorageBindings } from './storage';
import { callCoreWasm } from './wasm-bridge';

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

/** One hit in a source list, as Go (package websearch) shapes and fuses it. */
export interface SearchItem {
  url: string;
  fetchUrl?: string;
  title: string;
  snippet: string;
  isFiller?: boolean;
  rrfWeight?: number;
}

/** websearch.Input: one provider call (secrets never included). */
export interface ProviderInput {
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
  replicas?: ProviderReplica[];
}

interface ProviderReplica {
  url: string;
  body?: string;
  retryUrl?: string;
  retryBody?: string;
  htmlUrl?: string;
}

/** websearch.BreakerState / CallRecord (internal/websearch/health.go). */
export interface BreakerState {
  failures: number;
  openUntil?: number;
  probing?: boolean;
}
export interface CallRecord {
  provider: string;
  code?: string;
  ms: number;
  hits: number;
  costUsd?: number;
  breaker?: string;
  skipped?: boolean;
  cached?: boolean;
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

/** Longest wait in a provider's pacing queue (websearch.MaxPacingWaitMs); past it the provider is skipped. */
const MAX_PACING_WAIT_MS = 30_000;

/** Which providers are skipped for now, in this isolate. Go decides (websearch.BreakerAllow / BreakerRecord). */
const providerBreakers = new Map<string, BreakerState>();

export const breakerStates = (): Record<string, BreakerState> => Object.fromEntries(providerBreakers);

export function keepBreakerStates(states: Record<string, BreakerState>): void {
  for (const [id, state] of Object.entries(states)) providerBreakers.set(id, state);
}

export function forgetProviderStateForTests(): void {
  providerLocks.clear();
  providerNextAllowedAt.clear();
  providerBreakers.clear();
}

/** Counts a call for or against its provider. Returns the record with Go's error code and the state of the breaker. */
export function recordProviderCall(call: CallRecord): CallRecord {
  const health = callCoreWasm<{ state: BreakerState; breaker: string; code: string }>('search_record', {
    state: providerBreakers.get(call.provider) ?? { failures: 0 },
    call,
    nowMs: Date.now(),
  });
  providerBreakers.set(call.provider, health.state);
  return { ...call, breaker: health.breaker, ...(call.code ? { code: health.code } : {}) };
}

/** True when the Cloudflare Web Search API is configured (Workers AI binding, or account id + API token for REST). */
function hasCloudflareWebSearch(env: SearchBindings): boolean {
  return (
    typeof env.AI?.websearch === 'function' ||
    Boolean(env.CLOUDFLARE_ACCOUNT_ID?.trim() && env.CLOUDFLARE_WEBSEARCH_API_TOKEN?.trim())
  );
}

export function configuredSearchProviders(env: SearchBindings): Record<string, boolean> {
  return {
    serper: Boolean(env.SERPER_API_KEY?.trim()),
    brave: Boolean(env.BRAVE_API_KEY?.trim()),
    tavily: Boolean(env.TAVILY_API_KEY?.trim()),
    searxng: Boolean(env.SEARXNG_URL?.trim()),
    ceramic: Boolean(env.CERAMIC_API_KEY?.trim()),
    cloudflare: hasCloudflareWebSearch(env),
  };
}

/** Serializes calls per provider in this isolate, keeps `minGapMs` between them, and honors 429 cooldowns. */
async function runWithProviderPoliteness<T>(
  provider: string,
  minGapMs: number,
  isPaced: boolean,
  fn: () => Promise<T>,
): Promise<T> {
  if (!isPaced) return fn();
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
      return await fn();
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

interface ProviderCall {
  id: string;
  input: ProviderInput;
  env: SearchBindings;
  fetchFn: typeof fetch;
  isPaced: boolean;
  tracer: RequestTracer | null;
  /** When the search must be done (ms epoch); 0 means never. */
  deadline: number;
}

interface ProviderReply {
  hits?: SearchItem[];
  failure?: string;
  rateLimited?: boolean;
  retryAfterMs?: number;
}

export async function callSearchProvider(call: ProviderCall): Promise<SearchItem[]> {
  const { id, env, tracer } = call;
  const input: ProviderInput = {
    ...call.input,
    vars: {
      baseUrl: env.SEARXNG_URL?.trim() ?? '',
      accountId: env.CLOUDFLARE_ACCOUNT_ID?.trim() ?? '',
      engine: env.CLOUDFLARE_WEBSEARCH_PROVIDER?.trim() ?? '',
      gatewayId: env.CLOUDFLARE_AI_GATEWAY_ID?.trim() ?? '',
      byokAlias: env.CLOUDFLARE_WEBSEARCH_BYOK_ALIAS?.trim() ?? '',
    },
    useBinding: id === 'cloudflare' && typeof env.AI?.websearch === 'function',
  };
  const prep = callCoreWasm<{ ok: boolean; request?: ProviderRequest; error?: string }>('search_provider_request', { provider: id, input });
  if (!prep.ok || !prep.request) throw new Error(prep.error ?? `${id}_request_build_error`);
  const req = prep.request;
  if (req.skip) return [];

  return runWithProviderPoliteness(id, req.minGapMs, call.isPaced, async () => {
    if (!tracer) return askProvider({ ...call, input }, req);
    const url = req.binding ? `binding:${req.binding}` : (req.url ?? '');
    const attributes = { 'search.provider': id, 'http.request.method': req.method, 'url.full': sanitizeUrlForSpan(url) };
    return tracer.withSpan(`edgefetch.search.${id}`, { kind: 3, attributes }, async (span) => {
      try {
        return await askProvider({ ...call, input }, req, span);
      } catch (err) {
        span.setStatus(false, sanitizeErrorMessageForSpan(err, `${id}_error`));
        throw err;
      }
    });
  });
}

async function askProvider(call: ProviderCall, req: ProviderRequest, span?: ActiveSpanHandle): Promise<SearchItem[]> {
  const { id, input, env } = call;
  const send = sender(call, req);
  const { resp, htmlUrl } = req.binding
    ? { resp: await env.AI!.websearch!(req.bindingBody ?? {}), htmlUrl: undefined }
    : await sendToFirstWorkingReplica(id, req, send);
  span?.setAttribute('http.response.status_code', resp.status);

  let reply = callCoreWasm<ProviderReply>('search_provider_reply', {
    provider: id,
    input,
    status: resp.status,
    retryAfter: resp.headers.get('retry-after') ?? '',
    body: await resp.text(),
  });
  if (htmlUrl && (reply.failure === `${id}_parse_error` || resp.status === 403 || resp.status === 406)) {
    // This instance has JSON turned off. Read its results page instead.
    const page = await send(htmlUrl);
    const html = callCoreWasm<ProviderReply>('search_provider_html_reply', { provider: id, input, status: page.status, body: await page.text() });
    if (!html.failure) reply = html;
  }
  if (reply.rateLimited) throw new SearchProviderRateLimitError(id, reply.retryAfterMs ?? 15_000);
  if (reply.failure) throw new Error(reply.failure);
  const hits = reply.hits ?? [];
  span?.setAttribute('search.result_count', hits.length);
  return hits;
}

type Send = (url: string, body?: string) => Promise<Response>;

/** Sends with the provider's secret, and no longer than the provider or the search allows. */
function sender(call: ProviderCall, req: ProviderRequest): Send {
  const { id, env, fetchFn, deadline } = call;
  const headers: Record<string, string> = { ...req.headers };
  if (req.secretEnv && req.secretHeader) {
    if (!PROVIDER_SECRET_ENVS.has(req.secretEnv)) throw new Error(`${id}_secret_not_allowed`);
    const secret = (env as unknown as Record<string, string | undefined>)[req.secretEnv]?.trim() ?? '';
    headers[req.secretHeader] = `${req.secretPrefix ?? ''}${secret}`;
  }
  return (url, body) => {
    const timeoutMs = deadline > 0 ? Math.max(1, Math.min(req.timeoutMs, deadline - Date.now())) : req.timeoutMs;
    return fetchFn(url, { method: req.method, headers, ...(body ? { body } : {}), signal: AbortSignal.timeout(timeoutMs) });
  };
}

/** Tries the replicas (SEARXNG_URL "a;b") in order: an unreachable one or a 5xx moves on to the next. */
async function sendToFirstWorkingReplica(id: string, req: ProviderRequest, send: Send): Promise<{ resp: Response; htmlUrl?: string | undefined }> {
  const { url = '', body, retryUrl, retryBody, htmlUrl } = req;
  const replicas: ProviderReplica[] = req.replicas ?? [
    { url, ...(body ? { body } : {}), ...(retryUrl ? { retryUrl } : {}), ...(retryBody ? { retryBody } : {}), ...(htmlUrl ? { htmlUrl } : {}) },
  ];
  let lastError: unknown;
  for (const replica of replicas) {
    try {
      let resp = await send(replica.url, replica.body);
      if (replica.retryUrl && req.retryOn?.includes(resp.status)) {
        await resp.body?.cancel().catch(() => undefined);
        resp = await send(replica.retryUrl, replica.retryBody);
      }
      if (resp.status < 500 || replicas.length === 1) return { resp, htmlUrl: replica.htmlUrl };
      await resp.body?.cancel().catch(() => undefined);
      lastError = new Error(`${id}_http_${resp.status}`);
    } catch (e) {
      lastError = e;
    }
  }
  throw lastError instanceof Error ? lastError : new Error(`${id}_unavailable`);
}
