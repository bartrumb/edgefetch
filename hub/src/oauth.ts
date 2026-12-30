/**
 * Self-hosted OAuth 2.1 + PKCE (`S256`) + Dynamic Client Registration (RFC 7591) + Protected Resource Metadata
 * (RFC 9728) + Authorization Server Metadata (RFC 8414) + HMAC-signed Admin Session cookies.
 *
 * Built with 100% Web Standard Crypto (`crypto.subtle`) and zero external npm packages or external IdP dependencies so
 * MCP clients like Claude Code (`claude mcp add --transport http <name> https://<worker>/mcp`) authenticate out of the
 * box with full consent-screen protection, PKCE S256 verification, audience (`resource`) binding, and instant grant
 * revocation in `/admin`.
 *
 * This file routes a request to its endpoint; the endpoints, the SQLite store and the caller authorizer live in
 * `oauth/` and are re-exported here.
 */
import { hasUsableSecret } from './auth';
import { signInSettings } from './github-auth';
import { handleAuthorize } from './oauth/authorize';
import { type OAuthEndpointContext, type OAuthHandlerDeps, oauthJson, type OAuthRequestContext } from './oauth/context';
import { handleMetadata } from './oauth/discovery';
import { handleRegister } from './oauth/register';
import { handleRevoke } from './oauth/revoke';
import { handleToken } from './oauth/token';
import { oauthCorsHeaders } from './oauth/trusted-origins';

export {
  ADMIN_COOKIE_NAME,
  ADMIN_COOKIE_NAME_DEV,
  createAdminSessionValue,
  formatCookie,
  isSameOriginFormPost,
  resolveAdminCookieAttrs,
  verifyAdminSessionCookie,
  verifyLiveAdminSession,
} from './oauth/admin-session';
export {
  authorizeMcpRequest,
  authorizeRawCallerRequest,
  mcpAuthFailureResponse,
  type McpAuthResult,
  type RawCallerAuthResult,
} from './oauth/authorize-caller';
export {
  type ActiveCallerAuthContext,
  annotateCallerAuthFailure,
  type CallerAuthFailureReason,
  getActiveCallerAuthContext,
  mayCallServers,
  runWithCallerAuthContext,
  setActiveCallerAuthContext,
} from './oauth/caller-context';
export type { OAuthHandlerDeps } from './oauth/context';
export { randomUrlToken } from './oauth/encoding';
export { readCookie } from './oauth/rules';
export { createSqliteOAuthStore } from './oauth/store';
export { OAUTH_SQLITE_SCHEMA } from './oauth/store/schema';
export { isTrustedMcpBrowserOrigin, oauthCorsHeaders } from './oauth/trusted-origins';
export {
  type ActiveRefreshToken,
  type AdminPrincipal,
  type HubUserRecord,
  type OAuthAdmissionQuotaTier,
  type OAuthClientRecord,
  type OAuthCodeRecord,
  type OAuthGrantSummary,
  DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC,
  isOAuthQuotaExceededError,
  OAUTH_QUOTA_EXCEEDED_PREFIX,
  OAuthQuotaExceededError,
  parseOAuthQuotaExceededError,
  type OAuthStore,
  type OAuthTokenRecord,
  type RotateRefreshParams,
  type RotateRefreshResult,
  type SqlStorageLike,
  type UserAdmissionMethod,
  type UserMutationKind,
  type UserRole,
} from './oauth/types';

/**
 * Handles all RFC 9728 / RFC 8414 / RFC 7591 / OAuth 2.1 routes (`/.well-known/*` and `/oauth/*`).
 * Returns `null` when `url.pathname` is not an OAuth/discovery route.
 */
export async function handleOAuthRoute(request: Request, url: URL, deps: OAuthHandlerDeps): Promise<Response | null> {
  const path = url.pathname;
  const trimmedPath = path.length > 1 ? path.replace(/\/+$/, '') : path;
  const isResourceMeta =
    trimmedPath === '/.well-known/oauth-protected-resource' ||
    trimmedPath === '/.well-known/oauth-protected-resource/mcp';
  const isServerMeta =
    trimmedPath === '/.well-known/oauth-authorization-server' ||
    trimmedPath === '/.well-known/oauth-authorization-server/mcp' ||
    trimmedPath === '/.well-known/openid-configuration' ||
    trimmedPath === '/.well-known/openid-configuration/mcp' ||
    trimmedPath === '/mcp/.well-known/openid-configuration';
  const isDiscovery = isResourceMeta || isServerMeta;
  const isOAuth =
    path === '/oauth/register' || path === '/oauth/authorize' || path === '/oauth/token' || path === '/oauth/revoke';

  if (!isDiscovery && !isOAuth) return null;

  const origin = url.origin;
  const cors = oauthCorsHeaders(request, origin, deps.redirectAllowlist);
  if (request.method === 'OPTIONS') {
    return new Response(null, { status: 204, headers: cors });
  }

  const now = deps.now ? deps.now() : Date.now();
  const base: OAuthRequestContext = { request, url, path, origin, cors, now, deps };

  if (isResourceMeta) {
    return handleMetadata(base, 'resource');
  }
  if (isServerMeta) {
    return handleMetadata(base, 'server');
  }

  const { ownerSecret: CALLER_TOKEN, mcpToken } = deps;
  const settings = signInSettings({ ...deps.githubAuthEnv, CALLER_TOKEN });
  const signingSecret = deps.sessionSecret || settings.signingSecret;
  if (!signingSecret) {
    const refusal = settings.oauthSecretRefusal!;
    return oauthJson({ error: refusal.code, error_description: refusal.description }, refusal.status, cors);
  }
  const c: OAuthEndpointContext = {
    ...base,
    signingSecret,
    hasOwnerTokenAuth: hasUsableSecret(CALLER_TOKEN, mcpToken),
    site: { origin, allowed: deps.redirectAllowlist ?? [] },
  };
  if (path === '/oauth/register') return handleRegister(c);
  if (path === '/oauth/authorize') return handleAuthorize(c);
  if (path === '/oauth/token') return handleToken(c);
  if (path === '/oauth/revoke') return handleRevoke(c);

  return null;
}
