/**
 * The `/admin` web control center: sign-in, the dashboard page, and the JSON API behind it.
 *
 * Sessions are an 8-hour HMAC-SHA256 `HttpOnly; Secure; SameSite=Lax` cookie with a per-session CSRF token, and failed
 * logins are rate limited in SQLite. The routes live in `admin/`, the page in Go (internal/hubpages). This file decides
 * the order of the checks; the lists below say which gate each route sits behind.
 */
import { handlePolicyList, handlePolicyMutation, handleShareList, handleShareMutation } from './admin/access-policies';
import { handleApiKeyList, handleApiKeyMutation } from './admin/api-keys';
import { handleCallerKeyEvents, handleCallerKeyList, handleCallerKeyMutation } from './admin/caller-keys';
import { handleConnectorConnect } from './admin/connector-connect';
import {
  handleConnectorOAuthCallback,
  handleConnectorOAuthStart,
  handleConnectorOAuthStartLink,
} from './admin/connector-oauth';
import { handleConnectorTest } from './admin/connector-test';
import {
  handleConnectorDisconnect,
  handleConnectorList,
  handleConnectorProbe,
  handleConnectorRegistry,
} from './admin/connectors';
import {
  type AdminSessionContext,
  type AdminSignInContext,
  buildAdminRequestContext,
  resolveMutationOp,
} from './admin/context';
import type { AdminPortalDeps } from './admin/deps';
import { handleAdminFetch } from './admin/fetch-tester';
import { handleGrantRevoke } from './admin/grants';
import { adminJson, withAdminAuditSpan } from './admin/http';
import { handleNodeTokenList, handleNodeTokenMutation } from './admin/node-tokens';
import {
  handleAffinityClear,
  handleEventsClear,
  handleTelemetryToggle,
  handleTrackerRefresh,
} from './admin/operations';
import {
  handleRobotsBypassRead,
  handleRobotsBypassUpdate,
  handleSecretList,
  handleSecretMutation,
} from './admin/settings';
import {
  handleAdminPage,
  handleGitHubSignIn,
  handleLogout,
  handleOwnerTokenLogin,
  handleSignedOut,
} from './admin/sign-in';
import { handleState, handleUserList } from './admin/state';
import { handleUserDelete, handleUserRole } from './admin/users';
import { sameBytes } from './auth';
import { resolveSessionSecret } from './github-auth';
import { resolveCallerUserId } from './mcp-vault';
import { isSameOriginFormPost, verifyLiveAdminSession } from './oauth';

export type { AdminPortalDeps } from './admin/deps';

type AdminRoute = (c: AdminSessionContext) => Promise<Response | null>;

/** GET routes behind the session. Owner-only reads check the role themselves; OAuth start checks the CSRF token. */
const SIGNED_IN_READS: AdminRoute[] = [
  handleState,
  handleUserList,
  handleConnectorRegistry,
  handleConnectorList,
  handleApiKeyList,
  handleCallerKeyList,
  handleNodeTokenList,
  handleCallerKeyEvents,
  handleSecretList,
  handleRobotsBypassRead,
  handlePolicyList,
  handleShareList,
  handleConnectorOAuthStartLink,
  handleConnectorOAuthCallback,
];

/** Mutations behind the session and the CSRF header, open to members for their own data. */
const MEMBER_MUTATIONS: AdminRoute[] = [
  handleGrantRevoke,
  handleConnectorProbe,
  handleConnectorOAuthStart,
  handleConnectorTest,
  handleConnectorConnect,
  handleConnectorDisconnect,
  handleApiKeyMutation,
  handleShareMutation,
];

/** Mutations behind the session, the CSRF header and the owner role. */
const OWNER_MUTATIONS: AdminRoute[] = [
  handleNodeTokenMutation,
  handleCallerKeyMutation,
  handleSecretMutation,
  handleRobotsBypassUpdate,
  handlePolicyMutation,
  handleUserRole,
  handleUserDelete,
  handleEventsClear,
  handleAffinityClear,
  handleTelemetryToggle,
  handleTrackerRefresh,
  handleAdminFetch,
];

async function firstResponse(routes: AdminRoute[], c: AdminSessionContext): Promise<Response | null> {
  for (const handle of routes) {
    const response = await handle(c);
    if (response) return response;
  }
  return null;
}

/** Runs a mutation: the CSRF check, then the member routes, then the owner check, then the owner routes. */
async function handleMutation(c: AdminSessionContext): Promise<Response | null> {
  const { request, session, apiOp } = c;

  const hdrCsrf = request.headers.get('x-csrf-token') ?? '';
  if (!hdrCsrf || !sameBytes(hdrCsrf, session.csrf)) {
    if (apiOp) {
      return withAdminAuditSpan(apiOp, async (span) => {
        span.setAttributes({ 'admin.outcome': 'invalid_csrf', 'http.response.status_code': 403 });
        span.setStatus(false, 'invalid_csrf');
        return adminJson({ error: 'invalid_csrf' }, 403);
      });
    }
    return adminJson({ error: 'invalid_csrf' }, 403);
  }

  const memberResponse = await firstResponse(MEMBER_MUTATIONS, c);
  if (memberResponse) return memberResponse;

  if (session.role !== 'owner') {
    if (apiOp) {
      return withAdminAuditSpan(apiOp, async (span) => {
        span.setAttributes({
          'admin.user_id': session.userId,
          'admin.outcome': 'forbidden_role',
          'http.response.status_code': 403,
        });
        span.setStatus(false, 'forbidden_role');
        return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
      });
    }
    return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
  }

  return firstResponse(OWNER_MUTATIONS, c);
}

/** Answers every `/admin` request; null for any other path. */
export async function handleAdminRoute(request: Request, url: URL, deps: AdminPortalDeps): Promise<Response | null> {
  const path = url.pathname;
  if (path !== '/admin' && !path.startsWith('/admin/')) return null;

  const base = buildAdminRequestContext(request, url, deps);
  const { ghEnv, hasOwnerSecret, ownerSecret, cookieAttrs } = base;
  const signingSecret = resolveSessionSecret(ghEnv) ?? (hasOwnerSecret ? ownerSecret : undefined);

  const github = await handleGitHubSignIn(base);
  if (github) return github;

  if (!signingSecret) {
    return adminJson({ error: 'owner_secret_unconfigured' }, 503);
  }

  const nowMs = Date.now();
  const session = await verifyLiveAdminSession({
    cookieHeader: request.headers.get('cookie'),
    signingSecret,
    store: deps.oauthStore,
    now: nowMs,
    strictHostPrefix: cookieAttrs.strictHostPrefix,
    githubAuthEnv: ghEnv,
  });

  if (
    (request.method === 'POST' || request.method === 'PUT' || request.method === 'PATCH' || request.method === 'DELETE') &&
    !isSameOriginFormPost(request, url, deps.publicOrigin)
  ) {
    return adminJson({ error: 'invalid_origin' }, 403);
  }

  const signIn: AdminSignInContext = { ...base, signingSecret, session };
  const signedOutRoute = (await handleAdminPage(signIn)) ?? (await handleOwnerTokenLogin(signIn)) ?? (await handleLogout(signIn));
  if (signedOutRoute) return signedOutRoute;

  const apiOp = resolveMutationOp(request, path);
  if (!session.ok) return handleSignedOut(signIn, apiOp);

  const c: AdminSessionContext = {
    ...base,
    session,
    userId: resolveCallerUserId(session as { userId?: string }),
    safeFetch: deps.safePublicFetch ?? fetch,
    selfHost: deps.selfHost ?? url.hostname,
    apiOp,
  };
  const read = await firstResponse(SIGNED_IN_READS, c);
  if (read) return read;

  if (request.method === 'POST' || request.method === 'PUT' || request.method === 'PATCH' || request.method === 'DELETE') {
    const mutated = await handleMutation(c);
    if (mutated) return mutated;
  }

  return adminJson({ error: 'not_found' }, 404);
}
