/** Who is calling, kept per request in AsyncLocalStorage, and why a caller was refused. */
// @ts-ignore: `hub/tsconfig.json` uses `@cloudflare/workers-types` without `@types/node`
import { AsyncLocalStorage } from 'node:async_hooks';
import type { GitHubAuthEnv } from '../github-auth';
import type { UserRole } from './types';

export interface ActiveCallerAuthContext {
  userId: string;
  role: UserRole;
  scopes: string[];
  principal: string;
}

interface CallerAuthSlot {
  current?: ActiveCallerAuthContext;
  githubAuthEnv?: GitHubAuthEnv;
  /** Why the last `authorizeMcpRequest` in this request failed, for `annotateCallerAuthFailure`. */
  authFailure?: { reason: CallerAuthFailureReason; tokenFp?: string };
}

/**
 * Why a `/v1/*` caller got 401, returned as `reason` beside the existing `error: "unauthorized"` so callers can alert on
 * "our token is wrong" instead of treating it as a site failure:
 * - `missing_token`: no `Authorization: Bearer` / `X-API-Key` was sent;
 * - `token_rejected`: the token is not this hub's `CALLER_TOKEN`, `CALLER_TOKEN_PREVIOUS`, `MCP_TOKEN`, or a live OAuth
 *   access token for this resource (unknown, rotated away, expired, or issued for another hub);
 * - `grant_revoked`: a valid OAuth token whose grant was just revoked (user disabled, de-allowlisted, or failed org
 *   re-verification).
 */
export type CallerAuthFailureReason = 'missing_token' | 'token_rejected' | 'grant_revoked';

const CALLER_AUTH_FAILURE_MESSAGES: Record<CallerAuthFailureReason, string> = {
  missing_token: 'No caller token was sent. Use Authorization: Bearer <token>.',
  token_rejected:
    "The token was not accepted: it is not this hub's CALLER_TOKEN, CALLER_TOKEN_PREVIOUS, MCP_TOKEN, a live named caller key, or a live OAuth access token for this resource.",
  grant_revoked: 'The OAuth grant behind this token was revoked (user disabled or no longer allowed). Sign in again.',
};

export function noteCallerAuthFailure(reason: CallerAuthFailureReason, tokenHash?: string): void {
  const slot = callerAuthAls.getStore();
  if (slot) slot.authFailure = { reason, ...(tokenHash ? { tokenFp: tokenHash.slice(0, 10) } : {}) };
}

/**
 * Adds `reason` and `message` to a `/v1/*` 401 `{ "error": "unauthorized" }` body when `authorizeMcpRequest` recorded
 * why, and logs a warn-level `caller_auth_rejected` line (with a short token-hash fingerprint, never the token) so
 * repeated rejections of one caller's token are easy to alert on. Must run inside `runWithCallerAuthContext`.
 */
export async function annotateCallerAuthFailure(url: URL, response: Response): Promise<Response> {
  if (response.status !== 401 || !url.pathname.startsWith('/v1/')) return response;
  const failure = callerAuthAls.getStore()?.authFailure;
  if (!failure) return response;
  if (failure.reason !== 'missing_token') {
    console.warn(
      JSON.stringify({ event: 'caller_auth_rejected', reason: failure.reason, path: url.pathname, tokenFp: failure.tokenFp ?? null }),
    );
  }
  if (!/^application\/json\b/i.test(response.headers.get('content-type') ?? '')) return response;
  let body: unknown;
  try {
    body = await response.clone().json();
  } catch {
    return response;
  }
  if (!body || typeof body !== 'object' || (body as { error?: unknown }).error !== 'unauthorized') return response;
  const headers = new Headers(response.headers);
  headers.delete('content-length');
  return new Response(
    JSON.stringify({ ...(body as Record<string, unknown>), reason: failure.reason, message: CALLER_AUTH_FAILURE_MESSAGES[failure.reason] }),
    { status: 401, headers },
  );
}

interface AsyncLocalStorageLike<T> {
  getStore(): T | undefined;
  run<R>(store: T, callback: () => R): R;
}

export const callerAuthAls: AsyncLocalStorageLike<CallerAuthSlot> = (() => {
  try {
    if (typeof AsyncLocalStorage === 'function') {
      return new (AsyncLocalStorage as unknown as new () => AsyncLocalStorageLike<CallerAuthSlot>)();
    }
  } catch {
    // fallback when async_hooks is unavailable
  }
  let fallbackSlot: CallerAuthSlot | undefined;
  return {
    getStore: () => fallbackSlot,
    run<T>(slot: CallerAuthSlot, fn: () => T): T {
      const prev = fallbackSlot;
      fallbackSlot = slot;
      try {
        return fn();
      } finally {
        fallbackSlot = prev;
      }
    },
  };
})();

export function runWithCallerAuthContext<T>(
  fn: () => T,
  initial?: ActiveCallerAuthContext,
  githubAuthEnv?: GitHubAuthEnv,
): T {
  return callerAuthAls.run(
    {
      ...(initial ? { current: initial } : {}),
      ...(githubAuthEnv ? { githubAuthEnv } : {}),
    },
    fn,
  );
}

export function setActiveCallerAuthContext(ctx: ActiveCallerAuthContext): void {
  const slot = callerAuthAls.getStore();
  if (slot) {
    slot.current = ctx;
  }
}

export function getActiveCallerAuthContext(): ActiveCallerAuthContext | undefined {
  return callerAuthAls.getStore()?.current;
}

/** Whether the caller holds the scope for connected MCP servers. The hub's own keys have every scope. */
export function mayCallServers(): boolean {
  const auth = getActiveCallerAuthContext();
  return !auth || auth.scopes.includes('mcp:call');
}
