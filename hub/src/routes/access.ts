/** Access rules on `/v1` routes: the gate that every route's authorization goes through. */
import { type AccessPolicyStore, evaluateRouteAccess } from '../access-policy';
import type { Env } from '../env';
import { hubActivityProxy } from '../hub-rpc-stores';
import { resolveCallerUserId } from '../mcp-vault';
import { authorizeMcpRequest as authorizeMcpRequestUngated } from '../oauth';
import { writeAudit } from '../oauth/rules';
import type { Shards } from './shards';

/** Thrown by the gated authorizer when access policy denies a route; converted to a 403 by `withRouteSpan`/`fetch`. */
export class AccessPolicyDeniedSignal extends Error {
  constructor(readonly response: Response) {
    super('forbidden_by_policy');
  }
}

export type AccessGate = ReturnType<typeof createAccessGate>;

export function createAccessGate({ request, url, env, hub }: { request: Request; url: URL; env: Env; hub: Shards['hub'] }) {
  const accessPolicyStore = (): AccessPolicyStore | null => (env.AGENT_HUB ? (hub() as unknown as AccessPolicyStore) : null);
  const accessPolicyCacheKey = (env.AGENT_HUB as unknown as object | undefined) ?? 'default';
  /** Spread into executeFederatedMcpQuery / tryScrapeViaConnectedMcp so shared MCP servers resolve for members. */
  const federationPolicyOpts = (): { accessPolicy?: AccessPolicyStore; accessPolicyCacheKey?: string | object } => {
    const store = accessPolicyStore();
    return store ? { accessPolicy: store, accessPolicyCacheKey } : {};
  };

  /**
   * Policy-gated authorizer; routes take it from the context, never from `../oauth`. After a SUCCESSFUL auth it checks
   * the rules for the path (compatible addresses count as the `/v1` route they stand for); a denial throws AccessPolicyDeniedSignal carrying the 403
   * `forbidden_by_policy` response (logged to the activity log), so every /v1 route is covered by this one hook.
   * Owners bypass route policy. Policy-store failures fail closed for non-owners.
   */
  const authorizeMcpRequest: typeof authorizeMcpRequestUngated = async (params) => {
    const res = await authorizeMcpRequestUngated(params);
    if (!res.ok || res.role === 'owner') return res;
    const store = accessPolicyStore();
    if (!store) return res;
    const caller = { userId: res.userId || resolveCallerUserId(res), role: res.role };
    const { allowed, reason, path } = await evaluateRouteAccess(caller, url.pathname, {
      store,
      cacheKey: accessPolicyCacheKey,
    }).catch(() => ({ allowed: false, reason: 'policy_unavailable', path: url.pathname }));
    if (allowed) return res;
    void request.body?.cancel().catch(() => undefined);
    const { userId } = caller;
    await writeAudit((ev) => hubActivityProxy(hub).recordEvent(ev), 'access_denied_route', { userId, path, reason });
    throw new AccessPolicyDeniedSignal(
      Response.json(
        { ok: false, error: 'forbidden_by_policy', path, reason },
        { status: 403, headers: { 'cache-control': 'private, no-store' } },
      ),
    );
  };

  return { accessPolicyStore, accessPolicyCacheKey, federationPolicyOpts, authorizeMcpRequest };
}
