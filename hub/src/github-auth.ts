/**
 * GitHub accounts on the hub: the settings that say who may sign in, the session tokens, and the repeated check that a
 * person is still in the organization that let them in. The sign-in itself is in `github-sign-in.ts`.
 */

import { SignJWT, jwtVerify } from 'jose';
import { MIN_TOKEN_LENGTH } from './auth';
import { randomUrlToken, type HubUserRecord, type OAuthStore, type UserRole } from './oauth';
import { ensureD1ColumnsIfMissing } from './d1-schema';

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
export const USERS_PROMOTED_BY_MIGRATION = USERS_LEGACY_COLUMN_MIGRATIONS.slice(0, 1);

export const GITHUB_ORG_REVERIFY_TTL_MS = 5 * 60_000; // Re-verify @org membership when > 5m stale (and on every refresh)
const ADMIN_JWT_TTL_MS = 8 * 60 * 60_000; // 8h browser session
const JWT_ISSUER = 'urn:edgefetch:hub';
const JWT_AUDIENCE = 'urn:edgefetch:admin';

export const GITHUB_LOGIN_RE = /^[a-z0-9](?:[a-z0-9-]{0,38})$/i;
const GITHUB_NUMERIC_ID_RE = /^[1-9][0-9]{0,19}$/;

export type SignupMode = 'invite_only' | 'allowlist' | 'open' | 'bootstrap_first';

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

export function isGitHubAuthConfigured(env: Pick<GitHubAuthEnv, 'GITHUB_CLIENT_ID' | 'GITHUB_CLIENT_SECRET'>): boolean {
  const id = (env.GITHUB_CLIENT_ID ?? '').trim();
  const secret = (env.GITHUB_CLIENT_SECRET ?? '').trim();
  return id.length > 0 && secret.length >= 16;
}

/**
 * Resolves the canonical Hub session/HMAC signing secret:
 *  - If `SESSION_SECRET` is configured, it MUST be `>= MIN_TOKEN_LENGTH` (fails closed as `undefined` if too short — never silently falling back to `CALLER_TOKEN`!).
 *  - When `SESSION_SECRET` is omitted and GitHub OAuth is configured, mixes `GITHUB_CLIENT_SECRET` with `CALLER_TOKEN` so `CALLER_TOKEN` alone cannot forge GitHub user JWTs.
 */
export function resolveSessionSecret(env: Pick<GitHubAuthEnv, 'SESSION_SECRET' | 'CALLER_TOKEN' | 'GITHUB_CLIENT_ID' | 'GITHUB_CLIENT_SECRET'>): string | undefined {
  const rawSessionSec = env.SESSION_SECRET;
  if (typeof rawSessionSec === 'string' && rawSessionSec.trim().length > 0) {
    const sessionSec = rawSessionSec.trim();
    return sessionSec.length >= MIN_TOKEN_LENGTH ? sessionSec : undefined;
  }
  const callerTok = (env.CALLER_TOKEN ?? '').trim();
  if (isGitHubAuthConfigured(env)) {
    const ghSecret = (env.GITHUB_CLIENT_SECRET ?? '').trim();
    return callerTok.length >= MIN_TOKEN_LENGTH ? `gh-sess:${callerTok}:${ghSecret}` : ghSecret;
  }
  if (callerTok.length >= MIN_TOKEN_LENGTH) return callerTok;
  return undefined;
}

export function normalizeSignupMode(raw?: string): SignupMode {
  const clean = (raw ?? '').trim().toLowerCase();
  if (clean === 'open') return 'open';
  if (clean === 'allowlist') return 'allowlist';
  if (clean === 'bootstrap_first') return 'bootstrap_first';
  return 'invite_only';
}

export function parseGitHubAllowlist(raw?: string): { users: Set<string>; userIds: Set<string>; orgs: Set<string> } {
  const users = new Set<string>();
  const userIds = new Set<string>();
  const orgs = new Set<string>();
  if (!raw || !raw.trim()) return { users, userIds, orgs };
  for (const part of raw.split(/[\s,]+/)) {
    const trimmed = part.trim().toLowerCase();
    if (!trimmed) continue;
    if (trimmed.startsWith('@')) {
      const org = trimmed.slice(1);
      if (GITHUB_LOGIN_RE.test(org)) orgs.add(org);
    } else if (trimmed.startsWith('id:')) {
      const idVal = trimmed.slice(3);
      if (GITHUB_NUMERIC_ID_RE.test(idVal)) userIds.add(idVal);
    } else if (trimmed.startsWith('login:')) {
      const loginVal = trimmed.slice(6);
      if (GITHUB_LOGIN_RE.test(loginVal)) users.add(loginVal);
    } else if (/^[0-9]+$/.test(trimmed)) {
      // Bare all-digit entries are ambiguous between numeric GitHub IDs and all-digit logins; require `id:` or `login:`.
      continue;
    } else if (GITHUB_LOGIN_RE.test(trimmed) && /[a-z-]/.test(trimmed)) {
      users.add(trimmed);
    }
  }
  return { users, userIds, orgs };
}

export function isGitHubOwnerConfigMissingRequiredId(
  env: Pick<GitHubAuthEnv, 'GITHUB_OWNER_ID' | 'GITHUB_OWNER_LOGIN' | 'SIGNUP_MODE'>,
): boolean {
  const rawOwnerId = (env.GITHUB_OWNER_ID ?? '').trim();
  if (rawOwnerId) {
    return !GITHUB_NUMERIC_ID_RE.test(rawOwnerId);
  }
  const ownerLogin = (env.GITHUB_OWNER_LOGIN ?? '').trim();
  const mode = normalizeSignupMode(env.SIGNUP_MODE);
  return Boolean(ownerLogin) || mode === 'bootstrap_first';
}

export function resolvePinnedGitHubOwnerId(env?: Pick<GitHubAuthEnv, 'GITHUB_OWNER_ID'>): string | null {
  const raw = (env?.GITHUB_OWNER_ID ?? '').trim();
  return GITHUB_NUMERIC_ID_RE.test(raw) ? raw : null;
}

export function isPinnedGitHubFounder(
  user: Pick<HubUserRecord, 'userId' | 'githubId'>,
  env?: Pick<GitHubAuthEnv, 'GITHUB_OWNER_ID'>,
): boolean {
  if (user.userId === 'owner') return true;
  const pinnedOwnerId = resolvePinnedGitHubOwnerId(env);
  if (!pinnedOwnerId) return false;
  return String(user.githubId ?? '') === pinnedOwnerId && user.userId === `gh_${pinnedOwnerId}`;
}

const migratedMetaDbSet = new WeakSet<object>();

export async function reconcileUpgradedFounderOwners(params: {
  store?: Pick<OAuthStore, 'enforcePinnedFounderOwners'>;
  env?: Pick<GitHubAuthEnv, 'GITHUB_OWNER_ID'>;
  metaDb?: D1Database;
}): Promise<void> {
  const pinnedOwnerId = resolvePinnedGitHubOwnerId(params.env);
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

export function isGitHubUserDeAllowlisted(user: HubUserRecord, env?: GitHubAuthEnv): boolean {
  if (!env || !isGitHubAuthConfigured(env)) return false;
  if (isPinnedGitHubFounder(user, env)) return false;
  const mode = normalizeSignupMode(env.SIGNUP_MODE);
  if (mode === 'open') return false;
  const allowlist = parseGitHubAllowlist(env.GITHUB_ALLOWED_USERS);
  const directMatch = Boolean(
    (user.githubId && allowlist.userIds.has(String(user.githubId))) ||
      (user.githubLogin && allowlist.users.has(user.githubLogin.toLowerCase())),
  );
  if (directMatch) return false;
  if (user.admittedVia === 'org' && user.admittedOrg) {
    return !allowlist.orgs.has(user.admittedOrg.toLowerCase());
  }
  return true;
}

export function sanitizeRelativeReturnTo(raw: string | null | undefined): string {
  if (typeof raw !== 'string') return '/admin';
  const trimmed = raw.trim();
  if (!trimmed || !trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/\\')) {
    return '/admin';
  }
  if (/[\r\n\0]/.test(trimmed)) return '/admin';
  const qIdx = trimmed.indexOf('?');
  const pathPart = qIdx >= 0 ? trimmed.slice(0, qIdx) : trimmed;
  if (pathPart === '/admin') {
    // Strip arbitrary query parameters (`/admin?next=...`) to prevent post-login open-redirect gadget chains.
    return '/admin';
  }
  if (pathPart === '/oauth/authorize') {
    return trimmed.slice(0, 1_024);
  }
  return '/admin';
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
  const ttlMs = params.ttlMs ?? ADMIN_JWT_TTL_MS;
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
    const epoch = typeof payload.ep === 'number' && Number.isInteger(payload.ep) && payload.ep >= 1 ? payload.ep : 1;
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
      epoch,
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

export function base64UrlBytes(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]!);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export function resolveGitHubSafeFetch(env: Pick<GitHubAuthEnv, 'SAFE_PUBLIC_FETCH' | 'SAFE_FETCH'>): typeof fetch {
  return env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch;
}

function base64UrlDecodeBytes(raw: string): Uint8Array | null {
  if (!raw || !/^[A-Za-z0-9_-]+$/.test(raw)) return null;
  try {
    const padded = raw.replace(/-/g, '+').replace(/_/g, '/');
    const bin = atob(padded + '='.repeat((4 - (padded.length % 4)) % 4));
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  } catch {
    return null;
  }
}

function resolveGhTokenSecrets(env?: GitHubAuthEnv, sessionSecret?: string): string[] {
  const candidates: string[] = [];
  const add = (val?: string) => {
    const trimmed = (val ?? '').trim();
    if (trimmed.length >= 16 && !candidates.includes(trimmed)) {
      candidates.push(trimmed);
    }
  };
  if (env) {
    add(resolveSessionSecret(env));
    add(env.SESSION_SECRET);
    add(env.CALLER_TOKEN);
    add(env.GITHUB_CLIENT_SECRET);
  }
  add(sessionSecret);
  return candidates;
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
  return `ght1.${base64UrlBytes(salt)}.${base64UrlBytes(iv)}.${base64UrlBytes(new Uint8Array(ct))}`;
}

export async function unsealGitHubUserAccessToken(params: {
  secrets: readonly string[];
  userId: string;
  ciphertext: string;
}): Promise<string | null> {
  const parts = params.ciphertext.split('.');
  if (parts.length !== 4 || parts[0] !== 'ght1') return null;
  const salt = base64UrlDecodeBytes(parts[1]!);
  const iv = base64UrlDecodeBytes(parts[2]!);
  const ct = base64UrlDecodeBytes(parts[3]!);
  if (!salt || salt.byteLength !== 16 || !iv || iv.byteLength !== 12 || !ct || ct.byteLength < 17) return null;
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

/**
 * Re-verifies active GitHub `@org` membership against `https://api.github.com/user/orgs?per_page=100`
 * for users admitted via `@org` (called unconditionally on OAuth refresh rotation and when `orgVerifiedAt` is > 5m stale).
 */
export async function reverifyGitHubOrgAdmission(params: {
  user: HubUserRecord;
  env?: GitHubAuthEnv;
  fetchFn?: typeof fetch;
  sessionSecret?: string;
  store?: Pick<OAuthStore, 'upsertUser' | 'getUser'>;
  now?: number;
}): Promise<{ ok: boolean; matchedOrg?: string; reason?: string }> {
  const { user, env, store, now = Date.now() } = params;
  if (isPinnedGitHubFounder(user, env)) return { ok: true };
  if (!env || !isGitHubAuthConfigured(env)) return { ok: true };
  if (normalizeSignupMode(env.SIGNUP_MODE) === 'open') return { ok: true };

  const allowlist = parseGitHubAllowlist(env.GITHUB_ALLOWED_USERS);
  const directMatch = Boolean(
    (user.githubId && allowlist.userIds.has(String(user.githubId))) ||
      (user.githubLogin && allowlist.users.has(user.githubLogin.toLowerCase())),
  );
  if (directMatch) return { ok: true };

  if (user.admittedVia !== 'org') {
    return { ok: false, reason: 'not_org_admitted' };
  }

  const initialEpoch = user.sessionEpoch ?? 1;
  const initialRole = user.role;

  const revokeOrgAdmission = async (reason: string): Promise<{ ok: false; reason: string }> => {
    if (store) {
      const live = await store.getUser(user.userId);
      if (!live || live.disabled || (live.sessionEpoch ?? 1) !== initialEpoch) {
        return { ok: false, reason };
      }
    }
    await store?.upsertUser({
      ...user,
      sessionEpoch: initialEpoch + 1,
      admittedVia: undefined,
      admittedOrg: undefined,
      encryptedGhToken: undefined,
      orgVerifiedAt: undefined,
      mutationKind: 'org_revoke',
      expectedSessionEpoch: initialEpoch,
    });
    return { ok: false, reason };
  };

  if (allowlist.orgs.size === 0 || (user.admittedOrg && !allowlist.orgs.has(user.admittedOrg.toLowerCase()))) {
    return await revokeOrgAdmission('org_removed_from_allowlist');
  }

  const secrets = resolveGhTokenSecrets(env, params.sessionSecret);
  if (!user.encryptedGhToken || secrets.length === 0) {
    return await revokeOrgAdmission('missing_sealed_gh_token');
  }

  const ghAccessToken = await unsealGitHubUserAccessToken({
    secrets,
    userId: user.userId,
    ciphertext: user.encryptedGhToken,
  });
  if (!ghAccessToken) {
    return await revokeOrgAdmission('unreadable_sealed_gh_token');
  }

  const fetchFn = params.fetchFn ?? resolveGitHubSafeFetch(env);
  try {
    const orgsRes = await fetchFn('https://api.github.com/user/orgs?per_page=100', {
      method: 'GET',
      headers: {
        authorization: `Bearer ${ghAccessToken}`,
        accept: 'application/vnd.github+json',
        'user-agent': 'EdgeFetch-Hub/2.7',
        'x-github-api-version': '2022-11-28',
      },
      redirect: 'manual',
      signal: AbortSignal.timeout(10_000),
    });
    if (orgsRes.status !== 200) {
      await orgsRes.body?.cancel().catch(() => undefined);
      return await revokeOrgAdmission(`github_orgs_http_${orgsRes.status}`);
    }
    const orgsText = await orgsRes.text();
    if (orgsText.length > 262_144) {
      return await revokeOrgAdmission('github_orgs_payload_too_large');
    }
    const orgsList = JSON.parse(orgsText) as Array<{ login?: unknown }>;
    let matchedOrg: string | undefined;
    if (Array.isArray(orgsList)) {
      // Prefer keeping previously matched org if still active, otherwise any active allowed org
      const activeOrgs = new Set<string>();
      for (const o of orgsList) {
        if (typeof o?.login === 'string') {
          activeOrgs.add(o.login.trim().toLowerCase());
        }
      }
      if (user.admittedOrg && activeOrgs.has(user.admittedOrg.toLowerCase()) && allowlist.orgs.has(user.admittedOrg.toLowerCase())) {
        matchedOrg = user.admittedOrg.toLowerCase();
      } else {
        for (const allowedOrg of allowlist.orgs) {
          if (activeOrgs.has(allowedOrg)) {
            matchedOrg = allowedOrg;
            break;
          }
        }
      }
    }
    if (!matchedOrg) {
      return await revokeOrgAdmission('org_membership_revoked');
    }

    if (store) {
      const live = await store.getUser(user.userId);
      if (!live || live.disabled || live.role !== initialRole || (live.sessionEpoch ?? 1) !== initialEpoch) {
        return { ok: false, reason: 'user_state_changed' };
      }
    }
    if (store?.upsertUser) {
      const updated = await store.upsertUser({
        ...user,
        admittedVia: 'org',
        admittedOrg: matchedOrg,
        orgVerifiedAt: now,
        mutationKind: 'org_reverify',
        expectedSessionEpoch: initialEpoch,
        expectedRole: initialRole,
      });
      if (
        !updated ||
        updated.mutationAborted ||
        updated.disabled ||
        updated.role !== initialRole ||
        (updated.sessionEpoch ?? 1) !== initialEpoch
      ) {
        return { ok: false, reason: 'user_state_changed' };
      }
    }
    return { ok: true, matchedOrg };
  } catch {
    return await revokeOrgAdmission('github_orgs_fetch_failed');
  }
}
