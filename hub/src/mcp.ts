/**
 * Stateless Streamable HTTP Model Context Protocol (MCP) server (`POST /mcp`, `GET /mcp`, `DELETE /mcp`, `OPTIONS /mcp`).
 *
 * - Dual-era MCP server speaking both modern `2026-07-28` (`server/discover`, per-request `_meta`, `Mcp-Method`/`Mcp-Name`
 *   validation, `resultType`, `CacheableResult`) and legacy `2025-11-25` / `2025-06-18` / `2025-03-26` / `2024-11-05`
 *   with zero external runtime dependencies.
 * - Authenticates via self-hosted OAuth 2.1 (`authorizeMcpRequest`, returning RFC 9728 `401 + WWW-Authenticate` and
 *   RFC 6750 `403 insufficient_scope` step-up challenges) OR direct `Bearer` / `x-api-key` token.
 * - Enforces `Origin` validation against DNS-rebinding / cross-origin attacks and per-tool OAuth scopes
 *   (`crawl:read` vs `crawl:fetch`).
 */
import { evaluateToolAccess, filterToolDefinitions, type AccessCallerContext } from './access-policy';
import { redactUrlForLog, sanitizeDetails, type HubEventInput } from './activity-log';
import { mcpServerIcons } from './favicon';
import type { McpServerDeps, ToolReply } from './mcp-call';
import {
  callTool,
  findUnknownToolArguments,
  listedTools,
  MCP_TOOL_SCHEMAS,
  missingScope,
  refusesCookieHeader,
  unknownToolArgumentsWarning,
} from './mcp-tools';
import { resolveCallerUserId } from './mcp-vault';
import { authorizeMcpRequest, getActiveCallerAuthContext, isTrustedMcpBrowserOrigin } from './oauth';
import { getActiveRequestTracer } from './otel';
import { readBodyTextCapped } from './safe-input';
import {
  buildSessionCookieRejectedBody,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from './storage';

const SUPPORTED_PROTOCOL_VERSIONS = ['2026-07-28', '2025-11-25', '2025-06-18', '2025-03-26', '2024-11-05'] as const;
const LEGACY_PROTOCOL_VERSIONS = ['2025-11-25', '2025-06-18', '2025-03-26', '2024-11-05'] as const;
const DEFAULT_PROTOCOL_VERSION = '2025-03-26';
const MCP_INSTRUCTIONS =
  'Choose the right tool for the task: (1) Use scrape to read a single web page, article, documentation page, PDF, or RSS/Atom feed as clean Markdown with metadata. (2) Use extract to retrieve query-ranked passages across 1 to 20 URLs at once. (3) Use search for open-web, news (topic="news"), and indexed collection discovery. (4) Use interact when a page requires live browser actions (click, fill, press, scroll, screenshots, or video transcripts). (5) Use fetch_url or fetch_batch ONLY for raw unparsed HTTP bytes and response headers on JSON/XML APIs or raw text files — never for HTML articles or web pages. (6) Use map to list a site\'s URLs, crawl for multi-page site indexing, search_collection to query saved collections, read_artifact to page through large stored outputs, search_artifact to find text, regex matches or JSON records inside one without paging it, jobs for structured job-board search and verification, catalog for full Shopify/WooCommerce product catalogs, find_extractors to look up built-in site/API adapters, agent for multi-step LLM-guided research and semantic JSON-Schema extraction, discover_mcps / query_mcp for federated MCP servers, and list_agents for crawler node health.';
const MAX_MCP_REQUEST_BYTES = 256 * 1024;
interface JsonRpcRequest {
  jsonrpc?: string;
  id?: string | number | null;
  method?: string;
  params?: Record<string, unknown>;
}

/** First MCP revision whose Implementation object defines `icons` (2025-11-25). ISO dates compare as strings. */
const MCP_ICONS_MIN_PROTOCOL_VERSION = '2025-11-25';

/** MCP Implementation object; `icons` only for revisions that define it, so older clients see the shape they expect. */
function mcpServerInfo(deps: McpServerDeps, withIcons: boolean): Record<string, unknown> {
  const info: Record<string, unknown> = { name: deps.serverName, version: deps.serverVersion };
  if (withIcons && deps.publicOrigin) info.icons = mcpServerIcons(deps.publicOrigin);
  return info;
}

function isAllowedMcpOrigin(
  originHeader: string | null,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): boolean {
  return isTrustedMcpBrowserOrigin(originHeader, selfOrigin, extraAllowedHosts);
}

function mcpCorsHeaders(
  request: Request,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): Record<string, string> {
  const originHeader = request.headers.get('origin');
  if (!originHeader || !isAllowedMcpOrigin(originHeader, selfOrigin, extraAllowedHosts)) return {};
  return {
    'access-control-allow-origin': originHeader,
    'access-control-allow-methods': 'GET, POST, DELETE, OPTIONS',
    'access-control-allow-headers':
      'authorization, x-api-key, content-type, accept, mcp-protocol-version, mcp-method, mcp-name, mcp-session-id',
    'access-control-expose-headers': 'www-authenticate, mcp-protocol-version, mcp-session-id',
    vary: 'Origin',
  };
}

function jsonRpcError(id: string | number | null, code: number, message: string, data?: unknown) {
  return {
    jsonrpc: '2.0',
    id,
    error: data !== undefined ? { code, message, data } : { code, message },
  };
}

function jsonRpcResult(id: string | number | null, result: unknown) {
  return { jsonrpc: '2.0', id, result };
}

/** Decodes MCP Streamable HTTP `=?base64?...?=` header sentinel values (SEP-2243). */
function decodeMcpHeaderValue(raw: string): { ok: true; value: string } | { ok: false } {
  for (let i = 0; i < raw.length; i++) {
    const c = raw.charCodeAt(i);
    if (c !== 0x09 && (c < 0x20 || c > 0x7e)) return { ok: false };
  }
  if (raw.startsWith('=?base64?') && raw.endsWith('?=')) {
    const b64 = raw.slice('=?base64?'.length, -2);
    try {
      const bin = atob(b64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      return { ok: true, value: new TextDecoder('utf-8', { fatal: true }).decode(bytes) };
    } catch {
      return { ok: false };
    }
  }
  return { ok: true, value: raw };
}

/** Caller identity for tool policy: the request's auth context, else derived from the dispatch userId. */
function toolPolicyCaller(userId: string): AccessCallerContext {
  const active = getActiveCallerAuthContext();
  if (active && active.userId === userId) return { userId: active.userId, role: active.role };
  return { userId, role: userId === 'owner' ? 'owner' : 'member' };
}

/** What every step of one JSON-RPC message needs. */
interface RpcTurn {
  id: string | number | null;
  params: Record<string, unknown>;
  isModern: boolean;
  scopes: string[];
  principal: string;
  authType: 'bearer_token' | 'oauth';
  userId: string;
  startedAt: number;
  deps: McpServerDeps;
  /** Fields that each result has since MCP 2026-07-28. */
  modernMeta: Record<string, unknown>;
  /** Counts the message as answered, with an entry for the activity log if given. */
  finish: (event?: HubEventInput) => Promise<void>;
}

interface RpcAnswer {
  body: Record<string, unknown>;
  status?: number;
  sseLeading?: Array<Record<string, unknown>>;
}

/** Why the owner's access policy refuses this caller the tool, or null. */
async function policyRefusal(toolName: string, { userId, deps }: RpcTurn): Promise<{ reason: string; userId: string } | null> {
  if (!deps.accessPolicy) return null;
  const caller = toolPolicyCaller(userId);
  try {
    const decision = await evaluateToolAccess(caller, toolName, {
      store: deps.accessPolicy,
      ...(deps.accessPolicyCacheKey !== undefined ? { cacheKey: deps.accessPolicyCacheKey } : {}),
    });
    return decision.allowed ? null : { reason: decision.reason, userId: caller.userId };
  } catch {
    return caller.role === 'owner' ? null : { reason: 'policy_unavailable', userId: caller.userId };
  }
}

/** Runs a tool inside a trace span that records how it ended. */
async function tracedTool(toolName: string, unknownNames: string, turn: RpcTurn, run: () => Promise<ToolReply>): Promise<ToolReply> {
  const tracer = turn.deps.tracer ?? getActiveRequestTracer();
  if (!tracer) return run();
  const attributes = {
    'rpc.system': 'jsonrpc',
    'rpc.method': 'tools/call',
    'mcp.tool.name': toolName,
    'mcp.auth.type': turn.authType,
    'mcp.principal': turn.principal,
    'mcp.protocol_version': turn.isModern ? '2026-07-28' : DEFAULT_PROTOCOL_VERSION,
  };
  return tracer.withSpan('edgefetch.mcp.tool', { kind: 1, attributes }, async (span) => {
    const reply = await run();
    span.setAttribute('mcp.is_error', Boolean(reply.isError));
    if (unknownNames) span.setAttribute('mcp.unknown_arguments', unknownNames);
    const text = reply.content[0]?.text ?? '';
    if (text.startsWith('{') && text.length <= 65_536) {
      const { status, outcome, error } = JSON.parse(text) as Record<string, unknown>;
      if (typeof status === 'number') span.setAttribute('http.response.status_code', Math.floor(status));
      const label = [outcome, error].find((value): value is string => typeof value === 'string' && value !== '');
      if (label) span.setAttribute('edgefetch.outcome', label.slice(0, 64));
    }
    if (reply.isError) span.setStatus(false, 'mcp_tool_error');
    return reply;
  });
}

/** The arguments worth a line in the activity log, without secrets in addresses. */
function argsForLog(args: Record<string, unknown>): Record<string, unknown> {
  const logged: Record<string, unknown> = {};
  if (typeof args.url === 'string') logged.url = redactUrlForLog(args.url);
  if (Array.isArray(args.urls)) {
    logged.urlCount = args.urls.length;
    logged.urls = args.urls.slice(0, 5).map((url) => (typeof url === 'string' ? redactUrlForLog(url) : ''));
  }
  for (const key of ['kind', 'target', 'site']) if (typeof args[key] === 'string') logged[key] = args[key];
  return logged;
}

async function answerToolCall(turn: RpcTurn): Promise<RpcAnswer> {
  const { id, params, scopes, principal, authType, userId, startedAt, deps } = turn;
  const toolName = typeof params.name === 'string' ? params.name : '';
  if (!toolName) {
    await turn.finish();
    return { body: jsonRpcError(id, -32602, 'Missing tool name') };
  }
  const args =
    params.arguments && typeof params.arguments === 'object' && !Array.isArray(params.arguments)
      ? (params.arguments as Record<string, unknown>)
      : {};
  const tools = listedTools(deps);
  const tool = tools.find(({ name }) => name === toolName);

  const refusal = tool ? await policyRefusal(toolName, turn) : null;
  if (refusal) {
    await turn.finish({
      level: 'warn',
      category: 'admin',
      event: 'access_denied_tool',
      summary: `Tool ${toolName} denied by access policy for ${refusal.userId}`,
      details: { userId: refusal.userId, tool: toolName, reason: refusal.reason, principal },
    });
    const data = { error: 'forbidden_by_policy', status: 403, tool: toolName, reason: refusal.reason };
    return { status: 403, body: jsonRpcError(id, -32003, `Tool ${toolName} is not permitted by the hub access policy.`, data) };
  }

  const unknown = findUnknownToolArguments(tool?.inputSchema, args);
  const unknownNames = unknown.map(({ name }) => name).join(',').slice(0, 256);
  const reply = await tracedTool(toolName, unknownNames, turn, async () => {
    const out = await callTool({ name: toolName, args, scopes, principal, userId, deps });
    if (unknown.length === 0) return out;
    return { ...out, content: [...out.content, { type: 'text', text: unknownToolArgumentsWarning(toolName, unknown) }] };
  });

  const durationMs = Date.now() - startedAt;
  await turn.finish({
    level: 'info',
    category: 'mcp',
    event: 'mcp_tool_call',
    summary: `MCP ${toolName} called by ${principal} (${durationMs}ms)`,
    details: sanitizeDetails({
      principal,
      authType,
      toolName,
      args: argsForLog(args),
      durationMs,
      isError: Boolean(reply.isError),
      ...(unknownNames ? { unknownArguments: unknownNames } : {}),
    }),
  });
  if (!Object.hasOwn(MCP_TOOL_SCHEMAS, toolName)) {
    // A name the hub does not have usually comes from a tools/list that the client cached before a deploy renamed or
    // removed the tool (the hub advertises listChanged: false), so tell it to re-initialize.
    return {
      body: jsonRpcError(
        id,
        -32602,
        `Unknown tool: ${toolName}. This hub does not provide it (its tools may have changed in a deploy); re-initialize the MCP session and call tools/list again.`,
        { error: 'unknown_tool', tool: toolName, reinitialize: true, tools: tools.map(({ name }) => name) },
      ),
    };
  }
  return { body: jsonRpcResult(id, { ...turn.modernMeta, ...reply }) };
}

async function dispatchRpcMessage(
  msg: JsonRpcRequest,
  scopes: string[],
  principal: string,
  userAgent: string,
  deps: McpServerDeps,
  isModern = false,
  userId = 'owner',
): Promise<RpcAnswer | null> {
  const isNotification = msg.id === undefined;
  const id = msg.id ?? null;

  if (msg.jsonrpc !== '2.0' || typeof msg.method !== 'string') {
    return { body: jsonRpcError(id, -32600, 'Invalid JSON-RPC 2.0 request') };
  }

  if (isNotification || msg.method.startsWith('notifications/')) {
    return null;
  }

  const startedAt = Date.now();
  const authType = principal === 'owner_token' || principal === 'mcp_token' ? ('bearer_token' as const) : ('oauth' as const);
  const methodLabel =
    msg.method === 'tools/call' && typeof msg.params?.name === 'string'
      ? `tools/call:${msg.params.name}`
      : msg.method;

  const runActivity = (p: void | Promise<unknown> | undefined): Promise<void> => {
    if (!p || typeof (p as Promise<unknown>).then !== 'function') return Promise.resolve();
    const safe = (p as Promise<unknown>).catch(() => undefined).then(() => undefined);
    if (deps.scheduleBackground) {
      deps.scheduleBackground(safe);
      return Promise.resolve();
    }
    return safe;
  };

  const finishMcpTurn = async (event?: HubEventInput): Promise<void> => {
    if (!deps.activity) return;
    await runActivity(
      deps.activity.recordMcpTurn({
        principal,
        authType,
        userAgent,
        method: methodLabel,
        now: startedAt,
        ...(event ? { event } : {}),
      }),
    );
  };

  const modernMeta = isModern
    ? {
        resultType: 'complete' as const,
        _meta: {
          'io.modelcontextprotocol/serverInfo': mcpServerInfo(deps, true),
        },
      }
    : {};

  const turn: RpcTurn = {
    id,
    params: msg.params ?? {},
    isModern,
    scopes,
    principal,
    authType,
    userId,
    startedAt,
    deps,
    modernMeta,
    finish: finishMcpTurn,
  };
  switch (msg.method) {
    case 'server/discover': {
      await finishMcpTurn();
      return {
        body: jsonRpcResult(id, {
          resultType: 'complete',
          supportedVersions: [...SUPPORTED_PROTOCOL_VERSIONS],
          capabilities: { tools: { listChanged: false } },
          _meta: {
            'io.modelcontextprotocol/serverInfo': mcpServerInfo(deps, true),
          },
          instructions: MCP_INSTRUCTIONS,
          ttlMs: 60_000,
          cacheScope: 'private',
        }),
      };
    }
    case 'subscriptions/listen': {
      // MCP 2026-07-28 change-notification stream. The hub's tool list is fixed per deployed version (it never changes
      // while a client is connected) and it advertises `listChanged: false`, so it honors no notification types: it
      // acknowledges with an empty `notifications` set, then ends the subscription gracefully with a `complete` result
      // (spec "Graceful Closure"), which tells the client not to reconnect. Before this, the method was unknown and
      // 2026-07-28 clients retried it with backoff on every connect (HTTP 404 bursts).
      await finishMcpTurn();
      const subscriptionMeta = { 'io.modelcontextprotocol/subscriptionId': id };
      return {
        sseLeading: [
          {
            jsonrpc: '2.0',
            method: 'notifications/subscriptions/acknowledged',
            params: { _meta: subscriptionMeta, notifications: {} },
          },
        ],
        body: jsonRpcResult(id, { resultType: 'complete', _meta: subscriptionMeta }),
      };
    }
    case 'initialize': {
      const clientProto = typeof msg.params?.protocolVersion === 'string' ? msg.params.protocolVersion : '';
      const clientInfo = (msg.params?.clientInfo ?? {}) as { name?: string; version?: string };
      const protocolVersion = (LEGACY_PROTOCOL_VERSIONS as readonly string[]).includes(clientProto)
        ? clientProto
        : DEFAULT_PROTOCOL_VERSION;
      await finishMcpTurn({
        level: 'info',
        category: 'mcp',
        event: 'mcp_initialize',
        summary: `MCP initialize from ${principal} (${clientInfo.name ?? userAgent}, proto ${protocolVersion})`,
        details: sanitizeDetails({ principal, authType, clientName: clientInfo.name ?? '', protocolVersion, userAgent }),
      });
      return {
        body: jsonRpcResult(id, {
          protocolVersion,
          capabilities: { tools: { listChanged: false } },
          serverInfo: mcpServerInfo(deps, protocolVersion >= MCP_ICONS_MIN_PROTOCOL_VERSION),
          instructions: MCP_INSTRUCTIONS,
        }),
      };
    }
    case 'ping':
    case 'logging/setLevel':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta }) };
    case 'resources/list':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta, resources: [] }) };
    case 'resources/templates/list':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta, resourceTemplates: [] }) };
    case 'prompts/list':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta, prompts: [] }) };
    case 'tools/list':
      await finishMcpTurn({
        level: 'info',
        category: 'mcp',
        event: 'mcp_tools_list',
        summary: `MCP tools/list queried by ${principal}`,
        details: { principal, authType, userAgent },
      });
      return {
        body: jsonRpcResult(id, {
          ...modernMeta,
          tools: deps.accessPolicy
            ? await filterToolDefinitions(toolPolicyCaller(userId), listedTools(deps), {
                store: deps.accessPolicy,
                ...(deps.accessPolicyCacheKey !== undefined ? { cacheKey: deps.accessPolicyCacheKey } : {}),
              })
            : listedTools(deps),
          ...(isModern ? { ttlMs: 300_000, cacheScope: 'private' as const } : {}),
        }),
      };
    case 'tools/call':
      return answerToolCall(turn);
    default:
      await finishMcpTurn();
      return {
        body: jsonRpcError(id, -32601, `Method not found: ${msg.method}`),
        ...(isModern ? { status: 404 } : {}),
      };
  }
}

/**
 * Validates MCP `2026-07-28` Streamable HTTP request metadata & header-body consistency (`SEP-2243` & `SEP-2575`)
 * when a modern request is detected, while allowing legacy (`<= 2025-11-25`) requests to pass unchanged.
 */
function validateRequestEra(
  request: Request,
  msg: JsonRpcRequest,
):
  | { ok: true; isModern: boolean; negotiatedVersion: string }
  | { ok: false; status: number; body: Record<string, unknown> } {
  const id = msg.id ?? null;
  const meta =
    msg.params && typeof msg.params._meta === 'object' && msg.params._meta !== null && !Array.isArray(msg.params._meta)
      ? (msg.params._meta as Record<string, unknown>)
      : null;
  const metaVersion = typeof meta?.['io.modelcontextprotocol/protocolVersion'] === 'string'
    ? (meta['io.modelcontextprotocol/protocolVersion'] as string)
    : null;
  const headerVersion = request.headers.get('mcp-protocol-version');

  const isLegacyHeader = headerVersion !== null && (LEGACY_PROTOCOL_VERSIONS as readonly string[]).includes(headerVersion);
  const entersModernValidation =
    metaVersion !== null ||
    msg.method === 'server/discover' ||
    (headerVersion !== null && !isLegacyHeader && msg.method !== 'initialize');

  if (!entersModernValidation) {
    return {
      ok: true,
      isModern: false,
      negotiatedVersion: isLegacyHeader ? headerVersion! : DEFAULT_PROTOCOL_VERSION,
    };
  }

  // `server/discover` without `_meta` or headers may still be probed leniently if neither is supplied,
  // but if HTTP headers/meta ARE supplied on HTTP transport, enforce SEP-2243 consistency.
  const effectiveVersion = metaVersion ?? headerVersion ?? '2026-07-28';
  if (metaVersion !== null || headerVersion !== null) {
    if (!headerVersion || (metaVersion !== null && headerVersion !== metaVersion)) {
      return {
        ok: false,
        status: 400,
        body: jsonRpcError(id, -32020, 'Header mismatch: MCP-Protocol-Version header must be present and match _meta protocolVersion'),
      };
    }
  }

  if (!(SUPPORTED_PROTOCOL_VERSIONS as readonly string[]).includes(effectiveVersion)) {
    return {
      ok: false,
      status: 400,
      body: jsonRpcError(id, -32022, 'Unsupported protocol version', {
        supported: [...SUPPORTED_PROTOCOL_VERSIONS],
        requested: effectiveVersion,
      }),
    };
  }

  const isModern = effectiveVersion === '2026-07-28';
  if (isModern && (metaVersion !== null || headerVersion === '2026-07-28')) {
    const mcpMethod = request.headers.get('mcp-method');
    if (!mcpMethod || mcpMethod !== msg.method) {
      return {
        ok: false,
        status: 400,
        body: jsonRpcError(id, -32020, `Header mismatch: Mcp-Method header must match body method '${msg.method ?? ''}'`),
      };
    }
    if (msg.method === 'tools/call') {
      const rawMcpName = request.headers.get('mcp-name');
      const bodyName = typeof msg.params?.name === 'string' ? msg.params.name : '';
      if (!rawMcpName) {
        return {
          ok: false,
          status: 400,
          body: jsonRpcError(id, -32020, 'Header mismatch: Mcp-Name header is required for tools/call'),
        };
      }
      const decoded = decodeMcpHeaderValue(rawMcpName);
      if (!decoded.ok || decoded.value !== bodyName) {
        return {
          ok: false,
          status: 400,
          body: jsonRpcError(id, -32020, 'Header mismatch: Mcp-Name header does not match params.name'),
        };
      }
    }
  }

  return { ok: true, isModern, negotiatedVersion: effectiveVersion };
}

/**
 * True for an MCP Streamable HTTP request sent to the site root instead of `/mcp`: a JSON POST (JSON-RPC), a GET that
 * only asks for an SSE stream, or a DELETE that ends an MCP session. Clients configured with the bare origin discover
 * OAuth via `/.well-known/*` (and the root resource already normalizes to `/mcp`), then send every MCP call to `/`.
 * Answering those with 401 made clients refresh tokens in a loop until `/oauth/token` rate-limited them, so the hub
 * serves them as `/mcp`. Browser GETs (HTML) and other root requests are unaffected.
 */
export function isMcpRootRequest(request: Request, url: URL): boolean {
  if (url.pathname !== '/') return false;
  const method = request.method.toUpperCase();
  if (method === 'POST') {
    return /^application\/json(?:\s*;|$)/i.test((request.headers.get('content-type') ?? '').trim());
  }
  if (method === 'GET') {
    const accept = (request.headers.get('accept') ?? '').toLowerCase();
    return accept.includes('text/event-stream') && !accept.includes('text/html');
  }
  if (method === 'DELETE') return request.headers.has('mcp-session-id');
  return false;
}

function isMcpRpcRequestPrivate(req: unknown, callerUserId: string): boolean {
  if (sanitizeStorageUserId(callerUserId) !== 'owner') return true;
  if (!req || typeof req !== 'object' || Array.isArray(req)) return false;
  const r = req as Record<string, unknown>;
  const params =
    r.params && typeof r.params === 'object' && !Array.isArray(r.params)
      ? (r.params as Record<string, unknown>)
      : null;
  const args =
    params?.arguments && typeof params.arguments === 'object' && !Array.isArray(params.arguments)
      ? params.arguments
      : null;
  return args ? isPrivateRequestPayload(args, callerUserId) : false;
}

function isMcpRpcResponsePrivate(body: Record<string, unknown>): boolean {
  const res =
    body.result && typeof body.result === 'object' && !Array.isArray(body.result)
      ? (body.result as Record<string, unknown>)
      : null;
  if (!res) return false;
  if (res.visibility === 'private') return true;
  const sc =
    res.structuredContent && typeof res.structuredContent === 'object' && !Array.isArray(res.structuredContent)
      ? (res.structuredContent as Record<string, unknown>)
      : null;
  if (sc?.visibility === 'private') return true;
  const content = Array.isArray(res.content) ? res.content : null;
  if (content && content[0] && typeof content[0] === 'object') {
    const txt = (content[0] as { text?: unknown }).text;
    if (typeof txt === 'string' && txt.includes('"visibility"')) {
      try {
        const parsedTxt = JSON.parse(txt) as { visibility?: unknown };
        if (parsedTxt?.visibility === 'private') return true;
      } catch {
        // ignore non-JSON tool output
      }
    }
  }
  return false;
}

export async function handleMcpRequest(request: Request, url: URL, deps: McpServerDeps): Promise<Response> {
  const origin = url.origin;
  const resolvedDeps: McpServerDeps = {
    ...deps,
    selfHost: deps.selfHost || url.hostname,
    publicOrigin: deps.publicOrigin || origin,
  };
  if (!isAllowedMcpOrigin(request.headers.get('origin'), origin, resolvedDeps.allowedOrigins)) {
    return Response.json({ error: 'forbidden_origin' }, { status: 403 });
  }

  const cors = mcpCorsHeaders(request, origin, resolvedDeps.allowedOrigins);
  if (request.method === 'OPTIONS') {
    return new Response(null, { status: 204, headers: cors });
  }

  const auth = await authorizeMcpRequest({
    request,
    origin,
    ownerSecret: resolvedDeps.ownerSecret,
    mcpToken: resolvedDeps.mcpToken,
    store: resolvedDeps.oauthStore,
    // MCP is also served at `/`, so the scope cannot come from the path.
    callerKeyScope: 'mcp',
  });
  if (!auth.ok) {
    return Response.json(
      auth.error === 'insufficient_scope'
        ? { error: 'insufficient_scope', message: 'This caller key does not have the mcp scope' }
        : { error: 'unauthorized', message: 'OAuth 2.1 or Bearer token required' },
      {
        status: auth.status,
        headers: {
          'cache-control': 'no-store',
          'www-authenticate': auth.wwwAuthenticate,
          ...cors,
        },
      },
    );
  }

  const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
  const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
  const callerCacheControl = isCallerPrivate ? 'private, no-store' : 'no-store';

  if (request.method === 'DELETE') {
    return new Response(null, { status: 204, headers: cors });
  }
  if (request.method === 'GET') {
    // Per MCP Streamable HTTP stateless specification: return 405 when standalone GET SSE is unused.
    return new Response(null, { status: 405, headers: { allow: 'POST, DELETE, OPTIONS', ...cors } });
  }
  if (request.method !== 'POST') {
    return Response.json({ error: 'method_not_allowed' }, { status: 405, headers: cors });
  }

  const cappedBody = await readBodyTextCapped(request, MAX_MCP_REQUEST_BYTES);
  if (!cappedBody.ok) {
    if (cappedBody.error === 'too_large') {
      return Response.json(jsonRpcError(null, -32600, 'MCP payload exceeds 256 KiB'), {
        status: 413,
        headers: { 'cache-control': callerCacheControl, ...cors },
      });
    }
    return Response.json(jsonRpcError(null, -32700, 'Parse error'), {
      status: 400,
      headers: { 'cache-control': callerCacheControl, ...cors },
    });
  }
  const rawText = cappedBody.text;

  let parsed: unknown;
  try {
    parsed = JSON.parse(rawText);
  } catch {
    return Response.json(jsonRpcError(null, -32700, 'Parse error'), {
      status: 400,
      headers: { 'cache-control': callerCacheControl, ...cors },
    });
  }

  const userAgent = request.headers.get('user-agent') ?? 'mcp-client';

  const inboundHasHttpCookie = hasInboundHttpCookieHeader(request);
  const buildMcpInboundCookieRejection = (id: unknown, isPriv: boolean) => {
    const rej = buildSessionCookieRejectedBody(isPriv);
    return {
      jsonrpc: '2.0',
      id: (id as string | number | null | undefined) ?? null,
      result: {
        content: [{ type: 'text', text: JSON.stringify(rej, null, 2) }],
        structuredContent: rej,
        isError: true,
      },
    };
  };

  if (Array.isArray(parsed)) {
    if (parsed.length === 0 || parsed.length > 20) {
      return Response.json(jsonRpcError(null, -32600, 'Invalid batch length'), {
        status: 400,
        headers: { 'cache-control': callerCacheControl, ...cors },
      });
    }
    let isPrivateBatchHttp = isCallerPrivate;
    const replies: Array<Record<string, unknown>> = [];
    for (const item of parsed) {
      if (isMcpRpcRequestPrivate(item, callerUserId)) isPrivateBatchHttp = true;
      const itemObj = (item ?? {}) as JsonRpcRequest;
      if (
        inboundHasHttpCookie &&
        itemObj.method === 'tools/call' &&
        typeof itemObj.params?.name === 'string' &&
        refusesCookieHeader(itemObj.params.name)
      ) {
        replies.push(buildMcpInboundCookieRejection(itemObj.id, isPrivateBatchHttp));
        continue;
      }
      const out = await dispatchRpcMessage(
        itemObj,
        auth.scopes,
        auth.principal,
        userAgent,
        resolvedDeps,
        false,
        callerUserId,
      );
      if (out) {
        if (isMcpRpcResponsePrivate(out.body)) isPrivateBatchHttp = true;
        replies.push(out.body);
      }
    }
    if (replies.length === 0) return new Response(null, { status: 202, headers: cors });
    return Response.json(replies, {
      status: 200,
      headers: {
        'cache-control': isPrivateBatchHttp ? 'private, no-store' : 'no-store',
        'mcp-protocol-version': DEFAULT_PROTOCOL_VERSION,
        ...cors,
      },
    });
  }

  const msg = (parsed ?? {}) as JsonRpcRequest;
  let isPrivateMcpHttp = isCallerPrivate || isMcpRpcRequestPrivate(msg, callerUserId);
  const era = validateRequestEra(request, msg);
  if (!era.ok) {
    return Response.json(era.body, {
      status: era.status,
      headers: { 'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store', ...cors },
    });
  }

  // RFC 6750 §3.1 + MCP 2026-07-28 Step-Up Authorization: challenge insufficient OAuth scopes with 403 + WWW-Authenticate.
  if (msg.method === 'tools/call' && typeof msg.params?.name === 'string') {
    const needed = missingScope(msg.params.name, auth.scopes);
    if (needed) {
      const wwwAuth = `Bearer error="insufficient_scope", scope="${needed}", resource_metadata="${origin}/.well-known/oauth-protected-resource", error_description="OAuth scope ${needed} is required for ${msg.params.name}"`;
      return Response.json(jsonRpcError(msg.id ?? null, -32001, `Insufficient OAuth scope: ${needed} is required.`), {
        status: 403,
        headers: {
          'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
          'www-authenticate': wwwAuth,
          ...cors,
        },
      });
    }
    if (inboundHasHttpCookie && refusesCookieHeader(msg.params.name)) {
      return Response.json(buildMcpInboundCookieRejection(msg.id, isPrivateMcpHttp), {
        status: 200,
        headers: {
          'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
          'mcp-protocol-version': era.negotiatedVersion,
          ...cors,
        },
      });
    }
  }

  const single = await dispatchRpcMessage(msg, auth.scopes, auth.principal, userAgent, resolvedDeps, era.isModern, callerUserId);
  if (!single) {
    return new Response(null, { status: 202, headers: cors });
  }
  if (isMcpRpcResponsePrivate(single.body)) isPrivateMcpHttp = true;
  if (single.sseLeading) {
    // SSE response stream: the leading notifications (e.g. `notifications/subscriptions/acknowledged`), then the final
    // JSON-RPC response, which ends the stream.
    const events = [...single.sseLeading, single.body].map((m) => `event: message\ndata: ${JSON.stringify(m)}\n\n`).join('');
    return new Response(events, {
      status: 200,
      headers: {
        'content-type': 'text/event-stream; charset=utf-8',
        'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
        'x-accel-buffering': 'no',
        'mcp-protocol-version': era.negotiatedVersion,
        ...cors,
      },
    });
  }
  return Response.json(single.body, {
    status: single.status ?? 200,
    headers: {
      'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
      'mcp-protocol-version': era.negotiatedVersion,
      ...cors,
    },
  });
}
