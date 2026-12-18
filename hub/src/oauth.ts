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
import { MIN_TOKEN_LENGTH } from './auth';
import { handleAuthorize } from './oauth/authorize';
import { type OAuthEndpointContext, type OAuthHandlerDeps, oauthJson, type OAuthRequestContext } from './oauth/context';
import { handleAuthorizationServerMetadata, handleProtectedResourceMetadata } from './oauth/discovery';
import { handleRegister } from './oauth/register';
import { handleRevoke } from './oauth/revoke';
import { handleToken } from './oauth/token';
import { oauthCorsHeaders } from './oauth/trusted-origins';

export {
  ADMIN_COOKIE_NAME,
  ADMIN_COOKIE_NAME_DEV,
  createAdminSessionValue,
  formatCookie,
  isAdminSessionRevoked,
  isEffectiveHttpsOrigin,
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
  callerAuthAls,
  type CallerAuthFailureReason,
  getActiveCallerAuthContext,
  runWithCallerAuthContext,
  setActiveCallerAuthContext,
} from './oauth/caller-context';
export type { OAuthHandlerDeps } from './oauth/context';
export { base64UrlEncode, escapeHtml, randomUrlToken, readCookie, sha256Base64Url } from './oauth/encoding';
export {
  AUTH_CODE_TTL_MS,
  MAX_AUTH_FAILURE_BUCKETS,
  MAX_OAUTH_CODES_GLOBAL,
  MAX_OAUTH_CODES_OPEN_GLOBAL,
  MAX_OAUTH_CODES_PER_OPEN_USER,
  MAX_OAUTH_CODES_PER_USER,
  MAX_OAUTH_GRANTS_PER_OPEN_USER,
  MAX_OAUTH_GRANTS_PER_USER,
  MAX_OAUTH_TOKENS_GLOBAL,
  MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL,
  MAX_OAUTH_TOKENS_OPEN_GLOBAL,
  MAX_OAUTH_TOKENS_PER_OPEN_USER,
  MAX_OAUTH_TOKENS_PER_USER,
  MAX_REFRESH_ROTATIONS_PER_GRANT_WINDOW,
  RATE_LIMIT_MAX_FAILURES,
  REFRESH_RATE_LIMIT_WINDOW_MS,
  RESERVED_VETTED_OAUTH_TOKEN_POOL,
} from './oauth/limits';
export { isValidRedirectUri, matchesRegisteredRedirectUri } from './oauth/redirects';
export { parseRequestedScopes } from './oauth/request-params';
export { createSqliteOAuthStore } from './oauth/store';
export { normalizeRoleForUser, OAUTH_SQLITE_SCHEMA } from './oauth/store/schema';
export { DEFAULT_TRUSTED_MCP_HOSTS, isTrustedMcpBrowserOrigin, oauthCorsHeaders } from './oauth/trusted-origins';
export {
  type AdminPrincipal,
  type HubUserRecord,
  MCP_SCOPES,
  type McpScope,
  type OAuthAdmissionQuotaTier,
  type OAuthClientRecord,
  type OAuthCodeRecord,
  type OAuthGrantSummary,
  OAuthQuotaExceededError,
  type OAuthStore,
  type OAuthTokenRecord,
  type RotateRefreshParams,
  type RotateRefreshResult,
  type SqlStorageLike,
  SUPPORTED_MCP_SCOPES,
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
  const isDiscovery =
    path === '/.well-known/oauth-protected-resource' ||
    path === '/.well-known/oauth-protected-resource/mcp' ||
    path === '/.well-known/oauth-authorization-server' ||
    path === '/.well-known/openid-configuration';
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

  if (path === '/.well-known/oauth-protected-resource' || path === '/.well-known/oauth-protected-resource/mcp') {
    return handleProtectedResourceMetadata(base);
  }
  if (path === '/.well-known/oauth-authorization-server' || path === '/.well-known/openid-configuration') {
    return handleAuthorizationServerMetadata(base);
  }

  const ownerSecret = deps.ownerSecret;
  const hasOwnerTokenAuth = Boolean(
    (ownerSecret && ownerSecret.length >= MIN_TOKEN_LENGTH) || (deps.mcpToken && deps.mcpToken.length >= MIN_TOKEN_LENGTH),
  );
  const signingSecret =
    deps.sessionSecret && deps.sessionSecret.length >= 16
      ? deps.sessionSecret
      : ownerSecret && ownerSecret.length >= MIN_TOKEN_LENGTH
        ? ownerSecret
        : undefined;
  if (!signingSecret) {
    return oauthJson({ error: 'server_error', error_description: 'Owner token secret is not configured on hub' }, 503, cors);
  }

  const c: OAuthEndpointContext = { ...base, signingSecret, hasOwnerTokenAuth };
  if (path === '/oauth/register') return handleRegister(c);
  if (path === '/oauth/authorize') return handleAuthorize(c);
  if (path === '/oauth/token') return handleToken(c);
  if (path === '/oauth/revoke') return handleRevoke(c);

  return null;
}
