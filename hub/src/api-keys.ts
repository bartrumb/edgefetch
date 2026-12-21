/**
 * Which key an official API gets. Go (`internal/extract/official_api_key.go`) knows the providers, the names a key can
 * go by, and the keys in the request and the settings. This file asks the user's stored keys first. `api-key-store.ts`
 * keeps those, and `keyed-fetch.ts` sends the request.
 */

import { type ApiKeyVaultStore, normalizeApiKeyUserId } from './api-key-store';
import { bytesToHex } from './bytes';
import type { OfficialApiKeyInjection } from './keyed-fetch';
import { unsealServerSecret } from './mcp-credentials';
import type { McpVaultStore } from './mcp-vault';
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
  const stored = (await keyFromVault(plan, params)) ?? (await keyFromConnector(plan, params));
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
async function keyFromConnector(plan: KeyPlan, { userId, mcpVaultStore: vaultStore, vaultMasterKey }: KeyOwner): Promise<StoredKey | null> {
  if (!vaultStore) return null;
  const owner = normalizeApiKeyUserId(userId);
  for (const slug of plan.connectorSlugs) {
    const row = await vaultStore.getServer(owner, slug);
    if (!row?.enabled || !row.encryptedCredentials || normalizeApiKeyUserId(row.userId) !== owner) continue;
    const opened = await unsealServerSecret(row, { vaultStore, vaultMasterKey, now: Date.now() });
    if (!opened.ok) return opened;
    const { kind, oauth, headers } = opened.secret;
    const { apiKey } = callCoreWasm<{ apiKey: string }>('official_api_connector_key', {
      ...(kind === 'oauth2' ? { accessToken: oauth?.accessToken } : {}),
      ...(kind === 'headers' ? { headers } : {}),
      prefix: plan.prefix,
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
  const { headers, secrets, signText } = callCoreWasm<{ headers: Record<string, string>; secrets: string[]; signText?: string }>(
    'official_api_companions',
    { provider, apiKey, targetUrl, baseHeaders, caller: forGo(params.caller), randomNonce: crypto.randomUUID().slice(0, 12), nowMs },
  );
  if (signText) headers.Authorization = bytesToHex(await crypto.subtle.digest('SHA-1', new TextEncoder().encode(signText)));
  return { headers, secrets };
}
