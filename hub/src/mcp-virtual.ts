/**
 * Virtual MCP servers: services without an MCP server of their own (Strava, Trailforks, Garmin Connect) whose REST API
 * the hub offers as tools. Go (`internal/mcpfed/virtual_*.go`) holds the tools, the consent rule, the request each tool
 * stands for and the cleaning of the reply. The token is always the server owner's own, and goes to the vendor's API only.
 */
import type { ApiKeyVaultStore } from './api-key-store';
import { fetchWithOfficialApiKey } from './keyed-fetch';
import { unsealServerSecret } from './mcp-credentials';
import { slimRow, type QueryMcpCallOutput } from './mcp-sanitize';
import type { McpVaultStore, StoredMcpServerRow } from './mcp-vault';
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
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  fetchFn: typeof fetch;
  timeoutMs?: number;
  userAgent?: string;
}

/** Sends the request that Go planned for a tool of a virtual server. */
export async function executeVirtualMcpRestCall(
  params: VirtualMcpCall,
): Promise<QueryMcpCallOutput | { status: number; error: string; message: string }> {
  const { row, request, access, vaultMasterKey, apiKeyVaultStore } = params;
  const unsealed = await unsealServerSecret(row, { vaultStore: params.vaultStore, vaultMasterKey, now: Date.now() });
  if (!unsealed.ok) return unsealed;
  const { secret } = unsealed;
  type CredentialChoice =
    | { credential: RestCredential; refusal?: null }
    | { credential?: null; refusal: { status: number; error: string; message: string } };
  let chosen = callCoreWasm<CredentialChoice>('mcp_virtual_credential', { secret, serverId: request.serverId });
  if (!chosen.credential && apiKeyVaultStore) {
    const own = await apiKeyVaultStore.getApiKey({ userId: row.userId, provider: request.serverId, vaultMasterKey });
    if (own.ok) {
      chosen = callCoreWasm<CredentialChoice>('mcp_virtual_credential', {
        serverId: request.serverId,
        fallbackApiKey: own.apiKey,
      });
    }
  }
  if (!chosen.credential) return chosen.refusal!;
  const { credential } = chosen;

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
    ...(params.userAgent ? { userAgent: params.userAgent } : {}),
  });
  if (!reply.ok) return { status: reply.status, error: reply.error, message: reply.message };

  return callCoreWasmRaw<QueryMcpCallOutput>(
    'mcp_virtual_sanitize_answer',
    {
      row: slimRow(row),
      access,
      toolName: params.toolName,
      secret,
      extraSecrets: [credential.apiKey, vaultMasterKey?.trim() ?? ''],
    },
    reply.body,
  );
}
