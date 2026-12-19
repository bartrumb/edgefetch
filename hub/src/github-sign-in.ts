/**
 * Sign-in with GitHub: `/admin/auth/github` sends the browser to GitHub, and `/admin/auth/github/callback` takes it back.
 *
 * The state and the PKCE verifier travel in one signed cookie that works once. Only GITHUB_OWNER_ID makes someone the
 * owner. Everyone else needs GITHUB_ALLOWED_USERS (a login, an ID or an `@org`) or SIGNUP_MODE=open. Codes and tokens
 * never reach a log or a trace.
 */

import { sha256Base64Url } from './bytes';
import { base64ToBytes, bytesToBase64Url } from './bytes';
import * as oauth from 'oauth4webapi';
import { sameBytes } from './auth';
import { ensureD1ColumnsIfMissing } from './d1-schema';
import { ICON_LINK_TAGS } from './favicon';
import {
  type GitHubAuthEnv,
  mintSessionJwt,
  reconcileUpgradedFounderOwners,
  resolveGitHubSafeFetch,
  sealGitHubUserAccessToken,
  settingsForRules,
  signInSettings,
  USERS_LEGACY_COLUMN_MIGRATIONS,
} from './github-auth';
import {
  escapeHtml,
  formatCookie,
  randomUrlToken,
  resolveAdminCookieAttrs,
  type HubUserRecord,
  type OAuthStore,
  type UserAdmissionMethod,
  type UserRole,
} from './oauth';
import { cookieName, oauthLimits, readHostCookie } from './oauth/rules';
import { clientRateLimitKey } from './safe-input';
import { callCoreWasm } from './wasm-bridge';

const GITHUB_STATE_COOKIE = 'ef_gh_oauth';
const GITHUB_STATE_TTL_MS = 10 * 60_000; // 10m PKCE + state flow window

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
  return bytesToBase64Url(new Uint8Array(sig));
}

async function sealGitHubState(secret: string, data: SealedGitHubState): Promise<string> {
  const payloadB64 = bytesToBase64Url(new TextEncoder().encode(JSON.stringify(data)));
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
    const parsed = JSON.parse(new TextDecoder().decode(base64ToBytes(payloadB64))) as SealedGitHubState;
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

/** Where the browser goes after the sign-in: a page of this hub. */
function safeReturnTo(raw: unknown): string {
  return callCoreWasm<{ text: string }>('sign_in_return_to', { text: typeof raw === 'string' ? raw : '' }).text;
}

function callbackUrl(url: URL, publicOrigin?: string): string {
  const own = publicOrigin?.trim() ?? '';
  return `${URL.canParse(own) ? new URL(own).origin : url.origin}/admin/auth/github/callback`;
}

function notConfigured(message?: string): { response: Response; outcome: string } {
  const response = Response.json({ error: 'github_oauth_not_configured', ...(message ? { message } : {}) }, { status: 503, headers: GITHUB_REDIRECT_HEADERS });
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
  const { gitHub, signingSecret, secretProblem, ownerIdProblem, asksOrgs } = signInSettings(env);
  if (!gitHub || !signingSecret) return notConfigured(secretProblem);
  if (ownerIdProblem) {
    return {
      outcome: 'owner_id_required',
      response: Response.json(
        { error: 'owner_id_required', message: ownerIdProblem },
        { status: 503, headers: GITHUB_REDIRECT_HEADERS },
      ),
    };
  }

  const clientId = env.GITHUB_CLIENT_ID!.trim();
  const stateCookieAttrs = cookieName(GITHUB_STATE_COOKIE, url, publicOrigin);
  const returnTo = safeReturnTo(url.searchParams.get('return_to'));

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

  const ghScope = asksOrgs ? 'read:user read:org' : 'read:user';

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
  admittedVia?: UserAdmissionMethod;
  admittedOrg?: string;
  encryptedGhToken?: string;
  orgVerifiedAt?: number;
}

/** A refusal as the rules word it, with an event for the log of the hub if it has one. */
interface SignInRefusal {
  status: number;
  outcome: string;
  title: string;
  message: string;
  event?: string;
  summary?: string;
  details?: Record<string, string>;
}

interface SignInCheck {
  admittedVia?: UserAdmissionMethod;
  refusal?: SignInRefusal;
  askOrgs?: boolean;
  /** Users who hold the login of the owner. */
  evict?: string[];
  /** Stored owners whom nothing in the settings allows now. */
  demote?: string[];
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

function refusedBy(r: SignInRefusal): SignInRefused {
  return new SignInRefused(r.status, r.outcome, r.title, r.message);
}

/** A refusal that counts towards the limit of failed attempts. */
class FailedAttempt extends SignInRefused {}

export async function handleGitHubOAuthCallback(
  params: CallbackParams,
): Promise<{ response: Response; outcome: string; userId?: string; role?: UserRole }> {
  const { request, url, env, oauthStore, serviceName, publicOrigin, now = Date.now() } = params;
  const { gitHub, signingSecret, secretProblem } = signInSettings(env);
  if (!gitHub || !signingSecret) return notConfigured(secretProblem);
  const attemptsKey = `gh_cb:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
  const { name, secure } = cookieName(GITHUB_STATE_COOKIE, url, publicOrigin);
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
      const { attemptWindowMs, maxFailedCallbacks } = oauthLimits();
      await oauthStore.recordAuthFailure(attemptsKey, now, attemptWindowMs, maxFailedCallbacks);
    }
    const headers = new Headers({ ...GITHUB_HTML_HEADERS, ...err.headers });
    headers.append('set-cookie', clearState);
    const page = renderGitHubAuthErrorHtml(serviceName, err.title, err.message);
    return { outcome: err.outcome, response: new Response(page, { status: err.status, headers }) };
  }
}

async function signIn(s: SignIn): Promise<{ user: HubUserRecord; token: string; maxAgeSec: number; returnTo: string }> {
  const { env, oauthStore, metaDb, now } = s;
  const { ownerIdProblem } = signInSettings(env);
  if (ownerIdProblem) {
    throw new SignInRefused(503, 'owner_id_required', 'Owner ID Configuration Required', `${ownerIdProblem} (owner_id_required).`);
  }
  const { sealed, callback } = await checkState(s);
  const accessToken = await exchangeCode(s, sealed, callback);
  const profile = await readProfile(s, accessToken);

  await reconcileUpgradedFounderOwners({ store: oauthStore, env, ...(metaDb ? { metaDb } : {}) });
  const existing = await oauthStore.getUser(profile.userId);
  const admission = await admit(s, profile, accessToken, existing);
  await oauthStore.clearAuthFailures(s.attemptsKey);

  const user = await saveUser(s, profile, admission, existing);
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
  return { user, token, maxAgeSec, returnTo: safeReturnTo(sealed.returnTo) };
}

/** Checks that this browser started the sign-in, not long ago, and that its state was not used before. */
async function checkState(s: SignIn): Promise<{ sealed: SealedGitHubState; callback: URLSearchParams }> {
  const { request, url, env, oauthStore, now } = s;
  const lock = await oauthStore.checkAuthLockout(s.attemptsKey, now, oauthLimits().maxFailedCallbacks);
  if (!lock.allowed) {
    const message = 'Too many failed GitHub callback attempts from this IP. Please wait a few minutes and try again.';
    throw new SignInRefused(429, 'rate_limited', 'Too Many Sign-In Attempts', message, { 'retry-after': String(lock.retryAfterSec) });
  }

  const { secure } = cookieName(GITHUB_STATE_COOKIE, url, s.publicOrigin);
  const cookie = readHostCookie(request.headers.get('cookie'), GITHUB_STATE_COOKIE, secure);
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
        headers: { accept: 'application/json', 'user-agent': 'EdgeFetch-Hub' },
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
      'user-agent': 'EdgeFetch-Hub',
      'x-github-api-version': '2022-11-28',
    }),
    undefined,
    { [oauth.customFetch]: (url, options) => customFetch(url, options as unknown as RequestInit) },
  );
}

/** Asks the API of GitHub. Status 0: no reply. */
async function readGitHub(s: SignIn, accessToken: string, path: string): Promise<{ status: number; body: string }> {
  try {
    const reply = await askGitHub(s, accessToken, path);
    return { status: reply.status, body: reply.status === 200 ? await reply.text() : '' };
  } catch {
    return { status: 0, body: '' };
  }
}

async function readProfile(s: SignIn, accessToken: string): Promise<GitHubProfile> {
  const reply = await readGitHub(s, accessToken, '/user');
  const { profile, refusal } = callCoreWasm<{ profile: GitHubProfile; refusal?: SignInRefusal }>('read_github_profile', reply);
  if (refusal) throw refusedBy(refusal);
  return profile;
}

/** Decides whether the person may sign in, and carries out what that means for other users. */
async function admit(s: SignIn, profile: GitHubProfile, accessToken: string, existing: HubUserRecord | null): Promise<Admission> {
  const settings = settingsForRules(s.env);
  const listed = await s.oauthStore.listUsers();
  // The list leaves out disabled users.
  const users = existing && !listed.some((u) => u.userId === existing.userId) ? [...listed, existing] : listed;
  let check = callCoreWasm<SignInCheck>('check_sign_in', { settings, profile, users });
  for (const u of users) {
    if (check.demote?.includes(u.userId)) await demote(s, u);
  }
  if (check.askOrgs) {
    const reply = await readGitHub(s, accessToken, '/user/orgs?per_page=100');
    const { org } = callCoreWasm<{ org?: string }>('read_orgs', { settings, ...reply });
    if (org) {
      // The token is kept, sealed, to check the membership again later. Without it the organization cannot count.
      const sealed = await sealGitHubUserAccessToken({ secret: s.signingSecret, userId: profile.userId, accessToken }).catch(() => null);
      if (sealed) return { admittedVia: 'org', admittedOrg: org, encryptedGhToken: sealed, orgVerifiedAt: s.now };
    }
    check = callCoreWasm<SignInCheck>('check_sign_in', { settings, profile, users, orgsAsked: true });
  }
  const { refusal, admittedVia } = check;
  if (refusal) {
    const { event, summary = '', details } = refusal;
    const { userId, login: githubLogin } = profile;
    if (event) await s.onEvent?.({ level: 'warn', category: 'oauth', event, summary, details: { userId, githubLogin, ...details } });
    throw refusedBy(refusal);
  }
  if (admittedVia === 'owner') await evictFromFounderLogin(s, profile, users.filter((u) => check.evict?.includes(u.userId)));
  return { admittedVia };
}

async function demote(s: SignIn, u: HubUserRecord): Promise<void> {
  const { ownerId } = signInSettings(s.env);
  await s.oauthStore.upsertUser({
    ...u,
    role: 'member',
    promotedByOwnerId: undefined,
    sessionEpoch: (u.sessionEpoch ?? 1) + 1,
    mutationKind: 'demote_unapproved_owner',
    ...(ownerId ? { reconcilePinnedOwnerId: ownerId } : {}),
  });
}

/** Disables other accounts that hold the login of the owner, and ends their access. */
async function evictFromFounderLogin(s: SignIn, founder: GitHubProfile, users: HubUserRecord[]): Promise<void> {
  const { oauthStore, metaDb, now } = s;
  const login = founder.login.toLowerCase();
  for (const u of users) {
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

/**
 * Stores the user. The row is read again first: someone may have disabled, demoted or deleted this user while GitHub was
 * asked, and a sign-in must not undo that.
 */
async function saveUser(
  s: SignIn,
  profile: GitHubProfile,
  admission: Admission,
  existing: HubUserRecord | null,
): Promise<HubUserRecord> {
  const { oauthStore, now } = s;
  const { userId, login } = profile;
  const latest = await oauthStore.getUser(userId);
  const decide = (user: HubUserRecord | null) =>
    callCoreWasm<{ role: UserRole; promotedByOwnerId?: string; sessionEpoch: number; refusal?: SignInRefusal }>('complete_sign_in', {
      settings: settingsForRules(s.env),
      profile,
      user,
      existed: Boolean(existing),
    });
  const { refusal, ...decided } = decide(latest);
  if (refusal) throw refusedBy(refusal);
  const isFounder = admission.admittedVia === 'owner';
  const { ownerId } = signInSettings(s.env);
  const saved = await oauthStore.upsertUser({
    userId,
    githubId: profile.id,
    githubLogin: login,
    ...(profile.avatarUrl ? { avatarUrl: profile.avatarUrl } : {}),
    ...decided,
    disabled: false,
    ...admission,
    createdAt: latest?.createdAt ?? existing?.createdAt ?? now,
    lastLoginAt: now,
    mutationKind: isFounder ? 'founder_heal' : existing ? 'oauth_login_existing' : 'oauth_login_new',
    ...(ownerId ? { reconcilePinnedOwnerId: ownerId } : {}),
  });
  if (!isFounder && (saved.mutationAborted || saved.disabled)) throw refusedBy(decide({ ...saved, disabled: true }).refusal!);
  await mirrorUserToMetaD1(s.metaDb, saved);
  return { ...saved, sessionEpoch: saved.sessionEpoch ?? decided.sessionEpoch };
}
