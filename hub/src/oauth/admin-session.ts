/** The `/admin` browser session: its cookie, its signature, and the live checks against revocations and the user row. */
import { sameBytes } from '../auth';
import { sha256Base64Url } from '../bytes';
import { checkLiveUser, type GitHubAuthEnv, verifySessionJwt } from '../github-auth';
import { callCoreWasm } from '../wasm-bridge';
import { hmacSha256Base64Url, randomUrlToken } from './encoding';
import { cookieName, oauthLimits, readHostCookie } from './rules';
import type { AdminPrincipal, OAuthStore } from './types';

export const ADMIN_COOKIE_NAME_DEV = 'ef_admin_session';
export const ADMIN_COOKIE_NAME = `__Host-${ADMIN_COOKIE_NAME_DEV}`;

async function isAdminSessionRevoked(
  store: Pick<OAuthStore, 'checkAuthLockout'>,
  session: AdminPrincipal,
  now: number,
): Promise<boolean> {
  const keys = [await sha256Base64Url(session.csrf)];
  if (session.jti) keys.unshift(`jti:${await sha256Base64Url(session.jti)}`);
  for (const key of keys) {
    if (!(await store.checkAuthLockout(`revoked_admin:${key}`, now, 1)).allowed) return true;
  }
  return false;
}

export function isSameOriginFormPost(request: Request, url: URL, publicOrigin?: string): boolean {
  return callCoreWasm<{ same: boolean }>('same_origin', {
    secFetchSite: request.headers.get('sec-fetch-site'),
    origin: request.headers.get('origin'),
    own: [url.origin, ...(publicOrigin ? [publicOrigin] : [])],
  }).same;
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
  ttlMs = oauthLimits().sessionTtlMs,
): Promise<{ value: string; csrf: string; maxAgeSec: number }> {
  const csrf = randomUrlToken(24);
  const payload = `v1.${now + ttlMs}.${csrf}`;
  const sig = await hmacSha256Base64Url(`admin-cookie:${secret}`, payload);
  return { value: `${payload}.${sig}`, csrf, maxAgeSec: Math.floor(ttlMs / 1_000) };
}

export function resolveAdminCookieAttrs(url: URL, publicOrigin?: string): { name: string; secure: boolean; mcpBindName: string } {
  return cookieName(ADMIN_COOKIE_NAME_DEV, url, publicOrigin);
}

/** `secure`: browsers reach the hub over HTTPS, so only the cookie with the `__Host-` prefix counts. */
export async function verifyAdminSessionCookie(
  cookieHeader: string | null,
  secret: string | undefined,
  now = Date.now(),
  secure = false,
): Promise<({ ok: true } & AdminPrincipal) | { ok: false }> {
  const raw = secret ? readHostCookie(cookieHeader, ADMIN_COOKIE_NAME_DEV, secure) : '';
  if (!secret || !raw) return { ok: false };
  const parts = raw.split('.');
  if (parts.length === 3) return verifySessionJwt(raw, secret, now);
  const [version, expires, csrf = '', sig = ''] = parts;
  const expiresAt = Number(expires);
  if (parts.length !== 4 || version !== 'v1' || !(expiresAt > now) || csrf.length < 16) return { ok: false };
  if (!sameBytes(sig, await hmacSha256Base64Url(`admin-cookie:${secret}`, `v1.${expires}.${csrf}`))) return { ok: false };
  return { ok: true, userId: 'owner', role: 'owner', authMethod: 'owner_token', csrf, expiresAt };
}

/** Verifies the cookie, that nobody signed the session out, and that its user may still use the hub. */
export async function verifyLiveAdminSession(params: {
  cookieHeader: string | null;
  signingSecret: string | undefined;
  store: OAuthStore;
  now?: number;
  secure?: boolean;
  githubAuthEnv?: GitHubAuthEnv;
}): Promise<({ ok: true } & AdminPrincipal) | { ok: false }> {
  const { store, signingSecret } = params;
  const now = params.now ?? Date.now();
  const session = await verifyAdminSessionCookie(params.cookieHeader, signingSecret, now, params.secure);
  if (!session.ok || (await isAdminSessionRevoked(store, session, now))) return { ok: false };
  if (session.userId === 'owner') return session.authMethod === 'owner_token' ? session : { ok: false };
  const live = await checkLiveUser({
    store,
    env: params.githubAuthEnv,
    userId: session.userId,
    sessionEpoch: session.epoch ?? 1,
    signingSecret,
    now,
  });
  if (live.status !== 'ok') return { ok: false };
  const { githubLogin, avatarUrl } = live.user;
  return { ...session, role: live.role, ...(githubLogin ? { githubLogin } : {}), ...(avatarUrl ? { avatarUrl } : {}) };
}
