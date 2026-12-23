/**
 * The `/admin` web control center: sign-in, the dashboard page, and the JSON API behind it.
 *
 * Sessions are an 8-hour HMAC-SHA256 `HttpOnly; Secure; SameSite=Lax` cookie with a per-session CSRF token, and failed
 * logins are rate limited in SQLite. The routes live in `admin/`, the page in Go (internal/hubpages). This file decides
 * the order of the checks; the tables below say which gate each route sits behind.
 */
import { changePolicy, changeShare, listPolicies, listShares } from './admin/access-policies';
import { changeApiKey, listApiKeys } from './admin/api-keys';
import { changeCallerKey, listCallerKeyEvents, listCallerKeys } from './admin/caller-keys';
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
  readAdminOp,
} from './admin/context';
import type { AdminPortalDeps } from './admin/deps';
import { testFetch } from './admin/fetch-tester';
import { revokeGrant } from './admin/grants';
import { type AdminAuditSpan, adminJson, refuseAdmin, withAdminAuditSpan } from './admin/http';
import { changeNodeToken, listNodeTokens } from './admin/node-tokens';
import { clearAffinities, clearEvents, refreshTrackerList, toggleTelemetry } from './admin/operations';
import { changeSecret, listSecrets, readRobotsBypass, updateRobotsBypass } from './admin/settings';
import {
  handleAdminPage,
  handleGitHubSignIn,
  handleLogout,
  handleOwnerTokenLogin,
  handleSignedOut,
} from './admin/sign-in';
import { listUsers, readState } from './admin/state';
import { changeUser } from './admin/users';
import { sameBytes } from './auth';
import { signInSettings } from './github-auth';
import { resolveCallerUserId } from './mcp-vault';
import { isSameOriginFormPost, verifyLiveAdminSession } from './oauth';
import { oauthLimits, writeAudit } from './oauth/rules';

export type { AdminPortalDeps } from './admin/deps';

type Read = (c: AdminSessionContext) => Promise<Response | null>;
type Change = (c: AdminSessionContext, span: AdminAuditSpan) => Promise<Response>;
type ConnectorRoute = (c: AdminSessionContext) => Promise<Response | null>;

/** Route handlers keyed by the canonical name assigned by Go (`internal/hubrules/adminops.go`). */
const READ_HANDLERS = new Map<string, Read>([
  ['state', readState],
  ['api_keys', listApiKeys],
  ['shares', listShares],
  ['users', listUsers],
  ['caller_keys', listCallerKeys],
  ['caller_key_events', listCallerKeyEvents],
  ['node_tokens', listNodeTokens],
  ['secrets', listSecrets],
  ['robots_bypass', readRobotsBypass],
  ['policies', listPolicies],
  ['mcp_registry', handleConnectorRegistry],
  ['mcp_servers', handleConnectorList],
  ['mcp_oauth_start_link', handleConnectorOAuthStartLink],
  ['mcp_oauth_callback', handleConnectorOAuthCallback],
]);

const CONNECTOR_CHANGE_HANDLERS = new Map<string, ConnectorRoute>([
  ['mcp_probe', handleConnectorProbe],
  ['mcp_oauth', handleConnectorOAuthStart],
  ['mcp_test', handleConnectorTest],
  ['mcp_connect', handleConnectorConnect],
  ['mcp_disconnect', handleConnectorDisconnect],
]);

const CHANGE_HANDLERS = new Map<string, Change>([
  ['grant_revoke', revokeGrant],
  ['api_keys_set', changeApiKey],
  ['api_keys_delete', changeApiKey],
  ['share_set', changeShare],
  ['share_delete', changeShare],
  ['node_token_create', changeNodeToken],
  ['node_token_revoke', changeNodeToken],
  ['caller_key_create', changeCallerKey],
  ['caller_key_rename', changeCallerKey],
  ['caller_key_revoke', changeCallerKey],
  ['secret_set', changeSecret],
  ['secret_delete', changeSecret],
  ['robots_bypass_set', updateRobotsBypass],
  ['policy_set', changePolicy],
  ['policy_delete', changePolicy],
  ['user_role', changeUser],
  ['user_delete', changeUser],
  ['events_clear', clearEvents],
  ['affinity_clear', clearAffinities],
  ['telemetry_toggle', toggleTelemetry],
  ['tracker_refresh', (c, span) => refreshTrackerList(c.deps, c.session.userId, span)],
  ['fetch', testFetch],
]);

async function answerRead(c: AdminSessionContext): Promise<Response | null> {
  const { op } = c;
  if (!op.handler) return null;
  if (op.ownerOnly && c.session.role !== 'owner') {
    const { status, ...refusal } = oauthLimits().adminPolicy.ownerOnlyRefusal;
    return adminJson(refusal, status);
  }
  const read = READ_HANDLERS.get(op.handler);
  return read ? read(c) : null;
}

/** Checks the CSRF token, then makes the change; changes that are not for members need the owner role first. */
async function makeChange(c: AdminSessionContext): Promise<Response | null> {
  const { request, session, op } = c;
  const { csrfRefusal, ownerOnlyRefusal } = oauthLimits().adminPolicy;

  const inSpan = (change: (span: AdminAuditSpan) => Promise<Response>) =>
    withAdminAuditSpan(op.name, (span) => {
      span.setAttribute('admin.user_id', session.userId);
      return change(span);
    });

  const csrf = request.headers.get('x-csrf-token');
  if (!csrf || !sameBytes(csrf, session.csrf)) return inSpan(async (span) => refuseAdmin(span, csrfRefusal));

  if (op.handler && !op.auditSpan) {
    const connector = CONNECTOR_CHANGE_HANDLERS.get(op.handler);
    if (connector) return connector(c);
  }

  if (op.ownerOnly && session.role !== 'owner') return inSpan(async (span) => refuseAdmin(span, ownerOnlyRefusal));
  const change = op.handler ? CHANGE_HANDLERS.get(op.handler) : undefined;
  return change ? inSpan((span) => change(c, span)) : null;
}

/** Answers every `/admin` request; null for any other path. */
export async function handleAdminRoute(request: Request, url: URL, deps: AdminPortalDeps): Promise<Response | null> {
  const path = url.pathname;
  if (path !== '/admin' && !path.startsWith('/admin/')) return null;

  const base = buildAdminRequestContext(request, url, deps);
  const { ghEnv, cookieAttrs } = base;
  const { signingSecret, secretProblem } = signInSettings(ghEnv);

  const github = await handleGitHubSignIn(base);
  if (github) return github;

  if (!signingSecret) {
    return adminJson({ error: 'owner_secret_unconfigured', ...(secretProblem ? { message: secretProblem } : {}) }, 503);
  }

  const nowMs = Date.now();
  const session = await verifyLiveAdminSession({
    cookieHeader: request.headers.get('cookie'),
    signingSecret,
    store: deps.oauthStore,
    now: nowMs,
    secure: cookieAttrs.secure,
    githubAuthEnv: ghEnv,
  });

  const { mutatingMethods, originRefusal } = oauthLimits().adminPolicy;
  const isMutating = mutatingMethods.includes(request.method);
  if (isMutating && !isSameOriginFormPost(request, url, deps.publicOrigin)) {
    const { status, ...body } = originRefusal;
    return adminJson(body, status);
  }

  const signIn: AdminSignInContext = { ...base, signingSecret, session };
  const signedOutRoute = (await handleAdminPage(signIn)) ?? (await handleOwnerTokenLogin(signIn)) ?? (await handleLogout(signIn));
  if (signedOutRoute) return signedOutRoute;

  const op = readAdminOp(request, path);
  if (!session.ok) return handleSignedOut(signIn, op);

  const c: AdminSessionContext = {
    ...base,
    session,
    userId: resolveCallerUserId(session as { userId?: string }),
    safeFetch: deps.safePublicFetch ?? fetch,
    selfHost: deps.selfHost ?? url.hostname,
    op,
    audit: (name, details) => writeAudit(deps.onEvent, name, details),
  };
  const answer = request.method === 'GET' ? await answerRead(c) : op.mutating ? await makeChange(c) : null;
  return answer ?? adminJson({ error: 'not_found' }, 404);
}
