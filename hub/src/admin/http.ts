/** Response headers, JSON helpers, body reading and the audit span shared by the admin routes. */
import { serverRefusal } from '../mcp-registry';
import { type ActiveSpanHandle, getActiveRequestTracer } from '../otel';
import { readBodyTextCapped } from '../safe-input';
import { callCoreWasm } from '../wasm-bridge';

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

/** A refusal as the rules word it. */
export interface AdminRefusal {
  status: number;
  error: string;
  message?: string;
}

/** Reads a JSON object. An empty body counts as `{}` unless `required` is set. */
export async function readAdminJsonObject(
  request: Request,
  maxBytes = 16_384,
  required = false,
): Promise<{ ok: true; value: Record<string, unknown> } | ({ ok: false } & AdminRefusal)> {
  const capped = await readBodyTextCapped(request, maxBytes);
  if (!capped.ok) return { ok: false, status: capped.error === 'too_large' ? 413 : 400, error: 'payload_too_large' };
  const { value, problem } = callCoreWasm<{ value: Record<string, unknown>; problem?: string }>('read_json_object', {
    body: capped.text,
    emptyOk: !required,
  });
  return problem ? { ok: false, status: 400, error: problem } : { ok: true, value };
}

/** Answers with a refusal and notes it in the audit span. */
export function refuseAdmin(span: AdminAuditSpan, { status, error, message }: AdminRefusal): Response {
  span.setAttributes({ 'admin.outcome': error, 'http.response.status_code': status });
  span.setStatus(false, error);
  return adminJson({ ok: false, error, ...(message ? { message } : {}) }, status);
}

/** Answers a change that was made, and notes it in the audit span. */
export function done(span: AdminAuditSpan, data: unknown, outcome = 'ok'): Response {
  span.setAttributes({ 'admin.outcome': outcome, 'http.response.status_code': 200 });
  return adminJson(data);
}

/** Reads text fields, trimmed. What is missing or not text is ''. */
export function readTexts<N extends string>(fields: Record<string, unknown>, ...names: N[]): Record<N, string> {
  return callCoreWasm('read_texts', { fields, names });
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
  /** For a changing request, the name that Go gives it (`internal/hubrules/adminops.go`). Without a name there is no span. */
  op: string,
  fn: (span: AdminAuditSpan) => Promise<T>,
): Promise<T> {
  const tracer = getActiveRequestTracer();
  if (!tracer || !op) return fn(NOOP_ADMIN_AUDIT_SPAN);
  return tracer.withSpan(`edgefetch.admin.${op}`, { kind: 1, attributes: { 'admin.op': op } }, (span) => fn(span));
}
