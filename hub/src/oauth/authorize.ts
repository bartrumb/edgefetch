import { isValidSecretMatch } from '../auth';
import { sha256Base64Url } from '../bytes';
import { clientRateLimitKey } from '../safe-input';
import { formatCookie, isSameOriginFormPost, verifyLiveAdminSession } from './admin-session';
import { resolveCimdClient } from './client-metadata';
import { CONSENT_CSRF_COOKIE, CONSENT_PAGE_HEADERS, renderAuthorizePage, sealConsent, unsealConsent } from './consent';
import {
  METHOD_NOT_ALLOWED,
  noteRefusal,
  type OAuthAuditSpan,
  type OAuthEndpointContext,
  oauthRedirect,
  oauthRefuse,
  quotaRefusal,
  readForm,
  withOAuthAuditSpan,
} from './context';
import { randomUrlToken } from './encoding';
import { checkAuthorize, checkConsent, type Consent, cookieName, oauthLimits, type PageRefusal, readHostCookie } from './rules';
import { OAuthQuotaExceededError } from './types';

interface AuthorizeContext extends OAuthEndpointContext {
  span: OAuthAuditSpan;
  csrfCookie: { name: string; secure: boolean };
  adminSession: Awaited<ReturnType<typeof verifyLiveAdminSession>>;
}

/** `/oauth/authorize`: GET shows the consent page, POST answers it. */
export async function handleAuthorize(c: OAuthEndpointContext): Promise<Response> {
  const { url, deps, request, signingSecret, now, cors } = c;

  return withOAuthAuditSpan('authorize', async (span) => {
    const csrfCookie = cookieName(CONSENT_CSRF_COOKIE, url, deps.publicOrigin);
    const adminSession = await verifyLiveAdminSession({
      cookieHeader: request.headers.get('cookie'),
      signingSecret,
      store: deps.store,
      now,
      secure: csrfCookie.secure,
      githubAuthEnv: deps.githubAuthEnv,
    });
    const a: AuthorizeContext = { ...c, span, csrfCookie, adminSession };
    if (request.method === 'GET') return showConsent(a);
    if (request.method === 'POST') return answerConsent(a);
    return oauthRefuse(span, METHOD_NOT_ALLOWED, cors);
  });
}

/** Shows why the request ends here, or sends the browser back to the client with the reason. */
function refuse(a: AuthorizeContext, refusal: PageRefusal, cookie?: string): Response {
  a.span.setAttribute('oauth.phase', 'error');
  noteRefusal(a.span, refusal);
  if (refusal.location) return oauthRedirect(refusal.location, cookie);
  return new Response(refusal.message, { status: refusal.status, headers: CONSENT_PAGE_HEADERS });
}

function csrfCookie(a: AuthorizeContext, value: string, maxAge: number): string {
  return formatCookie(a.csrfCookie.name, value, { maxAge, path: '/', sameSite: 'Lax', secure: a.csrfCookie.secure });
}

async function showConsent(a: AuthorizeContext): Promise<Response> {
  const { span, adminSession, url, deps, now, signingSecret, site } = a;

  const clientId = (url.searchParams.get('client_id') ?? '').trim();
  const client = clientId
    ? ((await deps.store.getClient(clientId)) ??
      (clientId.startsWith('https://') ? await resolveCimdClient({ clientId, site, store: deps.store, now }) : null))
    : null;
  if (client) span.setAttribute('oauth.client_id', client.clientId);
  const { consent, refusal, ttlMs, external, sessionMayConsent } = checkAuthorize(site, {
    query: url.search.slice(1),
    client,
    signedIn: adminSession.ok,
    withGitHub: adminSession.ok && adminSession.authMethod === 'github',
  });
  if (refusal) return refuse(a, refusal);

  const csrf = randomUrlToken(24);
  const sealedState = await sealConsent(signingSecret, { ...consent, csrf, exp: now + ttlMs });
  span.setAttributes({
    'oauth.phase': 'consent_render',
    'oauth.scopes': consent.scopes.join(' '),
    'oauth.external_redirect': external,
    'oauth.admin_session': adminSession.ok,
    'oauth.outcome': 'consent_rendered',
    'http.response.status_code': 200,
  });
  const headers = new Headers(CONSENT_PAGE_HEADERS);
  headers.append('set-cookie', csrfCookie(a, csrf, Math.floor(ttlMs / 1_000)));
  const signedInLabel = !adminSession.ok
    ? undefined
    : adminSession.githubLogin
      ? `GitHub @${adminSession.githubLogin} (${adminSession.role})`
      : 'active Admin Portal session';
  return new Response(
    consentPage(a, consent, sealedState, csrf, {
      alreadySignedIn: sessionMayConsent,
      ...(signedInLabel ? { signedInLabel } : {}),
      githubReturnTo: `?return_to=${encodeURIComponent(`${url.pathname}${url.search}`)}`,
    }),
    { status: 200, headers },
  );
}

function consentPage(
  a: AuthorizeContext,
  consent: Consent,
  sealedState: string,
  csrf: string,
  view: { alreadySignedIn: boolean; signedInLabel?: string; githubReturnTo?: string; errorMessage?: string },
): string {
  const { githubReturnTo = '', ...rest } = view;
  return renderAuthorizePage({
    serviceName: a.deps.serviceName,
    clientName: consent.clientName,
    redirectUri: consent.redirectUri,
    scopes: consent.scopes,
    sealedState,
    csrf,
    ...rest,
    ...(a.deps.githubAuthEnabled ? { githubLoginUrl: `/admin/auth/github${githubReturnTo}` } : {}),
    hasOwnerTokenAuth: a.hasOwnerTokenAuth,
  });
}

/** Takes the consent form: origin, CSRF and sealed state first, then the session or owner token, then issues a code. */
async function answerConsent(a: AuthorizeContext): Promise<Response> {
  const { span, adminSession, request, url, deps, signingSecret, now, cors, site } = a;

  if (!isSameOriginFormPost(request, url, deps.publicOrigin)) {
    return refuse(a, { status: 403, outcome: 'invalid_origin', message: 'Cross-origin authorization submission rejected.' });
  }
  const read = await readForm(request);
  if (read.refusal) return refuse(a, { ...read.refusal, message: `${read.refusal.description}.` });
  const form = read.params;
  const consent = await unsealConsent(signingSecret, form.sealed ?? '', now);
  if (consent) span.setAttribute('oauth.client_id', consent.clientId);
  const code = `efc_${randomUrlToken(32)}`;
  const checked = checkConsent(site, {
    form,
    consent,
    cookieCsrf: readHostCookie(request.headers.get('cookie'), CONSENT_CSRF_COOKIE, a.csrfCookie.secure),
    now,
    code,
    signedIn: adminSession.ok,
    withGitHub: adminSession.ok && adminSession.authMethod === 'github',
  });
  if (checked.refusal || !consent) return refuse(a, checked.refusal!, csrfCookie(a, '', 0));

  const bySession = adminSession.ok && checked.sessionMayConsent;
  if (!bySession) {
    const refused = await checkOwnerToken(a, form, consent);
    if (refused) return refused;
  }
  const userId = bySession ? adminSession.userId : 'owner';
  try {
    await deps.store.putCode({
      codeHash: await sha256Base64Url(code),
      clientId: consent.clientId,
      clientName: consent.clientName,
      redirectUri: consent.redirectUri,
      codeChallenge: consent.codeChallenge,
      scopes: consent.scopes,
      resource: consent.resource,
      userId,
      userRole: bySession ? adminSession.role : 'owner',
      expiresAt: checked.expiresAt,
    });
  } catch (err) {
    if (!(err instanceof OAuthQuotaExceededError)) throw err;
    span.setAttribute('oauth.phase', 'error');
    return oauthRefuse(span, quotaRefusal(err.message), { ...cors, 'retry-after': '2' });
  }
  span.setAttributes({
    'oauth.phase': 'code_issued',
    'oauth.scopes': consent.scopes.join(' '),
    'oauth.user_id': userId,
    'oauth.external_redirect': checked.external,
    'oauth.admin_session': adminSession.ok,
    'oauth.outcome': 'approved',
    'http.response.status_code': 302,
  });
  return oauthRedirect(checked.location, csrfCookie(a, '', 0));
}

/** The right token works from a locked address too, and opens it again: other people may share the address. */
async function checkOwnerToken(a: AuthorizeContext, form: Record<string, string>, consent: Consent): Promise<Response | null> {
  const { request, deps, now, hasOwnerTokenAuth } = a;
  const bucket = `oauth:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
  if (isValidSecretMatch((form.owner_token ?? '').trim(), deps.ownerSecret, deps.mcpToken)) {
    await deps.store.clearAuthFailures(bucket);
    return null;
  }
  const { attemptWindowMs, maxFailedLogins } = oauthLimits();
  let lock = await deps.store.checkAuthLockout(bucket, now, maxFailedLogins);
  if (lock.allowed) lock = await deps.store.recordAuthFailure(bucket, now, attemptWindowMs, maxFailedLogins);
  if (!lock.allowed) {
    const message = 'Too many failed authorization attempts. Please wait 5 minutes.';
    const response = refuse(a, { status: 429, outcome: 'rate_limited', message });
    response.headers.set('retry-after', String(lock.retryAfterSec));
    return response;
  }
  a.span.setAttribute('oauth.phase', 'error');
  noteRefusal(a.span, { status: 401, outcome: 'unauthorized' });
  const errorMessage = hasOwnerTokenAuth
    ? 'Invalid token. Paste your MCP_TOKEN or CALLER_TOKEN.'
    : 'Sign in with GitHub first to authorize MCP access.';
  return new Response(consentPage(a, consent, form.sealed ?? '', consent.csrf, { alreadySignedIn: false, errorMessage }), {
    status: 401,
    headers: CONSENT_PAGE_HEADERS,
  });
}
