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
import { writeAudit } from './oauth/rules';

export type { AdminPortalDeps } from './admin/deps';

type Read = (c: AdminSessionContext) => Promise<Response>;
type Change = (c: AdminSessionContext, span: AdminAuditSpan) => Promise<Response>;
/** Looks at the path itself, and returns null if it is not its own. */
type ConnectorRoute = (c: AdminSessionContext) => Promise<Response | null>;

const MEMBER_READS = new Map<string, Read>([
  ['/admin/api/state', readState],
  ['/admin/api/api-keys', listApiKeys],
  ['/admin/api/mcp/shares', listShares],
]);

const OWNER_READS = new Map<string, Read>([
  ['/admin/api/users', listUsers],
  ['/admin/api/caller-keys', listCallerKeys],
  ['/admin/api/caller-keys/events', listCallerKeyEvents],
  ['/admin/api/node-tokens', listNodeTokens],
  ['/admin/api/secrets', listSecrets],
  ['/admin/settings/robots-bypass', readRobotsBypass],
  ['/admin/api/settings/robots-bypass', readRobotsBypass],
  ['/admin/api/policies', listPolicies],
]);

/** The OAuth start checks the CSRF token itself. */
const CONNECTOR_READS: ConnectorRoute[] = [
  handleConnectorRegistry,
  handleConnectorList,
  handleConnectorOAuthStartLink,
  handleConnectorOAuthCallback,
];

/** Changes that members make to their own data, by the name that Go gives them (`internal/hubrules/adminops.go`). */
const MEMBER_CHANGES = new Map<string, Change>([
  ['grant_revoke', revokeGrant],
  ['api_keys_set', changeApiKey],
  ['api_keys_delete', changeApiKey],
  ['share_set', changeShare],
  ['share_delete', changeShare],
]);

const CONNECTOR_CHANGES: ConnectorRoute[] = [
  handleConnectorProbe,
  handleConnectorOAuthStart,
  handleConnectorTest,
  handleConnectorConnect,
  handleConnectorDisconnect,
];

const OWNER_CHANGES = new Map<string, Change>([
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

const OWNER_ONLY = { status: 403, error: 'forbidden_role', message: 'Owner role required' };

const isMutating = (method: string) => ['POST', 'PUT', 'PATCH', 'DELETE'].includes(method);

async function firstResponse(routes: ConnectorRoute[], c: AdminSessionContext): Promise<Response | null> {
  for (const handle of routes) {
    const response = await handle(c);
    if (response) return response;
  }
  return null;
}

async function answerRead(c: AdminSessionContext): Promise<Response | null> {
  const read = MEMBER_READS.get(c.path);
  if (read) return read(c);
  const ownerRead = OWNER_READS.get(c.path);
  if (!ownerRead) return firstResponse(CONNECTOR_READS, c);
  const { status, ...refusal } = OWNER_ONLY;
  return c.session.role === 'owner' ? ownerRead(c) : adminJson(refusal, status);
}

/** Checks the CSRF token, then makes the change; changes that are not for members need the owner role first. */
async function makeChange(c: AdminSessionContext): Promise<Response | null> {
  const { request, session, op } = c;

  const inSpan = (change: (span: AdminAuditSpan) => Promise<Response>) =>
    withAdminAuditSpan(op.name, (span) => {
      span.setAttribute('admin.user_id', session.userId);
      return change(span);
    });

  const csrf = request.headers.get('x-csrf-token');
  if (!csrf || !sameBytes(csrf, session.csrf)) return inSpan(async (span) => refuseAdmin(span, { status: 403, error: 'invalid_csrf' }));

  const memberChange = MEMBER_CHANGES.get(op.name);
  if (memberChange) return inSpan((span) => memberChange(c, span));
  const connector = await firstResponse(CONNECTOR_CHANGES, c);
  if (connector) return connector;

  if (session.role !== 'owner') return inSpan(async (span) => refuseAdmin(span, OWNER_ONLY));
  const ownerChange = OWNER_CHANGES.get(op.name);
  return ownerChange ? inSpan((span) => ownerChange(c, span)) : null;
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

  if (isMutating(request.method) && !isSameOriginFormPost(request, url, deps.publicOrigin)) {
    return adminJson({ error: 'invalid_origin' }, 403);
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
  const answer = request.method === 'GET' ? await answerRead(c) : isMutating(request.method) ? await makeChange(c) : null;
  return answer ?? adminJson({ error: 'not_found' }, 404);
}
