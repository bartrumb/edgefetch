import { sha256Base64Url } from '../bytes';
import { isValidSecretMatch, sameBytes } from '../auth';
import { normalizeClientRateLimitIp } from '../safe-input';
import {
  formatCookie,
  isEffectiveHttpsOrigin,
  isSameOriginFormPost,
  resolveAdminCookieAttrs,
  verifyLiveAdminSession,
} from './admin-session';
import { resolveCimdClient } from './client-metadata';
import { CONSENT_CSRF_COOKIE, CONSENT_PAGE_HEADERS, renderAuthorizePage, sealConsent, unsealConsent } from './consent';
import {
  OAUTH_SECURITY_HEADERS,
  type OAuthAuditSpan,
  type OAuthEndpointContext,
  oauthJson,
  oauthRedirect,
  parseFormOrJson,
  withOAuthAuditSpan,
} from './context';
import { randomUrlToken, readCookie } from './encoding';
import { AUTH_CODE_TTL_MS, RATE_LIMIT_MAX_FAILURES, RATE_LIMIT_WINDOW_MS } from './limits';
import { isLoopbackRedirectUri, isValidRedirectUri, matchesRegisteredRedirectUri } from './redirects';
import { normalizeResource, parseRequestedScopes } from './request-params';
import { OAuthQuotaExceededError, type UserRole } from './types';

interface AuthorizeContext extends OAuthEndpointContext {
  span: OAuthAuditSpan;
  isSecure: boolean;
  adminSession: Awaited<ReturnType<typeof verifyLiveAdminSession>>;
}

/** `/oauth/authorize`: GET shows the consent page, POST answers it. */
export async function handleAuthorize(c: OAuthEndpointContext): Promise<Response> {
  const { url, deps, request, signingSecret, now, cors } = c;

  return withOAuthAuditSpan('authorize', async (span) => {
    const isSecure = isEffectiveHttpsOrigin(url, deps.publicOrigin);
    const cookieAttrs = resolveAdminCookieAttrs(url, deps.publicOrigin);
    const adminSession = await verifyLiveAdminSession({
      cookieHeader: request.headers.get('cookie'),
      signingSecret,
      store: deps.store,
      now,
      strictHostPrefix: cookieAttrs.strictHostPrefix,
      githubAuthEnv: deps.githubAuthEnv,
    });
    const a: AuthorizeContext = { ...c, span, isSecure, adminSession };

    if (request.method === 'GET') return showConsent(a);
    if (request.method === 'POST') return answerConsent(a);

    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'method_not_allowed', 'http.response.status_code': 405 });
    span.setStatus(false, 'method_not_allowed');
    return oauthJson({ error: 'method_not_allowed' }, 405, cors);
  });
}

/** Checks the client, redirect URI, scope, PKCE challenge and resource, then renders the consent page. */
async function showConsent(a: AuthorizeContext): Promise<Response> {
  const { span, adminSession, isSecure, url, deps, now, signingSecret, hasOwnerTokenAuth, origin } = a;

  const clientId = (url.searchParams.get('client_id') ?? '').trim();
  const redirectUri = (url.searchParams.get('redirect_uri') ?? '').trim();
  const responseType = (url.searchParams.get('response_type') ?? '').trim();
  const state = url.searchParams.get('state') ?? '';
  const codeChallenge = (url.searchParams.get('code_challenge') ?? '').trim();
  const codeChallengeMethod = (url.searchParams.get('code_challenge_method') ?? '').trim();
  const scopeCheck = parseRequestedScopes(url.searchParams.get('scope'));
  const resCheck = normalizeResource(url.searchParams.get('resource'), origin);

  let client = clientId ? await deps.store.getClient(clientId) : null;
  if (!client && clientId.startsWith('https://')) {
    client = await resolveCimdClient({
      clientId,
      selfOrigin: origin,
      redirectAllowlist: deps.redirectAllowlist ?? [],
      store: deps.store,
      now,
    });
  }
  if (!client) {
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'unknown_client', 'http.response.status_code': 400 });
    span.setStatus(false, 'unknown_client');
    return new Response('Unknown client_id. Register via POST /oauth/register or use an allowlisted Client ID Metadata Document URL.', {
      status: 400,
      headers: CONSENT_PAGE_HEADERS,
    });
  }
  span.setAttribute('oauth.client_id', client.clientId);
  if (
    !redirectUri ||
    !isValidRedirectUri(redirectUri, origin, deps.redirectAllowlist) ||
    !matchesRegisteredRedirectUri(redirectUri, client.redirectUris)
  ) {
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_redirect_uri', 'http.response.status_code': 400 });
    span.setStatus(false, 'invalid_redirect_uri');
    return new Response('Unregistered or disallowed redirect_uri for this client_id.', { status: 400, headers: CONSENT_PAGE_HEADERS });
  }
  if (responseType !== 'code') {
    const errUrl = new URL(redirectUri);
    errUrl.searchParams.set('error', 'unsupported_response_type');
    if (state) errUrl.searchParams.set('state', state);
    errUrl.searchParams.set('iss', origin);
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'unsupported_response_type', 'http.response.status_code': 302 });
    span.setStatus(false, 'unsupported_response_type');
    return oauthRedirect(errUrl.toString());
  }
  if (!scopeCheck.ok) {
    const errUrl = new URL(redirectUri);
    errUrl.searchParams.set('error', 'invalid_scope');
    if (state) errUrl.searchParams.set('state', state);
    errUrl.searchParams.set('iss', origin);
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_scope', 'http.response.status_code': 302 });
    span.setStatus(false, 'invalid_scope');
    return oauthRedirect(errUrl.toString());
  }
  const scopes = scopeCheck.scopes;
  if (codeChallengeMethod !== 'S256' || !/^[A-Za-z0-9_-]{43,128}$/.test(codeChallenge)) {
    const errUrl = new URL(redirectUri);
    errUrl.searchParams.set('error', 'invalid_request');
    errUrl.searchParams.set('error_description', 'PKCE code_challenge with S256 is required');
    if (state) errUrl.searchParams.set('state', state);
    errUrl.searchParams.set('iss', origin);
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_request', 'http.response.status_code': 302 });
    span.setStatus(false, 'invalid_request');
    return oauthRedirect(errUrl.toString());
  }
  if (!resCheck.ok) {
    const errUrl = new URL(redirectUri);
    errUrl.searchParams.set('error', 'invalid_target');
    if (state) errUrl.searchParams.set('state', state);
    errUrl.searchParams.set('iss', origin);
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_target', 'http.response.status_code': 302 });
    span.setStatus(false, 'invalid_target');
    return oauthRedirect(errUrl.toString());
  }

  const isExternalRedirect = !isLoopbackRedirectUri(redirectUri);
  const csrf = randomUrlToken(24);
  const sealedState = await sealConsent(signingSecret, {
    clientId: client.clientId,
    clientName: client.clientName,
    redirectUri,
    state,
    codeChallenge,
    scopes,
    resource: resCheck.resource,
    csrf,
    exp: now + 10 * 60_000,
  });

  const githubLoginUrl = deps.githubAuthEnabled
    ? `/admin/auth/github?return_to=${encodeURIComponent(`${url.pathname}${url.search}`)}`
    : undefined;
  // Non-loopback external redirects require explicit CALLER_TOKEN when signed in via legacy owner cookie,
  // while verified GitHub OAuth sessions (`authMethod === 'github'`) carry per-user identity.
  const canReuseSession = adminSession.ok && (!isExternalRedirect || adminSession.authMethod === 'github');
  const signedInLabel = adminSession.ok
    ? adminSession.githubLogin
      ? `GitHub @${adminSession.githubLogin} (${adminSession.role})`
      : 'active Admin Portal session'
    : undefined;

  const headers = new Headers(CONSENT_PAGE_HEADERS);
  headers.append('set-cookie', formatCookie(CONSENT_CSRF_COOKIE, csrf, { maxAge: 600, path: '/oauth/authorize', sameSite: 'Lax', secure: isSecure }));
  span.setAttributes({
    'oauth.phase': 'consent_render',
    'oauth.scopes': scopes.join(' '),
    'oauth.external_redirect': isExternalRedirect,
    'oauth.admin_session': adminSession.ok,
    'oauth.outcome': 'consent_rendered',
    'http.response.status_code': 200,
  });
  return new Response(
    renderAuthorizePage({
      serviceName: deps.serviceName,
      clientName: client.clientName,
      redirectUri,
      scopes,
      sealedState,
      csrf,
      alreadySignedIn: canReuseSession,
      ...(signedInLabel ? { signedInLabel } : {}),
      ...(githubLoginUrl ? { githubLoginUrl } : {}),
      hasOwnerTokenAuth,
    }),
    { status: 200, headers },
  );
}

/** Takes the consent form: origin, CSRF and sealed state first, then the session or owner token, then issues a code. */
async function answerConsent(a: AuthorizeContext): Promise<Response> {
  const { span, isSecure, adminSession, request, url, deps, signingSecret, now, hasOwnerTokenAuth, cors, origin } = a;

  if (!isSameOriginFormPost(request, url, deps.publicOrigin)) {
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_origin', 'http.response.status_code': 403 });
    span.setStatus(false, 'invalid_origin');
    return new Response('Cross-origin authorization submission rejected.', {
      status: 403,
      headers: CONSENT_PAGE_HEADERS,
    });
  }
  const form = await parseFormOrJson(request);
  if (!form) {
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'payload_too_large', 'http.response.status_code': 413 });
    span.setStatus(false, 'payload_too_large');
    return new Response('Request payload too large.', { status: 413, headers: CONSENT_PAGE_HEADERS });
  }
  const sealed = await unsealConsent(signingSecret, form.sealed ?? '', now);
  const cookieCsrf = readCookie(request.headers.get('cookie'), CONSENT_CSRF_COOKIE) ?? '';
  if (!sealed || !cookieCsrf || !sameBytes(cookieCsrf, sealed.csrf) || !sameBytes(form.csrf ?? '', sealed.csrf)) {
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_csrf', 'http.response.status_code': 400 });
    span.setStatus(false, 'invalid_csrf');
    return new Response('Authorization session expired or invalid CSRF token. Please retry from your MCP client.', {
      status: 400,
      headers: CONSENT_PAGE_HEADERS,
    });
  }
  span.setAttribute('oauth.client_id', sealed.clientId);
  if (!isValidRedirectUri(sealed.redirectUri, origin, deps.redirectAllowlist)) {
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'invalid_redirect_uri', 'http.response.status_code': 400 });
    span.setStatus(false, 'invalid_redirect_uri');
    return new Response('Disallowed redirect_uri.', { status: 400, headers: CONSENT_PAGE_HEADERS });
  }

  if (form.decision !== 'approve') {
    const denyUrl = new URL(sealed.redirectUri);
    denyUrl.searchParams.set('error', 'access_denied');
    if (sealed.state) denyUrl.searchParams.set('state', sealed.state);
    denyUrl.searchParams.set('iss', origin);
    const denyHeaders = new Headers({
      location: denyUrl.toString(),
      'cache-control': 'no-store',
      ...OAUTH_SECURITY_HEADERS,
    });
    denyHeaders.append(
      'set-cookie',
      formatCookie(CONSENT_CSRF_COOKIE, '', { maxAge: 0, path: '/oauth/authorize', sameSite: 'Lax', secure: isSecure }),
    );
    span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'access_denied', 'http.response.status_code': 302 });
    span.setStatus(false, 'access_denied');
    return new Response(null, { status: 302, headers: denyHeaders });
  }

  const clientIp = normalizeClientRateLimitIp(request.headers.get('cf-connecting-ip'));
  const isExternalRedirect = !isLoopbackRedirectUri(sealed.redirectUri);
  const canReuseSession = adminSession.ok && (!isExternalRedirect || adminSession.authMethod === 'github');
  let grantedUserId = adminSession.ok ? adminSession.userId : 'owner';
  let grantedUserRole: UserRole = adminSession.ok ? adminSession.role : 'owner';

  if (!canReuseSession) {
    const supplied = (form.owner_token ?? '').trim();
    // Verify constant-time secret match FIRST: a valid owner/MCP token succeeds and clears any spoofed/shared-IP
    // lockout bucket, while invalid guesses are rejected with `429` once the bucket reaches `RATE_LIMIT_MAX_FAILURES`!
    if (isValidSecretMatch(supplied, deps.ownerSecret, deps.mcpToken)) {
      await deps.store.clearAuthFailures(`oauth:${clientIp}`);
      grantedUserId = 'owner';
      grantedUserRole = 'owner';
    } else {
      const preLock = await deps.store.checkAuthLockout(`oauth:${clientIp}`, now, RATE_LIMIT_MAX_FAILURES);
      if (!preLock.allowed) {
        span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'rate_limited', 'http.response.status_code': 429 });
        span.setStatus(false, 'rate_limited');
        return new Response('Too many failed authorization attempts. Please wait 5 minutes.', {
          status: 429,
          headers: { ...CONSENT_PAGE_HEADERS, 'retry-after': String(preLock.retryAfterSec) },
        });
      }
      const rl = await deps.store.recordAuthFailure(`oauth:${clientIp}`, now, RATE_LIMIT_WINDOW_MS, RATE_LIMIT_MAX_FAILURES);
      if (!rl.allowed) {
        span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'rate_limited', 'http.response.status_code': 429 });
        span.setStatus(false, 'rate_limited');
        return new Response('Too many failed authorization attempts. Please wait 5 minutes.', {
          status: 429,
          headers: { ...CONSENT_PAGE_HEADERS, 'retry-after': String(rl.retryAfterSec) },
        });
      }
      span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'unauthorized', 'http.response.status_code': 401 });
      span.setStatus(false, 'unauthorized');
      return new Response(
        renderAuthorizePage({
          serviceName: deps.serviceName,
          clientName: sealed.clientName,
          redirectUri: sealed.redirectUri,
          scopes: sealed.scopes,
          sealedState: form.sealed ?? '',
          csrf: sealed.csrf,
          alreadySignedIn: false,
          ...(deps.githubAuthEnabled ? { githubLoginUrl: '/admin/auth/github' } : {}),
          hasOwnerTokenAuth,
          errorMessage: hasOwnerTokenAuth
            ? 'Invalid token. Paste your MCP_TOKEN or CALLER_TOKEN.'
            : 'Sign in with GitHub first to authorize MCP access.',
        }),
        { status: 401, headers: CONSENT_PAGE_HEADERS },
      );
    }
  }

  const rawCode = `efc_${randomUrlToken(32)}`;
  const codeHash = await sha256Base64Url(rawCode);
  try {
    await deps.store.putCode({
      codeHash,
      clientId: sealed.clientId,
      clientName: sealed.clientName,
      redirectUri: sealed.redirectUri,
      codeChallenge: sealed.codeChallenge,
      scopes: sealed.scopes,
      resource: sealed.resource,
      userId: grantedUserId,
      userRole: grantedUserRole,
      expiresAt: now + AUTH_CODE_TTL_MS,
    });
  } catch (err) {
    if (err instanceof OAuthQuotaExceededError) {
      span.setAttributes({ 'oauth.phase': 'error', 'oauth.outcome': 'quota_exceeded', 'http.response.status_code': 429 });
      span.setStatus(false, 'user_quota_exceeded');
      return oauthJson(
        { error: 'user_quota_exceeded', error_description: err.message },
        429,
        { ...cors, 'retry-after': '2' },
      );
    }
    throw err;
  }

  const cb = new URL(sealed.redirectUri);
  cb.searchParams.set('code', rawCode);
  if (sealed.state) cb.searchParams.set('state', sealed.state);
  cb.searchParams.set('iss', origin);

  const headers = new Headers({
    location: cb.toString(),
    'cache-control': 'no-store',
    ...OAUTH_SECURITY_HEADERS,
  });
  headers.append('set-cookie', formatCookie(CONSENT_CSRF_COOKIE, '', { maxAge: 0, path: '/oauth/authorize', sameSite: 'Lax', secure: isSecure }));
  span.setAttributes({
    'oauth.phase': 'code_issued',
    'oauth.scopes': sealed.scopes.join(' '),
    'oauth.user_id': grantedUserId,
    'oauth.external_redirect': isExternalRedirect,
    'oauth.admin_session': adminSession.ok,
    'oauth.outcome': 'approved',
    'http.response.status_code': 302,
  });
  return new Response(null, { status: 302, headers });
}
