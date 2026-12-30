/** GitHub sign-in, owner-token login, logout, and the `/admin` page itself. */
import { sha256Base64Url } from '../bytes';
import { matchCallerToken } from '../auth';
import { handleGitHubOAuthCallback, startGitHubOAuthFlow } from '../github-sign-in';
import { createAdminSessionValue, formatCookie } from '../oauth';
import { dashboardPage, loginPage } from '../pages';
import { oauthLimits, pageRefusal } from '../oauth/rules';
import { clientRateLimitKey, readBodyTextCapped } from '../safe-input';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminOp, AdminRequestContext, AdminSignInContext } from './context';
import { ADMIN_HTML_HEADERS, ADMIN_JSON_HEADERS, type AdminRefusal, adminJson, withAdminAuditSpan } from './http';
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
        loginPage({ serviceName: deps.serviceName, github: githubEnabled, ownerToken: hasOwnerSecret }),
        { status: 200, headers: ADMIN_HTML_HEADERS },
      );
    }
    return new Response(
      dashboardPage({
        serviceName: deps.serviceName,
        mcpSlug: deps.mcpSlug,
        sampleUrl: deps.sampleUrl ?? 'https://example.com/',
        origin: url.origin,
        csrf: session.csrf,
        userId: session.userId,
        ...(session.githubLogin ? { githubLogin: session.githubLogin } : {}),
        role: session.role,
        targets: deps.allowedTargets,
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
      const renderRefusal = (refusal: { status: number; outcome: string; message: string }, retryAfterSec = 0) => {
        const headers: Record<string, string> = retryAfterSec ? { 'retry-after': String(retryAfterSec) } : {};
        span.setAttributes({ 'admin.outcome': refusal.outcome, 'http.response.status_code': refusal.status });
        span.setStatus(false, refusal.outcome);
        const page = loginPage({ serviceName: deps.serviceName, error: refusal.message, github: githubEnabled, ownerToken: hasOwnerSecret });
        return new Response(page, { status: refusal.status, headers: { ...ADMIN_HTML_HEADERS, ...headers } });
      };
      const now = Date.now();
      const clientIp = clientRateLimitKey(request.headers.get('cf-connecting-ip'));
      const cappedForm = hasOwnerSecret ? await readBodyTextCapped(request, oauthLimits().adminPolicy.loginMaxBodyBytes) : { ok: true, text: '' };
      const decision = callCoreWasm<{
        ok: boolean;
        bucket?: string;
        windowMs?: number;
        maxFailures?: number;
        recordFailure?: boolean;
        refusal?: { status: number; outcome: string; message: string };
      }>('admin_owner_login', {
        hasOwnerSecret,
        bodyOk: cappedForm.ok,
        formBody: cappedForm.ok ? cappedForm.text : '',
        ownerSecret: ownerSecret ?? '',
        clientIp,
      });
      const locked = await deps.oauthStore.checkAuthLockout(
        `admin:${clientIp}`,
        now,
        oauthLimits().maxFailedLogins,
      );
      if (!locked.allowed) {
        return renderRefusal(pageRefusal('login', 'rate_limited', locked.retryAfterSec), locked.retryAfterSec);
      }
      if (!decision.ok) {
        if (decision.recordFailure) {
          const lock = await deps.oauthStore.recordAuthFailure(decision.bucket!, now, decision.windowMs!, decision.maxFailures!);
          if (!lock.allowed) return renderRefusal(pageRefusal('login', 'rate_limited', lock.retryAfterSec), lock.retryAfterSec);
        }
        return renderRefusal(decision.refusal!);
      }

      // Lockout is checked before clearing so a locked-out IP cannot bypass 429 or oracle-probe tokens.
      await deps.oauthStore.clearAuthFailures(decision.bucket!);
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
      const cappedLogout = await readBodyTextCapped(request, oauthLimits().adminPolicy.logoutMaxBodyBytes);
      const plan = callCoreWasm<{
        ok: boolean;
        refusal?: AdminRefusal;
        ttlMs?: number;
        clearCookies?: string[];
        location?: string;
      }>('admin_logout', {
        signedIn: session.ok,
        bodyOk: cappedLogout.ok,
        formBody: cappedLogout.ok ? cappedLogout.text : '',
        sessionCsrf: session.ok ? session.csrf : '',
        cookieName: cookieAttrs.name,
      });
      if (!plan.ok || !session.ok) {
        const refusal = plan.refusal ?? { status: 403, error: 'invalid_csrf' };
        span.setAttributes({ 'admin.outcome': refusal.error, 'http.response.status_code': refusal.status });
        span.setStatus(false, refusal.error);
        return adminJson({ error: refusal.error }, refusal.status);
      }
      // Server-side revocation of this admin session cookie: revoke both `csrf` and JWT `jti`.
      const nowRevoke = Date.now();
      const csrfHash = await sha256Base64Url(session.csrf);
      await deps.oauthStore.recordAuthFailure(`revoked_admin:${csrfHash}`, nowRevoke, plan.ttlMs!, 1);
      if (session.jti) {
        const jtiHash = await sha256Base64Url(session.jti);
        await deps.oauthStore.recordAuthFailure(`revoked_admin:jti:${jtiHash}`, nowRevoke, plan.ttlMs!, 1);
      }
      const headers = new Headers({
        location: plan.location!,
        ...ADMIN_JSON_HEADERS,
      });
      for (const name of plan.clearCookies ?? []) {
        headers.append(
          'set-cookie',
          formatCookie(name, '', { maxAge: 0, path: '/', sameSite: 'Lax', secure: cookieAttrs.secure }),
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
    if (!op.allowsOwnerBearer || matchCallerToken(request, ownerSecret).match < 0) {
      span.setAttributes({ 'admin.outcome': 'unauthorized', 'http.response.status_code': 401 });
      span.setStatus(false, 'unauthorized');
      return adminJson({ error: 'unauthorized' }, 401);
    }
    return refreshTrackerList(deps, 'owner', span);
  });
}
