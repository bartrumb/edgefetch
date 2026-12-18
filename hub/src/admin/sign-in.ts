/** GitHub sign-in, owner-token login, logout, and the `/admin` page itself. */
import { sameBytes } from '../auth';
import { handleGitHubOAuthCallback, startGitHubOAuthFlow } from '../github-auth';
import { ADMIN_COOKIE_NAME_DEV, createAdminSessionValue, formatCookie, sha256Base64Url } from '../oauth';
import { normalizeClientRateLimitIp, readBodyTextCapped } from '../safe-input';
import type { AdminMutationOp, AdminRequestContext, AdminSignInContext } from './context';
import { renderDashboardHtml } from './dashboard';
import { ADMIN_HTML_HEADERS, ADMIN_JSON_HEADERS, adminJson, withAdminAuditSpan } from './http';
import { renderLoginHtml } from './login-page';

const RATE_LIMIT_WINDOW_MS = 5 * 60_000;
const RATE_LIMIT_MAX_FAILURES = 5;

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
        ...(deps.getHubSetting ? { getHubSetting: deps.getHubSetting } : {}),
        ...(deps.setHubSetting ? { setHubSetting: deps.setHubSetting } : {}),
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
      if (!hasOwnerSecret || !ownerSecret) {
        span.setAttributes({ 'admin.outcome': 'owner_token_disabled', 'http.response.status_code': 403 });
        span.setStatus(false, 'owner_token_disabled');
        return new Response(
          renderLoginHtml(deps.serviceName, 'Caller token login is disabled; sign in with GitHub.', {
            githubEnabled,
            ownerTokenEnabled: false,
          }),
          { status: 403, headers: ADMIN_HTML_HEADERS },
        );
      }
      const now = Date.now();
      const clientIp = normalizeClientRateLimitIp(request.headers.get('cf-connecting-ip'));
      const cappedForm = await readBodyTextCapped(request, 8_192);
      if (!cappedForm.ok) {
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': 413 });
        span.setStatus(false, 'payload_too_large');
        return new Response(
          renderLoginHtml(deps.serviceName, 'Login payload too large.', { githubEnabled, ownerTokenEnabled: hasOwnerSecret }),
          {
            status: 413,
            headers: ADMIN_HTML_HEADERS,
          },
        );
      }
      const supplied = (new URLSearchParams(cappedForm.text).get('token') ?? '').trim();
      // Verify constant-time `CALLER_TOKEN` match FIRST so an attacker spoofing `X-Forwarded-For` or sharing a
      // reverse-proxy / IPv6 `/64` bucket can NEVER lock out the legitimate admin, while invalid tokens get `429` after 5 failures!
      if (!supplied || !sameBytes(supplied, ownerSecret)) {
        const preLock = await deps.oauthStore.checkAuthLockout(`admin:${clientIp}`, now, RATE_LIMIT_MAX_FAILURES);
        if (!preLock.allowed) {
          span.setAttributes({ 'admin.outcome': 'rate_limited', 'http.response.status_code': 429 });
          span.setStatus(false, 'rate_limited');
          return new Response(
            renderLoginHtml(deps.serviceName, 'Too many failed attempts. Try again in 5 minutes.', {
              githubEnabled,
              ownerTokenEnabled: hasOwnerSecret,
            }),
            {
              status: 429,
              headers: { ...ADMIN_HTML_HEADERS, 'retry-after': String(preLock.retryAfterSec) },
            },
          );
        }
        const rl = await deps.oauthStore.recordAuthFailure(`admin:${clientIp}`, now, RATE_LIMIT_WINDOW_MS, RATE_LIMIT_MAX_FAILURES);
        if (!rl.allowed) {
          span.setAttributes({ 'admin.outcome': 'rate_limited', 'http.response.status_code': 429 });
          span.setStatus(false, 'rate_limited');
          return new Response(
            renderLoginHtml(deps.serviceName, 'Too many failed attempts. Try again in 5 minutes.', {
              githubEnabled,
              ownerTokenEnabled: hasOwnerSecret,
            }),
            {
              status: 429,
              headers: { ...ADMIN_HTML_HEADERS, 'retry-after': String(rl.retryAfterSec) },
            },
          );
        }
        span.setAttributes({ 'admin.outcome': 'unauthorized', 'http.response.status_code': 401 });
        span.setStatus(false, 'unauthorized');
        return new Response(
          renderLoginHtml(deps.serviceName, 'Invalid caller token.', { githubEnabled, ownerTokenEnabled: hasOwnerSecret }),
          {
            status: 401,
            headers: ADMIN_HTML_HEADERS,
          },
        );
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
      if (typeof deps.oauthStore.recordAuthFailure === 'function') {
        const nowRevoke = Date.now();
        const csrfHash = await sha256Base64Url(session.csrf);
        await deps.oauthStore.recordAuthFailure(`revoked_admin:${csrfHash}`, nowRevoke, 8 * 60 * 60_000, 1);
        if (session.jti) {
          const jtiHash = await sha256Base64Url(session.jti);
          await deps.oauthStore.recordAuthFailure(`revoked_admin:jti:${jtiHash}`, nowRevoke, 8 * 60 * 60_000, 1);
        }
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

/** `/admin` API requests without a session: only an owner bearer token on the tracker refresh gets past 401. */
export async function handleSignedOut(c: AdminSignInContext, apiOp: AdminMutationOp | null): Promise<Response> {
  const { path, request, hasOwnerSecret, ownerSecret, deps } = c;

  if (path === '/admin/api/tracker-list/refresh' && request.method === 'POST') {
    const rawAuth = (request.headers.get('authorization') ?? '').trim();
    const bearerToken = /^Bearer\s+(\S+)$/i.exec(rawAuth)?.[1] ?? '';
    const sfs = (request.headers.get('sec-fetch-site') ?? '').trim().toLowerCase();
    if (hasOwnerSecret && ownerSecret && bearerToken && sameBytes(bearerToken, ownerSecret) && sfs !== 'cross-site') {
      return withAdminAuditSpan('tracker_refresh', async (span) => {
        if (!deps.refreshTrackerList) {
          span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
          span.setStatus(false, 'unsupported');
          return adminJson({ error: 'tracker_refresh_unavailable' }, 501);
        }
        const out = await deps.refreshTrackerList();
        span.setAttributes({
          'admin.user_id': 'owner',
          'admin.updated': out.updated,
          'admin.outcome': out.ok ? (out.updated ? 'updated' : 'unchanged') : 'failed',
          'http.response.status_code': out.ok ? 200 : 502,
        });
        if (!out.ok) span.setStatus(false, out.reason ?? 'refresh_failed');
        return adminJson(out, out.ok ? 200 : 502);
      });
    }
  }
  if (apiOp) {
    return withAdminAuditSpan(apiOp, async (span) => {
      span.setAttributes({ 'admin.outcome': 'unauthorized', 'http.response.status_code': 401 });
      span.setStatus(false, 'unauthorized');
      return adminJson({ error: 'unauthorized' }, 401);
    });
  }
  return adminJson({ error: 'unauthorized' }, 401);
}
