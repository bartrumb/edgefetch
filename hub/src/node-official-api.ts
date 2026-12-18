/**
 * Official APIs that need a key, for a request that a node answers. The keys (the caller's, their vault's or this hub's)
 * never leave this hub: it asks the API itself and sends the answer along, and the node formats it.
 */
import {
  type ApiKeyVaultStore,
  buildKeyRequiredResponse,
  isSameApiEndpointOriginAndPath,
  resolveOfficialApiKey,
} from './api-keys';
import { resolveSiteExtractorTwin } from './extractors/registry';
import { resolveAtsPreFetchSpec } from './jobs';
import type { McpVaultStore } from './mcp-vault';
import type { RelayRequestBody } from './node-relay';
import { validatePublicHttpsTargetUrl } from './overflow';
import type { OptionalStorageBindings } from './storage';
import { executeKeyedTwinOfficialFetch } from './twin-transport';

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

async function askApi(
  rawUrl: unknown,
  payload: Record<string, unknown>,
  caller: { env: OptionalStorageBindings; userId: string; isPrivate: boolean; selfHost: string | undefined; keys: KeyStores },
): Promise<{ answer?: OfficialApis[number]; refused?: RefusedPage; usedOwnKey?: boolean }> {
  const { env, userId, isPrivate, selfHost, keys } = caller;
  const url = validatePublicHttpsTargetUrl(rawUrl, selfHost);
  if (!url.ok || resolveAtsPreFetchSpec(url.normalized)) return {};
  const adapter = resolveSiteExtractorTwin(url.normalized, { allowPageKeyTwins: false });
  if (adapter?.authMode !== 'key') return {};

  const envVars = env as unknown as Record<string, unknown>;
  const masterKey = [envVars.API_KEY_VAULT_MASTER_KEY, envVars.VAULT_MASTER_KEY].find((k): k is string => typeof k === 'string' && k.trim() !== '');
  const key = await resolveOfficialApiKey({
    provider: adapter.id,
    adapterId: adapter.id,
    targetUrl: adapter.fetchUrl,
    userId,
    ...(keys.apiKeys ? { vaultStore: keys.apiKeys } : {}),
    ...(keys.mcp ? { mcpVaultStore: keys.mcp } : {}),
    ...(masterKey ? { vaultMasterKey: masterKey } : {}),
    callerApiKeys: payload.apiKeys,
    callerHeaders: payload.headers,
    env: envVars,
  });
  // A page has its HTML to fall back on. The API's own address has nothing else.
  const hasNoPage = isSameApiEndpointOriginAndPath(adapter.fetchUrl, url.normalized) || adapter.id === 'walmart';
  if (!key.ok) {
    if (key.outcome === 'vault_error') {
      const { outcome, error, adapter: adapterId, provider, message } = key;
      return { refused: { url: rawUrl, status: key.status, body: { ok: false, success: false, outcome, error, adapter: adapterId, provider, message } } };
    }
    return hasNoPage ? { refused: { url: rawUrl, ...buildKeyRequiredResponse({ ...key, isPrivate }) } } : {};
  }

  const publicFetch = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
  const out = await executeKeyedTwinOfficialFetch({
    twin: adapter,
    requestedUrl: url.normalized,
    apiKey: key.apiKey,
    callerApiKeys: payload.apiKeys,
    callerHeaders: payload.headers,
    env: envVars,
    ...(publicFetch ? { fetchFn: publicFetch } : {}),
    ...(selfHost ? { selfHost } : {}),
  });
  const usedOwnKey = key.requiresPrivateVisibility;
  if (!out.ok) {
    if (!hasNoPage) return { usedOwnKey };
    return { refused: { url: rawUrl, status: out.status, body: { ok: false, success: false, error: out.error, adapter: adapter.id, message: out.message } } };
  }
  return {
    usedOwnKey,
    answer: {
      url: adapter.fetchUrl,
      status: Number(out.item.status),
      contentType: String(out.item.contentType ?? ''),
      body: out.body,
      ...(out.item.truncated === true ? { truncated: true } : {}),
    },
  };
}

/** Asks the official API of each page that needs one. An answer read with a user's own key is private to that user. */
export async function askOfficialApis(
  urls: unknown[],
  payload: Record<string, unknown>,
  caller: Parameters<typeof askApi>[2],
): Promise<{ answers: OfficialApis; refused: RefusedPage[]; isPrivate: boolean }> {
  const asked = await Promise.all(urls.map((u) => askApi(u, payload, caller)));
  return {
    answers: asked.flatMap((a) => a.answer ?? []),
    refused: asked.flatMap((a) => a.refused ?? []),
    isPrivate: caller.isPrivate || asked.some((a) => a.usedOwnKey),
  };
}
