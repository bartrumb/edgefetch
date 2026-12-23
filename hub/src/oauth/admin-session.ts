/** The `/admin` browser session: its cookie, its signature, and the live checks against revocations and the user row. */
import { sameBytes } from '../auth';
import { sha256Base64Url } from '../bytes';
import { checkLiveUser, type GitHubAuthEnv, type VerifiedSessionJwt, verifySessionJwt } from '../github-auth';
import { callCoreWasm } from '../wasm-bridge';
import { hmacSha256Base64Url, randomUrlToken } from './encoding';
import { cookieName, oauthLimits } from './rules';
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
  return callCoreWasm<{ cookie: string }>('format_cookie', {
    name,
    value,
    maxAge: opts.maxAge,
    path: opts.path ?? '',
    sameSite: opts.sameSite ?? '',
    secure: opts.secure !== false,
  }).cookie;
}

/** Signs an 8-hour browser session cookie (`v1.<expiresAt>.<csrf>.<hmac>`) bound to the hub's secret token. */
export async function createAdminSessionValue(
  secret: string,
  now = Date.now(),
  ttlMs = oauthLimits().sessionTtlMs,
): Promise<{ value: string; csrf: string; maxAgeSec: number }> {
  const csrf = randomUrlToken(24);
  const { signed, maxAgeSec } = callCoreWasm<{ signed: string; expiresAt: number; maxAgeSec: number }>('prepare_session_token', {
    kind: 'admin_cookie',
    now,
    ttlMs,
    csrf,
  });
  const sig = await hmacSha256Base64Url(`admin-cookie:${secret}`, signed);
  return { value: `${signed}.${sig}`, csrf, maxAgeSec };
}

export function resolveAdminCookieAttrs(url: URL, publicOrigin?: string): { name: string; secure: boolean; mcpBindName: string } {
  return cookieName(ADMIN_COOKIE_NAME_DEV, url, publicOrigin);
}

interface ParsedAdminSession {
  kind: 'invalid' | 'v1_hmac' | 'jwt';
  raw?: string;
  signed?: string;
  signature?: string;
  issuer?: string;
  audience?: string;
  principal?: { ok: true } & AdminPrincipal;
}

/** `secure`: browsers reach the hub over HTTPS, so only the cookie with the `__Host-` prefix counts. */
export async function verifyAdminSessionCookie(
  cookieHeader: string | null,
  secret: string | undefined,
  now = Date.now(),
  secure = false,
): Promise<({ ok: true } & AdminPrincipal) | { ok: false }> {
  if (!secret || !cookieHeader) return { ok: false };
  const parsed = callCoreWasm<ParsedAdminSession>('read_cookie', {
    header: cookieHeader,
    name: ADMIN_COOKIE_NAME_DEV,
    host: true,
    secure,
    adminSession: true,
    now,
    secretLen: secret.length,
  });
  if (parsed.kind === 'jwt' && parsed.raw && parsed.principal) {
    return verifySessionJwt(parsed.raw, secret, now, {
      principal: parsed.principal as VerifiedSessionJwt,
      issuer: parsed.issuer!,
      audience: parsed.audience!,
    });
  }
  if (parsed.kind !== 'v1_hmac' || !parsed.signed || !parsed.signature || !parsed.principal) return { ok: false };
  if (!sameBytes(parsed.signature, await hmacSha256Base64Url(`admin-cookie:${secret}`, parsed.signed))) return { ok: false };
  return parsed.principal;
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
