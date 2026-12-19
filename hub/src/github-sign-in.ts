/**
 * Sign-in with GitHub: `/admin/auth/github` sends the browser to GitHub, and `/admin/auth/github/callback` takes it back.
 *
 * The state and the PKCE verifier travel in one signed cookie that works once. Only GITHUB_OWNER_ID makes someone the
 * owner. Everyone else needs GITHUB_ALLOWED_USERS (a login, an ID or an `@org`) or SIGNUP_MODE=open. Codes and tokens
 * never reach a log or a trace.
 */

import { sha256Base64Url } from './bytes';
import * as oauth from 'oauth4webapi';
import {
  type GitHubAuthEnv,
  mintSessionJwt,
  mirrorUserToD1,
  reconcileUpgradedFounderOwners,
  resolveGitHubSafeFetch,
  sealGitHubUserAccessToken,
  settingsForRules,
  signInSettings,
} from './github-auth';
import {
  formatCookie,
  randomUrlToken,
  resolveAdminCookieAttrs,
  type HubUserRecord,
  type OAuthStore,
  type UserAdmissionMethod,
  type UserRole,
} from './oauth';
import type { UserMutationKind } from './oauth/types';
import { signInErrorPage } from './pages';
import type { HubEventInput } from './activity-log';
import { seal, unseal } from './oauth/encoding';
import { askOnce, cookieName, type EventSink, oauthLimits, readHostCookie, writeAudit } from './oauth/rules';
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

const stateKey = (secret: string) => `gh-oauth-state:${secret}`;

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

  const sealedCookie = await seal(stateKey(signingSecret), {
    state,
    nonce,
    codeVerifier,
    returnTo,
    exp: now + GITHUB_STATE_TTL_MS,
  } satisfies SealedGitHubState);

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
  onEvent?: EventSink;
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

/** A refusal as the rules word it, with an entry for the activity log if it has one. */
interface SignInRefusal {
  status: number;
  outcome: string;
  title: string;
  message: string;
  log?: HubEventInput;
}

interface SignInCheck {
  admittedVia?: UserAdmissionMethod;
  refusal?: SignInRefusal;
  askOrgs?: boolean;
  /** Stored owners whom nothing in the settings allows now. */
  demote?: string[];
}

/** Ends a sign-in with a page for the person. */
class SignInRefused extends Error {
  constructor(
    readonly refusal: SignInRefusal,
    readonly retryAfterSec = 0,
    /** Counts towards the limit of failed attempts. */
    readonly countsAsFailure = false,
  ) {
    super(refusal.message);
  }
}

/** Ends a sign-in before GitHub said who the person is. */
function endedBy(outcome: string, retryAfterSec = 0): SignInRefused {
  const { refusal } = askOnce<{ refusal: SignInRefusal }>('refusal', { where: 'callback', outcome, retryAfterSec });
  return new SignInRefused(refusal, retryAfterSec, outcome !== 'owner_id_required' && outcome !== 'rate_limited');
}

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
    const { refusal, retryAfterSec } = err;
    if (err.countsAsFailure) {
      const { attemptWindowMs, maxFailedCallbacks } = oauthLimits();
      await oauthStore.recordAuthFailure(attemptsKey, now, attemptWindowMs, maxFailedCallbacks);
    }
    const headers = new Headers(GITHUB_HTML_HEADERS);
    if (retryAfterSec) headers.set('retry-after', String(retryAfterSec));
    headers.append('set-cookie', clearState);
    const page = signInErrorPage({ serviceName, title: refusal.title, message: refusal.message });
    return { outcome: refusal.outcome, response: new Response(page, { status: refusal.status, headers }) };
  }
}

async function signIn(s: SignIn): Promise<{ user: HubUserRecord; token: string; maxAgeSec: number; returnTo: string }> {
  const { env, oauthStore, metaDb, now } = s;
  if (signInSettings(env).ownerIdProblem) throw endedBy('owner_id_required');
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
  await writeAudit(s.onEvent, 'github_login_ok', { userId, githubLogin: profile.login, role });
  return { user, token, maxAgeSec, returnTo: safeReturnTo(sealed.returnTo) };
}

/** Checks that this browser started the sign-in, not long ago, and that its state was not used before. */
async function checkState(s: SignIn): Promise<{ sealed: SealedGitHubState; callback: URLSearchParams }> {
  const { request, url, env, oauthStore, now } = s;
  const lock = await oauthStore.checkAuthLockout(s.attemptsKey, now, oauthLimits().maxFailedCallbacks);
  if (!lock.allowed) throw endedBy('rate_limited', lock.retryAfterSec);

  const { secure } = cookieName(GITHUB_STATE_COOKIE, url, s.publicOrigin);
  const cookie = readHostCookie(request.headers.get('cookie'), GITHUB_STATE_COOKIE, secure);
  if (!cookie) throw endedBy('missing_state_cookie');
  const sealed = await unseal<SealedGitHubState>(stateKey(s.signingSecret), cookie, now);
  if (!sealed) throw endedBy('invalid_state_cookie');

  let callback: URLSearchParams;
  try {
    callback = oauth.validateAuthResponse(GITHUB_AS, { client_id: env.GITHUB_CLIENT_ID!.trim() }, url, sealed.state);
  } catch (err) {
    throw endedBy(err instanceof oauth.AuthorizationResponseError ? 'oauth_denied' : 'state_mismatch');
  }

  // Used up before the code is exchanged, so that a second request with the same cookie cannot get that far.
  const usedKey = `revoked_admin:gh_state:${await sha256Base64Url(`${sealed.state}:${sealed.nonce}`)}`;
  if (!(await oauthStore.checkAuthLockout(usedKey, now, 1)).allowed) throw endedBy('replayed_state_cookie');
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
    throw endedBy('token_exchange_failed');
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
  if (refusal) throw new SignInRefused(refusal);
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
    if (check.demote?.includes(u.userId)) await s.oauthStore.upsertUser({ ...u, mutationKind: 'demote_unapproved_owner' });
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
    if (refusal.log) await s.onEvent?.(refusal.log);
    throw new SignInRefused(refusal);
  }
  return { admittedVia };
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
    callCoreWasm<{ kind: UserMutationKind; refusal?: SignInRefusal }>('complete_sign_in', {
      settings: settingsForRules(s.env),
      profile,
      user,
      existed: Boolean(existing),
    });
  const { kind, refusal } = decide(latest);
  if (refusal) throw new SignInRefused(refusal);
  const { ownerId } = signInSettings(s.env);
  const saved = await oauthStore.upsertUser({
    userId,
    githubId: profile.id,
    githubLogin: login,
    ...(profile.avatarUrl ? { avatarUrl: profile.avatarUrl } : {}),
    role: 'member',
    ...admission,
    createdAt: now,
    lastLoginAt: now,
    mutationKind: kind,
    ...(ownerId ? { reconcilePinnedOwnerId: ownerId } : {}),
  });
  if (saved.mutationAborted || saved.disabled) throw new SignInRefused(decide({ ...saved, disabled: true }).refusal!);
  if (kind === 'founder_heal') await evictFromD1(s, profile);
  await mirrorUserToD1(s.metaDb, saved);
  return saved;
}

/** The store evicts whoever holds the login or the ID of the founder. This does the same in the copy in D1. */
async function evictFromD1(s: SignIn, founder: GitHubProfile): Promise<void> {
  await s.metaDb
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
        WHERE user_id != ?2 AND (LOWER(github_login) = LOWER(?3) OR github_id = ?1)`,
    )
    .bind(founder.id, founder.userId, founder.login)
    .run()
    .catch(() => undefined);
}
