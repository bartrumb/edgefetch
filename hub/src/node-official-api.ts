/**
 * Official APIs that need a key, for a request that a node answers. The keys (the caller's, their vault's or this hub's)
 * never leave this hub: it asks the API itself and sends the answer along, and the node formats it.
 */
import { type KeyedApi, keyedApiForPage } from './adapters';
import type { ApiKeyVaultStore } from './api-key-store';
import { officialApiCompanions, type ResolvedApiKey, resolveOfficialApiKey } from './api-keys';
import { fetchWithOfficialApiKey, resolveOperatorUserAgent } from './keyed-fetch';
import type { McpVaultStore } from './mcp-vault';
import type { RelayRequestBody } from './node-relay';
import { getActiveRequestTracer } from './otel';
import { validatePublicHttpsTargetUrl } from './public-url';
import type { OptionalStorageBindings } from './storage';
import { callCoreWasm } from './wasm-bridge';

/** Where a user's own keys are kept. */
export interface KeyStores {
  apiKeys?: ApiKeyVaultStore | undefined;
  mcp?: McpVaultStore | undefined;
}

/** A page that cannot be read without the API, and the answer for it. */
export interface RefusedPage {
  url: unknown;
  status: number;
  body: Record<string, unknown>;
}

type OfficialApis = NonNullable<RelayRequestBody['officialApis']>;

interface Caller {
  env: OptionalStorageBindings;
  userId: string;
  isPrivate: boolean;
  selfHost: string | undefined;
  keys: KeyStores;
}

/** A page of a site with a keyed API: the key is at hand (`ask`), or the page is refused, or neither and the page is read. */
interface KeyedPage {
  ask?: () => Promise<{ answer?: OfficialApis[number]; refused?: RefusedPage }>;
  refused?: RefusedPage;
  usesOwnKey?: boolean;
}

async function findKey(rawUrl: unknown, payload: Record<string, unknown>, caller: Caller): Promise<KeyedPage> {
  const { env, userId, isPrivate, selfHost, keys } = caller;
  const url = validatePublicHttpsTargetUrl(rawUrl, selfHost);
  const api = url.ok ? keyedApiForPage(url.normalized) : null;
  if (!url.ok || !api) return {};

  const envVars = env as unknown as Record<string, unknown>;
  const masterKey = [envVars.API_KEY_VAULT_MASTER_KEY, envVars.VAULT_MASTER_KEY].find((k): k is string => typeof k === 'string' && k.trim() !== '');
  const key = await resolveOfficialApiKey({
    adapterId: api.id,
    targetUrl: api.fetchUrl,
    userId,
    ...(keys.apiKeys ? { vaultStore: keys.apiKeys } : {}),
    ...(keys.mcp ? { mcpVaultStore: keys.mcp } : {}),
    ...(masterKey ? { vaultMasterKey: masterKey } : {}),
    ...(selfHost ? { selfHost } : {}),
    caller: { apiKeys: payload.apiKeys, headers: payload.headers, env: envVars },
  });
  if (!key.ok) {
    const { ok: _ok, status, ...extra } = key;
    const decided = callCoreWasm<{ refuse: boolean; status?: number; body?: Record<string, unknown> }>('official_api_decision', {
      phase: 'key',
      adapterId: key.outcome === 'vault_error' ? key.adapter : api.id,
      apiUrl: api.fetchUrl,
      pageUrl: url.normalized,
      isPrivate,
      status,
      outcome: key.outcome,
      error: key.error,
      provider: key.provider,
      message: key.message,
      extra,
    });
    return decided.refuse ? { refused: { url: rawUrl, status: decided.status!, body: decided.body! } } : {};
  }

  const ask = async () => {
    const tracer = getActiveRequestTracer();
    const runFetch = () => sendWithKey(api, key, payload, env, selfHost, url.normalized);
    const answer = tracer
      ? await tracer.withSpan(
          'edgefetch.official_api',
          { kind: 3, attributes: { 'edgefetch.adapter_id': api.id, 'url.full': api.fetchUrl } },
          async (span) => {
            const out = await runFetch();
            span.setAttribute('http.response.status_code', out.status);
            if (!out.ok) {
              span.setAttribute('edgefetch.official_api.error', out.error);
              span.setStatus(false, out.error || `official_api_http_${out.status}`);
            } else {
              span.setStatus(true);
            }
            return out;
          },
        )
      : await runFetch();
    if (answer.ok) {
      const { status, contentType, body, truncated } = answer;
      return { answer: { url: api.fetchUrl, status, contentType, body, ...(truncated ? { truncated: true } : {}) } };
    }
    if (tracer) {
      tracer.setAttribute('edgefetch.official_api.adapter_id', api.id);
      tracer.setAttribute('edgefetch.official_api.status', answer.status);
      tracer.setAttribute('edgefetch.official_api.error', answer.error);
    }
    const blockedBy =
      answer.error === 'robots_page' ||
      answer.error === 'robots_page_disallowed' ||
      (answer as { blockedBy?: unknown }).blockedBy === 'robots_page'
        ? 'robots_page'
        : undefined;
    const decided = callCoreWasm<{ refuse: boolean; status?: number; body?: Record<string, unknown> }>('official_api_decision', {
      phase: 'fetch',
      adapterId: api.id,
      apiUrl: api.fetchUrl,
      pageUrl: url.normalized,
      isPrivate,
      status: answer.status,
      error: answer.error,
      message: answer.message,
      ...(blockedBy ? { blockedBy } : {}),
    });
    return decided.refuse ? { refused: { url: rawUrl, status: decided.status!, body: decided.body! } } : {};
  };
  return { ask, usesOwnKey: key.requiresPrivateVisibility };
}

/** Sends the API request. An error message never holds the key. */
async function sendWithKey(
  api: KeyedApi,
  { apiKey, injection }: Extract<ResolvedApiKey, { ok: true }>,
  payload: Record<string, unknown>,
  env: OptionalStorageBindings,
  selfHost: string | undefined,
  robotsPageUrl?: string,
) {
  const envVars = env as unknown as Record<string, unknown>;
  const companions = await officialApiCompanions({
    provider: api.id,
    apiKey,
    targetUrl: api.fetchUrl,
    caller: { apiKeys: payload.apiKeys, headers: payload.headers, env: envVars },
    ...(api.headers ? { baseHeaders: api.headers } : {}),
  });
  const fetchFn = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
  const userAgent = resolveOperatorUserAgent(envVars);
  return fetchWithOfficialApiKey({
    url: api.fetchUrl,
    apiKey,
    injection,
    ...(api.method === 'GET' || api.method === 'POST' ? { method: api.method } : {}),
    ...(api.requestBody ? { body: api.requestBody } : {}),
    ...(api.contentType ? { contentType: api.contentType } : {}),
    accept: api.accept,
    extraHeaders: companions.headers,
    extraSecrets: companions.secrets,
    ...(typeof envVars.USAJOBS_USER_AGENT === 'string' ? { keyOwner: envVars.USAJOBS_USER_AGENT } : {}),
    ...(userAgent ? { userAgent } : {}),
    ...(robotsPageUrl ? { robotsPageUrl } : {}),
    ...(fetchFn ? { fetchFn } : {}),
    ...(selfHost ? { selfHost } : {}),
    maxBytes: api.maxBytes,
  });
}

/**
 * Finds the pages whose site has an official API, and the key for each. `ask` sends the requests. An answer read with a
 * user's own key is private to that user.
 */
export async function findOfficialApis(urls: unknown[], payload: Record<string, unknown>, caller: Caller) {
  const pages = await Promise.all(urls.map((u) => findKey(u, payload, caller)));
  return {
    isPrivate: caller.isPrivate || pages.some((p) => p.usesOwnKey),
    hasRequests: pages.some((p) => p.ask),
    ask: async (): Promise<{ answers: OfficialApis; refused: RefusedPage[] }> => {
      const asked = await Promise.all(pages.map((p) => p.ask?.() ?? p));
      return {
        answers: asked.flatMap((a) => ('answer' in a && a.answer) || []),
        refused: asked.flatMap((a) => a.refused ?? []),
      };
    },
  };
}
