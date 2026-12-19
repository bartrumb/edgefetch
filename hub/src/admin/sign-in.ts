/** GitHub sign-in, owner-token login, logout, and the `/admin` page itself. */
import { sha256Base64Url } from '../bytes';
import { isValidSecretMatch, matchCallerToken, sameBytes } from '../auth';
import { handleGitHubOAuthCallback, startGitHubOAuthFlow } from '../github-sign-in';
import { ADMIN_COOKIE_NAME_DEV, createAdminSessionValue, formatCookie } from '../oauth';
import { oauthLimits } from '../oauth/rules';
import { clientRateLimitKey, readBodyTextCapped } from '../safe-input';
import type { AdminOp, AdminRequestContext, AdminSignInContext } from './context';
import { renderDashboardHtml } from './dashboard';
import { ADMIN_HTML_HEADERS, ADMIN_JSON_HEADERS, adminJson, withAdminAuditSpan } from './http';
import { renderLoginHtml } from './login-page';
import { refreshTrackerList } from './operations';

/** GitHub OAuth start and callback. These run before the signing secret is required and before any session check. */
export async function handleGitHubSignIn(c: AdminRequestContext): Promise<Response | null> {
  const { path, request, url, ghEnv, deps } = c;

  if (path === '/admin/auth/github' && request.method === 'GET') {
    return withAdminAuditSpan('github_login', async (span) => {
      const started = await startGitHubOAuthFlow({
        request,
        url,
        env: ghEnv,
        publicOrigin: deps.publicOrigin,
      });
      span.setAttributes({
        'admin.outcome': started.outcome,
        'http.response.status_code': started.response.status,
      });
      if (started.response.status >= 400) {
        span.setStatus(false, started.outcome);
      }
      return started.response;
    });
  }

  if (path === '/admin/auth/github/callback' && request.method === 'GET') {
    return withAdminAuditSpan('github_callback', async (span) => {
      const cb = await handleGitHubOAuthCallback({
        request,
        url,
        env: ghEnv,
        oauthStore: deps.oauthStore,
        ...(deps.metaDb ? { metaDb: deps.metaDb } : {}),
        serviceName: deps.serviceName,
        publicOrigin: deps.publicOrigin,
        ...(deps.onEvent ? { onEvent: deps.onEvent } : {}),
      });
      span.setAttributes({
        'admin.outcome': cb.outcome,
        ...(cb.userId ? { 'admin.user_id': cb.userId } : {}),
        ...(cb.role ? { 'admin.role': cb.role } : {}),
        'http.response.status_code': cb.response.status,
      });
      if (cb.response.status >= 400) {
        span.setStatus(false, cb.outcome);
      }
      return cb.response;
    });
  }

  return null;
}

/** `GET /admin`: the dashboard, or the sign-in page without a session. */
export async function handleAdminPage(c: AdminSignInContext): Promise<Response | null> {
  const { path, request, session, deps, githubEnabled, hasOwnerSecret, url } = c;

  if (path === '/admin/login' && request.method === 'GET') {
    return new Response(null, {
      status: 302,
      headers: { ...ADMIN_JSON_HEADERS, location: '/admin' },
    });
  }

  if (path === '/admin' && request.method === 'GET') {
    if (!session.ok) {
      return new Response(
        renderLoginHtml(deps.serviceName, undefined, { githubEnabled, ownerTokenEnabled: hasOwnerSecret }),
        { status: 200, headers: ADMIN_HTML_HEADERS },
      );
    }
    return new Response(
      renderDashboardHtml({
        serviceName: deps.serviceName,
        mcpSlug: deps.mcpSlug,
        sampleUrl: deps.sampleUrl ?? 'https://example.com/',
        origin: url.origin,
        csrf: session.csrf,
        principal: {
          userId: session.userId,
          role: session.role,
          ...(session.githubLogin ? { githubLogin: session.githubLogin } : {}),
        },
        allowedTargets: deps.allowedTargets,
        defaultTarget: deps.defaultTarget,
      }),
      { status: 200, headers: ADMIN_HTML_HEADERS },
    );
  }

  return null;
}

export async function handleOwnerTokenLogin(c: AdminSignInContext): Promise<Response | null> {
  const { path, request, hasOwnerSecret, ownerSecret, deps, githubEnabled, signingSecret, cookieAttrs } = c;

  if (path === '/admin/login' && request.method === 'POST') {
    return withAdminAuditSpan('login', async (span) => {
      const refuse = (status: number, outcome: string, message: string, headers?: Record<string, string>) => {
        span.setAttributes({ 'admin.outcome': outcome, 'http.response.status_code': status });
        span.setStatus(false, outcome);
        const page = renderLoginHtml(deps.serviceName, message, { githubEnabled, ownerTokenEnabled: hasOwnerSecret });
        return new Response(page, { status, headers: { ...ADMIN_HTML_HEADERS, ...headers } });
      };
      if (!hasOwnerSecret) return refuse(403, 'owner_token_disabled', 'Caller token login is disabled; sign in with GitHub.');
      const now = Date.now();
      const clientIp = clientRateLimitKey(request.headers.get('cf-connecting-ip'));
      const cappedForm = await readBodyTextCapped(request, 8_192);
      if (!cappedForm.ok) return refuse(413, 'payload_too_large', 'Login payload too large.');
      const supplied = (new URLSearchParams(cappedForm.text).get('token') ?? '').trim();
      // The right token works from a locked address too, or an attacker who shares the address could lock the owner out.
      if (!isValidSecretMatch(supplied, ownerSecret)) {
        const bucket = `admin:${clientIp}`;
        const { attemptWindowMs, maxFailedLogins } = oauthLimits();
        let lock = await deps.oauthStore.checkAuthLockout(bucket, now, maxFailedLogins);
        if (lock.allowed) lock = await deps.oauthStore.recordAuthFailure(bucket, now, attemptWindowMs, maxFailedLogins);
        if (lock.allowed) return refuse(401, 'unauthorized', 'Invalid caller token.');
        const headers = { 'retry-after': String(lock.retryAfterSec) };
        return refuse(429, 'rate_limited', 'Too many failed attempts. Try again in 5 minutes.', headers);
      }

      await deps.oauthStore.clearAuthFailures(`admin:${clientIp}`);
      const minted = await createAdminSessionValue(signingSecret);
      const headers = new Headers({
        location: '/admin',
        ...ADMIN_JSON_HEADERS,
      });
      headers.append(
        'set-cookie',
        formatCookie(cookieAttrs.name, minted.value, {
          maxAge: minted.maxAgeSec,
          path: '/',
          sameSite: 'Lax',
          secure: cookieAttrs.secure,
        }),
      );
      span.setAttributes({ 'admin.outcome': 'authenticated', 'admin.user_id': 'owner', 'http.response.status_code': 302 });
      return new Response(null, { status: 302, headers });
    });
  }

  return null;
}

export async function handleLogout(c: AdminSignInContext): Promise<Response | null> {
  const { path, request, session, deps, cookieAttrs } = c;

  if (path === '/admin/logout' && request.method === 'POST') {
    return withAdminAuditSpan('logout', async (span) => {
      const cappedLogout = await readBodyTextCapped(request, 4_096);
      const formCsrf = cappedLogout.ok ? new URLSearchParams(cappedLogout.text).get('csrf') ?? '' : '';
      if (!session.ok || !sameBytes(formCsrf, session.csrf)) {
        span.setAttributes({ 'admin.outcome': 'invalid_csrf', 'http.response.status_code': 403 });
        span.setStatus(false, 'invalid_csrf');
        return adminJson({ error: 'invalid_csrf' }, 403);
      }
      // Server-side revocation of this exact admin session cookie: revoke both `csrf` AND JWT `jti`!
      const nowRevoke = Date.now();
      const { sessionTtlMs } = oauthLimits();
      const csrfHash = await sha256Base64Url(session.csrf);
      await deps.oauthStore.recordAuthFailure(`revoked_admin:${csrfHash}`, nowRevoke, sessionTtlMs, 1);
      if (session.jti) {
        const jtiHash = await sha256Base64Url(session.jti);
        await deps.oauthStore.recordAuthFailure(`revoked_admin:jti:${jtiHash}`, nowRevoke, sessionTtlMs, 1);
      }
      const headers = new Headers({
        location: '/admin',
        ...ADMIN_JSON_HEADERS,
      });
      headers.append(
        'set-cookie',
        formatCookie(cookieAttrs.name, '', { maxAge: 0, path: '/', sameSite: 'Lax', secure: cookieAttrs.secure }),
      );
      if (cookieAttrs.name !== ADMIN_COOKIE_NAME_DEV) {
        headers.append(
          'set-cookie',
          formatCookie(ADMIN_COOKIE_NAME_DEV, '', { maxAge: 0, path: '/', sameSite: 'Lax', secure: cookieAttrs.secure }),
        );
      }
      span.setAttributes({
        'admin.outcome': 'logged_out',
        'admin.user_id': session.userId,
        'http.response.status_code': 302,
      });
      return new Response(null, { status: 302, headers });
    });
  }

  return null;
}

/** `/admin` API requests without a session: only the owner token on the tracker refresh gets past 401. */
export async function handleSignedOut(c: AdminSignInContext, op: AdminOp): Promise<Response> {
  const { request, ownerSecret, deps } = c;

  return withAdminAuditSpan(op.name, async (span) => {
    if (op.name !== 'tracker_refresh' || request.method !== 'POST' || matchCallerToken(request, ownerSecret).match < 0) {
      span.setAttributes({ 'admin.outcome': 'unauthorized', 'http.response.status_code': 401 });
      span.setStatus(false, 'unauthorized');
      return adminJson({ error: 'unauthorized' }, 401);
    }
    return refreshTrackerList(deps, 'owner', span);
  });
}
