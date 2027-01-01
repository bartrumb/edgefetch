/**
 * The caller's connected MCP servers in a `/v1/agent` run. Go (`internal/agentloop`) picks the servers and tools the run
 * may use, and fences what they answer; this file reads the vault and makes the calls.
 */
import { listCallableServersForCaller, type AccessPolicyStore } from './access-policy';
import { executeFederatedMcpQuery, tryScrapeViaConnectedMcp, type QueryMcpCallInput } from './mcp-federation';
import type { McpVaultStore, StoredMcpServerRow } from './mcp-vault';
import { getActiveRequestTracer } from './otel';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

/** `agentloop.ResearchMCPAnswer`. Without a preview the call is not traced. */
export interface AgentMcpAnswer {
  ok: boolean;
  text: string;
  touched?: boolean;
  source?: { url: string; title?: string; via?: string; extractorId?: string };
  evidence?: { url: string; title?: string; markdown: string; json?: Record<string, unknown>; mcpServer?: string; mcpTool?: string };
  input?: Record<string, unknown>;
  preview?: Record<string, unknown>;
}

export interface AgentMcps {
  /** The servers of the run, each with only the tools it may call. */
  servers: StoredMcpServerRow[];
  /** The slugs of those that match the prompt or its URLs. */
  routed: string[];
  query(args: Record<string, unknown>): Promise<AgentMcpAnswer>;
  /** Reads a page with a connected server that covers it, or returns null. `onlyServers` limits which may, by ID. */
  scrape(url: string, query?: string, onlyServers?: string[]): Promise<AgentMcpAnswer | null>;
}

/** `agentloop.MCPWishes`: what the request asks of connected servers. */
export interface McpWishes {
  selectors: string[];
  allowedTools: string[];
  preferMcp: boolean;
}

/** `agentloop.ServerQuestion`: an answer, or the call to make. */
interface ServerQuestion {
  answer?: AgentMcpAnswer;
  server?: { id: string; ownerId: string; slug: string };
  gone?: AgentMcpAnswer;
  call?: QueryMcpCallInput;
}

/** Connects a run to the servers its request names. A run that names none gets none. */
export async function connectAgentMcps(params: {
  wishes: McpWishes;
  userId: string;
  scopes?: readonly string[];
  prompt: string;
  urls: string[];
  vaultStore: McpVaultStore | undefined;
  vaultMasterKey: string | undefined;
  fetchFn: typeof fetch;
  selfHost: string | undefined;
  accessPolicy: AccessPolicyStore | undefined;
  accessPolicyCacheKey: string | object | undefined;
  userAgent?: string;
}): Promise<AgentMcps> {
  const { wishes, userId, vaultStore, selfHost, accessPolicy, accessPolicyCacheKey: cacheKey } = params;
  let rows: StoredMcpServerRow[] = [];
  if (vaultStore && wishes.selectors.length > 0) {
    rows = accessPolicy
      ? (await listCallableServersForCaller(userId, { store: accessPolicy, vaultStore, ...(cacheKey !== undefined ? { cacheKey } : {}) })).rows
      : await vaultStore.listServers(userId);
  }
  const { servers, routed } =
    rows.length === 0
      ? { servers: [], routed: [] }
      : callCoreWasm<Pick<AgentMcps, 'servers' | 'routed'>>('agent_mcp_servers', {
          rows: rows.map((row) => ({ ...row, encryptedCredentials: null })),
          wishes,
          callerId: userId,
          prompt: params.prompt,
          urls: params.urls,
        });

  const query = async (args: Record<string, unknown>): Promise<AgentMcpAnswer> => {
    const question = callCoreWasm<ServerQuestion>('agent_mcp_ask', { args, servers, callerId: userId, isEnabled: wishes.selectors.length > 0 });
    const { server, call } = question;
    if (server) {
      const current = await vaultStore?.getServer(server.ownerId, server.slug);
      if (!current?.enabled || current.id !== server.id) return question.gone!;
    }
    if (question.answer) return question.answer;
    const { status, body } = await executeFederatedMcpQuery({ ...access(), input: call!, tracer: getActiveRequestTracer() });
    return callCoreWasmRaw<AgentMcpAnswer>('agent_mcp_answered', { server, call, status }, JSON.stringify(body));
  };

  const scrape = async (url: string, pageQuery?: string, onlyServers?: string[]): Promise<AgentMcpAnswer | null> => {
    const pageServers = onlyServers ? servers.filter((s) => onlyServers.includes(s.id)) : servers;
    if (pageServers.length === 0) return null;
    const out = await tryScrapeViaConnectedMcp({
      ...access(),
      targetUrl: url,
      ...(pageQuery ? { query: pageQuery } : {}),
      preferMcp: wishes.preferMcp,
      allowedServerIds: new Set(pageServers.map((s) => s.id)),
    });
    return out && callCoreWasm<AgentMcpAnswer>('agent_mcp_page', { url, page: out.body });
  };

  const access = () => ({
    userId,
    ...(params.scopes !== undefined ? { scopes: params.scopes } : {}),
    allowedMcpTools: wishes.allowedTools,
    vaultStore: vaultStore!,
    vaultMasterKey: params.vaultMasterKey,
    fetchFn: params.fetchFn,
    ...(selfHost ? { selfHost } : {}),
    ...(params.userAgent ? { userAgent: params.userAgent } : {}),
    ...(accessPolicy ? { accessPolicy, ...(cacheKey !== undefined ? { accessPolicyCacheKey: cacheKey } : {}) } : {}),
  });
  return { servers, routed, query, scrape };
}
