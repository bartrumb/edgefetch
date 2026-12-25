/**
 * The MCP server (`/mcp`). What a request gets (protocol version, errors, scopes, tools, replies) is decided in Go
 * (internal/mcpserver); here are sign-in, the CORS headers, running the tools and sending the replies.
 */
import { loadAccessPolicySnapshot } from './access-policy';
import type { HubEventInput } from './activity-log';
import { hasCookieHeader } from './caller-input';
import { recordRobotsBypass, type McpServerDeps, type ToolArgs, type ToolOutcome } from './mcp-call';
import { runnableTools, runTool } from './mcp-tools';
import { resolveCallerUserId } from './mcp-vault';
import { authorizeMcpRequest, getActiveCallerAuthContext, isTrustedMcpBrowserOrigin } from './oauth';
import { oauthLimits } from './oauth/rules';
import { getActiveRequestTracer } from './otel';
import { readBodyTextCapped } from './safe-input';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

type Message = Record<string, unknown>;

/** `mcpserver.Plan` */
interface Plan {
  status: number;
  problem?: Message;
  challenge?: string;
  version?: string;
  batch: boolean;
  private: boolean;
  authType: 'bearer_token' | 'caller_key' | 'oauth';
  callerRole?: string;
  boundedPrincipal?: string;
  boundedUserAgent?: string;
  steps: Step[];
}

interface Step {
  method: string;
  boundedMethod?: string;
  call?: { name: string; args: ToolArgs; openedSites?: unknown[]; view?: string[]; state: unknown };
  answer?: Answer;
  trace?: Record<string, string>;
}

interface Answer {
  status?: number;
  leading?: Message[];
  reply: Message;
  fill?: boolean;
  remove?: string[];
  rename?: Record<string, string>;
  set?: Record<string, unknown>;
  private?: boolean;
  event?: HubEventInput;
  trace?: Record<string, string | number | boolean>;
  failed?: boolean;
}

interface Caller {
  userId: string;
  role: string;
  activeUserId?: string;
  activeRole?: string;
  principal: string;
  scopes: string[];
  userAgent: string;
}

function mcpCorsHeaders(
  request: Request,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): Record<string, string> {
  const originHeader = request.headers.get('origin');
  if (!originHeader || !isTrustedMcpBrowserOrigin(originHeader, selfOrigin, extraAllowedHosts)) return {};
  const http = oauthLimits().mcpHttp;
  return {
    'access-control-allow-origin': originHeader,
    'access-control-allow-methods': http.corsAllowMethods,
    'access-control-allow-headers': http.corsAllowHeaders,
    'access-control-expose-headers': http.corsExposeHeaders,
    vary: http.corsVary,
  };
}

/** The owner's rules on tools. They do not bind the owner, so those requests need not read them. */
async function policyFor(caller: Caller, deps: McpServerDeps): Promise<object | null> {
  const isOwner = caller.activeUserId === caller.userId ? caller.activeRole === 'owner' : caller.userId === 'owner';
  if (!deps.accessPolicy || isOwner) return null;
  try {
    const { rules } = await loadAccessPolicySnapshot({
      store: deps.accessPolicy,
      ...(deps.accessPolicyCacheKey !== undefined ? { cacheKey: deps.accessPolicyCacheKey } : {}),
    });
    return { rules };
  } catch {
    return { unavailable: true };
  }
}

/** Runs the tool of a step and has Go turn its outcome into the answer. */
async function callTool(call: NonNullable<Step['call']>, caller: Caller, deps: McpServerDeps): Promise<Answer> {
  if (call.openedSites) {
    const allowlist = (await deps.getRobotsBypassAllowlist?.()) ?? [];
    const { answer } = callCoreWasm<{ answer: Answer | null }>('mcp_refuse_sites', { call, allowlist });
    if (answer) return answer;
  }
  const startedAt = Date.now();
  let outcome: ToolOutcome & { thrown?: string };
  try {
    outcome = await runTool({ ...call, ...caller, deps });
  } catch (err) {
    outcome = { thrown: err instanceof Error ? err.message : 'Unexpected tool execution failure' };
  }
  const { body, ...how } = outcome;
  const elapsedMs = Math.max(0, Date.now() - startedAt);
  let normalizedBody = body;
  if (body && typeof body === 'object' && !Array.isArray(body)) {
    const next: Message = { ...body };
    for (const internalKey of ['_etag', '_llmsProbed', '_originEtag', '_backendSessionId', '_rawStart']) {
      delete next[internalKey];
    }
    if (typeof next.via !== 'string' || next.via.trim() === '') next.via = 'hub';
    if (typeof next.durationMs !== 'number' || !Number.isFinite(next.durationMs) || next.durationMs < 0) {
      next.durationMs = elapsedMs;
    }
    normalizedBody = next;
  }
  recordRobotsBypass(normalizedBody?.trace);
  const answer = callCoreWasm<Answer>('mcp_finish', {
    state: call.state,
    outcome: { ...how, durationMs: elapsedMs },
    body: normalizedBody && call.view ? viewOf(normalizedBody, call.view) : normalizedBody,
  });
  if (answer.fill) {
    const src = normalizedBody ?? {};
    const shown: Record<string, unknown> = {};
    for (const [field, value] of Object.entries(src)) {
      if (field === '_mcpImageData' || field === '_mcpImageMimeType') continue;
      if (answer.rename?.[field]) continue;
      if (!answer.remove?.includes(field)) shown[field] = value;
    }
    if (answer.rename) {
      for (const [field, target] of Object.entries(answer.rename)) {
        if (!(field in src)) continue;
        if (src[target] === undefined || src[target] === null) shown[target] = src[field];
      }
    }
    const content = (answer.reply.result as { content: Array<Record<string, unknown>> }).content;
    content[0]!.text = JSON.stringify({ ...shown, ...answer.set }, null, 2);
    if (typeof src._mcpImageData === 'string' && src._mcpImageData.length > 0 && typeof src._mcpImageMimeType === 'string' && src._mcpImageMimeType.length > 0) {
      content.push({ type: 'image', data: src._mcpImageData, mimeType: src._mcpImageMimeType });
    }
  }
  return answer;
}

/** The fields that Go judges a reply by: of a list its length, of a text the start. A page can be too large to pass. */
function viewOf(body: Message, fields: string[]): Message {
  return Object.fromEntries(
    fields.map((field) => {
      const value = body[field];
      return [field, Array.isArray(value) ? value.length : typeof value === 'string' ? value.slice(0, 1024) : value];
    }),
  );
}

async function answerStep(step: Step, caller: Caller, deps: McpServerDeps): Promise<Answer> {
  const run = async () => step.answer ?? (await callTool(step.call!, caller, deps));
  const tracer = deps.tracer ?? getActiveRequestTracer();
  if (!tracer || !step.trace) return run();
  return tracer.withSpan('edgefetch.mcp.tool', { kind: 1, attributes: step.trace }, async (span) => {
    const answer = await run();
    for (const [name, value] of Object.entries(answer.trace ?? {})) span.setAttribute(name, value);
    if (answer.failed) span.setStatus(false, 'mcp_tool_error');
    return answer;
  });
}

/** Counts a message in the activity log, after the reply if the runtime can wait for it. */
async function recordTurn(turn: Parameters<NonNullable<McpServerDeps['activity']>['recordMcpTurn']>[0], deps: McpServerDeps): Promise<void> {
  if (!deps.activity) return;
  const done = Promise.resolve(deps.activity.recordMcpTurn(turn)).catch(() => undefined);
  if (deps.scheduleBackground) deps.scheduleBackground(done);
  else await done;
}

/** Whether a request to the root of the site is meant for the MCP server. */
export function isMcpRootRequest(request: Request, url: URL): boolean {
  if (url.pathname !== '/') return false;
  return callCoreWasm<{ is: boolean }>('mcp_is_root_request', {
    method: request.method.toUpperCase(),
    contentType: request.headers.get('content-type') ?? '',
    accept: request.headers.get('accept') ?? '',
    hasSession: request.headers.has('mcp-session-id'),
  }).is;
}

export async function handleMcpRequest(request: Request, url: URL, deps: McpServerDeps): Promise<Response> {
  const origin = url.origin;
  const resolvedDeps: McpServerDeps = {
    ...deps,
    selfHost: deps.selfHost || url.hostname,
    publicOrigin: deps.publicOrigin || origin,
  };
  if (!isTrustedMcpBrowserOrigin(request.headers.get('origin'), origin, resolvedDeps.allowedOrigins)) {
    return Response.json({ error: oauthLimits().mcpHttp.forbiddenOriginError }, { status: 403 });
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
  const http = oauthLimits().mcpHttp;
  if (!auth.ok) {
    const refusal = auth.error === 'insufficient_scope' ? http.authRefusals.insufficient_scope : http.authRefusals.unauthorized;
    return Response.json(refusal, {
      status: auth.status,
      headers: {
        'cache-control': 'no-store',
        'www-authenticate': auth.wwwAuthenticate,
        ...cors,
      },
    });
  }

  const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });

  const methodPolicy = http.methods[request.method] ?? http.defaultMethod;
  if (!methodPolicy.post) {
    const methodHeaders = { ...(methodPolicy.allow ? { allow: methodPolicy.allow } : {}), ...cors };
    if (methodPolicy.error) {
      return Response.json({ error: methodPolicy.error }, { status: methodPolicy.status ?? 405, headers: methodHeaders });
    }
    return new Response(null, { status: methodPolicy.status ?? 405, headers: methodHeaders });
  }

  const active = getActiveCallerAuthContext();
  const caller: Caller = {
    userId: callerUserId,
    role: '',
    ...(active ? { activeUserId: active.userId, activeRole: active.role } : {}),
    principal: auth.principal,
    scopes: auth.scopes,
    userAgent: request.headers.get('user-agent') ?? http.defaultUserAgent,
  };
  const send = (body: unknown, status: number, isPrivate: boolean, more: Record<string, string> = {}) =>
    new Response(typeof body === 'string' ? body : JSON.stringify(body), {
      status,
      headers: { 'content-type': 'application/json', 'cache-control': isPrivate ? 'private, no-store' : 'no-store', ...more, ...cors },
    });

  const body = await readBodyTextCapped(request, http.maxBodyBytes);
  if (!body.ok) {
    const problem = callCoreWasm<{ status: number; reply: Message; private: boolean }>('mcp_body_problem', {
      tooLarge: body.error === 'too_large',
      userId: callerUserId,
    });
    return send(problem.reply, problem.status, problem.private);
  }
  const plan = callCoreWasmRaw<Plan>(
    'mcp_open',
    {
      headers: {
        version: request.headers.get('mcp-protocol-version'),
        method: request.headers.get('mcp-method'),
        name: request.headers.get('mcp-name'),
        hasCookie: hasCookieHeader(request),
      },
      caller,
      hub: {
        name: deps.serverName,
        version: deps.serverVersion,
        origin: resolvedDeps.publicOrigin,
        tools: runnableTools(resolvedDeps),
        policy: await policyFor(caller, resolvedDeps),
      },
    },
    body.text,
  );
  if (plan.callerRole) caller.role = plan.callerRole;
  const headers: Record<string, string> = {
    ...(plan.version ? { 'mcp-protocol-version': plan.version } : {}),
    ...(plan.challenge ? { 'www-authenticate': plan.challenge } : {}),
  };
  if (plan.problem) return send(plan.problem, plan.status, plan.private, headers);
  if (plan.steps.length === 0) return new Response(null, { status: 202, headers: cors });

  const answers: Answer[] = [];
  for (const step of plan.steps) {
    const now = Date.now();
    const answer = await answerStep(step, caller, resolvedDeps);
    answers.push(answer);
    await recordTurn(
      {
        principal: plan.boundedPrincipal ?? caller.principal,
        authType: plan.authType,
        userAgent: plan.boundedUserAgent ?? caller.userAgent,
        method: step.boundedMethod ?? step.method,
        now,
        bounded: true,
        ...(answer.event ? { event: answer.event } : {}),
      },
      resolvedDeps,
    );
  }
  const isPrivate = plan.private || answers.some((answer) => answer.private);
  if (plan.batch) return send(answers.map(({ reply }) => reply), plan.status, isPrivate, headers);
  const [answer] = answers as [Answer];
  if (answer.leading) {
    const { text } = callCoreWasm<{ text: string }>('mcp_event_stream', { messages: [...answer.leading, answer.reply] });
    return send(text, 200, isPrivate, { ...headers, 'content-type': 'text/event-stream; charset=utf-8', 'x-accel-buffering': 'no' });
  }
  return send(answer.reply, answer.status ?? plan.status, isPrivate, headers);
}
