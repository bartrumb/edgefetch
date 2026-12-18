/** The values the admin routes share, built once per request by `handleAdminRoute`. */
import { MIN_TOKEN_LENGTH } from '../auth';
import { type GitHubAuthEnv, isGitHubAuthConfigured } from '../github-auth';
import { MCP_OAUTH_BIND_COOKIE, MCP_OAUTH_BIND_COOKIE_DEV } from '../mcp-vault';
import { resolveAdminCookieAttrs, verifyLiveAdminSession } from '../oauth';
import type { AdminPortalDeps } from './deps';

/** Known for every `/admin` request, signed in or not. */
export interface AdminRequestContext {
  request: Request;
  url: URL;
  path: string;
  deps: AdminPortalDeps;
  cookieAttrs: ReturnType<typeof resolveAdminCookieAttrs>;
  mcpBindCookieName: string;
  ownerSecret: string | undefined;
  hasOwnerSecret: boolean;
  ghEnv: GitHubAuthEnv;
  githubEnabled: boolean;
}

export type AdminSession = Awaited<ReturnType<typeof verifyLiveAdminSession>>;

/** For the sign-in page, login and logout: the session may be missing. */
export interface AdminSignInContext extends AdminRequestContext {
  signingSecret: string;
  session: AdminSession;
}

/** For every route behind the sign-in. `apiOp` names the audit span of a mutation, or null. */
export interface AdminSessionContext extends AdminRequestContext {
  session: Extract<AdminSession, { ok: true }>;
  userId: string;
  safeFetch: typeof fetch;
  selfHost: string;
  apiOp: AdminMutationOp | null;
}

export function buildAdminRequestContext(request: Request, url: URL, deps: AdminPortalDeps): AdminRequestContext {
  const path = url.pathname;
  const cookieAttrs = resolveAdminCookieAttrs(url, deps.publicOrigin);
  const mcpBindCookieName = cookieAttrs.strictHostPrefix ? MCP_OAUTH_BIND_COOKIE : MCP_OAUTH_BIND_COOKIE_DEV;
  const ownerSecret = deps.ownerSecret;
  const hasOwnerSecret = Boolean(ownerSecret && ownerSecret.length >= MIN_TOKEN_LENGTH);
  const ghEnv: GitHubAuthEnv = {
    ...(deps.githubAuthEnv ?? {}),
    ...(ownerSecret ? { CALLER_TOKEN: ownerSecret } : {}),
  };
  const githubEnabled = isGitHubAuthConfigured(ghEnv);
  return {
    request,
    url,
    path,
    deps,
    cookieAttrs,
    mcpBindCookieName,
    ownerSecret,
    hasOwnerSecret,
    ghEnv,
    githubEnabled,
  };
}

/** `/admin/api/users/{id}`; `role` and `delete` are their own routes, not user ids. */
export function matchUserItemPath(path: string, method: string) {
  const userIdPathMatch = /^\/admin\/api\/users\/([^/]+)$/.exec(path);
  const isUserItemPatch = Boolean(
    userIdPathMatch &&
      method === 'PATCH' &&
      userIdPathMatch[1] !== 'role' &&
      userIdPathMatch[1] !== 'delete',
  );
  const isUserItemDelete = Boolean(
    userIdPathMatch &&
      method === 'DELETE' &&
      userIdPathMatch[1] !== 'role' &&
      userIdPathMatch[1] !== 'delete',
  );
  return { userIdPathMatch, isUserItemPatch, isUserItemDelete };
}

export type AdminMutationOp = NonNullable<ReturnType<typeof resolveMutationOp>>;

/** The audit span name of a mutating admin request, or null when the path has none. */
export function resolveMutationOp(request: Request, path: string) {
  const { isUserItemPatch, isUserItemDelete } = matchUserItemPath(path, request.method);
  return request.method === 'POST' || request.method === 'PUT' || request.method === 'PATCH' || request.method === 'DELETE'
    ? path === '/admin/api/events/clear'
      ? ('events_clear' as const)
      : path === '/admin/api/affinity/clear'
        ? ('affinity_clear' as const)
        : path === '/admin/api/grants/revoke'
          ? ('grant_revoke' as const)
          : path === '/admin/api/users/role' || isUserItemPatch
            ? ('user_role' as const)
            : path === '/admin/api/users/delete' || path === '/admin/api/users' || isUserItemDelete
              ? ('user_delete' as const)
              : path === '/admin/api/telemetry'
              ? ('telemetry_toggle' as const)
              : path === '/admin/api/tracker-list/refresh'
                ? ('tracker_refresh' as const)
                : path === '/admin/api/fetch'
                ? ('fetch' as const)
                : path === '/admin/api/mcp/connect'
                  ? ('mcp_connect' as const)
                  : path === '/admin/api/mcp/disconnect'
                    ? ('mcp_disconnect' as const)
                    : path === '/admin/api/mcp/test'
                      ? ('mcp_test' as const)
                      : path === '/admin/mcp/oauth/start'
                        ? ('mcp_oauth' as const)
                        : path === '/admin/api/api-keys'
                          ? request.method === 'DELETE'
                            ? ('api_keys_delete' as const)
                            : ('api_keys_set' as const)
                        : path === '/admin/api/caller-keys' || path.startsWith('/admin/api/caller-keys/')
                          ? request.method === 'DELETE'
                            ? ('caller_key_revoke' as const)
                            : request.method === 'PATCH'
                              ? ('caller_key_rename' as const)
                              : ('caller_key_create' as const)
                        : path === '/admin/api/secrets' || path.startsWith('/admin/api/secrets/')
                          ? request.method === 'DELETE'
                            ? ('secret_delete' as const)
                            : ('secret_set' as const)
                          : path === '/admin/api/policies'
                            ? request.method === 'DELETE'
                              ? ('policy_delete' as const)
                              : ('policy_set' as const)
                            : path === '/admin/api/mcp/shares'
                              ? request.method === 'DELETE'
                                ? ('share_delete' as const)
                                : ('share_set' as const)
                              : path === '/admin/settings/robots-bypass' || path === '/admin/api/settings/robots-bypass'
                                ? ('robots_bypass_set' as const)
                                : null
    : null;
}
