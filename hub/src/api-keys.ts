/**
 * Which key an official API gets. Go (`internal/extract/official_api_key.go`) knows the providers, the names a key can
 * go by, and the keys in the request and the settings. This file asks the user's stored keys first. `api-key-store.ts`
 * keeps those, and `keyed-fetch.ts` sends the request.
 */

import { type ApiKeyVaultStore, normalizeApiKeyUserId } from './api-key-store';
import { bytesToHex } from './bytes';
import type { OfficialApiKeyInjection } from './keyed-fetch';
import { type McpVaultStore, unsealVaultCredentials } from './mcp-vault';
import { callCoreWasm } from './wasm-bridge';

/** The parts of a request that can bring keys along, and the hub's settings. */
export interface KeyCaller {
  apiKeys?: unknown;
  headers?: unknown;
  env?: Record<string, unknown> | undefined;
}

// The Worker's `env` also holds bindings, which are not JSON.
const forGo = ({ apiKeys, headers, env = {} }: KeyCaller) => ({
  apiKeys,
  headers,
  env: Object.fromEntries(Object.entries(env).filter(([, value]) => typeof value === 'string')),
});

export function hasExplicitCallerApiKeys({ apiKeys, headers }: KeyCaller): boolean {
  if (!apiKeys && !headers) return false;
  return callCoreWasm<{ has: boolean }>('official_api_has_caller_keys', { apiKeys, headers }).has;
}

interface MissingKey {
  envKeyName: string;
  message: string;
}

interface KeyPlan {
  adapter: string;
  provider: string;
  envKeyName: string;
  vaultProvider: string;
  injection: OfficialApiKeyInjection;
  vaultNames: string[];
  connectorSlugs: string[];
  key: { apiKey: string; source: 'caller' | 'env' | 'demo'; envKeyName: string } | null;
  missingSecret: MissingKey | null;
  unconfigured: MissingKey;
}

type ProviderNames = Pick<KeyPlan, 'provider' | 'envKeyName' | 'vaultProvider'>;

export type ResolvedApiKey =
  | (ProviderNames & {
      ok: true;
      apiKey: string;
      source: 'vault' | 'caller' | 'env' | 'demo';
      injection: OfficialApiKeyInjection;
      /** The key is the user's own, so what it reads is too. */
      requiresPrivateVisibility: boolean;
    })
  | (ProviderNames & {
      ok: false;
      outcome: 'key_required' | 'vault_error';
      status: 422 | 403 | 500 | 503;
      error: string;
      adapter: string;
      message: string;
    });

interface KeyOwner {
  userId?: string;
  vaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  vaultMasterKey?: string;
}

type StoredKey = { ok: true; apiKey: string } | { ok: false; status: 403 | 500 | 503; error: string; message: string };

/**
 * Finds the key for an API: the user's stored key, one from their MCP connectors, one in the request, the hub's own, or
 * the provider's demo key. A stored key that cannot be opened is an error, and never falls back to another key.
 */
export async function resolveOfficialApiKey(
  params: KeyOwner & { adapterId: string; targetUrl?: string; caller?: KeyCaller },
): Promise<ResolvedApiKey> {
  const plan = callCoreWasm<KeyPlan>('official_api_key_plan', {
    adapterId: params.adapterId,
    targetUrl: params.targetUrl,
    caller: forGo(params.caller ?? {}),
  });
  const names = { provider: plan.provider, envKeyName: plan.envKeyName, vaultProvider: plan.vaultProvider };
  const stored = (await keyFromVault(plan, params)) ?? (await keyFromConnector(plan, params));
  if (stored && !stored.ok) return { ...stored, ...names, outcome: 'vault_error', adapter: plan.adapter };

  const key = stored ? { apiKey: stored.apiKey, source: 'vault' as const, envKeyName: plan.envKeyName } : plan.key;
  const missing = key ? plan.missingSecret : plan.unconfigured;
  if (!key || missing) {
    return { ...names, ...(missing ?? plan.unconfigured), ok: false, outcome: 'key_required', status: 422, error: 'key_required', adapter: plan.adapter };
  }
  const isOwn = key.source === 'vault' || key.source === 'caller';
  return { ...names, ...key, ok: true, injection: plan.injection, requiresPrivateVisibility: isOwn };
}

async function keyFromVault(plan: KeyPlan, owner: KeyOwner): Promise<StoredKey | null> {
  if (!owner.vaultStore) return null;
  const userId = normalizeApiKeyUserId(owner.userId);
  for (const provider of plan.vaultNames) {
    const found = await owner.vaultStore.getApiKey({ userId, provider, vaultMasterKey: owner.vaultMasterKey });
    if (found.ok) return found;
    if (found.status !== 404) return { ...found, status: found.status };
  }
  return null;
}

/** A user can also connect an API as an MCP connector under the provider's name. Its credentials then hold the key. */
async function keyFromConnector(plan: KeyPlan, owner: KeyOwner): Promise<StoredKey | null> {
  if (!owner.mcpVaultStore) return null;
  const userId = normalizeApiKeyUserId(owner.userId);
  for (const slug of plan.connectorSlugs) {
    const row = await owner.mcpVaultStore.getServer(userId, slug);
    if (!row?.enabled || !row.encryptedCredentials || normalizeApiKeyUserId(row.userId) !== userId) continue;
    const opened = await unsealVaultCredentials({
      vaultMasterKey: owner.vaultMasterKey,
      userId,
      remoteOrigin: row.remoteOrigin,
      remoteUrl: row.remoteUrl,
      id: row.id,
      serverId: row.id,
      slug: row.slug,
      authType: row.authType,
      secretVersion: row.secretVersion,
      ciphertext: row.encryptedCredentials,
    });
    if (!opened.ok) {
      const { error, message } = opened;
      return { ok: false, status: error === 'vault_master_key_unconfigured' ? 503 : 500, error, message };
    }
    const { kind, oauth, headers } = opened.payload;
    const { apiKey } = callCoreWasm<{ apiKey: string }>('official_api_connector_key', {
      ...(kind === 'oauth2' ? { accessToken: oauth?.accessToken } : {}),
      ...(kind === 'headers' ? { headers } : {}),
      prefix: plan.injection.prefix,
    });
    if (apiKey) return { ok: true, apiKey };
  }
  return null;
}

/** The headers that an API wants next to its key, such as a client ID or a signature, and the secrets among them. */
export async function officialApiCompanions(params: {
  provider: string;
  apiKey: string;
  targetUrl: string;
  caller: KeyCaller;
  baseHeaders?: Record<string, string>;
  nowMs?: number;
}): Promise<{ headers: Record<string, string>; secrets: string[] }> {
  const { provider, apiKey, targetUrl, baseHeaders, nowMs = Date.now() } = params;
  const found = callCoreWasm<{ headers: Record<string, string> | null; secrets: string[]; podcastIndexSecret?: string }>(
    'official_api_companions',
    { provider, targetUrl, baseHeaders, caller: forGo(params.caller), randomNonce: crypto.randomUUID().slice(0, 12) },
  );
  const headers = { ...found.headers };
  if (found.podcastIndexSecret) {
    const date = String(Math.floor(nowMs / 1000));
    const signed = new TextEncoder().encode(`${apiKey}${found.podcastIndexSecret}${date}`);
    headers['X-Auth-Key'] = apiKey;
    headers['X-Auth-Date'] = date;
    headers.Authorization = bytesToHex(await crypto.subtle.digest('SHA-1', signed));
  }
  return { headers, secrets: found.secrets };
}
