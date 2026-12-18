/** Response headers, JSON helpers, body reading and the audit span shared by the admin routes. */
import { serverRefusal } from '../mcp-registry';
import { type ActiveSpanHandle, getActiveRequestTracer } from '../otel';
import { readBodyTextCapped } from '../safe-input';

export const ADMIN_HTML_HEADERS: Record<string, string> = {
  'content-type': 'text/html; charset=utf-8',
  'cache-control': 'no-store',
  'content-security-policy':
    "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
};

export const ADMIN_JSON_HEADERS: Record<string, string> = {
  'cache-control': 'no-store',
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
  'content-security-policy': "default-src 'none'; frame-ancestors 'none'; base-uri 'none'",
};

export async function readAdminJsonObject(
  request: Request,
  maxBytes = 16_384,
): Promise<{ ok: true; value: Record<string, unknown> } | { ok: false; status: number; error: string }> {
  const capped = await readBodyTextCapped(request, maxBytes);
  if (!capped.ok) return { ok: false, status: capped.error === 'too_large' ? 413 : 400, error: 'payload_too_large' };
  try {
    const parsed = JSON.parse(capped.text || '{}') as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return { ok: false, status: 400, error: 'bad_json' };
    return { ok: true, value: parsed as Record<string, unknown> };
  } catch {
    return { ok: false, status: 400, error: 'invalid_json' };
  }
}

export function adminJson(data: unknown, status = 200): Response {
  return Response.json(data, { status, headers: ADMIN_JSON_HEADERS });
}

/** The answer for an MCP server that may not be connected, or null when it may. */
export function refuseConnector(
  server: Parameters<typeof serverRefusal>[0],
  extra: Record<string, unknown> = {},
): Response | null {
  const refusal = serverRefusal(server);
  if (!refusal) return null;
  const { error, message, target } = refusal;
  return adminJson(
    { ok: false, ...extra, error, message, ...(target !== undefined ? { status: 'closed_api_refusal', target, guidance: message } : {}) },
    403,
  );
}

export type AdminAuditSpan = Pick<ActiveSpanHandle, 'setAttribute' | 'setAttributes' | 'setStatus'>;
const NOOP_ADMIN_AUDIT_SPAN: AdminAuditSpan = {
  setAttribute() {},
  setAttributes() {},
  setStatus() {},
};

export async function withAdminAuditSpan<T>(
  op:
    | 'login'
    | 'logout'
    | 'github_login'
    | 'github_callback'
    | 'events_clear'
    | 'affinity_clear'
    | 'grant_revoke'
    | 'user_role'
    | 'user_delete'
    | 'telemetry_toggle'
    | 'tracker_refresh'
    | 'fetch'
    | 'mcp_connect'
    | 'mcp_disconnect'
    | 'mcp_test'
    | 'mcp_oauth'
    | 'api_keys_set'
    | 'api_keys_delete'
    | 'caller_key_create'
    | 'caller_key_revoke'
    | 'caller_key_rename'
    | 'node_token_create'
    | 'node_token_revoke'
    | 'secret_set'
    | 'secret_delete'
    | 'policy_set'
    | 'policy_delete'
    | 'share_set'
    | 'share_delete'
    | 'robots_bypass_set',
  fn: (span: AdminAuditSpan) => Promise<T>,
): Promise<T> {
  const tracer = getActiveRequestTracer();
  if (!tracer) return fn(NOOP_ADMIN_AUDIT_SPAN);
  return tracer.withSpan(`edgefetch.admin.${op}`, { kind: 1, attributes: { 'admin.op': op } }, (span) => fn(span));
}

export function readCookieFromHeader(cookieHeader: string | null, targetName: string): string | null {
  if (!cookieHeader) return null;
  for (const part of cookieHeader.split(';')) {
    const eq = part.indexOf('=');
    if (eq <= 0) continue;
    const k = part.slice(0, eq).trim();
    if (k === targetName) return part.slice(eq + 1).trim();
  }
  return null;
}
