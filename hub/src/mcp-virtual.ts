/**
 * Virtual MCP servers: services without an MCP server of their own (Strava, Trailforks, Garmin Connect) whose REST API
 * the hub offers as tools. Go (`internal/mcpfed/virtual_*.go`) holds the tools, the consent rule, the request each tool
 * stands for and the cleaning of the reply. The token is always the server owner's own, and goes to the vendor's API only.
 */
import type { ApiKeyVaultStore } from './api-key-store';
import { fetchWithOfficialApiKey } from './keyed-fetch';

import { slimRow, type QueryMcpCallOutput } from './mcp-sanitize';
import { unsealVaultCredentials, type StoredMcpServerRow, type VaultSecretPayload } from './mcp-vault';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

/** `mcpfed.VirtualRequest`: the API request that a tool call stands for. */
export interface VirtualRequest {
  serverId: string;
  method: 'GET' | 'POST' | 'PUT';
  url: string;
  body?: string;
}

interface RestCredential {
  apiKey: string;
  header: string;
  prefix?: string;
  extra: Record<string, string>;
}

interface VirtualMcpCall {
  row: StoredMcpServerRow;
  request: VirtualRequest;
  toolName: string;
  access: { callerId: string; selfHost: string };
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  fetchFn: typeof fetch;
  timeoutMs?: number;
}

/** Sends the request that Go planned for a tool of a virtual server. */
export async function executeVirtualMcpRestCall(
  params: VirtualMcpCall,
): Promise<QueryMcpCallOutput | { status: number; error: string; message: string }> {
  const { row, request, access } = params;
  const userId = access.callerId;
  let secret: VaultSecretPayload | null = null;
  if (row.encryptedCredentials && row.authType !== 'none') {
    const unsealed = await unsealVaultCredentials({
      vaultMasterKey: params.vaultMasterKey,
      userId,
      remoteOrigin: row.remoteOrigin,
      remoteUrl: row.remoteUrl,
      id: row.id,
      slug: row.slug,
      authType: row.authType,
      secretVersion: row.secretVersion ?? 1,
      ciphertext: row.encryptedCredentials,
    });
    if (!unsealed.ok) {
      const status = unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500;
      return { status, error: unsealed.error, message: unsealed.message };
    }
    secret = unsealed.payload;
  }
  let credential = callCoreWasm<{ credential: RestCredential | null }>('mcp_virtual_credential', { secret }).credential;
  if (!credential && params.apiKeyVaultStore && params.vaultMasterKey) {
    const own = await params.apiKeyVaultStore.getApiKey({
      userId,
      provider: request.serverId,
      vaultMasterKey: params.vaultMasterKey,
    });
    if (own.ok) credential = { apiKey: own.apiKey, header: 'Authorization', prefix: 'Bearer ', extra: {} };
  }
  if (!credential) {
    const message = `Per-user OAuth token in Vault is required for "${request.serverId}".`;
    return { status: 401, error: 'mcp_oauth_required', message };
  }

  const reply = await fetchWithOfficialApiKey({
    url: request.url,
    apiKey: credential.apiKey,
    injection: { kind: 'header', name: credential.header, ...(credential.prefix ? { prefix: credential.prefix } : {}) },
    method: request.method,
    ...(request.body !== undefined ? { body: request.body } : {}),
    extraHeaders: credential.extra,
    fetchFn: params.fetchFn,
    selfHost: access.selfHost,
    timeoutMs: params.timeoutMs,
  });
  if (!reply.ok) return { status: reply.status, error: reply.error, message: reply.message };

  return callCoreWasmRaw<QueryMcpCallOutput>(
    'mcp_virtual_sanitize_answer',
    {
      row: slimRow(row),
      access,
      toolName: params.toolName,
      secret,
      extraSecrets: [credential.apiKey, params.vaultMasterKey?.trim() ?? ''],
    },
    reply.body,
  );
}
