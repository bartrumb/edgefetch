/** What a caller adds to a page request: headers, cookies and keys of their own. Go reads it (`internal/callerinput`). */
import { getActiveCallerAuthContext } from './oauth';
import { callCoreWasm } from './wasm-bridge';

type Payload = Record<string, unknown>;

const asObject = (value: unknown): Payload => (value && typeof value === 'object' && !Array.isArray(value) ? (value as Payload) : {});

const MAX_WASM_FIELD_CHARS = 16_384;
const MAX_WASM_PAYLOAD_BUDGET = 262_144;

function boundForWasm(value: unknown, depth = 0, budget = { left: MAX_WASM_PAYLOAD_BUDGET }): unknown {
  if (typeof value === 'string') {
    const cap = Math.min(MAX_WASM_FIELD_CHARS, Math.max(64, budget.left));
    const cut = value.length > cap ? value.slice(0, cap) : value;
    budget.left = Math.max(0, budget.left - cut.length);
    return cut;
  }
  if (!value || typeof value !== 'object') return value;
  if (Array.isArray(value)) {
    if (depth >= 3) return value.length > 0 ? [1] : [];
    return value.slice(0, 64).map((v) => boundForWasm(v, depth + 1, budget));
  }
  const entries = Object.entries(value as Payload);
  if (depth >= 3) return entries.length > 0 ? { _: 1 } : {};
  const out: Payload = {};
  for (const [k, v] of entries.slice(0, 128)) out[k] = boundForWasm(v, depth + 1, budget);
  return out;
}

function readCaller(payload: unknown, userId?: string): { private: boolean; headers: boolean } {
  return callCoreWasm('caller_private', {
    payload: boundForWasm(asObject(payload)),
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
  const obj = asObject(payload);
  if (!obj.cookies && !obj.headers && !cookieHeader) return null;
  return callCoreWasm<{ refusal: Payload | null }>('caller_cookies', {
    payload: boundForWasm(obj),
    cookieHeader,
    private: isPrivate,
  }).refusal;
}

/** The same for an HTTP request: its own Cookie header and its payload. */
export function refuseCookies(request: Request, payload: unknown, isPrivate: boolean): Response | null {
  const body = cookiesRefused(payload, isPrivate, hasCookieHeader(request));
  return body && Response.json(body, { status: 400, headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store' } });
}
