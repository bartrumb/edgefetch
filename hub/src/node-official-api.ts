/**
 * Official APIs that need a key, for a request that a node answers. The keys (the caller's, their vault's or this hub's)
 * never leave this hub: it asks the API itself and sends the answer along, and the node formats it.
 */
import { isValidUserAgentHeaderValue } from './adapter-policy';
import { type KeyedApi, keyedApiForPage } from './adapters';
import {
  type ApiKeyVaultStore,
  buildKeyRequiredResponse,
  fetchWithOfficialApiKey,
  isSameApiEndpointOriginAndPath,
  resolveOfficialApiExtraHeadersAsync,
  resolveOfficialApiExtraSecrets,
  resolveOfficialApiKey,
  resolveOfficialApiProviderSpecForUrl,
  scrubSecretFromText,
} from './api-keys';
import type { McpVaultStore } from './mcp-vault';
import type { RelayRequestBody } from './node-relay';
import { validatePublicHttpsTargetUrl } from './public-url';
import type { OptionalStorageBindings } from './storage';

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

/** Request headers that carry keys for this hub, not for the site. */
const KEY_HEADERS = new Set(['x-edgefetch-api-keys', 'x-data-gov-api-key']);

/** The request without the caller's keys. */
export function withoutCallerKeys(payload: Record<string, unknown>): Record<string, unknown> {
  const { apiKeys: _, ...rest } = payload;
  if (rest.headers && typeof rest.headers === 'object' && !Array.isArray(rest.headers)) {
    rest.headers = Object.fromEntries(Object.entries(rest.headers).filter(([name]) => !KEY_HEADERS.has(name.trim().toLowerCase())));
  }
  return rest;
}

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
    provider: api.id,
    adapterId: api.id,
    targetUrl: api.fetchUrl,
    userId,
    ...(keys.apiKeys ? { vaultStore: keys.apiKeys } : {}),
    ...(keys.mcp ? { mcpVaultStore: keys.mcp } : {}),
    ...(masterKey ? { vaultMasterKey: masterKey } : {}),
    callerApiKeys: payload.apiKeys,
    callerHeaders: payload.headers,
    env: envVars,
  });
  // A page has its HTML to fall back on. The API's own address has nothing else.
  const hasNoPage = isSameApiEndpointOriginAndPath(api.fetchUrl, url.normalized) || api.id === 'walmart';
  if (!key.ok) {
    if (key.outcome === 'vault_error') {
      const { outcome, error, adapter: adapterId, provider, message } = key;
      return { refused: { url: rawUrl, status: key.status, body: { ok: false, success: false, outcome, error, adapter: adapterId, provider, message } } };
    }
    return hasNoPage ? { refused: { url: rawUrl, ...buildKeyRequiredResponse({ ...key, isPrivate }) } } : {};
  }

  const ask = async () => {
    const answer = await sendWithKey(api, key.apiKey, payload, env, selfHost);
    if (answer.ok) {
      const { status, contentType, body, truncated } = answer;
      return { answer: { url: api.fetchUrl, status, contentType, body, ...(truncated ? { truncated: true } : {}) } };
    }
    if (!hasNoPage) return {};
    const { status, error, message } = answer;
    return { refused: { url: rawUrl, status, body: { ok: false, success: false, error, adapter: api.id, message } } };
  };
  return { ask, usesOwnKey: key.requiresPrivateVisibility };
}

/** Sends the API request. An error message never holds the key. */
async function sendWithKey(api: KeyedApi, apiKey: string, payload: Record<string, unknown>, env: OptionalStorageBindings, selfHost: string | undefined) {
  const envVars = env as unknown as Record<string, unknown>;
  const from = { provider: api.id, callerApiKeys: payload.apiKeys, callerHeaders: payload.headers, env: envVars };
  const extraHeaders = await resolveOfficialApiExtraHeadersAsync({ ...from, apiKey, targetUrl: api.fetchUrl, baseHeaders: api.headers });
  const extraSecrets = resolveOfficialApiExtraSecrets({ ...from, extraHeaders });
  const contact = api.id === 'usajobs' ? envVars.USAJOBS_USER_AGENT : undefined; // USAJOBS asks for the key owner's address
  const fetchFn = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
  const res = await fetchWithOfficialApiKey({
    url: api.fetchUrl,
    apiKey,
    injection: resolveOfficialApiProviderSpecForUrl(api.id, api.fetchUrl).defaultInjection ?? { kind: 'query', name: 'key' },
    ...(api.method === 'GET' || api.method === 'POST' ? { method: api.method } : {}),
    ...(api.requestBody ? { body: api.requestBody } : {}),
    ...(api.contentType ? { contentType: api.contentType } : {}),
    accept: api.accept,
    ...(extraHeaders ? { extraHeaders } : {}),
    ...(extraSecrets.length > 0 ? { extraSecrets } : {}),
    ...(typeof contact === 'string' && isValidUserAgentHeaderValue(contact) ? { userAgent: contact.trim() } : {}),
    ...(fetchFn ? { fetchFn } : {}),
    ...(selfHost ? { selfHost } : {}),
    maxBytes: api.maxBytes,
    respectRobots: true,
  });
  if (res.ok) return res;
  return {
    ok: false as const,
    status: res.status >= 400 && res.status < 500 ? res.status : 502,
    error: res.error,
    message: scrubSecretFromText(res.message, [apiKey, ...extraSecrets]),
  };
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
