/**
 * Virtual MCP servers: services without an MCP server of their own (Strava, Trailforks, Garmin Connect) whose REST API
 * the hub offers as tools. Go (`internal/mcpfed/virtual_*.go`) holds the tools, the consent rule, the request each tool
 * stands for and the cleaning of the reply. The token is always the server owner's own, and goes to the vendor's API only.
 */
import type { ApiKeyVaultStore } from './api-key-store';
import { fetchWithOfficialApiKey } from './keyed-fetch';
import { unsealVaultCredentials, type CachedMcpToolSchema, type StoredMcpServerRow, type VaultSecretPayload } from './mcp-vault';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

export interface VirtualMcpServer {
  serverId: string;
  domains: string[];
  tools: CachedMcpToolSchema[];
}

/** The virtual server behind a connected row, or null when the row is a real MCP server. */
export function virtualServerForRow(
  row: Pick<StoredMcpServerRow, 'slug' | 'remoteUrl' | 'cachedTools'>,
): VirtualMcpServer | null {
  return callCoreWasm<{ server: VirtualMcpServer | null }>('mcp_virtual_server', {
    slug: row.slug,
    remoteUrl: row.remoteUrl,
    cachedTools: row.cachedTools.length,
  }).server;
}

interface RestCredential {
  apiKey: string;
  header: string;
  prefix?: string;
  extra: Record<string, string>;
}

export interface VirtualMcpCallParams {
  userId: string;
  serverRow: StoredMcpServerRow;
  server: VirtualMcpServer;
  action: 'list_tools' | 'call_tool';
  toolName: string;
  arguments: Record<string, unknown>;
  allowedMcpTools: ReadonlySet<string>;
  writeConsent?: boolean;
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  fetchFn?: typeof fetch;
  selfHost?: string;
  timeoutMs?: number;
}

export interface VirtualMcpCallResult {
  status: number;
  body: Record<string, unknown>;
}

function listVirtualTools(row: StoredMcpServerRow, server: VirtualMcpServer): VirtualMcpCallResult {
  return {
    status: 200,
    body: {
      ok: true,
      action: 'list_tools',
      visibility: 'private',
      cached: false,
      server: row.slug,
      domains: server.domains,
      count: server.tools.length,
      sanitized: true,
      fullySanitized: true,
      tools: server.tools,
    },
  };
}

/** Runs a tool of a virtual server. The caller has already checked the row: enabled, safe URL, not a refused site. */
export async function executeVirtualMcpRestCall(params: VirtualMcpCallParams): Promise<VirtualMcpCallResult> {
  const { serverRow: row, server, toolName } = params;
  const refuse = (status: number, error: string, message: string): VirtualMcpCallResult => ({
    status,
    body: {
      ok: false,
      visibility: 'private',
      server: row.slug,
      ...(toolName ? { tool: toolName } : {}),
      error,
      message,
      sanitized: true,
      fullySanitized: true,
    },
  });

  // A person's own account is behind the token, so a row shared by someone else is not used here.
  if (row.userId !== params.userId) {
    return refuse(404, 'mcp_server_not_connected', `No connected MCP server matching "${row.slug}" found for current user`);
  }
  if (params.action === 'list_tools') return listVirtualTools(row, server);

  const plan = callCoreWasm<{
    status?: number;
    errorCode?: string;
    message?: string;
    method: 'GET' | 'POST' | 'PUT';
    url: string;
    body?: string;
  }>('mcp_virtual_plan', {
    serverId: server.serverId,
    slug: row.slug,
    tool: toolName,
    arguments: params.arguments,
    allowedTools: [...params.allowedMcpTools],
    ...(params.writeConsent !== undefined ? { writeConsent: params.writeConsent } : {}),
  });
  if (plan.errorCode) return refuse(plan.status ?? 400, plan.errorCode, plan.message ?? plan.errorCode);

  let secret: VaultSecretPayload | null = null;
  if (row.encryptedCredentials && row.authType !== 'none') {
    const unsealed = await unsealVaultCredentials({
      vaultMasterKey: params.vaultMasterKey,
      userId: params.userId,
      remoteOrigin: row.remoteOrigin,
      remoteUrl: row.remoteUrl,
      id: row.id,
      slug: row.slug,
      authType: row.authType,
      secretVersion: row.secretVersion ?? 1,
      ciphertext: row.encryptedCredentials,
    });
    if (!unsealed.ok) {
      return refuse(unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500, unsealed.error, unsealed.message);
    }
    secret = unsealed.payload;
  }
  let credential = callCoreWasm<{ credential: RestCredential | null }>('mcp_virtual_credential', { secret }).credential;
  if (!credential && params.apiKeyVaultStore && params.vaultMasterKey) {
    const own = await params.apiKeyVaultStore.getApiKey({
      userId: params.userId,
      provider: server.serverId,
      vaultMasterKey: params.vaultMasterKey,
    });
    if (own.ok) credential = { apiKey: own.apiKey, header: 'Authorization', prefix: 'Bearer ', extra: {} };
  }
  if (!credential) {
    return refuse(401, 'mcp_oauth_required', `Per-user OAuth token in Vault is required for "${server.serverId}".`);
  }

  const reply = await fetchWithOfficialApiKey({
    url: plan.url,
    apiKey: credential.apiKey,
    injection: { kind: 'header', name: credential.header, ...(credential.prefix ? { prefix: credential.prefix } : {}) },
    method: plan.method,
    ...(plan.body !== undefined ? { body: plan.body } : {}),
    extraHeaders: credential.extra,
    fetchFn: params.fetchFn,
    selfHost: params.selfHost,
    timeoutMs: params.timeoutMs,
  });
  if (!reply.ok) return refuse(reply.status, reply.error, reply.message);

  return callCoreWasmRaw<VirtualMcpCallResult>(
    'mcp_virtual_sanitize_answer',
    {
      serverSlug: row.slug,
      serverName: row.name,
      remoteOrigin: row.remoteOrigin,
      toolName,
      selfHost: params.selfHost ?? '',
      secret,
      extraSecrets: [credential.apiKey, params.vaultMasterKey?.trim() ?? ''],
    },
    reply.body,
  );
}
