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
import { withServerCredentials } from './mcp-credentials';
import { throughMcpReadCache } from './mcp-read-cache';
import { asciiUrl } from './mcp-registry';
import {
  initializeRpc,
  listRemoteMcpTools,
  sendRemoteMcpRpc,
  startRemoteMcpExchange,
  type RemoteMcpExchange,
  type RemoteMcpFailure,
  type RemoteMcpReply,
} from './mcp-remote';
import { slimRow, type QueryMcpCallOutput, type ToolCallContext } from './mcp-sanitize';
import type { CachedMcpToolSchema, McpVaultStore, StoredMcpServerRow } from './mcp-vault';
import { executeVirtualMcpRestCall, type VirtualRequest } from './mcp-virtual';
import { mayCallServers } from './oauth';
import { withOptionalSpan, type RequestTracer } from './otel';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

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
  /** Optional operator-configured fallback User-Agent for virtual REST API calls. */
  userAgent?: string;
  fetchFn?: typeof fetch;
  selfHost?: string;
  tracer?: RequestTracer | null;
}

export interface QueryMcpParams extends ServerAccess {
  input: QueryMcpCallInput;
  /** The caller's scopes, when nothing has checked them for this query yet. */
  scopes?: readonly string[];
  /** Where relative links in an answer start, when that is not the server's own origin. */
  baseUrlOverride?: string;
  timeoutMs?: number;
  now?: number;
}

/** `mcpfed.Query`: what a caller asks, checked. */
interface Query {
  action: 'list_connected' | 'list_tools' | 'call_tool';
  server: string;
  tool: string;
  arguments: Record<string, unknown>;
  refresh: boolean;
  allowedTools: string[];
  writeConsent?: boolean;
}

/** `mcpfed.QueryPlan`: an answer, or what to ask the server. */
interface QueryPlan {
  reply?: QueryMcpCallOutput;
  url?: string;
  origin?: string;
  virtual?: VirtualRequest;
  cacheKey?: string;
}

/** A request whose server is known. */
interface ServerQuery extends QueryMcpParams {
  row: StoredMcpServerRow;
  query: Query;
  /** `mcpfed.ServerAccess` */
  access: { callerId: string; selfHost: string };
  extraSecrets: readonly string[];
  fetchFn: typeof fetch;
  now: number;
}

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
  const { input, userId, vaultMasterKey } = params;
  const { query, reply } = callCoreWasm<{ query: Query; reply: QueryMcpCallOutput | null }>('mcp_query_open', {
    input,
    allowedTools: [...(params.allowedMcpTools ?? [])],
    scopes: params.scopes,
  });
  if (reply) return reply;
  if (query.action === 'list_connected') return listConnected(params);

  const found = await findServer(params, query.server);
  if (!found) return callCoreWasm<QueryMcpCallOutput>('mcp_query_not_connected', query);
  const masterKey = vaultMasterKey?.trim();
  return queryServer({
    ...params,
    row: found,
    query,
    access: { callerId: userId, selfHost: params.selfHost ?? '' },
    extraSecrets: masterKey ? [masterKey] : [],
    fetchFn: params.fetchFn ?? fetch,
    now: params.now ?? Date.now(),
  });
}

async function listConnected(params: QueryMcpParams): Promise<QueryMcpCallOutput> {
  const rows = await params.vaultStore.listServers(params.userId);
  const shared = params.accessPolicy
    ? await listSharedServersFor(params.userId, policyOptions(params, params.accessPolicy))
    : [];
  return callCoreWasm<QueryMcpCallOutput>('mcp_query_connected', {
    callerId: params.userId,
    rows: rows.map((row) => ({ ...row, cachedTools: [], encryptedCredentials: null })),
    shared: shared.map(({ ownerUserId, ...server }) => ({ ...server, sharedBy: ownerUserId })),
  });
}

/** Finds the caller's own server, or one that was shared with them. A shared row belongs to its owner. */
async function findServer(params: QueryMcpParams, ref: string): Promise<StoredMcpServerRow | null> {
  if (params.accessPolicy) {
    const resolved = await resolveMcpServerForCaller({
      ...policyOptions(params, params.accessPolicy),
      callerUserId: params.userId,
      ref,
    });
    return resolved.ok ? resolved.server : null;
  }
  return params.vaultStore.getServer(params.userId, ref);
}

async function queryServer(q: ServerQuery): Promise<QueryMcpCallOutput> {
  const { row, query, userId } = q;
  const active = activeCallsByUser.get(userId) ?? 0;
  const plan = callCoreWasm<QueryPlan>('mcp_query_plan', {
    query,
    row: { ...row, encryptedCredentials: null },
    access: { ...q.access, activeCalls: active, verifyRef: !q.accessPolicy },
  });
  if (plan.reply) return plan.reply;
  const keep = (run: () => Promise<QueryMcpCallOutput>) =>
    plan.cacheKey
      ? throughMcpReadCache({ vaultStore: q.vaultStore, key: plan.cacheKey, refresh: query.refresh, now: q.now }, run)
      : run();
  const { virtual } = plan;
  activeCallsByUser.set(userId, active + 1);
  try {
    if (virtual) return await keep(() => callVirtualServer(q, virtual));
    const x = startRemoteMcpExchange({
      url: plan.url!,
      origin: plan.origin!,
      transport: row.transport,
      secret: null,
      fetchFn: q.fetchFn,
      selfHost: q.selfHost,
      tracer: q.tracer,
      timeoutMs: q.timeoutMs,
    });
    return await (query.action === 'list_tools' ? listTools(q, x) : keep(() => callTool(q, x, Boolean(plan.cacheKey))));
  } finally {
    const left = (activeCallsByUser.get(userId) ?? 1) - 1;
    if (left > 0) activeCallsByUser.set(userId, left);
    else activeCallsByUser.delete(userId);
  }
}

function callVirtualServer(q: ServerQuery, request: VirtualRequest): Promise<QueryMcpCallOutput> {
  const { row, query, access } = q;
  return withOptionalSpan(
    q.tracer,
    'edgefetch.mcp.virtual',
    { 'mcp.server': row.slug, 'mcp.action': query.action, 'mcp.tool': query.tool },
    async () => {
      const out = await executeVirtualMcpRestCall({
        row,
        request,
        toolName: query.tool,
        access,
        vaultStore: q.vaultStore,
        vaultMasterKey: q.vaultMasterKey,
        apiKeyVaultStore: q.apiKeyVaultStore,
        fetchFn: q.fetchFn,
        timeoutMs: q.timeoutMs,
        now: q.now,
        tracer: q.tracer,
        ...(q.userAgent ? { userAgent: q.userAgent } : {}),
      });
      return 'body' in out ? out : failed(q, null, out);
    },
    queryResult,
  );
}

/** Reports why there is no answer from the server. The message may quote the server, so Go cleans it. */
function failed(
  q: ServerQuery,
  x: RemoteMcpExchange | null,
  { status, error, message }: { status: number; error: string; message: string },
): QueryMcpCallOutput {
  return callCoreWasm<QueryMcpCallOutput>('mcp_query_failed', {
    query: q.query,
    row: slimRow(q.row),
    access: q.access,
    problem: { status, error, message },
    secret: x?.secret ?? null,
    extraSecrets: q.extraSecrets,
  });
}

function listTools(q: ServerQuery, x: RemoteMcpExchange): Promise<QueryMcpCallOutput> {
  const { row, vaultStore, now } = q;
  return withOptionalSpan(
    x.tracer,
    'edgefetch.mcp.list_tools',
    { 'mcp.server': row.slug, 'mcp.transport': row.transport, 'mcp.refresh': q.query.refresh },
    async () => {
      const listed = await withServerCredentials(row, x, q, () => listRemoteMcpTools(x));
      // The credentials may have been renewed meanwhile, so the result goes into the row as it is now.
      // If the connector was deleted while the call ran, skip persisting so it is never resurrected.
      const latest = await vaultStore.getServer(row.userId, row.id);
      if (!listed.ok) {
        const out = failed(q, x, listed);
        if (latest) {
          await vaultStore.upsertServer({ ...latest, lastError: String(out.body.message), updatedAt: now });
        }
        return out;
      }
      const { tools, reply } = callCoreWasm<{ tools: CachedMcpToolSchema[]; reply: QueryMcpCallOutput }>('mcp_query_listed', {
        row: slimRow(row),
        access: q.access,
        tools: listed.tools,
        wasScrubbed: listed.promptInjectionScrubbed,
        secret: x.secret,
      });
      if (latest) {
        const checked = { cachedTools: tools, toolCount: tools.length, lastVerifiedAt: now, lastError: null, updatedAt: now };
        await vaultStore.upsertServer({ ...latest, ...checked });
      }
      return reply;
    },
    queryResult,
  );
}

function callTool(q: ServerQuery, x: RemoteMcpExchange, isReadOnly: boolean): Promise<QueryMcpCallOutput> {
  const { row, query } = q;
  const context = (tokenRefreshed: boolean): ToolCallContext => ({
    row: slimRow(row),
    access: q.access,
    toolName: query.tool,
    sanitizeBaseUrl: q.baseUrlOverride ?? row.remoteOrigin,
    tokenRefreshed,
    extraSecrets: q.extraSecrets,
  });
  return withOptionalSpan(
    x.tracer,
    'edgefetch.mcp.call_tool',
    {
      'mcp.server': row.slug,
      'mcp.tool': query.tool,
      'mcp.transport': row.transport,
      'mcp.read_only': isReadOnly,
      'mcp.refresh': query.refresh,
    },
    async () => {
      const reply = await withServerCredentials(row, x, q, (refreshed) => sendToolCall(x, query, context(refreshed)));
      if (!reply.ok) return failed(q, x, reply);
      if (!reply.call) {
        return failed(q, x, { status: 502, error: 'remote_mcp_invalid_jsonrpc', message: 'Remote MCP server returned no JSON-RPC reply.' });
      }
      return reply.call;
    },
    queryResult,
  );
}

/** Calls a tool. Most servers need no session for it. One that asks for a session gets one, and the call again. */
async function sendToolCall(x: RemoteMcpExchange, query: Query, call: ToolCallContext): Promise<RemoteMcpReply | RemoteMcpFailure> {
  const rpc = { id: `ef-call-${Date.now()}`, method: 'tools/call', params: { name: query.tool, arguments: query.arguments } };
  const reply = await sendRemoteMcpRpc(x, rpc, { call, mayStartSession: true });
  if (!reply.ok || !reply.needsSessionInit) return reply;
  const started = await sendRemoteMcpRpc(x, initializeRpc());
  const sessionId = started.ok ? started.sessionId : undefined;
  return sendRemoteMcpRpc(x, rpc, { call, ...(sessionId ? { sessionId } : {}) });
}

/** `mcpfed.ScrapeMCPPlan` */
interface ScrapeToolPlan {
  matched: boolean;
  safeForwardUrl: string;
  serverSlug: string;
  toolName: string;
  toolArguments: Record<string, unknown>;
}

/** `mcpfed.ScrapeAnswer` */
export interface McpPage extends Record<string, unknown> {
  via: string;
}

/** Reads a page through a connected server whose domains cover it. Null when none fits or the server has no text. */
export async function tryScrapeViaConnectedMcp(
  params: ServerAccess & {
    targetUrl: string;
    query?: string;
    preferMcp?: boolean;
    allowedServerIds?: ReadonlySet<string>;
    mayCallServers?: boolean;
  },
): Promise<{ status: number; via: string; body: McpPage } | null> {
  if (!(params.mayCallServers ?? mayCallServers())) return null;
  const { targetUrl, query, preferMcp, allowedServerIds, mayCallServers: _mayCallServers, ...access } = params;
  const callable = params.accessPolicy
    ? await listCallableServersForCaller(params.userId, policyOptions(params, params.accessPolicy))
    : { rows: await params.vaultStore.listServers(params.userId), refBySlug: null };
  if (callable.rows.length === 0) return null;

  const { plan } = callCoreWasm<{ plan: ScrapeToolPlan }>('mcp_fed_select_scrape_tool', {
    servers: callable.rows.map((row) => ({ ...row, encryptedCredentials: null })),
    targetUrl: asciiUrl(targetUrl),
    query: query ?? '',
    preferMcp: preferMcp === true,
    hasAllowedServerIds: Boolean(allowedServerIds),
    allowedServerIds: [...(allowedServerIds ?? [])],
    allowedTools: [...(params.allowedMcpTools ?? [])],
    selfHost: params.selfHost ?? '',
    callerUserId: params.userId,
  });
  if (!plan.matched) return null;

  const out = await executeFederatedMcpQuery({
    ...access,
    input: {
      action: 'call_tool',
      server: callable.refBySlug?.get(plan.serverSlug.toLowerCase()) ?? plan.serverSlug,
      tool: plan.toolName,
      arguments: plan.toolArguments,
    },
    baseUrlOverride: plan.safeForwardUrl,
  });
  const { page } = callCoreWasmRaw<{ page: McpPage | null }>(
    'mcp_query_scraped',
    { plan, status: out.status },
    JSON.stringify(out.body),
  );
  return page && { status: 200, via: page.via, body: page };
}
