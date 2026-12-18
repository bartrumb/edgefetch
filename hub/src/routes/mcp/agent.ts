/** The MCP `agent` tool: start, poll, trace or cancel. */
import { cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from '../../agent-runner';
import type { McpServerDeps } from '../../mcp';
import { resolveCallerUserId } from '../../mcp-vault';
import { isPrivateRequestPayload, sanitizeStorageUserId } from '../../storage';
import type { RouteContext } from '../context';

export function agentTool(c: RouteContext): NonNullable<McpServerDeps['executeAgent']> {
  const {
    env, trackedCtx, flushTracerWithTelemetry, rootTracer, executeHubFetch, url, sessionSecret, vaultStore,
    apiKeyVaultStore, federationPolicyOpts,
  } = c;

  return async ({ args, principal, userId }) => {
    const effectiveUserId = userId ?? resolveCallerUserId({ principal });
    const isCallerPrivate = sanitizeStorageUserId(effectiveUserId) !== 'owner';
    if (typeof args.agentId === 'string' && args.agentId.trim()) {
      const aid = args.agentId.trim();
      if (args.cancel === true) {
        const cRes = await cancelAgentRun(aid, env.META, effectiveUserId);
        const isPrivCancel = isCallerPrivate || cRes.visibility === 'private';
        return {
          status: cRes.status,
          body: {
            ok: cRes.ok,
            ...(isPrivCancel ? { visibility: 'private' as const } : {}),
            id: aid,
            status: 'cancelled',
          },
        };
      }
      const rec = await loadAgentRun(aid, env.META, effectiveUserId);
      if (!rec) {
        return {
          status: 404,
          body: { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: 'agent_not_found' },
        };
      }
      const isPrivRec = isCallerPrivate || rec.visibility === 'private';
      if (args.trace === true) {
        return {
          status: 200,
          body: {
            ok: true,
            ...(isPrivRec ? { visibility: 'private' as const } : {}),
            id: rec.id,
            threadId: rec.threadId,
            status: rec.status,
            spans: rec.trace,
          },
        };
      }
      return {
        status: 200,
        body: {
          ...formatPublicAgentResponse(rec, false),
          ...(isPrivRec ? { visibility: 'private' as const } : {}),
        },
      };
    }
    const mcpAgentWaitUntil = trackedCtx?.waitUntil
      ? (p: Promise<unknown>) => trackedCtx.waitUntil(p)
      : (p: Promise<unknown>) => {
          void p
            .catch(() => undefined)
            .finally(() => flushTracerWithTelemetry(rootTracer).catch(() => false));
        };
    const isPrivateReq = isPrivateRequestPayload(args, effectiveUserId);
    const effectiveArgs = isPrivateReq && args.visibility !== 'private' ? { ...args, visibility: 'private' } : args;
    const out = await startOrExecuteAgentCall({
      payload: effectiveArgs,
      env,
      executeHubFetch,
      selfHost: url.hostname,
      principal: principal ?? 'mcp',
      userId: effectiveUserId,
      sessionSigningSecret: sessionSecret,
      vaultStore,
      ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
      ...federationPolicyOpts(),
      waitUntil: mcpAgentWaitUntil,
    });
    if (out.kind === 'sse') {
      return {
        status: 200,
        body: { ok: true, ...(isPrivateReq ? { visibility: 'private' as const } : {}), note: 'SSE stream completed' },
      };
    }
    const isPrivOut = isPrivateReq || (out.body as { visibility?: string }).visibility === 'private';
    return {
      status: out.status,
      body: { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
    };
  };
}
