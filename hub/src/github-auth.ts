/**
 * GitHub accounts on the hub: the session tokens, the sealed GitHub tokens, and the repeated check that a stored user may
 * still use the hub. The rules are in Go (`internal/hubrules`). The sign-in itself is in `github-sign-in.ts`.
 */

import { base64ToBytes, bytesToBase64Url } from './bytes';
import { SignJWT, jwtVerify } from 'jose';
import { randomUrlToken, type HubUserRecord, type OAuthStore, type UserRole } from './oauth';
import { ensureTable } from './d1-schema';
import { oauthLimits } from './oauth/rules';
import { USER_UPSERT_SQL, userValues } from './oauth/store/users';
import { callCoreWasm } from './wasm-bridge';

/** Columns added to `users` after the original schema; checked via PRAGMA so sign-ins emit no D1 error spans. */
export const USERS_LEGACY_COLUMN_MIGRATIONS: ReadonlyArray<{ column: string; alterSql: string }> = [
  { column: 'promoted_by_owner_id', alterSql: 'ALTER TABLE users ADD COLUMN promoted_by_owner_id TEXT' },
  { column: 'session_epoch', alterSql: 'ALTER TABLE users ADD COLUMN session_epoch INTEGER NOT NULL DEFAULT 1' },
  { column: 'disabled', alterSql: 'ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0' },
  { column: 'admitted_via', alterSql: 'ALTER TABLE users ADD COLUMN admitted_via TEXT' },
  { column: 'admitted_org', alterSql: 'ALTER TABLE users ADD COLUMN admitted_org TEXT' },
  { column: 'encrypted_gh_token', alterSql: 'ALTER TABLE users ADD COLUMN encrypted_gh_token TEXT' },
  { column: 'org_verified_at', alterSql: 'ALTER TABLE users ADD COLUMN org_verified_at INTEGER' },
];
/** Ensures the D1 `users` table and all legacy columns exist before reads or updates. */
export async function ensureUsersTable(metaDb: D1Database): Promise<void> {
  await ensureTable(metaDb, 'users', { create: CREATE_USERS_TABLE, columns: USERS_LEGACY_COLUMN_MIGRATIONS });
}

export interface GitHubAuthEnv {
  SESSION_SECRET?: string;
  CALLER_TOKEN?: string;
  GITHUB_CLIENT_ID?: string;
  GITHUB_CLIENT_SECRET?: string;
  GITHUB_ALLOWED_USERS?: string;
  GITHUB_OWNER_LOGIN?: string;
  GITHUB_OWNER_ID?: string;
  SIGNUP_MODE?: string;
  SAFE_PUBLIC_FETCH?: typeof fetch;
  SAFE_FETCH?: typeof fetch;
}

export interface VerifiedSessionJwt {
  ok: true;
  userId: string;
  role: UserRole;
  authMethod: 'github' | 'owner_token';
  epoch: number;
  jti: string;
  csrf: string;
  githubLogin?: string;
  avatarUrl?: string;
  expiresAt: number;
}

/** What the settings of the operator come down to. */
export interface SignInSettings {
  /** Signs sessions and OAuth tokens; empty if nothing configured is good enough. */
  signingSecret: string;
  /** Why there is no signing secret although SESSION_SECRET is set. */
  secretProblem?: string;
  gitHub: boolean;
  /** The GitHub ID of the owner, or empty. */
  ownerId: string;
  ownerIdProblem?: string;
  asksOrgs: boolean;
  clientId: string;
  gitHubStartRefusal?: { status: number; outcome: string; body: Record<string, string> } | null;
  gitHubCallbackRefusal?: { status: number; outcome: string; body: Record<string, string> } | null;
  oauthSecretRefusal?: OAuthRefusal | null;
}

/** The settings as the rules read them, without the bindings in the same object. */
export function settingsForRules(env?: GitHubAuthEnv) {
  return {
    SESSION_SECRET: env?.SESSION_SECRET,
    CALLER_TOKEN: env?.CALLER_TOKEN,
    GITHUB_CLIENT_ID: env?.GITHUB_CLIENT_ID,
    GITHUB_CLIENT_SECRET: env?.GITHUB_CLIENT_SECRET,
    GITHUB_ALLOWED_USERS: env?.GITHUB_ALLOWED_USERS,
    GITHUB_OWNER_LOGIN: env?.GITHUB_OWNER_LOGIN,
    GITHUB_OWNER_ID: env?.GITHUB_OWNER_ID,
    SIGNUP_MODE: env?.SIGNUP_MODE,
  };
}

let lastSettings: { key: string; value: SignInSettings } | undefined;

/** Kept for the next request: the settings of a running Worker do not change. */
export function signInSettings(env?: GitHubAuthEnv): SignInSettings {
  const settings = settingsForRules(env);
  const key = JSON.stringify(settings);
  if (lastSettings?.key !== key) lastSettings = { key, value: callCoreWasm<SignInSettings>('sign_in_settings', settings) };
  return lastSettings.value;
}

export function isGitHubAuthConfigured(env: GitHubAuthEnv): boolean {
  return signInSettings(env).gitHub;
}

export function resolveSessionSecret(env: GitHubAuthEnv): string | undefined {
  return signInSettings(env).signingSecret || undefined;
}

export async function reconcileUpgradedFounderOwners(params: {
  store?: Pick<OAuthStore, 'enforcePinnedFounderOwners'>;
  env?: Pick<GitHubAuthEnv, 'GITHUB_OWNER_ID'>;
  metaDb?: D1Database;
}): Promise<void> {
  const pinnedOwnerId = signInSettings(params.env).ownerId;
  if (!pinnedOwnerId) return;
  await params.store?.enforcePinnedFounderOwners(pinnedOwnerId);
  if (params.metaDb) {
    await ensureUsersTable(params.metaDb);
    await params.metaDb
      .prepare(
        `UPDATE users
            SET role = 'member',
                promoted_by_owner_id = NULL,
                session_epoch = COALESCE(session_epoch, 1) + 1
          WHERE user_id != 'owner'
            AND role = 'owner'
            AND COALESCE(github_id, '') != ?
            AND COALESCE(promoted_by_owner_id, '') NOT IN (?, 'owner')`,
      )
      .bind(pinnedOwnerId, pinnedOwnerId)
      .run()
      .catch((err) => {
        console.warn('github_owner_demote_d1_failed', err instanceof Error ? err.message : String(err));
      });
  }
}

const CREATE_USERS_TABLE = `CREATE TABLE IF NOT EXISTS users (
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
)`;

/** Keeps a copy of the user in D1. Best effort: the store of the hub decides who may do what. */
export async function mirrorUserToD1(metaDb: D1Database | undefined, user: HubUserRecord): Promise<void> {
  if (!metaDb) return;
  try {
    await ensureUsersTable(metaDb);
    await metaDb.prepare(USER_UPSERT_SQL).bind(...userValues(user)).run();
  } catch {
    // The sign-in or the change is already stored.
  }
}

const hkdfKeyCache = new Map<string, Uint8Array>();

async function deriveAdminJwtKey(secret: string): Promise<Uint8Array> {
  const cached = hkdfKeyCache.get(secret);
  if (cached) return cached;
  const enc = new TextEncoder();
  const baseKey = await crypto.subtle.importKey('raw', enc.encode(secret), 'HKDF', false, ['deriveBits']);
  const bits = await crypto.subtle.deriveBits(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: enc.encode('edgefetch-v2.7-session-salt'),
      info: enc.encode('edgefetch-admin-jwt-hs256-v1'),
    },
    baseKey,
    256,
  );
  const derived = new Uint8Array(bits);
  if (hkdfKeyCache.size >= 32) {
    const oldest = hkdfKeyCache.keys().next().value;
    if (oldest !== undefined) hkdfKeyCache.delete(oldest);
  }
  hkdfKeyCache.set(secret, derived);
  return derived;
}

export async function mintSessionJwt(params: {
  secret: string;
  userId: string;
  role: UserRole;
  epoch?: number;
  authMethod?: 'github' | 'owner_token';
  githubLogin?: string;
  avatarUrl?: string;
  now?: number;
  ttlMs?: number;
}): Promise<{ token: string; jti: string; csrf: string; epoch: number; maxAgeSec: number; expiresAt: number }> {
  const now = params.now ?? Date.now();
  const ttlMs = params.ttlMs ?? oauthLimits().sessionTtlMs;
  const plan = callCoreWasm<{
    issuer: string;
    audience: string;
    subject: string;
    jti: string;
    csrf: string;
    epoch: number;
    iatSec: number;
    expSec: number;
    maxAgeSec: number;
    expiresAt: number;
    claims: Record<string, unknown>;
  }>('prepare_session_token', {
    kind: 'jwt',
    userId: params.userId,
    role: params.role,
    ...(params.epoch !== undefined ? { epoch: params.epoch } : {}),
    ...(params.authMethod ? { authMethod: params.authMethod } : {}),
    ...(params.githubLogin ? { githubLogin: params.githubLogin } : {}),
    ...(params.avatarUrl ? { avatarUrl: params.avatarUrl } : {}),
    csrf: randomUrlToken(24),
    randomJti: randomUrlToken(18),
    now,
    ttlMs,
  });
  const key = await deriveAdminJwtKey(params.secret);

  const token = await new SignJWT(plan.claims)
    .setProtectedHeader({ alg: 'HS256', typ: 'JWT' })
    .setSubject(plan.subject)
    .setJti(plan.jti)
    .setIssuer(plan.issuer)
    .setAudience(plan.audience)
    .setIssuedAt(plan.iatSec)
    .setExpirationTime(plan.expSec)
    .sign(key);

  return {
    token,
    jti: plan.jti,
    csrf: plan.csrf,
    epoch: plan.epoch,
    maxAgeSec: plan.maxAgeSec,
    expiresAt: plan.expiresAt,
  };
}

export async function verifySessionJwt(
  token: string,
  secret: string | undefined,
  now = Date.now(),
  preParsed?: { principal: VerifiedSessionJwt; issuer: string; audience: string },
): Promise<VerifiedSessionJwt | { ok: false }> {
  if (!secret || !token) return { ok: false };
  let parsed = preParsed;
  if (!parsed) {
    const res = callCoreWasm<{
      kind: 'invalid' | 'v1_hmac' | 'jwt';
      issuer?: string;
      audience?: string;
      principal?: VerifiedSessionJwt;
    }>('read_cookie', {
      token,
      adminSession: true,
      now,
      secretLen: secret.length,
    });
    if (res.kind !== 'jwt' || !res.principal || !res.issuer || !res.audience) return { ok: false };
    parsed = { principal: res.principal, issuer: res.issuer, audience: res.audience };
  }
  try {
    const key = await deriveAdminJwtKey(secret);
    await jwtVerify(token, key, {
      algorithms: ['HS256'],
      issuer: parsed.issuer,
      audience: parsed.audience,
      currentDate: new Date(now),
    });
    return parsed.principal;
  } catch {
    return { ok: false };
  }
}

export function resolveGitHubSafeFetch(env: Pick<GitHubAuthEnv, 'SAFE_PUBLIC_FETCH' | 'SAFE_FETCH'>): typeof fetch {
  return env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch;
}

async function deriveGhTokenAesKey(secret: string, salt: Uint8Array, hkdfInfo: string): Promise<CryptoKey> {
  const enc = new TextEncoder();
  const baseKey = await crypto.subtle.importKey('raw', enc.encode(secret), 'HKDF', false, ['deriveKey']);
  return await crypto.subtle.deriveKey(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: salt as BufferSource,
      info: enc.encode(hkdfInfo),
    },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}

export async function sealGitHubUserAccessToken(params: {
  secret: string;
  userId: string;
  accessToken: string;
}): Promise<string> {
  const plan = callCoreWasm<{ ok: boolean; prefix?: string; hkdfInfo?: string; aad?: string }>('github_token_envelope', {
    mode: 'seal',
    secret: params.secret,
    userId: params.userId,
  });
  if (!plan.ok || !plan.prefix || !plan.hkdfInfo || !plan.aad) {
    throw new Error('Invalid GitHub token sealing parameters');
  }
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const aesKey = await deriveGhTokenAesKey(params.secret, salt, plan.hkdfInfo);
  const aad = new TextEncoder().encode(plan.aad);
  const ct = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad, tagLength: 128 },
    aesKey,
    new TextEncoder().encode(params.accessToken),
  );
  return `${plan.prefix}${bytesToBase64Url(salt)}.${bytesToBase64Url(iv)}.${bytesToBase64Url(new Uint8Array(ct))}`;
}

async function unsealGitHubUserAccessToken(params: {
  env?: GitHubAuthEnv;
  signingSecret?: string;
  userId: string;
  ciphertext: string;
}): Promise<string | null> {
  const plan = callCoreWasm<{
    ok: boolean;
    saltB64?: string;
    ivB64?: string;
    ctB64?: string;
    hkdfInfo?: string;
    aad?: string;
    secrets?: string[];
  }>('github_token_envelope', {
    mode: 'unseal',
    settings: settingsForRules(params.env),
    signingSecret: params.signingSecret ?? '',
    userId: params.userId,
    ciphertext: params.ciphertext,
  });
  if (!plan.ok || !plan.saltB64 || !plan.ivB64 || !plan.ctB64 || !plan.hkdfInfo || !plan.aad) return null;
  const [salt, iv, ct] = [base64ToBytes(plan.saltB64), base64ToBytes(plan.ivB64), base64ToBytes(plan.ctB64)];
  const aad = new TextEncoder().encode(plan.aad);
  for (const secret of plan.secrets ?? []) {
    try {
      const aesKey = await deriveGhTokenAesKey(secret, salt, plan.hkdfInfo);
      const plain = await crypto.subtle.decrypt(
        { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad, tagLength: 128 },
        aesKey,
        ct as BufferSource,
      );
      const decoded = new TextDecoder('utf-8', { fatal: true }).decode(plain);
      const verified = callCoreWasm<{ ok: boolean; token?: string }>('github_token_envelope', {
        mode: 'verify',
        plaintext: decoded,
      });
      if (verified.ok && verified.token) return verified.token;
    } catch {
      // try next candidate secret
    }
  }
  return null;
}

/** A refusal of the OAuth token endpoint, as the rules word it. */
export interface OAuthRefusal {
  status: number;
  outcome: string;
  code: string;
  description?: string;
}

interface UserCheck {
  status: 'ok' | 'refused' | 'ask_github' | 'unavailable';
  role?: UserRole;
  reason?: string;
  endAdmission?: boolean;
  org?: string;
  refusal?: OAuthRefusal;
}

export type LiveUser =
  | { status: 'ok'; user: HubUserRecord; role: UserRole }
  /** `unavailable`: GitHub did not answer. The request is refused, but nothing may be revoked. */
  | { status: 'refused' | 'unavailable'; reason: string; refusal: OAuthRefusal };

/**
 * Checks a stored user against the present settings, and asks GitHub if an organization let the user in and the last
 * check is too old. Who is no longer a member loses the admission for good.
 */
export async function checkLiveUser(params: {
  store: OAuthStore;
  env?: GitHubAuthEnv;
  userId: string;
  /** The row, if it was read already. */
  user?: HubUserRecord | null;
  /** The epoch in a session cookie. An OAuth token has none. */
  sessionEpoch?: number;
  /** Ask GitHub even if the last check is recent. */
  always?: boolean;
  signingSecret?: string;
  now: number;
}): Promise<LiveUser> {
  const { store, env, userId, now } = params;
  let user = params.user;
  if (user === undefined) {
    await reconcileUpgradedFounderOwners({ store, env });
    user = await store.getUser(userId);
  }
  const settings = settingsForRules(env);
  const { sessionEpoch, always } = params;
  let check = callCoreWasm<UserCheck>('check_user', { settings, user, sessionEpoch, always, now });
  if (check.status === 'ask_github' && user) {
    const reply = await askForOrgs(user, env, params.signingSecret);
    check = callCoreWasm<UserCheck>('check_user_orgs', { settings, check, ...reply, earlier: user.admittedOrg });
    if (check.status === 'ok') {
      const saved = await store.upsertUser({
        ...user,
        admittedOrg: check.org,
        orgVerifiedAt: now,
        mutationKind: 'org_reverify',
        expectedSessionEpoch: user.sessionEpoch,
        expectedRole: user.role,
      });
      // Somebody disabled or demoted the user while GitHub was asked.
      if (saved.mutationAborted) check = callCoreWasm<UserCheck>('check_user', { settings, user: null });
    }
  }
  if (check.endAdmission && user) {
    await store.upsertUser({ ...user, mutationKind: 'org_revoke', expectedSessionEpoch: user.sessionEpoch });
  }
  if (check.status === 'ok' && user) return { status: 'ok', user, role: check.role! };
  return { status: check.status === 'unavailable' ? 'unavailable' : 'refused', reason: check.reason ?? '', refusal: check.refusal! };
}

/** The reply of GitHub about the organizations of the user. Status 0: no reply. 401: the stored token is of no use. */
async function askForOrgs(user: HubUserRecord, env?: GitHubAuthEnv, signingSecret?: string): Promise<{ status: number; body: string }> {
  const token = await unsealGitHubUserAccessToken({ env, signingSecret, userId: user.userId, ciphertext: user.encryptedGhToken ?? '' });
  if (!token) return { status: 401, body: '' };
  try {
    const reply = await resolveGitHubSafeFetch(env ?? {})('https://api.github.com/user/orgs?per_page=100', {
      method: 'GET',
      headers: {
        authorization: `Bearer ${token}`,
        accept: 'application/vnd.github+json',
        'user-agent': 'EdgeFetch-Hub',
        'x-github-api-version': '2022-11-28',
      },
      redirect: 'manual',
      signal: AbortSignal.timeout(10_000),
    });
    if (reply.status === 200) return { status: 200, body: await reply.text() };
    await reply.body?.cancel().catch(() => undefined);
    return { status: reply.status, body: '' };
  } catch {
    return { status: 0, body: '' };
  }
}
