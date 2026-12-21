/** What the OAuth endpoints share: dependencies, request context, responses, body parsing and the audit span. */
import type { GitHubAuthEnv, OAuthRefusal } from '../github-auth';
import { type ActiveSpanHandle, getActiveRequestTracer } from '../otel';
import { readBodyTextCapped } from '../safe-input';
import { type OAuthSite, readOAuthForm } from './rules';
import type { OAuthStore } from './types';

export interface OAuthHandlerDeps {
  store: OAuthStore;
  ownerSecret?: string;
  mcpToken?: string;
  sessionSecret?: string;
  githubAuthEnabled?: boolean;
  githubAuthEnv?: GitHubAuthEnv;
  serviceName: string;
  publicOrigin?: string;
  redirectAllowlist?: readonly string[];
  now?: () => number;
  onEvent?: (ev: {
    level: 'info' | 'warn' | 'error';
    category: 'oauth';
    event: string;
    summary: string;
    details?: Record<string, unknown>;
  }) => Promise<void> | void;
}

/** Built once per request by `handleOAuthRoute`. */
export interface OAuthRequestContext {
  request: Request;
  url: URL;
  path: string;
  origin: string;
  cors: Record<string, string>;
  now: number;
  deps: OAuthHandlerDeps;
}

/** For the endpoints behind the "a signing secret is configured" check. */
export interface OAuthEndpointContext extends OAuthRequestContext {
  signingSecret: string;
  hasOwnerTokenAuth: boolean;
  site: OAuthSite;
}

export const OAUTH_SECURITY_HEADERS: Record<string, string> = {
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
  'content-security-policy': "default-src 'none'; frame-ancestors 'none'; base-uri 'none'",
};

/** Sends the browser on, with the cookie if there is one. */
export function oauthRedirect(location: string, cookie?: string): Response {
  const headers = new Headers({ location, 'cache-control': 'no-store', ...OAUTH_SECURITY_HEADERS });
  if (cookie) headers.append('set-cookie', cookie);
  return new Response(null, { status: 302, headers });
}

export function oauthJson(body: unknown, status: number, extraHeaders: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: {
      'content-type': 'application/json',
      'cache-control': 'no-store',
      pragma: 'no-cache',
      ...OAUTH_SECURITY_HEADERS,
      ...extraHeaders,
    },
  });
}

const MAX_OAUTH_FORM_BYTES = 32 * 1024; // anyone can send these bodies

/** Reads the parameters of a form or JSON body. */
export async function readForm(
  request: Request,
): Promise<{ params: Record<string, string>; refusal?: undefined } | { refusal: OAuthRefusal }> {
  const body = await readBodyTextCapped(request, MAX_OAUTH_FORM_BYTES);
  if (!body.ok) {
    return { refusal: { status: 413, outcome: 'payload_too_large', code: 'invalid_request', description: 'Request payload too large' } };
  }
  const { params, problem } = readOAuthForm(request.headers.get('content-type') ?? '', body.text);
  if (!params) return { refusal: { status: 400, outcome: 'invalid_request', code: 'invalid_request', description: problem } };
  return { params };
}

export type OAuthAuditSpan = Pick<ActiveSpanHandle, 'setAttribute' | 'setAttributes' | 'setStatus'>;
const NOOP_OAUTH_AUDIT_SPAN: OAuthAuditSpan = {
  setAttribute() {},
  setAttributes() {},
  setStatus() {},
};

export async function withOAuthAuditSpan<T>(
  op: 'register' | 'authorize' | 'token' | 'refresh' | 'revoke',
  fn: (span: OAuthAuditSpan) => Promise<T>,
): Promise<T> {
  const tracer = getActiveRequestTracer();
  if (!tracer) return fn(NOOP_OAUTH_AUDIT_SPAN);
  return tracer.withSpan(`edgefetch.oauth.${op}`, { kind: 1, attributes: { 'oauth.op': op } }, (span) => fn(span));
}

/** Records why the request failed. */
export function noteRefusal(span: OAuthAuditSpan, refusal: { status: number; outcome: string }): void {
  span.setAttributes({ 'oauth.outcome': refusal.outcome, 'http.response.status_code': refusal.status });
  span.setStatus(false, refusal.outcome);
}

export function oauthRefuse(span: OAuthAuditSpan, refusal: OAuthRefusal, headers: Record<string, string>): Response {
  noteRefusal(span, refusal);
  const { code, description } = refusal;
  return oauthJson({ error: code, ...(description ? { error_description: description } : {}) }, refusal.status, headers);
}

export const METHOD_NOT_ALLOWED: OAuthRefusal = { status: 405, outcome: 'method_not_allowed', code: 'method_not_allowed' };

export function quotaRefusal(message: string): OAuthRefusal {
  return { status: 429, outcome: 'quota_exceeded', code: 'user_quota_exceeded', description: message };
}
