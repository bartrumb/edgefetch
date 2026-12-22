/** The MCP `agent` tool: start, poll, trace or cancel. */
import { agentReply, cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from '../../agent-runner';
import { isPrivateRequestPayload } from '../../caller-input';
import { type HubReply, markPrivate, type McpServerDeps } from '../../mcp-call';
import { sanitizeStorageUserId } from '../../storage';
import type { RouteContext } from '../context';

export function agentTool(c: RouteContext): NonNullable<McpServerDeps['executeAgent']> {
  const { env, trackedCtx, flushTracerWithTelemetry, rootTracer, askNode, url, vaultStore, federationPolicyOpts } = c;

  return async ({ args, principal, userId }) => {
    const runId = typeof args.agentId === 'string' ? args.agentId.trim() : '';
    if (runId) return existingRun(c, runId, args, userId);

    const isPrivate = isPrivateRequestPayload(args, userId);
    const { stream: _stream, ...mcpArgs } = args;
    const out = await startOrExecuteAgentCall({
      payload: markPrivate(mcpArgs, isPrivate),
      env,
      askNode,
      selfHost: url.hostname,
      principal,
      userId,
      vaultStore,
      ...federationPolicyOpts(),
      waitUntil: (run) => {
        if (trackedCtx?.waitUntil) trackedCtx.waitUntil(run);
        else void run.catch(() => undefined).finally(() => flushTracerWithTelemetry(rootTracer).catch(() => false));
      },
    });
    if (out.kind === 'sse') return { status: 500, body: markPrivate({ ok: false, error: 'internal_error' }, isPrivate) };
    return { status: out.status, body: markPrivate({ ...out.body }, isPrivate) };
  };
}

async function existingRun({ env }: RouteContext, id: string, args: Record<string, unknown>, userId: string): Promise<HubReply> {
  const isMember = sanitizeStorageUserId(userId) !== 'owner';
  if (args.cancel === true) {
    const { ok, status, visibility } = await cancelAgentRun(id, env.META, userId);
    return { status, body: markPrivate({ ok, id, status: 'cancelled' }, isMember || visibility === 'private') };
  }
  const run = await loadAgentRun(id, env.META, userId);
  if (!run) return { status: 404, body: markPrivate({ ok: false, error: 'agent_not_found' }, isMember) };
  const body = args.trace === true ? agentReply(run, 'steps') : formatPublicAgentResponse(run, false);
  return { status: 200, body: markPrivate({ ...body }, isMember || run.visibility === 'private') };
}
