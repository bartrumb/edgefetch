/**
 * Which key an official API gets. Go (`internal/extract/official_api_key.go`) knows the providers, the names a key can
 * go by, and the keys in the request and the settings. This file asks the user's stored keys first. `api-key-store.ts`
 * keeps those, and `keyed-fetch.ts` sends the request.
 */

import { type ApiKeyVaultStore, normalizeApiKeyUserId } from './api-key-store';
import { bytesToHex } from './bytes';
import type { OfficialApiKeyInjection } from './keyed-fetch';
import { withServerCredentials } from './mcp-credentials';
import type { McpVaultStore, VaultSecretPayload } from './mcp-vault';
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

interface FoundKey {
  ok: true;
  provider: string;
  envKeyName: string;
  vaultProvider: string;
  adapter: string;
  apiKey: string;
  source: 'vault' | 'caller' | 'env' | 'demo';
  injection: OfficialApiKeyInjection;
  /** The key is the user's own, so what it reads is too. */
  requiresPrivateVisibility: boolean;
}

interface NoKey extends Pick<FoundKey, 'provider' | 'envKeyName' | 'vaultProvider' | 'adapter'> {
  ok: false;
  outcome: 'key_required' | 'vault_error';
  status: number;
  error: string;
  message: string;
}

/** `extract.OfficialAPIKeyAnswer` */
export type ResolvedApiKey = FoundKey | NoKey;

/** `extract.OfficialAPIKeyPlan` */
interface KeyPlan {
  vaultNames: string[];
  connectorSlugs: string[];
  prefix: string;
  withStored: ResolvedApiKey;
  withoutStored: ResolvedApiKey;
}

interface KeyOwner {
  userId?: string;
  vaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  vaultMasterKey?: string;
  fetchFn?: typeof fetch;
  selfHost?: string;
  now?: number;
}

type StoredKey = { ok: true; apiKey: string } | { ok: false; status: number; error: string; message: string };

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
  const callerEnv = params.caller?.env;
  const envFetch =
    (typeof callerEnv?.SAFE_PUBLIC_FETCH === 'function' ? (callerEnv.SAFE_PUBLIC_FETCH as typeof fetch) : undefined) ??
    (typeof callerEnv?.SAFE_FETCH === 'function' ? (callerEnv.SAFE_FETCH as typeof fetch) : undefined);
  const stored =
    (await keyFromVault(plan, params)) ??
    (await keyFromConnector(plan, { ...params, ...(params.fetchFn ?? envFetch ? { fetchFn: params.fetchFn ?? envFetch } : {}) }));
  if (!stored) return plan.withoutStored;
  if (!stored.ok) {
    const { provider, envKeyName, vaultProvider, adapter } = plan.withStored;
    return { ...stored, provider, envKeyName, vaultProvider, adapter, outcome: 'vault_error' };
  }
  return plan.withStored.ok ? { ...plan.withStored, apiKey: stored.apiKey } : plan.withStored;
}

async function keyFromVault(plan: KeyPlan, owner: KeyOwner): Promise<StoredKey | null> {
  if (!owner.vaultStore) return null;
  for (const provider of plan.vaultNames) {
    const found = await owner.vaultStore.getApiKey({ userId: owner.userId, provider, vaultMasterKey: owner.vaultMasterKey });
    if (found.ok || found.status !== 404) return found;
  }
  return null;
}

/** A user can also connect an API as an MCP connector under the provider's name. Its credentials then hold the key. */
async function keyFromConnector(
  plan: KeyPlan,
  { userId, mcpVaultStore: vaultStore, vaultMasterKey, fetchFn, selfHost, now }: KeyOwner,
): Promise<StoredKey | null> {
  if (!vaultStore) return null;
  const owner = normalizeApiKeyUserId(userId);
  for (const slug of plan.connectorSlugs) {
    const row = await vaultStore.getServer(owner, slug);
    if (!row?.enabled || !row.encryptedCredentials || normalizeApiKeyUserId(row.userId) !== owner) continue;
    const nowMs = now ?? Date.now();
    const x = {
      secret: null as VaultSecretPayload | null,
      fetchFn: fetchFn ?? fetch,
      ...(selfHost ? { selfHost } : {}),
      deadlineAt: Date.now() + 10_000,
    };
    const opened = await withServerCredentials(row, x, { vaultStore, vaultMasterKey, now: nowMs }, async () => {
      const { kind, oauth, headers } = x.secret!;
      const { apiKey } = callCoreWasm<{ apiKey: string }>('official_api_connector_key', {
        ...(kind === 'oauth2' ? { accessToken: oauth?.accessToken } : {}),
        ...(kind === 'headers' ? { headers } : {}),
        prefix: plan.prefix,
      });
      return { ok: true as const, apiKey };
    });
    if (!opened.ok) return opened;
    if (opened.apiKey) return { ok: true, apiKey: opened.apiKey };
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
  const { headers, secrets, signText } = callCoreWasm<{ headers: Record<string, string>; secrets: string[]; signText?: string }>(
    'official_api_companions',
    { provider, apiKey, targetUrl, baseHeaders, caller: forGo(params.caller), randomNonce: crypto.randomUUID().slice(0, 12), nowMs },
  );
  if (signText) headers.Authorization = bytesToHex(await crypto.subtle.digest('SHA-1', new TextEncoder().encode(signText)));
  return { headers, secrets };
}
