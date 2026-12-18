/**
 * Answers requests to the MCP servers a person has connected: lists the servers, lists and calls their tools, and reads
 * pages through a server that fits the address. Policies, cleaning and matching are in Go (`internal/mcpfed`).
 */
import {
  listCallableServersForCaller,
  listSharedServersFor,
  resolveMcpServerForCaller,
  type AccessPolicyStore,
} from './access-policy';
import type { ApiKeyVaultStore } from './api-key-store';
import { decideToolCall, filterVendorListedTools, type ToolCallDecision } from './mcp-catalog';
import { withServerCredentials } from './mcp-credentials';
import { throughMcpReadCache } from './mcp-read-cache';
import { isSafePublicHttpsUrl, serverRefusal } from './mcp-registry';
import {
  INITIALIZE_RPC,
  listRemoteMcpTools,
  sendRemoteMcpRpc,
  startRemoteMcpExchange,
  type RemoteMcpExchange,
  type RemoteMcpFailure,
  type RemoteMcpReply,
} from './mcp-remote';
import {
  extractMarkdownFromQueryMcpBody,
  sanitizeCallReply,
  sanitizeConnectorStructuredValue,
  sanitizeConnectorText,
  type QueryMcpCallOutput,
  type ToolCallContext,
} from './mcp-sanitize';
import {
  filterSafeCachedMcpTools,
  isSafeMcpIdentifier,
  isValidMcpConnectorSlug,
  parseAllowedMcpTools,
  toPublicMcpServerSummary,
  type McpVaultStore,
  type PublicMcpServerSummary,
  type StoredMcpServerRow,
} from './mcp-vault';
import { executeVirtualMcpRestCall, virtualServerForRow, type VirtualMcpServer } from './mcp-virtual';
import { getActiveCallerAuthContext } from './oauth';
import { withOptionalSpan, type RequestTracer } from './otel';
import { callCoreWasm } from './wasm-bridge';

const MAX_CONCURRENT_CALLS_PER_USER = 8;
const activeCallsByUser = new Map<string, number>();

export interface QueryMcpCallInput {
  action?: 'list_connected' | 'list_tools' | 'call_tool';
  server?: string;
  tool?: string;
  arguments?: Record<string, unknown>;
  refresh?: boolean;
  allowedMcpTools?: readonly string[];
  writeConsent?: boolean;
}

interface ServerAccess {
  userId: string;
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  /** Also offers the servers that other people shared with `userId`. The credentials stay with their owner. */
  accessPolicy?: AccessPolicyStore;
  accessPolicyCacheKey?: string | object;
  allowedMcpTools?: ReadonlyArray<string> | ReadonlySet<string>;
  fetchFn?: typeof fetch;
  selfHost?: string;
  tracer?: RequestTracer | null;
}

export interface QueryMcpParams extends ServerAccess {
  input: QueryMcpCallInput;
  /** Where relative links in an answer start, when that is not the server's own origin. */
  baseUrlOverride?: string;
  timeoutMs?: number;
  now?: number;
}

/** A request whose server is known. */
interface ServerQuery extends QueryMcpParams {
  row: StoredMcpServerRow;
  allowedTools: ReadonlySet<string>;
  extraSecrets: readonly string[];
  fetchFn: typeof fetch;
  now: number;
}

function refuse(status: number, error: string, message: string, extra: Record<string, unknown> = {}): QueryMcpCallOutput {
  return {
    status,
    body: { ok: false, visibility: 'private', ...extra, error, message, sanitized: true, fullySanitized: true },
  };
}

const refuseServer = ({ error, message, target }: NonNullable<ReturnType<typeof serverRefusal>>): QueryMcpCallOutput =>
  refuse(403, error, message, target ? { target, guidance: message } : {});

const policyOptions = (access: ServerAccess, store: AccessPolicyStore) => ({
  store,
  vaultStore: access.vaultStore,
  ...(access.accessPolicyCacheKey !== undefined ? { cacheKey: access.accessPolicyCacheKey } : {}),
});

const queryResult = (out: QueryMcpCallOutput) => ({
  'http.status_code': out.status,
  'mcp.ok': Boolean(out.body.ok),
  'mcp.cached': Boolean(out.body.cached),
});

export async function executeFederatedMcpQuery(params: QueryMcpParams): Promise<QueryMcpCallOutput> {
  const { input } = params;
  const action = input.action ?? 'list_connected';
  const allowedTools = new Set<string>();
  for (const list of [params.allowedMcpTools, input.allowedMcpTools]) {
    const parsed = parseAllowedMcpTools(list);
    if (!parsed.ok) return refuse(400, parsed.error, parsed.message);
    for (const tool of parsed.allowed) allowedTools.add(tool);
  }
  if (action === 'list_connected') return listConnected(params);
  if (action !== 'list_tools' && action !== 'call_tool') {
    return refuse(400, 'invalid_action', 'action must be one of "list_connected", "list_tools", or "call_tool"');
  }

  const found = await findServer(params);
  if (!('row' in found)) return found;
  const { row } = found;
  const masterKey = params.vaultMasterKey?.trim();
  const out = await queryServer(
    {
      ...params,
      row,
      allowedTools,
      extraSecrets: masterKey ? [masterKey] : [],
      fetchFn: params.fetchFn ?? fetch,
      now: params.now ?? Date.now(),
    },
    action,
  );
  return found.shared ? { ...out, body: redactSharedServerBody(out.body, row) } : out;
}

async function listConnected(params: QueryMcpParams): Promise<QueryMcpCallOutput> {
  const rows = await params.vaultStore.listServers(params.userId);
  const own = sanitizeConnectorStructuredValue(
    rows.map(toPublicMcpServerSummary).map((s) => ({
      slug: s.slug,
      name: s.name,
      remoteUrl: s.remoteUrl,
      transport: s.transport,
      authType: s.authType,
      authSummary: s.authSummary,
      domains: s.domains,
      autoRouteScrape: s.autoRouteScrape,
      toolCount: s.toolCount,
      enabled: s.enabled,
      lastVerifiedAt: s.lastVerifiedAt,
    })),
  );
  const sharedRows = params.accessPolicy
    ? await listSharedServersFor(params.userId, policyOptions(params, params.accessPolicy))
    : [];
  const shared =
    sharedRows.length > 0
      ? sanitizeConnectorStructuredValue(
          sharedRows.map(({ ref, ownerUserId, slug, name, enabled, toolCount }) => ({
            ref,
            sharedBy: ownerUserId,
            slug,
            name,
            enabled,
            toolCount,
          })),
        )
      : null;
  return {
    status: 200,
    body: {
      ok: true,
      action: 'list_connected',
      visibility: 'private',
      userId: params.userId,
      count: rows.length,
      sanitized: own.sanitized && (shared?.sanitized ?? true),
      fullySanitized: own.fullySanitized && (shared?.fullySanitized ?? true),
      servers: own.value,
      ...(shared ? { shared: shared.value } : {}),
    },
  };
}

/** Finds the caller's own server, or one that was shared with them. A shared row belongs to its owner. */
async function findServer(params: QueryMcpParams): Promise<{ row: StoredMcpServerRow; shared: boolean } | QueryMcpCallOutput> {
  const ref = typeof params.input.server === 'string' ? params.input.server.trim() : '';
  if (!ref) return refuse(400, 'missing_server', 'server id or slug is required for list_tools and call_tool');
  const refusal = serverRefusal({ slug: ref, remoteUrl: ref });
  if (refusal) return refuseServer(refusal);

  if (params.accessPolicy) {
    const resolved = await resolveMcpServerForCaller({
      ...policyOptions(params, params.accessPolicy),
      callerUserId: params.userId,
      ref,
    });
    if (resolved.ok) return { row: resolved.server, shared: resolved.shared };
    if (resolved.status === 409) return refuse(409, resolved.error, resolved.message);
  } else {
    const row = await params.vaultStore.getServer(params.userId, ref);
    if (row && [row.id, row.slug].some((name) => name.toLowerCase() === ref.toLowerCase())) return { row, shared: false };
  }
  const name = sanitizeConnectorText(ref, 80).text;
  return refuse(404, 'mcp_server_not_connected', `No connected MCP server matching "${name}" found for current user`);
}

/**
 * A member who calls a server SHARED with them must never learn its address: every occurrence of the owner's URL and
 * origin becomes `shared-mcp:<owner>/<slug>`, and `domains` goes.
 */
function redactSharedServerBody(body: Record<string, unknown>, row: StoredMcpServerRow): Record<string, unknown> {
  const label = `shared-mcp:${row.userId}/${row.slug}`;
  let text = JSON.stringify(body);
  for (const needle of [row.remoteUrl, row.remoteOrigin].filter((v) => typeof v === 'string' && v.length >= 8)) {
    text = text.split(JSON.stringify(needle).slice(1, -1)).join(label);
  }
  const out = JSON.parse(text) as Record<string, unknown>;
  delete out.domains;
  return { ...out, sharedBy: row.userId };
}

async function queryServer(q: ServerQuery, action: 'list_tools' | 'call_tool'): Promise<QueryMcpCallOutput> {
  const { row } = q;
  if (!isValidMcpConnectorSlug(row.slug)) {
    return refuse(400, 'invalid_server_slug', 'Connected MCP server has an invalid slug ("__" and unsafe characters are forbidden)');
  }
  if (!row.enabled) return refuse(409, 'mcp_server_disabled', `Connected MCP server "${row.slug}" is currently disabled`);
  const refusal = serverRefusal(row);
  if (refusal) return refuseServer(refusal);
  const url = isSafePublicHttpsUrl(row.remoteUrl, q.selfHost);
  if (!url.ok) return refuse(400, 'unsafe_remote_mcp_url', url.reason);
  if (url.origin !== row.remoteOrigin.toLowerCase()) {
    return refuse(400, 'unsafe_remote_mcp_url', 'Remote URL origin does not match pinned vault origin');
  }

  const virtual = virtualServerForRow(row);
  if (virtual) return queryVirtualServer(q, action, virtual);
  if (action === 'list_tools' && !q.input.refresh && row.cachedTools.length > 0) return listCachedTools(row);

  const active = activeCallsByUser.get(q.userId) ?? 0;
  if (active >= MAX_CONCURRENT_CALLS_PER_USER) {
    return refuse(
      429,
      'too_many_concurrent_mcp_queries',
      `Too many concurrent federated MCP requests (${MAX_CONCURRENT_CALLS_PER_USER} max per user).`,
    );
  }
  activeCallsByUser.set(q.userId, active + 1);
  try {
    const x = startRemoteMcpExchange({
      url: url.normalized,
      origin: url.origin,
      transport: row.transport,
      secret: null,
      fetchFn: q.fetchFn,
      selfHost: q.selfHost,
      tracer: q.tracer,
      timeoutMs: q.timeoutMs,
    });
    return await (action === 'list_tools' ? listTools(q, x) : callTool(q, x));
  } finally {
    const left = (activeCallsByUser.get(q.userId) ?? 1) - 1;
    if (left > 0) activeCallsByUser.set(q.userId, left);
    else activeCallsByUser.delete(q.userId);
  }
}

/** The name and arguments of a requested tool call. */
function requestedCall(input: QueryMcpCallInput): { toolName: string; args: Record<string, unknown> } {
  const { arguments: args } = input;
  return {
    toolName: typeof input.tool === 'string' ? input.tool.trim() : '',
    args: args && typeof args === 'object' && !Array.isArray(args) ? args : {},
  };
}

const consent = (input: QueryMcpCallInput) => (input.writeConsent !== undefined ? { writeConsent: input.writeConsent } : {});

const cacheRequest = (q: ServerQuery, toolName: string, args: Record<string, unknown>) => ({
  vaultStore: q.vaultStore,
  userId: q.userId,
  ownerId: q.row.userId,
  serverSlug: q.row.slug,
  toolName,
  arguments: args,
  refresh: q.input.refresh,
  now: q.now,
});

async function queryVirtualServer(
  q: ServerQuery,
  action: 'list_tools' | 'call_tool',
  server: VirtualMcpServer,
): Promise<QueryMcpCallOutput> {
  const { toolName, args } = requestedCall(q.input);
  const run = () =>
    withOptionalSpan(
      q.tracer,
      'edgefetch.mcp.virtual',
      { 'mcp.server': q.row.slug, 'mcp.action': action, ...(toolName ? { 'mcp.tool': toolName } : {}) },
      () =>
        executeVirtualMcpRestCall({
          userId: q.userId,
          serverRow: q.row,
          server,
          action,
          toolName,
          arguments: args,
          allowedMcpTools: q.allowedTools,
          ...consent(q.input),
          vaultMasterKey: q.vaultMasterKey,
          apiKeyVaultStore: q.apiKeyVaultStore,
          fetchFn: q.fetchFn,
          selfHost: q.selfHost,
          timeoutMs: q.timeoutMs,
        }),
      queryResult,
    );
  const onlyReads = action === 'call_tool' && server.tools.some((t) => t.name === toolName && t.readOnlyHint === true);
  return onlyReads ? throughMcpReadCache(cacheRequest(q, toolName, args), run) : run();
}

function toolListing(
  row: StoredMcpServerRow,
  count: number,
  clean: ReturnType<typeof sanitizeConnectorStructuredValue>,
  cached: boolean,
): QueryMcpCallOutput {
  return {
    status: 200,
    body: {
      ok: true,
      action: 'list_tools',
      visibility: 'private',
      cached,
      server: row.slug,
      domains: row.domains,
      count,
      sanitized: clean.sanitized,
      fullySanitized: clean.fullySanitized,
      tools: clean.value,
    },
  };
}

function listCachedTools(row: StoredMcpServerRow): QueryMcpCallOutput {
  const tools = filterVendorListedTools(row, filterSafeCachedMcpTools(row.cachedTools));
  return toolListing(row, tools.length, sanitizeConnectorStructuredValue(tools, { baseUrl: row.remoteOrigin }), true);
}

/** Reports why an exchange with the server failed. The message may quote the server, so it is cleaned. */
function exchangeFailed(q: ServerQuery, x: RemoteMcpExchange, problem: RemoteMcpFailure, toolName?: string): QueryMcpCallOutput {
  const clean = sanitizeConnectorText(problem.message, 400, q.row.remoteOrigin, x.secret, q.extraSecrets);
  const out = refuse(problem.status, problem.error, clean.text, { server: q.row.slug, ...(toolName ? { tool: toolName } : {}) });
  return { ...out, body: { ...out.body, sanitized: clean.sanitized, fullySanitized: clean.fullySanitized } };
}

function listTools(q: ServerQuery, x: RemoteMcpExchange): Promise<QueryMcpCallOutput> {
  const { row } = q;
  return withOptionalSpan(
    x.tracer,
    'edgefetch.mcp.list_tools',
    { 'mcp.server': row.slug, 'mcp.transport': row.transport, 'mcp.refresh': Boolean(q.input.refresh) },
    async () => {
      const listed = await withServerCredentials(row, x, q, () => listRemoteMcpTools(x));
      // The credentials may have been renewed meanwhile, so the result goes into the row as it is now.
      const latest = (await q.vaultStore.getServer(row.userId, row.id)) ?? row;
      if (!listed.ok) {
        const out = exchangeFailed(q, x, listed);
        await q.vaultStore.upsertServer({ ...latest, lastError: String(out.body.message), updatedAt: q.now });
        return out;
      }
      const tools = filterVendorListedTools(row, listed.tools);
      const clean = sanitizeConnectorStructuredValue(tools, { baseUrl: row.remoteOrigin, redactSecret: x.secret });
      await q.vaultStore.upsertServer({
        ...latest,
        cachedTools: tools,
        toolCount: tools.length,
        lastVerifiedAt: q.now,
        lastError: null,
        updatedAt: q.now,
      });
      const out = toolListing(row, tools.length, clean, false);
      if (listed.promptInjectionScrubbed || clean.detected) out.body.promptInjectionScrubbed = true;
      return out;
    },
    queryResult,
  );
}

async function callTool(q: ServerQuery, x: RemoteMcpExchange): Promise<QueryMcpCallOutput> {
  const { row } = q;
  const { toolName, args } = requestedCall(q.input);
  if (!isSafeMcpIdentifier(toolName)) {
    return refuse(400, 'missing_tool', 'Valid tool name (without "__") is required when action="call_tool"');
  }
  const decision = decideToolCall(row, { tool: toolName, allowedTools: q.allowedTools, ...consent(q.input) });
  if (!decision.permitted) {
    return refuse(403, decision.errorCode ?? 'mcp_tool_not_permitted', decision.reason ?? 'The tool call is not permitted.', {
      server: row.slug,
      tool: toolName,
      ...(decision.readOnlyOnly ? { readOnlyOnly: true } : {}),
    });
  }
  const run = () => callRemoteTool(q, x, toolName, args, decision);
  return decision.readOnly ? throughMcpReadCache(cacheRequest(q, toolName, args), run) : run();
}

function callRemoteTool(
  q: ServerQuery,
  x: RemoteMcpExchange,
  toolName: string,
  args: Record<string, unknown>,
  decision: ToolCallDecision,
): Promise<QueryMcpCallOutput> {
  const { row } = q;
  const context = (tokenRefreshed: boolean): ToolCallContext => ({
    serverSlug: row.slug,
    serverName: row.name,
    remoteOrigin: row.remoteOrigin,
    toolName,
    sanitizeBaseUrl: q.baseUrlOverride ?? row.remoteOrigin,
    tokenRefreshed,
    extraSecrets: q.extraSecrets,
  });
  return withOptionalSpan(
    x.tracer,
    'edgefetch.mcp.call_tool',
    {
      'mcp.server': row.slug,
      'mcp.tool': toolName,
      'mcp.transport': row.transport,
      'mcp.read_only': Boolean(decision.readOnly),
      'mcp.refresh': Boolean(q.input.refresh),
    },
    async () => {
      const reply = await withServerCredentials(row, x, q, (refreshed) => sendToolCall(x, toolName, args, context(refreshed)));
      if (!reply.ok) return exchangeFailed(q, x, reply, toolName);
      // A server may accept a call without answering it (202). That is an empty result.
      return reply.call ?? sanitizeCallReply({}, context(false), x.secret, x.selfHost);
    },
    queryResult,
  );
}

/** Calls a tool. Most servers need no session for it. One that asks for a session gets one, and the call again. */
async function sendToolCall(
  x: RemoteMcpExchange,
  name: string,
  args: Record<string, unknown>,
  call: ToolCallContext,
): Promise<RemoteMcpReply | RemoteMcpFailure> {
  const rpc = { id: `ef-call-${Date.now()}`, method: 'tools/call', params: { name, arguments: args } };
  const reply = await sendRemoteMcpRpc(x, rpc, { call, mayStartSession: true });
  if (!reply.ok || !reply.needsSessionInit) return reply;
  const started = await sendRemoteMcpRpc(x, INITIALIZE_RPC);
  const sessionId = started.ok ? started.sessionId : undefined;
  return sendRemoteMcpRpc(x, rpc, { call, ...(sessionId ? { sessionId } : {}) });
}

export interface MatchedConnectedMcp {
  server: PublicMcpServerSummary;
  matchedDomains: string[];
  score: number;
}

export function matchConnectedMcpsForContext(params: {
  servers: readonly StoredMcpServerRow[];
  query?: string;
  urls?: readonly string[];
}): MatchedConnectedMcp[] {
  const servers = params.servers.filter((row) => !serverRefusal(row));
  if (servers.length === 0) return [];
  return callCoreWasm<{ matches: MatchedConnectedMcp[] }>('mcp_fed_match_context', {
    servers,
    query: params.query ?? '',
    urls: params.urls ?? [],
  }).matches;
}

interface ScrapeToolPlan {
  matched: boolean;
  normalizedTarget?: string;
  safeForwardUrl?: string;
  serverSlug?: string;
  toolName?: string;
  toolArguments?: Record<string, unknown>;
}

/** Reads a page through a connected server whose domains cover it. Null when none fits or the server has no text. */
export async function tryScrapeViaConnectedMcp(
  params: ServerAccess & {
    targetUrl: string;
    query?: string;
    preferMcp?: boolean;
    allowedServerIds?: ReadonlySet<string>;
    requireExplicitReadOnlyHint?: boolean;
  },
): Promise<{ status: number; via: string; body: Record<string, unknown> } | null> {
  const auth = getActiveCallerAuthContext();
  if (auth?.principal.startsWith('oauth:') && !auth.scopes.includes('mcp:call')) return null;
  const allowed = parseAllowedMcpTools(params.allowedMcpTools);
  if (!allowed.ok) return null;
  const target = isSafePublicHttpsUrl(params.targetUrl, params.selfHost);
  if (!target.ok) return null;

  const callable = params.accessPolicy
    ? await listCallableServersForCaller(params.userId, policyOptions(params, params.accessPolicy))
    : { rows: await params.vaultStore.listServers(params.userId), refBySlug: null };
  const servers = callable.rows.filter((row) => !serverRefusal(row));
  if (servers.length === 0) return null;
  const { plan } = callCoreWasm<{ plan: ScrapeToolPlan }>('mcp_fed_select_scrape_tool', {
    servers,
    targetUrl: target.normalized,
    query: params.query ?? '',
    preferMcp: params.preferMcp === true,
    hasAllowedServerIds: Boolean(params.allowedServerIds),
    allowedServerIds: [...(params.allowedServerIds ?? [])],
    allowedTools: [...allowed.allowed],
    requireExplicitReadOnlyHint: params.requireExplicitReadOnlyHint !== false,
    selfHost: params.selfHost ?? '',
  });
  const { serverSlug, toolName, safeForwardUrl, normalizedTarget } = plan;
  if (!plan.matched || !serverSlug || !toolName || !safeForwardUrl || !normalizedTarget) return null;

  const { targetUrl: _targetUrl, query: _query, preferMcp: _preferMcp, ...access } = params;
  const out = await executeFederatedMcpQuery({
    ...access,
    input: {
      action: 'call_tool',
      server: callable.refBySlug?.get(serverSlug.toLowerCase()) ?? serverSlug,
      tool: toolName,
      arguments: plan.toolArguments ?? {},
    },
    allowedMcpTools: allowed.allowed,
    baseUrlOverride: safeForwardUrl,
  });
  if (out.status !== 200 || !out.body.ok) return null;
  const markdown = extractMarkdownFromQueryMcpBody(out.body);
  if (!markdown.trim()) return null;

  const via = `mcp:${serverSlug}`;
  const sanitized = out.body.sanitized === true;
  return {
    status: 200,
    via,
    body: {
      ok: true,
      cached: false,
      visibility: 'private',
      url: normalizedTarget,
      finalUrl: normalizedTarget,
      status: 200,
      via,
      extractorId: `${via}:${toolName}`,
      markdown,
      sanitized,
      fullySanitized: sanitized && out.body.fullySanitized !== false,
      promptInjection: out.body.promptInjection ?? { detected: false, scrubbed: false, triggers: [] },
      metadata: {
        title: `${serverSlug} — ${toolName}`,
        sourceMcpServer: serverSlug,
        sourceMcpTool: toolName,
        visibility: 'private',
      },
    },
  };
}
