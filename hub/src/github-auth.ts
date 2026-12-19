/**
 * GitHub accounts on the hub: the session tokens, the sealed GitHub tokens, and the repeated check that a stored user may
 * still use the hub. The rules are in Go (`internal/hubrules`). The sign-in itself is in `github-sign-in.ts`.
 */

import { base64ToBytes, bytesToBase64Url } from './bytes';
import { SignJWT, jwtVerify } from 'jose';
import { randomUrlToken, type HubUserRecord, type OAuthStore, type UserRole } from './oauth';
import { ensureD1ColumnsIfMissing } from './d1-schema';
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
const USERS_PROMOTED_BY_MIGRATION = USERS_LEGACY_COLUMN_MIGRATIONS.slice(0, 1);

const JWT_ISSUER = 'urn:edgefetch:hub';
const JWT_AUDIENCE = 'urn:edgefetch:admin';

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
  sealingSecrets: string[];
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

const migratedMetaDbSet = new WeakSet<object>();

export async function reconcileUpgradedFounderOwners(params: {
  store?: Pick<OAuthStore, 'enforcePinnedFounderOwners'>;
  env?: Pick<GitHubAuthEnv, 'GITHUB_OWNER_ID'>;
  metaDb?: D1Database;
}): Promise<void> {
  const pinnedOwnerId = signInSettings(params.env).ownerId;
  if (!pinnedOwnerId) return;
  await params.store?.enforcePinnedFounderOwners(pinnedOwnerId);
  if (params.metaDb) {
    const dbObj = params.metaDb as unknown as object;
    if (!migratedMetaDbSet.has(dbObj)) {
      await ensureD1ColumnsIfMissing({ db: params.metaDb, table: 'users', columns: USERS_PROMOTED_BY_MIGRATION });
      migratedMetaDbSet.add(dbObj);
    }
    await params.metaDb
      .prepare(
        `UPDATE users
            SET role = 'member',
                promoted_by_owner_id = NULL,
                session_epoch = COALESCE(session_epoch, 1) + 1
          WHERE user_id != 'owner'
            AND role = 'owner'
            AND COALESCE(github_id, '') != ?1
            AND COALESCE(promoted_by_owner_id, '') NOT IN (?1, 'owner')`,
      )
      .bind(pinnedOwnerId)
      .run()
      .catch(() => undefined);
  }
}

/** Keeps a copy of the user in D1. Best effort: the store of the hub decides who may do what. */
export async function mirrorUserToD1(metaDb: D1Database | undefined, user: HubUserRecord): Promise<void> {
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
  const expiresAt = now + ttlMs;
  const epoch = typeof params.epoch === 'number' && Number.isInteger(params.epoch) && params.epoch >= 1 ? params.epoch : 1;
  const jti = `jti_${randomUrlToken(18)}`;
  const csrf = randomUrlToken(24);
  const key = await deriveAdminJwtKey(params.secret);

  const token = await new SignJWT({
    csrf,
    role: params.role,
    ep: epoch,
    auth: params.authMethod ?? 'github',
    ...(params.githubLogin ? { login: params.githubLogin } : {}),
    ...(params.avatarUrl ? { avatar: params.avatarUrl } : {}),
  })
    .setProtectedHeader({ alg: 'HS256', typ: 'JWT' })
    .setSubject(params.userId)
    .setJti(jti)
    .setIssuer(JWT_ISSUER)
    .setAudience(JWT_AUDIENCE)
    .setIssuedAt(Math.floor(now / 1_000))
    .setExpirationTime(Math.floor(expiresAt / 1_000))
    .sign(key);

  return {
    token,
    jti,
    csrf,
    epoch,
    maxAgeSec: Math.floor(ttlMs / 1_000),
    expiresAt,
  };
}

export async function verifySessionJwt(
  token: string,
  secret: string | undefined,
  now = Date.now(),
): Promise<VerifiedSessionJwt | { ok: false }> {
  if (!secret || secret.length < 16 || !token) return { ok: false };
  const segs = token.split('.');
  if (segs.length !== 3) return { ok: false };
  try {
    const key = await deriveAdminJwtKey(secret);
    const { payload, protectedHeader } = await jwtVerify(token, key, {
      algorithms: ['HS256'],
      issuer: JWT_ISSUER,
      audience: JWT_AUDIENCE,
      currentDate: new Date(now),
    });
    if (protectedHeader.alg !== 'HS256') return { ok: false };
    const sub = typeof payload.sub === 'string' ? payload.sub.trim() : '';
    const jti = typeof payload.jti === 'string' ? payload.jti.trim() : '';
    const csrf = typeof payload.csrf === 'string' ? payload.csrf.trim() : '';
    const role: UserRole | null = payload.role === 'owner' ? 'owner' : payload.role === 'member' ? 'member' : null;
    const epoch = payload.ep ?? 1;
    if (typeof epoch !== 'number' || !Number.isInteger(epoch)) return { ok: false };
    const expSec = typeof payload.exp === 'number' ? payload.exp : 0;
    if (!sub || !jti || csrf.length < 16 || !role || !Number.isFinite(expSec) || expSec * 1_000 <= now) {
      return { ok: false };
    }
    const authMethod = payload.auth === 'owner_token' ? 'owner_token' : 'github';
    return {
      ok: true,
      userId: sub,
      role,
      authMethod,
      epoch: Math.max(epoch, 1),
      jti,
      csrf,
      ...(typeof payload.login === 'string' && payload.login ? { githubLogin: payload.login } : {}),
      ...(typeof payload.avatar === 'string' && payload.avatar ? { avatarUrl: payload.avatar } : {}),
      expiresAt: expSec * 1_000,
    };
  } catch {
    return { ok: false };
  }
}

export function resolveGitHubSafeFetch(env: Pick<GitHubAuthEnv, 'SAFE_PUBLIC_FETCH' | 'SAFE_FETCH'>): typeof fetch {
  return env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch;
}

async function deriveGhTokenAesKey(secret: string, salt: Uint8Array, userId: string): Promise<CryptoKey> {
  const enc = new TextEncoder();
  const baseKey = await crypto.subtle.importKey('raw', enc.encode(secret), 'HKDF', false, ['deriveKey']);
  return await crypto.subtle.deriveKey(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: salt as BufferSource,
      info: enc.encode(`edgefetch-gh-org-token-v1:${userId.length}:${userId}`),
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
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const aesKey = await deriveGhTokenAesKey(params.secret, salt, params.userId);
  const aad = new TextEncoder().encode(`gh-org-token:${params.userId.length}:${params.userId}`);
  const ct = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad, tagLength: 128 },
    aesKey,
    new TextEncoder().encode(params.accessToken),
  );
  return `ght1.${bytesToBase64Url(salt)}.${bytesToBase64Url(iv)}.${bytesToBase64Url(new Uint8Array(ct))}`;
}

export async function unsealGitHubUserAccessToken(params: {
  secrets: readonly string[];
  userId: string;
  ciphertext: string;
}): Promise<string | null> {
  const parts = params.ciphertext.split('.');
  if (parts.length !== 4 || parts[0] !== 'ght1') return null;
  let salt: Uint8Array;
  let iv: Uint8Array;
  let ct: Uint8Array;
  try {
    [salt, iv, ct] = [base64ToBytes(parts[1]!), base64ToBytes(parts[2]!), base64ToBytes(parts[3]!)];
  } catch {
    return null;
  }
  if (salt.byteLength !== 16 || iv.byteLength !== 12 || ct.byteLength < 17) return null;
  const aad = new TextEncoder().encode(`gh-org-token:${params.userId.length}:${params.userId}`);
  for (const secret of params.secrets) {
    try {
      const aesKey = await deriveGhTokenAesKey(secret, salt, params.userId);
      const plain = await crypto.subtle.decrypt(
        { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad, tagLength: 128 },
        aesKey,
        ct as BufferSource,
      );
      const tok = new TextDecoder('utf-8', { fatal: true }).decode(plain).trim();
      if (tok && !/[\r\n\0]/.test(tok)) return tok;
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
  const secrets = [...signInSettings(env).sealingSecrets, ...(signingSecret ? [signingSecret] : [])];
  const token = await unsealGitHubUserAccessToken({ secrets, userId: user.userId, ciphertext: user.encryptedGhToken ?? '' });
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
