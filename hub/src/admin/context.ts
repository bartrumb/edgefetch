/** The values the admin routes share, built once per request by `handleAdminRoute`. */
import { hasUsableSecret } from '../auth';
import { type GitHubAuthEnv, isGitHubAuthConfigured } from '../github-auth';
import { MCP_OAUTH_BIND_COOKIE, MCP_OAUTH_BIND_COOKIE_DEV } from '../mcp-vault';
import { resolveAdminCookieAttrs, verifyLiveAdminSession } from '../oauth';
import { askOnce } from '../oauth/rules';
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

/** For every route behind the sign-in. */
export interface AdminSessionContext extends AdminRequestContext {
  session: Extract<AdminSession, { ok: true }>;
  userId: string;
  safeFetch: typeof fetch;
  selfHost: string;
  op: AdminOp;
  /** Notes a change in the activity log. */
  audit: (name: string, details: Record<string, unknown>) => Promise<void>;
}

export function buildAdminRequestContext(request: Request, url: URL, deps: AdminPortalDeps): AdminRequestContext {
  const path = url.pathname;
  const cookieAttrs = resolveAdminCookieAttrs(url, deps.publicOrigin);
  const mcpBindCookieName = cookieAttrs.secure ? MCP_OAUTH_BIND_COOKIE : MCP_OAUTH_BIND_COOKIE_DEV;
  const ownerSecret = deps.ownerSecret;
  const hasOwnerSecret = hasUsableSecret(ownerSecret);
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

/** What a changing request does. The name is also that of the audit span; it is empty if the path changes nothing. */
export interface AdminOp {
  name: string;
  /** The last part of the path, for a request about one item. */
  id: string;
}

export function readAdminOp(request: Request, path: string): AdminOp {
  return askOnce<AdminOp>('admin_operation', { method: request.method, path });
}
