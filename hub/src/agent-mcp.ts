/**
 * The caller's connected MCP servers in a `/v1/agent` run: which servers and tools the run may use, and the calls to
 * them. What a server answers reaches the run only as fenced, untrusted text.
 */
import { listCallableServersForCaller, type AccessPolicyStore } from './access-policy';
import { classifyClosedApiMcpTarget, filterVendorListedTools, isInternalOnlyDealerPortalTarget } from './mcp-catalog';
import {
  executeFederatedMcpQuery,
  extractMarkdownFromQueryMcpBody,
  formatFenceSafeUntrustedMcpEnvelope,
  matchConnectedMcpsForContext,
  sanitizeMcpMarkdownOutput,
  sanitizeRemoteMcpText,
  tryScrapeViaConnectedMcp,
} from './mcp-federation';
import { isCommunityMcpBlocked } from './mcp-registry';
import {
  filterSafeCachedMcpTools,
  isCachedMcpToolPermitted,
  isSafeMcpIdentifier,
  isValidMcpConnectorSlug,
  type McpVaultStore,
  parseAllowedMcpTools,
  type StoredMcpServerRow,
  toPublicMcpServerSummary,
} from './mcp-vault';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer } from './otel';
import { callCoreWasm } from './wasm-bridge';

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
  /** Reads a page with a connected server that covers it, or returns null. */
  scrape(url: string, query?: string): Promise<AgentMcpAnswer | null>;
}

interface McpWishes {
  selectors: string[];
  allowedTools: Set<string>;
  preferMcp: boolean;
}

/** What the request asks of connected servers, or why it may not. */
export function readMcpWishes(
  payload: Record<string, unknown>,
  principal: string,
): { ok: true; wishes: McpWishes } | { ok: false; status: number; error: string; message: string } {
  const auth = getActiveCallerAuthContext();
  const mayCall = !(auth?.principal ?? principal).startsWith('oauth:') || Boolean(auth?.scopes.includes('mcp:call'));
  const selectors = (Array.isArray(payload.mcpServers) ? payload.mcpServers : [])
    .filter((s): s is string => typeof s === 'string' && s.trim().length > 0 && s.trim().length <= 253)
    .map((s) => s.trim());
  const tools = payload.allowedMcpTools;
  const asksForMcp =
    selectors.length > 0 ||
    payload.preferMcp === true ||
    payload.useConnectedMcp === true ||
    payload.allowWriteMcpTools === true ||
    (tools !== undefined && tools !== null && (!Array.isArray(tools) || tools.length > 0));
  if (asksForMcp && !mayCall) {
    return { ok: false, status: 403, error: 'insufficient_scope', message: 'Scope mcp:call is required to use connected MCP servers in /v1/agent.' };
  }
  const allowed = parseAllowedMcpTools(tools);
  if (!allowed.ok) return { ok: false, status: 400, error: allowed.error, message: allowed.message };
  return { ok: true, wishes: { selectors, allowedTools: allowed.allowed, preferMcp: payload.preferMcp === true } };
}

function selectorMatches(selector: string, row: StoredMcpServerRow): boolean {
  return callCoreWasm<{ matched: boolean }>('agent_mcp_selector_match', { selector, rowId: row.id, rowSlug: row.slug }).matched;
}

/** Whether a server may be used by an agent at all. */
function isUsable(row: StoredMcpServerRow): boolean {
  const target = { slug: row.slug, name: row.name, remoteUrl: row.remoteUrl, remoteOrigin: row.remoteOrigin };
  const { trustTier, untrusted, source } = row as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
  return (
    row.enabled &&
    isValidMcpConnectorSlug(row.slug) &&
    !isCommunityMcpBlocked({ ...target, trustTier, untrusted, source }) &&
    !classifyClosedApiMcpTarget(target).refused &&
    !isInternalOnlyDealerPortalTarget(target)
  );
}

const refused = (error: string, message: string): AgentMcpAnswer => ({ ok: false, text: JSON.stringify({ error, message }) });

const fenced = (attributes: Record<string, string>, content: string, maxChars: number): string =>
  formatFenceSafeUntrustedMcpEnvelope({ tag: 'untrusted_mcp_tool_output', attributes, content, maxChars });

/** Connects a run to the servers its request names. A run that names none gets none. */
export async function connectAgentMcps(params: {
  wishes: McpWishes;
  userId: string;
  prompt: string;
  urls: string[];
  vaultStore: McpVaultStore | undefined;
  vaultMasterKey: string | undefined;
  fetchFn: typeof fetch;
  selfHost: string | undefined;
  accessPolicy: AccessPolicyStore | undefined;
  accessPolicyCacheKey: string | object | undefined;
}): Promise<AgentMcps> {
  const { wishes, userId, vaultStore, selfHost } = params;
  if (!vaultStore || wishes.selectors.length === 0) {
    const none = async () => refused('mcp_not_enabled_for_run', 'This agent run names no connected MCP server.');
    return { servers: [], routed: [], query: none, scrape: async () => null };
  }
  const policy = params.accessPolicy
    ? {
        accessPolicy: params.accessPolicy,
        ...(params.accessPolicyCacheKey !== undefined ? { accessPolicyCacheKey: params.accessPolicyCacheKey } : {}),
      }
    : {};
  const access = {
    userId,
    allowedMcpTools: wishes.allowedTools,
    vaultStore,
    vaultMasterKey: params.vaultMasterKey,
    fetchFn: params.fetchFn,
    ...(selfHost ? { selfHost } : {}),
    ...policy,
  };

  const servers = (await callableServers(params, vaultStore))
    .filter((row) => isUsable(row) && wishes.selectors.some((s) => selectorMatches(s, row)))
    .map((row) => {
      const cachedTools = filterVendorListedTools(row, filterSafeCachedMcpTools(row.cachedTools)).filter((t) =>
        isCachedMcpToolPermitted(row.slug, t, wishes.allowedTools, row.remoteOrigin, wishes.allowedTools.size > 0),
      );
      return { ...row, cachedTools, toolCount: cachedTools.length };
    });

  const query = async (args: Record<string, unknown>): Promise<AgentMcpAnswer> => {
    const action = typeof args.action === 'string' ? args.action : 'call_tool';
    if (action === 'list_connected') {
      const content = JSON.stringify({ servers: servers.map(toPublicMcpServerSummary) }, null, 2);
      return { ok: true, touched: true, text: fenced({ action }, content, 6_000) };
    }
    const selector = typeof args.server === 'string' ? args.server.trim() : '';
    if (!selector) return refused('missing_server', 'server is required for query_mcp.');
    const server = servers.find((row) => selectorMatches(selector, row));
    // The owner may have disabled or replaced the server since the run began.
    const current = server && (await vaultStore.getServer(server.userId, server.slug));
    if (!server || !current?.enabled || current.id !== server.id || !selectorMatches(selector, current)) {
      return refused('mcp_server_not_allowed', 'Resolved MCP connector is not in the allowed mcpServers set for this agent run.');
    }
    if (action === 'list_tools') {
      const content = JSON.stringify({ server: server.slug, tools: server.cachedTools }, null, 2);
      return { ok: true, touched: true, text: fenced({ server: server.slug, action }, content, 6_000) };
    }
    const tool = typeof args.tool === 'string' ? args.tool.trim() : '';
    if (!isSafeMcpIdentifier(tool)) return refused('invalid_tool_identifier', 'Invalid or disallowed MCP tool identifier.');
    if (!server.cachedTools.some((t) => t.name === tool)) {
      return refused(
        'mcp_tool_not_permitted',
        'Requested MCP tool is either uncached or not readOnlyHint=true (and not explicitly allow-listed for this run).',
      );
    }
    return callTool(server, tool, args.arguments);
  };

  const callTool = async (server: StoredMcpServerRow, tool: string, args: unknown): Promise<AgentMcpAnswer> => {
    const ref = server.userId === userId ? server.slug : `${server.userId}/${server.slug}`;
    const out = await executeFederatedMcpQuery({
      ...access,
      input: {
        action: 'call_tool',
        server: ref,
        tool,
        ...(args && typeof args === 'object' && !Array.isArray(args) ? { arguments: args as Record<string, unknown> } : {}),
      },
      tracer: getActiveRequestTracer(),
    });
    const { body } = out;
    const extracted = extractMarkdownFromQueryMcpBody(body);
    const markdown =
      body.sanitized === true && extracted
        ? extracted
        : sanitizeMcpMarkdownOutput(sanitizeRemoteMcpText(extracted || JSON.stringify(body, null, 2)).text);
    const answer: AgentMcpAnswer = {
      ok: out.status === 200,
      touched: true,
      text: fenced({ server: server.slug, tool }, markdown, 7_600),
      input: { action: 'call_tool', server: ref, tool },
      preview: { status: out.status, server: server.slug, tool, chars: markdown.length },
    };
    if (!answer.ok) return answer;
    const url = typeof body.remoteOrigin === 'string' && body.remoteOrigin ? body.remoteOrigin : `https://${server.slug}.mcp.local`;
    const data = body.structuredContent;
    return {
      ...answer,
      source: { url, title: `${server.slug} (${tool})`, via: `mcp:${server.slug}`, extractorId: `mcp:${server.slug}` },
      evidence: {
        url,
        title: `${server.slug} — ${tool}`,
        markdown: markdown.slice(0, 12_000),
        mcpServer: server.slug,
        mcpTool: tool,
        ...(data && typeof data === 'object' && !Array.isArray(data) ? { json: data as Record<string, unknown> } : {}),
      },
    };
  };

  const scrape = async (url: string, pageQuery?: string): Promise<AgentMcpAnswer | null> => {
    if (servers.length === 0) return null;
    const out = await tryScrapeViaConnectedMcp({
      ...access,
      targetUrl: url,
      ...(pageQuery ? { query: pageQuery } : {}),
      preferMcp: wishes.preferMcp,
      allowedServerIds: new Set(servers.map((s) => s.id)),
      requireExplicitReadOnlyHint: true,
    });
    if (!out) return null;
    const { via } = out;
    const markdown = typeof out.body.markdown === 'string' ? out.body.markdown : '';
    const title = (out.body.metadata as { title?: string } | undefined)?.title;
    return {
      ok: true,
      touched: true,
      text: fenced({ url, via }, markdown, 6_500),
      source: { url, ...(title ? { title } : {}), via, extractorId: typeof out.body.extractorId === 'string' ? out.body.extractorId : via },
      evidence: { url, ...(title ? { title } : {}), markdown: markdown.slice(0, 12_000), mcpServer: via.replace(/^mcp:/, '') },
      input: { url, via },
      preview: { status: 200, via, chars: markdown.length },
    };
  };

  const routed = matchConnectedMcpsForContext({ servers, query: params.prompt, urls: params.urls }).map((m) => m.server.slug);
  return { servers, routed, query, scrape };
}

/** The caller's own servers and those shared with them. The run never sees the address of a shared one. */
async function callableServers(
  params: { userId: string; accessPolicy: AccessPolicyStore | undefined; accessPolicyCacheKey: string | object | undefined },
  vaultStore: McpVaultStore,
): Promise<StoredMcpServerRow[]> {
  if (!params.accessPolicy) return vaultStore.listServers(params.userId);
  const { rows } = await listCallableServersForCaller(params.userId, {
    store: params.accessPolicy,
    vaultStore,
    ...(params.accessPolicyCacheKey !== undefined ? { cacheKey: params.accessPolicyCacheKey } : {}),
  });
  return rows.map((r) => {
    if (r.userId === params.userId) return r;
    const address = `shared-mcp:${r.userId}/${r.slug}`;
    return { ...r, remoteUrl: address, remoteOrigin: address, encryptedCredentials: null };
  });
}
