/**
 * Sign-in with GitHub: `/admin/auth/github` sends the browser to GitHub, and `/admin/auth/github/callback` takes it back.
 *
 * The state and the PKCE verifier travel in one signed cookie that works once. Only GITHUB_OWNER_ID makes someone the
 * owner. Everyone else needs GITHUB_ALLOWED_USERS (a login, an ID or an `@org`) or SIGNUP_MODE=open. Codes and tokens
 * never reach a log or a trace.
 */

import * as oauth from 'oauth4webapi';
import { sameBytes } from './auth';
import { ensureD1ColumnsIfMissing } from './d1-schema';
import { ICON_LINK_TAGS } from './favicon';
import {
  base64UrlBytes,
  GITHUB_LOGIN_RE,
  isGitHubAuthConfigured,
  isGitHubOwnerConfigMissingRequiredId,
  isGitHubUserDeAllowlisted,
  isPinnedGitHubFounder,
  mintSessionJwt,
  normalizeSignupMode,
  parseGitHubAllowlist,
  reconcileUpgradedFounderOwners,
  resolveGitHubSafeFetch,
  resolvePinnedGitHubOwnerId,
  resolveSessionSecret,
  sanitizeRelativeReturnTo,
  sealGitHubUserAccessToken,
  USERS_LEGACY_COLUMN_MIGRATIONS,
  type GitHubAuthEnv,
} from './github-auth';
import {
  escapeHtml,
  formatCookie,
  randomUrlToken,
  readCookie,
  resolveAdminCookieAttrs,
  sha256Base64Url,
  type HubUserRecord,
  type OAuthStore,
  type UserAdmissionMethod,
  type UserRole,
} from './oauth';
import { normalizeClientRateLimitIp } from './safe-input';

const GITHUB_STATE_COOKIE_SECURE = '__Host-ef_gh_oauth';
const GITHUB_STATE_COOKIE_DEV = 'ef_gh_oauth';
const GITHUB_STATE_TTL_MS = 10 * 60_000; // 10m PKCE + state flow window
const CALLBACK_RATE_LIMIT_WINDOW_MS = 5 * 60_000;
const CALLBACK_RATE_LIMIT_MAX_FAILURES = 10;
const OWNER_ID_REQUIRED_MESSAGE =
  'Set GITHUB_OWNER_ID to your immutable numeric GitHub user ID to enable GitHub owner sign-in';

// `issuer` must equal the RFC 9207 `iss` value GitHub appends to authorization callbacks (`https://github.com/login/oauth`,
// since April 2026): oauth4webapi's validateAuthResponse rejects any `iss` that differs from it. Callbacks without `iss`
// are still accepted.
const GITHUB_AS: oauth.AuthorizationServer = {
  issuer: 'https://github.com/login/oauth',
  authorization_endpoint: 'https://github.com/login/oauth/authorize',
  token_endpoint: 'https://github.com/login/oauth/access_token',
};

const GITHUB_HTML_HEADERS: Record<string, string> = {
  'content-type': 'text/html; charset=utf-8',
  'cache-control': 'no-store',
  'content-security-policy':
    "default-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
};

const GITHUB_REDIRECT_HEADERS: Record<string, string> = {
  'cache-control': 'no-store',
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
  'content-security-policy': "default-src 'none'; frame-ancestors 'none'; base-uri 'none'",
};

interface SealedGitHubState {
  state: string;
  nonce: string;
  codeVerifier: string;
  returnTo: string;
  exp: number;
}

async function hmacSignState(secret: string, message: string): Promise<string> {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey('raw', enc.encode(`gh-oauth-state:${secret}`), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const sig = await crypto.subtle.sign('HMAC', key, enc.encode(message));
  return base64UrlBytes(new Uint8Array(sig));
}

async function sealGitHubState(secret: string, data: SealedGitHubState): Promise<string> {
  const payloadB64 = base64UrlBytes(new TextEncoder().encode(JSON.stringify(data)));
  const sig = await hmacSignState(secret, payloadB64);
  return `${payloadB64}.${sig}`;
}

async function unsealGitHubState(secret: string, raw: string, now: number): Promise<SealedGitHubState | null> {
  const dot = raw.indexOf('.');
  if (dot <= 0) return null;
  const payloadB64 = raw.slice(0, dot);
  const sig = raw.slice(dot + 1);
  const expected = await hmacSignState(secret, payloadB64);
  if (!sameBytes(sig, expected)) return null;
  try {
    const padded = payloadB64.replace(/-/g, '+').replace(/_/g, '/');
    const bin = atob(padded + '='.repeat((4 - (padded.length % 4)) % 4));
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    const parsed = JSON.parse(new TextDecoder().decode(bytes)) as SealedGitHubState;
    if (
      !parsed ||
      typeof parsed.state !== 'string' ||
      typeof parsed.nonce !== 'string' ||
      parsed.nonce.length < 16 ||
      typeof parsed.codeVerifier !== 'string' ||
      typeof parsed.exp !== 'number' ||
      parsed.exp <= now
    ) {
      return null;
    }
    return parsed;
  } catch {
    return null;
  }
}

function renderGitHubAuthErrorHtml(serviceName: string, title: string, message: string): string {
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  ${ICON_LINK_TAGS}
  <title>${escapeHtml(title)} — ${escapeHtml(serviceName)}</title>
  <style>
    :root { color-scheme: dark light; }
    body { font: 15px/1.55 system-ui, -apple-system, sans-serif; margin: 0; min-height: 100vh; display: grid; place-items: center; background: #0b1120; color: #e2e8f0; padding: 16px; }
    main { width: 100%; max-width: 440px; background: #1e293b; border: 1px solid #334155; border-radius: 14px; padding: 28px; box-shadow: 0 16px 40px rgba(0,0,0,.45); }
    h1 { margin: 0 0 8px; font-size: 1.2rem; color: #f8fafc; }
    p { margin: 0 0 18px; color: #cbd5e1; font-size: 0.92rem; }
    .err { background: #450a0a; border: 1px solid #dc2626; color: #fecaca; padding: 10px 12px; border-radius: 8px; margin-bottom: 16px; font-size: 0.88rem; }
    a.btn { display: inline-block; text-decoration: none; padding: 9px 16px; border-radius: 8px; background: #2563eb; border: 1px solid #3b82f6; color: #fff; font-weight: 600; font-size: 0.9rem; }
    a.btn:hover { background: #1d4ed8; }
  </style>
</head>
<body>
  <main>
    <h1>${escapeHtml(title)}</h1>
    <div class="err">${escapeHtml(message)}</div>
    <p>Return to the Hub login screen to sign in with an authorized account.</p>
    <a class="btn" href="/admin">Back to Sign In</a>
  </main>
</body>
</html>`;
}

async function mirrorUserToMetaD1(metaDb: D1Database | undefined, user: HubUserRecord): Promise<void> {
  if (!metaDb) return;
  try {
    await metaDb
      .prepare(
        `CREATE TABLE IF NOT EXISTS users (
           user_id TEXT PRIMARY KEY,
           github_id TEXT UNIQUE,
           github_login TEXT NOT NULL,
           avatar_url TEXT,
           role TEXT NOT NULL DEFAULT 'member',
           promoted_by_owner_id TEXT,
           session_epoch INTEGER NOT NULL DEFAULT 1,
           disabled INTEGER NOT NULL DEFAULT 0,
           admitted_via TEXT,
           admitted_org TEXT,
           encrypted_gh_token TEXT,
           org_verified_at INTEGER,
           created_at INTEGER NOT NULL,
           last_login_at INTEGER NOT NULL
         )`,
      )
      .run();
    await ensureD1ColumnsIfMissing({ db: metaDb, table: 'users', columns: USERS_LEGACY_COLUMN_MIGRATIONS });
    await metaDb
      .prepare(
        `INSERT INTO users (
           user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
           admitted_via, admitted_org, encrypted_gh_token, org_verified_at, created_at, last_login_at
         )
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(user_id) DO UPDATE SET
           github_id = COALESCE(excluded.github_id, users.github_id),
           github_login = excluded.github_login,
           avatar_url = excluded.avatar_url,
           role = excluded.role,
           promoted_by_owner_id = excluded.promoted_by_owner_id,
           session_epoch = excluded.session_epoch,
           disabled = excluded.disabled,
           admitted_via = excluded.admitted_via,
           admitted_org = excluded.admitted_org,
           encrypted_gh_token = excluded.encrypted_gh_token,
           org_verified_at = excluded.org_verified_at,
           last_login_at = excluded.last_login_at`,
      )
      .bind(
        user.userId,
        user.githubId ?? null,
        user.githubLogin ?? user.userId,
        user.avatarUrl ?? null,
        user.role,
        user.role === 'owner' ? (user.promotedByOwnerId ?? null) : null,
        user.sessionEpoch ?? 1,
        user.disabled ? 1 : 0,
        user.admittedVia ?? null,
        user.admittedOrg ?? null,
        user.encryptedGhToken ?? null,
        user.orgVerifiedAt ?? null,
        user.createdAt,
        user.lastLoginAt,
      )
      .run();
  } catch {
    // Non-fatal mirror when optional META D1 is unmigrated or read-only in tests
  }
}

function callbackUrl(url: URL, publicOrigin?: string): string {
  const own = publicOrigin?.trim() ?? '';
  return `${URL.canParse(own) ? new URL(own).origin : url.origin}/admin/auth/github/callback`;
}

function resolveGitHubStateCookieAttrs(url: URL, publicOrigin?: string): { name: string; secure: boolean; strictHostPrefix: boolean } {
  const adminAttrs = resolveAdminCookieAttrs(url, publicOrigin);
  return {
    name: adminAttrs.strictHostPrefix ? GITHUB_STATE_COOKIE_SECURE : GITHUB_STATE_COOKIE_DEV,
    secure: adminAttrs.secure,
    strictHostPrefix: adminAttrs.strictHostPrefix,
  };
}

function notConfigured(): { response: Response; outcome: string } {
  const response = Response.json({ error: 'github_oauth_not_configured' }, { status: 503, headers: GITHUB_REDIRECT_HEADERS });
  return { outcome: 'github_unconfigured', response };
}

export async function startGitHubOAuthFlow(params: {
  request: Request;
  url: URL;
  env: GitHubAuthEnv;
  publicOrigin?: string;
  now?: number;
}): Promise<{ response: Response; outcome: string }> {
  const { url, env, publicOrigin, now = Date.now() } = params;
  const signingSecret = resolveSessionSecret(env);
  if (!isGitHubAuthConfigured(env) || !signingSecret) {
    return notConfigured();
  }
  if (isGitHubOwnerConfigMissingRequiredId(env)) {
    return {
      outcome: 'owner_id_required',
      response: Response.json(
        { error: 'owner_id_required', message: OWNER_ID_REQUIRED_MESSAGE },
        { status: 503, headers: GITHUB_REDIRECT_HEADERS },
      ),
    };
  }

  const clientId = env.GITHUB_CLIENT_ID!.trim();
  const stateCookieAttrs = resolveGitHubStateCookieAttrs(url, publicOrigin);
  const returnTo = sanitizeRelativeReturnTo(url.searchParams.get('return_to'));

  const codeVerifier = oauth.generateRandomCodeVerifier();
  const codeChallenge = await oauth.calculatePKCECodeChallenge(codeVerifier);
  const state = oauth.generateRandomState();
  const nonce = randomUrlToken(24);

  const sealedCookie = await sealGitHubState(signingSecret, {
    state,
    nonce,
    codeVerifier,
    returnTo,
    exp: now + GITHUB_STATE_TTL_MS,
  });

  const allowlist = parseGitHubAllowlist(env.GITHUB_ALLOWED_USERS);
  const ghScope = allowlist.orgs.size > 0 ? 'read:user read:org' : 'read:user';

  const authorizeUrl = new URL(GITHUB_AS.authorization_endpoint!);
  authorizeUrl.searchParams.set('client_id', clientId);
  authorizeUrl.searchParams.set('redirect_uri', callbackUrl(url, publicOrigin));
  authorizeUrl.searchParams.set('response_type', 'code');
  authorizeUrl.searchParams.set('scope', ghScope);
  authorizeUrl.searchParams.set('state', state);
  authorizeUrl.searchParams.set('code_challenge', codeChallenge);
  authorizeUrl.searchParams.set('code_challenge_method', 'S256');

  const headers = new Headers({
    location: authorizeUrl.toString(),
    ...GITHUB_REDIRECT_HEADERS,
  });
  headers.append(
    'set-cookie',
    formatCookie(stateCookieAttrs.name, sealedCookie, {
      maxAge: Math.floor(GITHUB_STATE_TTL_MS / 1_000),
      path: '/',
      sameSite: 'Lax',
      secure: stateCookieAttrs.secure,
    }),
  );
  return {
    outcome: 'redirected',
    response: new Response(null, { status: 302, headers }),
  };
}

interface CallbackParams {
  request: Request;
  url: URL;
  env: GitHubAuthEnv;
  oauthStore: OAuthStore;
  metaDb?: D1Database;
  serviceName: string;
  publicOrigin?: string;
  now?: number;
  onEvent?: (ev: {
    level: 'info' | 'warn' | 'error';
    category: 'oauth';
    event: string;
    summary: string;
    details?: Record<string, unknown>;
  }) => Promise<void> | void;
}

interface SignIn extends CallbackParams {
  now: number;
  signingSecret: string;
  /** Where failed attempts from this address are counted. */
  attemptsKey: string;
}

interface GitHubProfile {
  id: string;
  login: string;
  avatarUrl?: string;
  userId: string;
}

/** Why someone may sign in. */
interface Admission {
  admittedVia: UserAdmissionMethod;
  admittedOrg?: string;
  encryptedGhToken?: string;
  orgVerifiedAt?: number;
}

/** Ends a sign-in with a page for the person. */
class SignInRefused extends Error {
  constructor(
    readonly status: number,
    readonly outcome: string,
    readonly title: string,
    message: string,
    readonly headers: Record<string, string> = {},
  ) {
    super(message);
  }
}

/** A refusal that counts towards the limit of failed attempts. */
class FailedAttempt extends SignInRefused {}

export async function handleGitHubOAuthCallback(
  params: CallbackParams,
): Promise<{ response: Response; outcome: string; userId?: string; role?: UserRole }> {
  const { request, url, env, oauthStore, serviceName, publicOrigin, now = Date.now() } = params;
  const signingSecret = resolveSessionSecret(env);
  if (!isGitHubAuthConfigured(env) || !signingSecret) return notConfigured();
  const attemptsKey = `gh_cb:${normalizeClientRateLimitIp(request.headers.get('cf-connecting-ip'))}`;
  const { name, secure } = resolveGitHubStateCookieAttrs(url, publicOrigin);
  const clearState = formatCookie(name, '', { maxAge: 0, path: '/', sameSite: 'Lax', secure });
  try {
    const { user, token, maxAgeSec, returnTo } = await signIn({ ...params, now, signingSecret, attemptsKey });
    const session = resolveAdminCookieAttrs(url, publicOrigin);
    const headers = new Headers({ location: returnTo, ...GITHUB_REDIRECT_HEADERS });
    headers.append('set-cookie', clearState);
    headers.append('set-cookie', formatCookie(session.name, token, { maxAge: maxAgeSec, path: '/', sameSite: 'Lax', secure: session.secure }));
    return { outcome: 'authenticated', userId: user.userId, role: user.role, response: new Response(null, { status: 302, headers }) };
  } catch (err) {
    if (!(err instanceof SignInRefused)) throw err;
    if (err instanceof FailedAttempt) {
      await oauthStore.recordAuthFailure(attemptsKey, now, CALLBACK_RATE_LIMIT_WINDOW_MS, CALLBACK_RATE_LIMIT_MAX_FAILURES);
    }
    const headers = new Headers({ ...GITHUB_HTML_HEADERS, ...err.headers });
    headers.append('set-cookie', clearState);
    const page = renderGitHubAuthErrorHtml(serviceName, err.title, err.message);
    return { outcome: err.outcome, response: new Response(page, { status: err.status, headers }) };
  }
}

async function signIn(s: SignIn): Promise<{ user: HubUserRecord; token: string; maxAgeSec: number; returnTo: string }> {
  const { env, oauthStore, metaDb, now } = s;
  if (isGitHubOwnerConfigMissingRequiredId(env)) {
    throw new SignInRefused(503, 'owner_id_required', 'Owner ID Configuration Required', `${OWNER_ID_REQUIRED_MESSAGE} (owner_id_required).`);
  }
  const { sealed, callback } = await checkState(s);
  const accessToken = await exchangeCode(s, sealed, callback);
  const profile = await readProfile(s, accessToken);

  await reconcileUpgradedFounderOwners({ store: oauthStore, env, ...(metaDb ? { metaDb } : {}) });
  const existing = await oauthStore.getUser(profile.userId);
  const users = await oauthStore.listUsers();
  await demoteUnapprovedOwners(s, users);
  const isFounder = profile.id === resolvePinnedGitHubOwnerId(env);
  if (isFounder) await evictFromFounderLogin(s, profile, users);
  const admission = isFounder ? { admittedVia: 'owner' as const } : await admitMember(s, profile, accessToken, existing, users);
  await oauthStore.clearAuthFailures(s.attemptsKey);

  const user = await saveUser(s, profile, admission, existing, isFounder);
  const { userId, role } = user;
  const { token, maxAgeSec } = await mintSessionJwt({
    secret: s.signingSecret,
    userId,
    role,
    epoch: user.sessionEpoch ?? 1,
    authMethod: 'github',
    githubLogin: profile.login,
    ...(profile.avatarUrl ? { avatarUrl: profile.avatarUrl } : {}),
    now,
  });
  await s.onEvent?.({
    level: 'info',
    category: 'oauth',
    event: 'github_login_ok',
    summary: `GitHub user @${profile.login} (${userId}, role=${role}) signed in`,
    details: { userId, githubLogin: profile.login, role },
  });
  return { user, token, maxAgeSec, returnTo: sanitizeRelativeReturnTo(sealed.returnTo) };
}

/** Checks that this browser started the sign-in, not long ago, and that its state was not used before. */
async function checkState(s: SignIn): Promise<{ sealed: SealedGitHubState; callback: URLSearchParams }> {
  const { request, url, env, oauthStore, now } = s;
  const lock = await oauthStore.checkAuthLockout(s.attemptsKey, now, CALLBACK_RATE_LIMIT_MAX_FAILURES);
  if (!lock.allowed) {
    const message = 'Too many failed GitHub callback attempts from this IP. Please wait a few minutes and try again.';
    throw new SignInRefused(429, 'rate_limited', 'Too Many Sign-In Attempts', message, { 'retry-after': String(lock.retryAfterSec) });
  }

  // On HTTPS only the `__Host-` cookie counts. A sibling subdomain can set the other one.
  const cookies = request.headers.get('cookie');
  const isStrict = resolveGitHubStateCookieAttrs(url, s.publicOrigin).strictHostPrefix;
  const cookie = (isStrict ? null : readCookie(cookies, GITHUB_STATE_COOKIE_DEV)) ?? readCookie(cookies, GITHUB_STATE_COOKIE_SECURE);
  if (!cookie) {
    throw new FailedAttempt(400, 'missing_state_cookie', 'Sign-In Session Expired', 'Missing or expired OAuth state cookie. Please start sign-in again.');
  }
  const sealed = await unsealGitHubState(s.signingSecret, cookie, now);
  if (!sealed) {
    throw new FailedAttempt(400, 'invalid_state_cookie', 'Invalid Sign-In State', 'OAuth state verification failed or expired. Please try again.');
  }

  let callback: URLSearchParams;
  try {
    callback = oauth.validateAuthResponse(GITHUB_AS, { client_id: env.GITHUB_CLIENT_ID!.trim() }, url, sealed.state);
  } catch (err) {
    if (err instanceof oauth.AuthorizationResponseError) {
      throw new FailedAttempt(400, 'oauth_denied', 'GitHub Sign-In Cancelled', 'GitHub authorization was cancelled or denied.');
    }
    throw new FailedAttempt(400, 'state_mismatch', 'Invalid OAuth Callback', 'State parameter mismatch or malformed callback parameters.');
  }

  // Used up before the code is exchanged, so that a second request with the same cookie cannot get that far.
  const usedKey = `revoked_admin:gh_state:${await sha256Base64Url(`${sealed.state}:${sealed.nonce}`)}`;
  if (!(await oauthStore.checkAuthLockout(usedKey, now, 1)).allowed) {
    const message = 'This OAuth sign-in state has already been consumed. Please start sign-in again.';
    throw new FailedAttempt(400, 'replayed_state_cookie', 'Sign-In State Already Used', message);
  }
  await oauthStore.recordAuthFailure(usedKey, now, GITHUB_STATE_TTL_MS + 60_000, 1);
  return { sealed, callback };
}

async function exchangeCode(s: SignIn, sealed: SealedGitHubState, callback: URLSearchParams): Promise<string> {
  const client: oauth.Client = { client_id: s.env.GITHUB_CLIENT_ID!.trim() };
  try {
    const reply = await oauth.authorizationCodeGrantRequest(
      GITHUB_AS,
      client,
      oauth.ClientSecretPost(s.env.GITHUB_CLIENT_SECRET!.trim()),
      callback,
      callbackUrl(s.url, s.publicOrigin),
      sealed.codeVerifier,
      {
        headers: { accept: 'application/json', 'user-agent': 'EdgeFetch-Hub/2.7' },
        [oauth.customFetch]: resolveGitHubSafeFetch(s.env),
      },
    );
    return (await oauth.processAuthorizationCodeResponse(GITHUB_AS, client, reply)).access_token;
  } catch {
    const message = 'Could not exchange GitHub authorization code for an access token.';
    throw new FailedAttempt(401, 'token_exchange_failed', 'GitHub Token Exchange Failed', message);
  }
}

function askGitHub(s: SignIn, accessToken: string, path: string): Promise<Response> {
  const customFetch = resolveGitHubSafeFetch(s.env);
  return oauth.protectedResourceRequest(
    accessToken,
    'GET',
    new URL(path, 'https://api.github.com'),
    new Headers({
      accept: 'application/vnd.github+json',
      'user-agent': 'EdgeFetch-Hub/2.7',
      'x-github-api-version': '2022-11-28',
    }),
    undefined,
    { [oauth.customFetch]: (url, options) => customFetch(url, options as unknown as RequestInit) },
  );
}

async function readProfile(s: SignIn, accessToken: string): Promise<GitHubProfile> {
  let status = 0;
  let text = '';
  let profile: { id?: unknown; login?: unknown; avatar_url?: unknown } | null = null;
  try {
    const reply = await askGitHub(s, accessToken, '/user');
    status = reply.status;
    text = status === 200 ? await reply.text() : '';
    profile = status === 200 && text.length <= 131_072 ? JSON.parse(text) : null;
  } catch {
    throw new SignInRefused(502, 'github_user_error', 'GitHub Profile Fetch Failed', 'Unable to verify GitHub account profile.');
  }
  if (status !== 200) throw new SignInRefused(502, 'github_user_error', 'GitHub Profile Error', `GitHub /user API returned HTTP ${status}.`);
  if (text.length > 131_072) throw new SignInRefused(502, 'github_user_error', 'GitHub Profile Error', 'GitHub /user payload exceeded size limit.');

  const { id, login, avatar_url: avatar } = profile ?? {};
  if (typeof id !== 'number' || !Number.isSafeInteger(id) || id <= 0 || typeof login !== 'string' || !GITHUB_LOGIN_RE.test(login.trim())) {
    const message = 'GitHub profile response did not contain a valid numeric id and login.';
    throw new SignInRefused(502, 'github_user_invalid', 'Invalid GitHub Profile', message);
  }
  return {
    id: String(id),
    login: login.trim(),
    ...(typeof avatar === 'string' && avatar.startsWith('https://') ? { avatarUrl: avatar.trim().slice(0, 512) } : {}),
    userId: `gh_${id}`,
  };
}

/** Owners that older versions let in, and that nothing in the settings allows now, become members. */
async function demoteUnapprovedOwners(s: SignIn, users: HubUserRecord[]): Promise<void> {
  const ownerId = resolvePinnedGitHubOwnerId(s.env);
  for (const u of users) {
    if (u.userId === 'owner' || u.role !== 'owner' || isPinnedGitHubFounder(u, s.env)) continue;
    if (u.githubId && !isGitHubUserDeAllowlisted({ ...u, role: 'member' }, s.env)) continue;
    await s.oauthStore.upsertUser({
      ...u,
      role: 'member',
      promotedByOwnerId: undefined,
      sessionEpoch: (u.sessionEpoch ?? 1) + 1,
      mutationKind: 'demote_unapproved_owner',
      ...(ownerId ? { reconcilePinnedOwnerId: ownerId } : {}),
    });
  }
}

/** Disables other accounts that hold the login of the owner, and ends their access. */
async function evictFromFounderLogin(s: SignIn, founder: GitHubProfile, users: HubUserRecord[]): Promise<void> {
  const { oauthStore, metaDb, now } = s;
  const login = founder.login.toLowerCase();
  for (const u of users) {
    if (u.userId === founder.userId || (u.githubLogin ?? '').toLowerCase() !== login) continue;
    await oauthStore.upsertUser({
      ...u,
      disabled: true,
      role: 'member',
      promotedByOwnerId: undefined,
      sessionEpoch: (u.sessionEpoch ?? 1) + 1,
      githubLogin: `__evicted_${u.userId}`,
      admittedVia: undefined,
      admittedOrg: undefined,
      encryptedGhToken: undefined,
      orgVerifiedAt: undefined,
      mutationKind: 'admin_disable',
      callerIsImmutableFounder: true,
    });
    const grants = await Promise.resolve(oauthStore.listGrants(now, u.userId)).catch(() => []);
    for (const g of grants) {
      await Promise.resolve(oauthStore.revokeGrant(g.grantId, u.userId)).catch(() => false);
    }
  }
  await metaDb
    ?.prepare(
      `UPDATE users
          SET disabled = 1,
              role = 'member',
              promoted_by_owner_id = NULL,
              session_epoch = COALESCE(session_epoch, 1) + 1,
              github_login = '__evicted_' || user_id,
              github_id = CASE WHEN github_id = ?1 THEN NULL ELSE github_id END,
              admitted_via = NULL,
              admitted_org = NULL,
              encrypted_gh_token = NULL,
              org_verified_at = NULL
        WHERE user_id != ?2 AND (LOWER(github_login) = ?3 OR github_id = ?1)`,
    )
    .bind(founder.id, founder.userId, login)
    .run()
    .catch(() => undefined);
}

/** Decides whether someone other than the owner may sign in. An owner's role alone is no reason. */
async function admitMember(
  s: SignIn,
  profile: GitHubProfile,
  accessToken: string,
  existing: HubUserRecord | null,
  users: HubUserRecord[],
): Promise<Admission> {
  const { env } = s;
  const { id, login, userId } = profile;
  const deny = async (event: string, summary: string, details: Record<string, unknown>, refusal: SignInRefused): Promise<never> => {
    await s.onEvent?.({ level: 'warn', category: 'oauth', event, summary, details: { userId, githubLogin: login, ...details } });
    throw refusal;
  };

  if (existing?.disabled) {
    const message = `GitHub account @${login} has been disabled or removed from this Hub.`;
    const refusal = new SignInRefused(403, 'account_disabled', 'Account Removed', message);
    await deny('github_disabled_user_denied', `Blocked sign-in for removed/disabled GitHub user @${login} (${userId})`, {}, refusal);
  }

  // GitHub gives a login that someone left to the next person who asks for it. The numeric ID tells them apart.
  const loginLower = login.toLowerCase();
  const holder = users.find((u) => u.userId !== userId && !u.disabled && (u.githubLogin ?? '').toLowerCase() === loginLower);
  if (holder) {
    const summary = `Blocked recycled GitHub handle @${login} (${userId}) colliding with existing ${holder.userId}`;
    const message = `GitHub login @${login} is already bound to a different immutable GitHub numeric ID on this Hub.`;
    const refusal = new SignInRefused(403, 'login_collision', 'Account Handle Conflict', message);
    await deny('github_login_collision_blocked', summary, { existingUserId: holder.userId }, refusal);
  }
  if (loginLower === (env.GITHUB_OWNER_LOGIN ?? '').trim().toLowerCase()) {
    const ownerId = resolvePinnedGitHubOwnerId(env);
    const summary = `Blocked GitHub login @${login} (${userId}) from claiming owner handle configured for gh_${ownerId}`;
    const message = 'This GitHub handle does not match the Hub’s configured immutable numeric GITHUB_OWNER_ID.';
    const refusal = new SignInRefused(403, 'owner_id_mismatch', 'Owner Identity Mismatch', message);
    await deny('github_owner_impersonation_blocked', summary, { configuredOwnerGithubId: ownerId }, refusal);
  }

  const allowed = parseGitHubAllowlist(env.GITHUB_ALLOWED_USERS);
  if (allowed.userIds.has(id)) return { admittedVia: 'allowlist_id' };
  if (allowed.users.has(loginLower)) return { admittedVia: 'allowlist_login' };
  const admittedOrg = allowed.orgs.size > 0 ? await findAllowedOrg(s, accessToken, allowed.orgs) : undefined;
  if (admittedOrg) {
    // The token is kept, sealed, to check the membership again later.
    const encryptedGhToken = await sealGitHubUserAccessToken({ secret: s.signingSecret, userId, accessToken }).catch(() => null);
    if (encryptedGhToken) return { admittedVia: 'org', admittedOrg, encryptedGhToken, orgVerifiedAt: s.now };
  }
  const signupMode = normalizeSignupMode(env.SIGNUP_MODE);
  if (signupMode === 'open') return { admittedVia: 'open' };

  const summary = `Denied GitHub sign-in for @${login} (${userId}) under SIGNUP_MODE=${signupMode}`;
  const message = `GitHub account @${login} is not authorized on this Hub (SIGNUP_MODE=${signupMode}). Ask the Hub owner to add your login to GITHUB_ALLOWED_USERS.`;
  const refusal = new SignInRefused(403, 'signup_denied', 'Account Not Authorized', message);
  return deny('github_signup_denied', summary, { signupMode }, refusal);
}

/** The first of the person's GitHub organizations that the settings allow. No answer from GitHub means none. */
async function findAllowedOrg(s: SignIn, accessToken: string, allowed: Set<string>): Promise<string | undefined> {
  try {
    const reply = await askGitHub(s, accessToken, '/user/orgs?per_page=100');
    const text = reply.status === 200 ? await reply.text() : '[]';
    const orgs: unknown = text.length <= 262_144 ? JSON.parse(text) : [];
    if (!Array.isArray(orgs)) return undefined;
    const logins = (orgs as Array<{ login?: unknown } | null>).map((org) => (typeof org?.login === 'string' ? org.login.trim().toLowerCase() : ''));
    return logins.find((login) => allowed.has(login));
  } catch {
    return undefined;
  }
}

/**
 * Stores the user. The row is read again first: someone may have disabled, demoted or deleted this user while GitHub was
 * asked, and a sign-in must not undo that.
 */
async function saveUser(
  s: SignIn,
  profile: GitHubProfile,
  admission: Admission,
  existing: HubUserRecord | null,
  isFounder: boolean,
): Promise<HubUserRecord> {
  const { oauthStore, now } = s;
  const { userId, login } = profile;
  const ownerId = resolvePinnedGitHubOwnerId(s.env);
  const disabled = () =>
    new SignInRefused(403, 'account_disabled', 'Account Disabled', `GitHub account @${login} has been disabled or removed from this Hub.`);

  const latest = await oauthStore.getUser(userId);
  if (!isFounder && ((existing && !latest) || latest?.disabled)) throw disabled();
  const promotedBy = latest?.role === 'owner' ? latest.promotedByOwnerId : undefined;
  const isOwner = isFounder || (latest?.role === 'owner' && (!ownerId || promotedBy === ownerId || promotedBy === 'owner'));
  const promotedByOwnerId = isFounder ? profile.id : isOwner ? promotedBy : undefined;
  const sessionEpoch = (latest?.sessionEpoch ?? 1) + (latest?.disabled ? 1 : 0);
  const saved = await oauthStore.upsertUser({
    userId,
    githubId: profile.id,
    githubLogin: login,
    ...(profile.avatarUrl ? { avatarUrl: profile.avatarUrl } : {}),
    role: isOwner ? 'owner' : 'member',
    ...(promotedByOwnerId ? { promotedByOwnerId } : {}),
    sessionEpoch,
    disabled: false,
    ...admission,
    createdAt: latest?.createdAt ?? existing?.createdAt ?? now,
    lastLoginAt: now,
    mutationKind: isFounder ? 'founder_heal' : existing ? 'oauth_login_existing' : 'oauth_login_new',
    ...(ownerId ? { reconcilePinnedOwnerId: ownerId } : {}),
  });
  if (!isFounder && (saved.mutationAborted || saved.disabled)) throw disabled();
  await mirrorUserToMetaD1(s.metaDb, saved);
  return { ...saved, sessionEpoch: saved.sessionEpoch ?? sessionEpoch };
}
