/** The MCP `agent` tool: start, poll, trace or cancel. */
import { agentReply, cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from '../../agent-runner';
import { type HubReply, markPrivate, type McpServerDeps } from '../../mcp-call';
import { callCoreWasm } from '../../wasm-bridge';
import type { RouteContext } from '../context';

interface McpAgentPlan {
  runId: string;
  isPrivate: boolean;
  isMember: boolean;
  cancel: boolean;
  trace: boolean;
}

export function agentTool(c: RouteContext): NonNullable<McpServerDeps['executeAgent']> {
  const { env, trackedCtx, flushTracerWithTelemetry, rootTracer, askNode, url, vaultStore, federationPolicyOpts } = c;

  return async ({ args, principal, userId }) => {
    const plan = callCoreWasm<McpAgentPlan>('agent_mcp_plan', { args, userId });
    if (plan.runId) return existingRun(c, plan, userId);

    const { stream: _stream, ...mcpArgs } = args;
    const out = await startOrExecuteAgentCall({
      payload: markPrivate(mcpArgs, plan.isPrivate),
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
    if (out.kind === 'sse') return { status: 500, body: markPrivate({ ok: false, error: 'internal_error' }, plan.isPrivate) };
    return { status: out.status, body: markPrivate({ ...out.body }, plan.isPrivate) };
  };
}

async function existingRun({ env }: RouteContext, plan: McpAgentPlan, userId: string): Promise<HubReply> {
  const { runId: id, isMember } = plan;
  if (plan.cancel) {
    const { ok, status, runStatus, visibility } = await cancelAgentRun(id, env.META, userId);
    const body = ok
      ? { ok: true, id, status: runStatus ?? 'cancelled' }
      : { ok: false, id, error: status === 503 ? 'storage_unavailable' : 'agent_not_found' };
    return { status, body: markPrivate(body, isMember || visibility === 'private') };
  }
  const run = await loadAgentRun(id, env.META, userId);
  if (!run) return { status: 404, body: markPrivate({ ok: false, error: 'agent_not_found' }, isMember) };
  const body = plan.trace ? agentReply(run, 'steps') : formatPublicAgentResponse(run, false);
  return { status: 200, body: markPrivate({ ...body }, isMember || run.visibility === 'private') };
}
