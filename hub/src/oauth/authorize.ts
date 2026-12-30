import { sha256Base64Url } from '../bytes';
import { clientRateLimitKey } from '../safe-input';
import { formatCookie, isSameOriginFormPost, verifyLiveAdminSession } from './admin-session';
import { CIMD_MAX_FETCHES_PER_WINDOW, canFetchCimdClient, isCimdClientStale, resolveCimdClient } from './client-metadata';
import { CONSENT_CSRF_COOKIE, CONSENT_PAGE_HEADERS, sealConsent, unsealConsent } from './consent';
import { consentPage } from '../pages';
import {
  noteRefusal,
  type OAuthAuditSpan,
  type OAuthEndpointContext,
  oauthRedirect,
  oauthRefuse,
  readForm,
  withOAuthAuditSpan,
} from './context';
import { randomUrlToken } from './encoding';
import {
  checkAuthorize,
  checkConsent,
  type Consent,
  cookieName,
  oauthLimits,
  oauthRefusal,
  pageRefusal,
  type PageRefusal,
  quotaRefusal,
  readHostCookie,
} from './rules';
import { isOAuthQuotaExceededError, type OAuthClientRecord, parseOAuthQuotaExceededError } from './types';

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
    return oauthRefuse(span, oauthRefusal('method_not_allowed'), cors);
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
  const { span, adminSession, request, url, deps, now, signingSecret, site } = a;

  const clientId = (url.searchParams.get('client_id') ?? '').trim();
  let client: OAuthClientRecord | null = clientId ? await deps.store.getClient(clientId) : null;
  if (clientId && clientId.startsWith('https://') && (!client || isCimdClientStale(client, now))) {
    if (!adminSession.ok && canFetchCimdClient(site, clientId)) {
      const bucket = `cimd:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
      const lock = await deps.store.recordAuthFailure(bucket, now, oauthLimits().attemptWindowMs, CIMD_MAX_FETCHES_PER_WINDOW);
      if (!lock.allowed) {
        const response = refuse(a, pageRefusal('consent', 'rate_limited', lock.retryAfterSec));
        response.headers.set('retry-after', String(lock.retryAfterSec));
        return response;
      }
    }
    client = await resolveCimdClient({
      clientId,
      site,
      store: deps.store,
      now,
      ...(deps.safePublicFetch ? { fetchFn: deps.safePublicFetch } : {}),
    });
  }
  if (client) span.setAttribute('oauth.client_id', client.clientId);
  const csrf = randomUrlToken(24);
  const { consent, refusal, maxAgeSec, external, sessionMayConsent, signedInLabel, githubLoginUrl } = checkAuthorize(site, {
    query: url.search.slice(1),
    client,
    signedIn: adminSession.ok,
    withGitHub: adminSession.ok && adminSession.authMethod === 'github',
    ...(adminSession.ok && adminSession.githubLogin ? { githubLogin: adminSession.githubLogin } : {}),
    ...(adminSession.ok ? { role: adminSession.role } : {}),
    path: `${url.pathname}${url.search}`,
    githubAuthEnabled: Boolean(deps.githubAuthEnabled),
    csrf,
    now,
  });
  if (refusal) return refuse(a, refusal);

  const sealedState = await sealConsent(signingSecret, consent);
  span.setAttributes({
    'oauth.phase': 'consent_render',
    'oauth.scopes': consent.scopes.join(' '),
    'oauth.external_redirect': external,
    'oauth.admin_session': adminSession.ok,
    'oauth.outcome': 'consent_rendered',
    'http.response.status_code': 200,
  });
  const headers = new Headers(CONSENT_PAGE_HEADERS);
  headers.append('set-cookie', csrfCookie(a, csrf, maxAgeSec));
  return new Response(
    renderConsent(a, consent, sealedState, csrf, {
      signedIn: sessionMayConsent,
      ...(signedInLabel ? { signedInLabel } : {}),
      ...(githubLoginUrl ? { githubLoginUrl } : {}),
    }),
    { status: 200, headers },
  );
}

function renderConsent(
  a: AuthorizeContext,
  consent: Consent,
  sealedState: string,
  csrf: string,
  view: { signedIn: boolean; signedInLabel?: string; githubLoginUrl?: string; error?: string },
): string {
  return consentPage({
    serviceName: a.deps.serviceName,
    clientName: consent.clientName,
    redirectUri: consent.redirectUri,
    scopes: consent.scopes,
    sealed: sealedState,
    csrf,
    ...view,
    ownerToken: a.hasOwnerTokenAuth,
  });
}

/** Takes the consent form: origin, CSRF and sealed state first, then the session or owner token, then issues a code. */
async function answerConsent(a: AuthorizeContext): Promise<Response> {
  const { span, adminSession, request, url, deps, signingSecret, now, cors, site } = a;

  if (!isSameOriginFormPost(request, url, deps.publicOrigin)) return refuse(a, pageRefusal('consent', 'invalid_origin'));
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
    ...(adminSession.ok ? { sessionUserId: adminSession.userId, sessionRole: adminSession.role } : {}),
    ownerSecrets: [deps.ownerSecret ?? '', deps.mcpToken ?? ''],
    hasOwnerTokenAuth: a.hasOwnerTokenAuth,
    githubAuthEnabled: Boolean(deps.githubAuthEnabled),
  });
  if (checked.refusal || !consent) return refuse(a, checked.refusal!, csrfCookie(a, '', 0));

  const bucket = `oauth:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
  const { attemptWindowMs, maxFailedLogins } = oauthLimits();
  const locked = await deps.store.checkAuthLockout(bucket, now, maxFailedLogins);
  if (!locked.allowed) {
    const response = refuse(a, pageRefusal('consent', 'rate_limited', locked.retryAfterSec));
    response.headers.set('retry-after', String(locked.retryAfterSec));
    return response;
  }
  if (checked.clearFailures) {
    await deps.store.clearAuthFailures(bucket);
  } else if (checked.recordFailure) {
    const lock = await deps.store.recordAuthFailure(bucket, now, attemptWindowMs, maxFailedLogins);
    if (!lock.allowed) {
      const response = refuse(a, pageRefusal('consent', 'rate_limited', lock.retryAfterSec));
      response.headers.set('retry-after', String(lock.retryAfterSec));
      return response;
    }
    a.span.setAttribute('oauth.phase', 'error');
    const refusal = checked.unauthorizedRefusal!;
    noteRefusal(a.span, refusal);
    return new Response(
      renderConsent(a, consent, form.sealed ?? '', consent.csrf, {
        signedIn: false,
        ...(checked.githubLoginUrl ? { githubLoginUrl: checked.githubLoginUrl } : {}),
        error: refusal.message,
      }),
      { status: refusal.status, headers: CONSENT_PAGE_HEADERS },
    );
  }
  const userId = checked.userId!;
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
      userRole: checked.userRole!,
      expiresAt: checked.expiresAt!,
    });
  } catch (err) {
    if (!isOAuthQuotaExceededError(err)) throw err;
    const details = parseOAuthQuotaExceededError(err);
    span.setAttribute('oauth.phase', 'error');
    return oauthRefuse(span, quotaRefusal(details.message), { ...cors, 'retry-after': String(details.retryAfterSec) });
  }
  span.setAttributes({
    'oauth.phase': 'code_issued',
    'oauth.scopes': consent.scopes.join(' '),
    'oauth.user_id': userId,
    'oauth.external_redirect': checked.external!,
    'oauth.admin_session': adminSession.ok,
    'oauth.outcome': 'approved',
    'http.response.status_code': 302,
  });
  return oauthRedirect(checked.location!, csrfCookie(a, '', 0));
}
