/** Access rules on `/v1` routes: the gate that every route's authorization goes through. */
import { type AccessPolicyStore, evaluateRouteAccess } from '../access-policy';
import type { Env } from '../env';
import { hubActivityProxy } from '../hub-rpc-stores';
import { resolveCallerUserId } from '../mcp-vault';
import { authorizeMcpRequest as authorizeMcpRequestUngated } from '../oauth';
import type { Shards } from './shards';

/** Thrown by the gated authorizer when access policy denies a route; converted to a 403 by `withRouteSpan`/`fetch`. */
export class AccessPolicyDeniedSignal extends Error {
  constructor(readonly response: Response) {
    super('forbidden_by_policy');
  }
}

/**
 * Route-policy resource path for a request path: `/v1/*` as-is, Firecrawl-compatible `/v2/*` and
 * `/compat/firecrawl/v2/*` and Tavily `/compat/tavily/*` mapped onto their `/v1/*` equivalents so compat aliases
 * can't bypass a `/v1` rule. `null` = not policy-governed (e.g. `/mcp`, `/admin`, `/oauth/*`).
 */
function policyRoutePathFor(pathname: string): string | null {
  if (pathname === '/v1' || pathname.startsWith('/v1/')) return pathname;
  if (pathname.startsWith('/v2/')) return `/v1${pathname.slice('/v2'.length)}`;
  if (pathname.startsWith('/compat/firecrawl/v2/')) return `/v1${pathname.slice('/compat/firecrawl/v2'.length)}`;
  if (pathname.startsWith('/compat/tavily/')) return `/v1/${pathname.slice('/compat/tavily/'.length)}`;
  return null;
}

export type AccessGate = ReturnType<typeof createAccessGate>;

export function createAccessGate({ request, url, env, hub }: { request: Request; url: URL; env: Env; hub: Shards['hub'] }) {
  const accessPolicyStore = (): AccessPolicyStore | null => {
    if (!env.AGENT_HUB) return null;
    const stub = hub() as unknown as Partial<AccessPolicyStore>;
    // Real DO stubs expose every RPC; minimal test doubles without the policy RPCs mean "no policy configured".
    return typeof stub.listAccessPolicyRules === 'function' && typeof stub.listMcpServerShares === 'function'
      ? (stub as AccessPolicyStore)
      : null;
  };
  const accessPolicyCacheKey = (env.AGENT_HUB as unknown as object | undefined) ?? 'default';
  /** Spread into executeFederatedMcpQuery / tryScrapeViaConnectedMcp so shared MCP servers resolve for members. */
  const federationPolicyOpts = (): { accessPolicy?: AccessPolicyStore; accessPolicyCacheKey?: string | object } => {
    const store = accessPolicyStore();
    return store ? { accessPolicy: store, accessPolicyCacheKey } : {};
  };

  /**
   * Policy-gated authorizer; routes take it from the context, never from `../oauth`. After a SUCCESSFUL auth on a
   * policy-governed path it evaluates `route:<path>`; a denial throws AccessPolicyDeniedSignal carrying the 403
   * `forbidden_by_policy` response (logged to the activity log), so every /v1 route is covered by this one hook.
   * Owners bypass route policy. Policy-store failures fail closed for non-owners.
   */
  const authorizeMcpRequest: typeof authorizeMcpRequestUngated = async (params) => {
    const res = await authorizeMcpRequestUngated(params);
    const policyPath = policyRoutePathFor(url.pathname);
    if (!res.ok || !policyPath || res.role === 'owner') return res;
    const store = accessPolicyStore();
    if (!store) return res;
    const caller = { userId: res.userId || resolveCallerUserId(res), role: res.role };
    let decision: { allowed: boolean; reason: string };
    try {
      decision = await evaluateRouteAccess(caller, policyPath, { store, cacheKey: accessPolicyCacheKey });
    } catch {
      decision = { allowed: false, reason: 'policy_unavailable' };
    }
    if (decision.allowed) return res;
    void request.body?.cancel().catch(() => undefined);
    await hubActivityProxy(hub).recordEvent({
      level: 'warn',
      category: 'admin',
      event: 'access_denied_route',
      summary: `Route ${policyPath} denied by access policy for ${caller.userId}`,
      details: { userId: caller.userId, path: policyPath, reason: decision.reason },
    });
    throw new AccessPolicyDeniedSignal(
      Response.json(
        { ok: false, error: 'forbidden_by_policy', path: policyPath, reason: decision.reason },
        { status: 403, headers: { 'cache-control': 'private, no-store' } },
      ),
    );
  };

  return { accessPolicyStore, accessPolicyCacheKey, federationPolicyOpts, authorizeMcpRequest };
}
