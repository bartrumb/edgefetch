/** What the OAuth endpoints share: dependencies, request context, responses, body parsing and the audit span. */
import type { GitHubAuthEnv } from '../github-auth';
import { type ActiveSpanHandle, getActiveRequestTracer } from '../otel';
import { readBodyTextCapped } from '../safe-input';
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
}

export const OAUTH_SECURITY_HEADERS: Record<string, string> = {
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
  'content-security-policy': "default-src 'none'; frame-ancestors 'none'; base-uri 'none'",
};

export function oauthRedirect(targetUrl: string): Response {
  return new Response(null, {
    status: 302,
    headers: {
      location: targetUrl,
      'cache-control': 'no-store',
      ...OAUTH_SECURITY_HEADERS,
    },
  });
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

const MAX_OAUTH_FORM_BYTES = 32 * 1024; // 32 KiB cap on unauthenticated OAuth form/JSON bodies

export async function parseFormOrJson(request: Request): Promise<Record<string, string> | null> {
  const capped = await readBodyTextCapped(request, MAX_OAUTH_FORM_BYTES);
  if (!capped.ok) return null;
  const ct = (request.headers.get('content-type') ?? '').toLowerCase();
  if (ct.includes('application/json')) {
    try {
      const raw = JSON.parse(capped.text || '{}') as Record<string, unknown>;
      const out: Record<string, string> = {};
      for (const [k, v] of Object.entries(raw ?? {})) {
        if (typeof v === 'string') out[k] = v;
      }
      return out;
    } catch {
      return {};
    }
  }
  const params = new URLSearchParams(capped.text);
  const out: Record<string, string> = {};
  for (const [k, v] of params.entries()) out[k] = v;
  return out;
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
