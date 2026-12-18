/** The `/admin` browser session: its cookie, its signature, and the live checks against revocations and the user row. */
import { MIN_TOKEN_LENGTH, sameBytes } from '../auth';
import {
  GITHUB_ORG_REVERIFY_TTL_MS,
  type GitHubAuthEnv,
  isGitHubAuthConfigured,
  isGitHubUserDeAllowlisted,
  isPinnedGitHubFounder,
  reconcileUpgradedFounderOwners,
  reverifyGitHubOrgAdmission,
  verifySessionJwt,
} from '../github-auth';
import { hmacSha256Base64Url, randomUrlToken, readCookie, sha256Base64Url } from './encoding';
import { ADMIN_SESSION_TTL_MS } from './limits';
import { isLoopbackHost } from './redirects';
import type { AdminPrincipal, OAuthStore } from './types';

export const ADMIN_COOKIE_NAME = '__Host-ef_admin_session';
export const ADMIN_COOKIE_NAME_DEV = 'ef_admin_session';

export function isEffectiveHttpsOrigin(url: URL, publicOrigin?: string): boolean {
  if (url.protocol === 'https:') return true;
  if (typeof publicOrigin === 'string' && publicOrigin.trim().toLowerCase().startsWith('https://')) {
    return true;
  }
  return false;
}

export async function isAdminSessionRevoked(
  store: Pick<OAuthStore, 'checkAuthLockout'> | undefined,
  csrf: string,
  now: number,
  jti?: string,
): Promise<boolean> {
  if (!store || typeof store.checkAuthLockout !== 'function') return false;
  if (jti) {
    const jtiHash = await sha256Base64Url(jti);
    const jtiCheck = await store.checkAuthLockout(`revoked_admin:jti:${jtiHash}`, now, 1);
    if (!jtiCheck.allowed) return true;
  }
  const csrfHash = await sha256Base64Url(csrf);
  const hashedCheck = await store.checkAuthLockout(`revoked_admin:${csrfHash}`, now, 1);
  if (!hashedCheck.allowed) return true;
  const legacyCheck = await store.checkAuthLockout(`revoked_admin:${csrf}`, now, 1);
  return !legacyCheck.allowed;
}

export function isSameOriginFormPost(request: Request, url: URL, publicOrigin?: string): boolean {
  const secFetchSite = (request.headers.get('sec-fetch-site') ?? '').trim().toLowerCase();
  if (secFetchSite === 'cross-site' || secFetchSite === 'same-site') return false;
  const rawOrigin = request.headers.get('origin');
  if (!rawOrigin || !rawOrigin.trim()) return true;
  if (rawOrigin.trim().toLowerCase() === 'null') {
    // Privacy browsers/extensions (e.g. Brave Shields, Firefox privacy flags, AdGuard/Privacy Badger)
    // and `Referrer-Policy: no-referrer` navigations can rewrite `Origin` to `"null"` on genuine
    // same-origin form POSTs after the browser has already stamped the forbidden `Sec-Fetch-Site: same-origin`
    // Fetch Metadata header. Reject `Origin: null` unless `Sec-Fetch-Site` is explicitly `same-origin`.
    return secFetchSite === 'same-origin';
  }
  try {
    const reqOriginUrl = new URL(rawOrigin.trim());
    if (reqOriginUrl.origin.toLowerCase() === url.origin.toLowerCase()) return true;
    if (publicOrigin?.trim()) {
      try {
        const pubUrl = new URL(publicOrigin.trim());
        if (reqOriginUrl.origin.toLowerCase() === pubUrl.origin.toLowerCase()) return true;
      } catch {
        // ignore invalid publicOrigin
      }
    }
    // Allow loopback equivalence (`127.0.0.1:<port>` <-> `localhost:<port>` <-> `hub.local:<port>`) when Hub runs over local HTTP
    if (
      url.protocol === 'http:' &&
      reqOriginUrl.protocol === 'http:' &&
      isLoopbackHost(reqOriginUrl.hostname.toLowerCase()) &&
      (isLoopbackHost(url.hostname.toLowerCase()) || url.hostname.toLowerCase() === 'hub.local') &&
      (reqOriginUrl.port || '80') === (url.port || '80')
    ) {
      return true;
    }
    return false;
  } catch {
    return false;
  }
}

export function formatCookie(
  name: string,
  value: string,
  opts: { maxAge: number; path?: string; sameSite?: 'Strict' | 'Lax'; secure?: boolean },
): string {
  const parts = [
    `${name}=${value}`,
    'HttpOnly',
    `SameSite=${opts.sameSite ?? 'Lax'}`,
    `Path=${opts.path ?? '/'}`,
    `Max-Age=${opts.maxAge}`,
  ];
  if (opts.secure !== false) parts.push('Secure');
  return parts.join('; ');
}

/** Signs an 8-hour browser session cookie (`v1.<expiresAt>.<csrf>.<hmac>`) bound to the hub's secret token. */
export async function createAdminSessionValue(
  secret: string,
  now = Date.now(),
  ttlMs = ADMIN_SESSION_TTL_MS,
): Promise<{ value: string; csrf: string; maxAgeSec: number }> {
  const expiresAt = now + ttlMs;
  const csrf = randomUrlToken(24);
  const payload = `v1.${expiresAt}.${csrf}`;
  const sig = await hmacSha256Base64Url(`admin-cookie:${secret}`, payload);
  return {
    value: `${payload}.${sig}`,
    csrf,
    maxAgeSec: Math.floor(ttlMs / 1_000),
  };
}

export function resolveAdminCookieAttrs(url: URL, publicOrigin?: string): { name: string; secure: boolean; strictHostPrefix: boolean } {
  const isSecure = isEffectiveHttpsOrigin(url, publicOrigin);
  if (!isSecure) {
    return { name: ADMIN_COOKIE_NAME_DEV, secure: false, strictHostPrefix: false };
  }
  return { name: ADMIN_COOKIE_NAME, secure: true, strictHostPrefix: true };
}

export async function verifyAdminSessionCookie(
  cookieHeader: string | null,
  secret: string | undefined,
  now = Date.now(),
  opts?: { strictHostPrefix?: boolean; githubAuthEnabled?: boolean },
): Promise<({ ok: true } & AdminPrincipal) | { ok: false }> {
  if (!secret) return { ok: false };
  const hostPrefixedVal = readCookie(cookieHeader, ADMIN_COOKIE_NAME);
  let raw: string | null = null;
  if (hostPrefixedVal !== null) {
    // Never fall back to unprefixed `ef_admin_session` when `__Host-ef_admin_session` is present in the Cookie header!
    raw = hostPrefixedVal;
  } else {
    const devVal = readCookie(cookieHeader, ADMIN_COOKIE_NAME_DEV);
    if (devVal !== null) {
      if (opts?.strictHostPrefix) {
        // On HTTPS / non-loopback origins, never accept tossed GitHub (`gh_*`) JWTs from unprefixed cookies;
        // allow only legacy `v1.` owner-token HMAC cookies when GitHub multi-user OAuth is disabled.
        if (!opts.githubAuthEnabled && devVal.startsWith('v1.')) {
          raw = devVal;
        }
      } else {
        raw = devVal;
      }
    }
  }
  if (!raw) return { ok: false };
  const parts = raw.split('.');
  if (parts.length === 3 && !raw.startsWith('v1.')) {
    return verifySessionJwt(raw, secret, now);
  }
  if (secret.length < MIN_TOKEN_LENGTH) return { ok: false };
  if (parts.length !== 4 || parts[0] !== 'v1') return { ok: false };
  const expiresAt = Number(parts[1]);
  const csrf = parts[2] ?? '';
  const sig = parts[3] ?? '';
  if (!Number.isFinite(expiresAt) || expiresAt <= now || csrf.length < 16 || sig.length < 16) {
    return { ok: false };
  }
  const expected = await hmacSha256Base64Url(`admin-cookie:${secret}`, `v1.${expiresAt}.${csrf}`);
  if (!sameBytes(sig, expected)) return { ok: false };
  return { ok: true, userId: 'owner', role: 'owner', authMethod: 'owner_token', csrf, expiresAt };
}

/**
 * Verifies an admin session cookie against BOTH server-side `jti`/`csrf` revocations AND the live `users` table
 * (`disabled`, `sessionEpoch`, live `role`, and `GITHUB_ALLOWED_USERS` de-allowlisting).
 */
export async function verifyLiveAdminSession(params: {
  cookieHeader: string | null;
  signingSecret: string | undefined;
  store: OAuthStore;
  now?: number;
  strictHostPrefix?: boolean;
  githubAuthEnv?: GitHubAuthEnv;
}): Promise<({ ok: true } & AdminPrincipal) | { ok: false }> {
  const now = params.now ?? Date.now();
  const githubEnabled = Boolean(params.githubAuthEnv && isGitHubAuthConfigured(params.githubAuthEnv));
  const session = await verifyAdminSessionCookie(params.cookieHeader, params.signingSecret, now, {
    strictHostPrefix: params.strictHostPrefix,
    githubAuthEnabled: githubEnabled,
  });
  if (!session.ok) return { ok: false };
  if (await isAdminSessionRevoked(params.store, session.csrf, now, session.jti)) {
    return { ok: false };
  }
  if (session.authMethod === 'github' || session.userId !== 'owner') {
    await reconcileUpgradedFounderOwners({ store: params.store, env: params.githubAuthEnv });
    let liveUser = (await params.store.getUser?.(session.userId)) ?? null;
    if (!liveUser) {
      const userCount = (await params.store.countUsers?.()) ?? 0;
      if (githubEnabled || userCount > 0 || session.role === 'owner') {
        return { ok: false };
      }
      return session;
    }
    if (liveUser.disabled) {
      return { ok: false };
    }
    const expectedEpoch = liveUser.sessionEpoch ?? 1;
    if ((session.epoch ?? 1) !== expectedEpoch) {
      return { ok: false };
    }
    if (isGitHubUserDeAllowlisted(liveUser, params.githubAuthEnv)) {
      return { ok: false };
    }
    if (
      liveUser.admittedVia === 'org' &&
      !isPinnedGitHubFounder(liveUser, params.githubAuthEnv) &&
      params.githubAuthEnv &&
      isGitHubAuthConfigured(params.githubAuthEnv) &&
      (!liveUser.orgVerifiedAt || now - liveUser.orgVerifiedAt > GITHUB_ORG_REVERIFY_TTL_MS)
    ) {
      const orgCheck = await reverifyGitHubOrgAdmission({
        user: liveUser,
        env: params.githubAuthEnv,
        sessionSecret: params.signingSecret,
        store: params.store,
        now,
      });
      if (!orgCheck.ok) {
        return { ok: false };
      }
      liveUser = (await params.store.getUser?.(session.userId)) ?? null;
      if (!liveUser || liveUser.disabled || (liveUser.sessionEpoch ?? 1) !== expectedEpoch) {
        return { ok: false };
      }
    }
    return {
      ...session,
      role: liveUser.role,
      ...(liveUser.githubLogin ? { githubLogin: liveUser.githubLogin } : {}),
      ...(liveUser.avatarUrl ? { avatarUrl: liveUser.avatarUrl } : {}),
    };
  }
  return session;
}
