/** Agent runs: start, trace, status and cancel. */
import { agentReply, cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from '../agent-runner';
import { callerRoute, refusal } from './caller-route';
import { wrapSseResponseWithFlush } from './telemetry';

export const handleAgentStart = callerRoute(
  { path: '/v1/agent', methods: { POST: 'fetch' }, span: 'edgefetch.agent' },
  async ({ payload, principal, userId }, c) => {
    const { trackedCtx, ctx, rootTracer, flushTracerWithTelemetry } = c;
    const out = await startOrExecuteAgentCall({
      payload,
      env: c.env,
      askNode: c.askNode,
      selfHost: c.url.hostname,
      principal,
      userId,
      vaultStore: c.vaultStore,
      ...c.federationPolicyOpts(),
      wantSseStream: (c.request.headers.get('accept') ?? '').toLowerCase().includes('text/event-stream'),
      waitUntil: trackedCtx
        ? (work) => trackedCtx.waitUntil(work)
        : (work) => void work.catch(() => undefined).finally(() => flushTracerWithTelemetry(rootTracer).catch(() => false)),
    });
    if (out.kind !== 'sse') return out;
    return wrapSseResponseWithFlush(out.response, () => {
      const flushed = flushTracerWithTelemetry(rootTracer);
      ctx?.waitUntil(flushed);
      return flushed;
    });
  },
);

export const handleAgentTrace = callerRoute(
  { path: '/v1/agent/:id/trace', methods: { GET: 'read' }, span: 'edgefetch.agent', op: 'trace' },
  async (call, { env }) => {
    const run = await loadAgentRun(call.id, env.META, call.userId);
    if (!run) return refusal(404, 'agent_not_found');
    return {
      body: agentReply(run, 'trace'),
      isPrivate: run.visibility === 'private',
    };
  },
);

export const handleAgentRun = callerRoute(
  { path: '/v1/agent/:id', methods: { GET: 'read', DELETE: 'fetch' }, span: 'edgefetch.agent' },
  async ({ method, id, userId }, { env }) => {
    if (method === 'DELETE') {
      const { ok, status, runStatus, visibility } = await cancelAgentRun(id, env.META, userId);
      if (!ok) return refusal(status, status === 503 ? 'storage_unavailable' : 'agent_not_found');
      return { status, body: { ok: true, id, status: runStatus ?? 'cancelled' }, isPrivate: visibility === 'private' };
    }
    const run = await loadAgentRun(id, env.META, userId);
    return run ? { body: formatPublicAgentResponse(run, false), isPrivate: run.visibility === 'private' } : refusal(404, 'agent_not_found');
  },
);
