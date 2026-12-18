/** What a caller adds to a page request: headers, cookies and keys of their own. Go reads it (`internal/callerinput`). */
import { getActiveCallerAuthContext } from './oauth';
import { callCoreWasm } from './wasm-bridge';

type Payload = Record<string, unknown>;

const asObject = (value: unknown): Payload => (value && typeof value === 'object' && !Array.isArray(value) ? (value as Payload) : {});

function readCaller(payload: unknown, userId?: string): { private: boolean; headers: boolean } {
  const { visibility, headers, cookies, auth, useConnectedMcp, preferMcp, apiKeys } = asObject(payload);
  return callCoreWasm('caller_private', {
    payload: { visibility, headers, cookies, auth: Boolean(auth), useConnectedMcp, preferMcp, apiKeys },
    userId: userId ?? getActiveCallerAuthContext()?.userId ?? '',
  });
}

/** Only this caller may see the answer, or get it from a cache. */
export function isPrivateRequestPayload(payload: unknown, userId?: string): boolean {
  return readCaller(payload, userId).private;
}

export function sendsHeaders(payload: unknown): boolean {
  return readCaller(payload).headers;
}

export function hasCookieHeader(request: Request): boolean {
  return Boolean(request.headers.get('cookie')?.trim() || request.headers.get('cookie2')?.trim());
}

/** The answer to a caller who sends session cookies, null for all others. */
export function cookiesRefused(payload: unknown, isPrivate = true, cookieHeader = false): Payload | null {
  const { cookies, headers } = asObject(payload);
  if (!cookies && !headers && !cookieHeader) return null;
  return callCoreWasm<{ refusal: Payload | null }>('caller_cookies', { payload: { cookies, headers }, cookieHeader, private: isPrivate }).refusal;
}

/** The same for an HTTP request: its own Cookie header and its payload. */
export function refuseCookies(request: Request, payload: unknown, isPrivate: boolean): Response | null {
  const body = cookiesRefused(payload, isPrivate, hasCookieHeader(request));
  return body && Response.json(body, { status: 400, headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store' } });
}
