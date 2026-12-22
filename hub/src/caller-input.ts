/** What a caller adds to a page request: headers, cookies and keys of their own. Go reads it (`internal/callerinput`). */
import { getActiveCallerAuthContext } from './oauth';
import { callCoreWasm } from './wasm-bridge';

type Payload = Record<string, unknown>;

const asObject = (value: unknown): Payload => (value && typeof value === 'object' && !Array.isArray(value) ? (value as Payload) : {});

const MAX_CALLER_INPUT_JSON = 1 << 20; // 1 MiB ceiling well below 4 MiB WASM input cap

function fitsWasm(obj: Payload): boolean {
  try {
    return JSON.stringify(obj).length <= MAX_CALLER_INPUT_JSON;
  } catch {
    return false;
  }
}

function hasOversizedCookie(cookies: unknown, headers: unknown): boolean {
  if (typeof cookies === 'string' ? cookies.trim() !== '' : Array.isArray(cookies) ? cookies.length > 0 : Boolean(cookies && typeof cookies === 'object' && Object.keys(cookies).length > 0)) {
    return true;
  }
  const isCookieName = (k: unknown) =>
    typeof k === 'string' && ['cookie', 'cookie2', 'set-cookie'].includes(k.trim().toLowerCase());
  if (Array.isArray(headers)) return headers.some((pair) => Array.isArray(pair) && isCookieName(pair[0]));
  if (headers && typeof headers === 'object') {
    return Object.entries(headers as Payload).some(([k, v]) => isCookieName(k) && v != null && String(v).trim() !== '');
  }
  return false;
}

function readCaller(payload: unknown, userId?: string): { private: boolean; headers: boolean } {
  const { visibility, headers, cookies, auth, useConnectedMcp, preferMcp, apiKeys } = asObject(payload);
  const projected: Payload = { visibility, headers, cookies, auth, useConnectedMcp, preferMcp, apiKeys };
  if (!fitsWasm(projected)) {
    // Fail closed when caller-auth/header fields alone exceed 1 MiB so private data can never enter a shared cache.
    return { private: true, headers: Boolean(headers) };
  }
  return callCoreWasm('caller_private', {
    payload: projected,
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
  const projected: Payload = { cookies, headers };
  if (!fitsWasm(projected)) {
    if (!cookieHeader && !hasOversizedCookie(cookies, headers)) return null;
    return callCoreWasm<{ refusal: Payload | null }>('caller_cookies', {
      payload: { cookies: 'oversized' },
      cookieHeader,
      private: isPrivate,
    }).refusal;
  }
  return callCoreWasm<{ refusal: Payload | null }>('caller_cookies', {
    payload: projected,
    cookieHeader,
    private: isPrivate,
  }).refusal;
}

/** The same for an HTTP request: its own Cookie header and its payload. */
export function refuseCookies(request: Request, payload: unknown, isPrivate: boolean): Response | null {
  const body = cookiesRefused(payload, isPrivate, hasCookieHeader(request));
  return body && Response.json(body, { status: 400, headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store' } });
}
