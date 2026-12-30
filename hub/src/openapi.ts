/** Serves hub/openapi.json (kept in lockstep with docs/openapi.json), with this hub's address and version. */

import document from '../openapi.json';

const DEFAULT_OPENAPI_ORIGIN = 'https://edgefetch.dev';

function isLoopbackHostname(hostname: string): boolean {
  const h = hostname.trim().toLowerCase();
  return h === '127.0.0.1' || h === 'localhost' || h === '[::1]' || h === '::1';
}

/**
 * Validates `origin` strictly via `new URL(origin).origin`, allowing only `https:` or loopback `http:` origins
 * (`127.0.0.1`, `localhost`, `[::1]`) and falling back to `https://edgefetch.dev` when malformed or untrusted.
 */
export function sanitizeOpenApiOrigin(rawOrigin?: string): string {
  if (typeof rawOrigin !== 'string' || !rawOrigin.trim()) {
    return DEFAULT_OPENAPI_ORIGIN;
  }
  try {
    const parsed = new URL(rawOrigin.trim());
    if (parsed.username || parsed.password || parsed.origin === 'null') {
      return DEFAULT_OPENAPI_ORIGIN;
    }
    if (parsed.protocol === 'https:') {
      return parsed.origin;
    }
    if (parsed.protocol === 'http:' && isLoopbackHostname(parsed.hostname)) {
      return parsed.origin;
    }
    return DEFAULT_OPENAPI_ORIGIN;
  } catch {
    return DEFAULT_OPENAPI_ORIGIN;
  }
}

function resolveOpenApiContentType(acceptHeader: string | null): string {
  const accept = (acceptHeader ?? '').toLowerCase();
  const openapiIdx = accept.indexOf('application/openapi+json');
  if (openapiIdx >= 0) {
    const jsonIdx = accept.indexOf('application/json');
    if (jsonIdx < 0 || openapiIdx < jsonIdx) {
      return 'application/openapi+json; charset=utf-8';
    }
  }
  return 'application/json; charset=utf-8';
}

export function buildOpenApiSpec(options: { origin?: string; version?: string } = {}): Record<string, unknown> {
  const spec = structuredClone(document);
  const origin = sanitizeOpenApiOrigin(options.origin);
  spec.info.version = options.version?.trim() || spec.info.version;
  spec.servers[0]!.url = origin;
  const flow = spec.components.securitySchemes.oauth2Pkce.flows.authorizationCode;
  flow.authorizationUrl = `${origin}/oauth/authorize`;
  flow.tokenUrl = `${origin}/oauth/token`;
  flow.refreshUrl = `${origin}/oauth/token`;
  return spec;
}

/**
 * Handles `GET /openapi.json`, `HEAD /openapi.json`, and `OPTIONS /openapi.json` with permissive CORS and
 * `X-Content-Type-Options: nosniff` so browser API explorers and LLM tool importers can load the spec cross-origin.
 */
export function handleOpenApiRoute(
  request: Request,
  url: URL,
  version?: string,
): Response | null {
  if (url.pathname !== '/openapi.json') {
    return null;
  }

  const corsHeaders: Record<string, string> = {
    'access-control-allow-origin': '*',
    'access-control-allow-methods': 'GET, HEAD, OPTIONS',
    'access-control-allow-headers': 'Accept, Authorization, Content-Type, X-API-Key',
    'x-content-type-options': 'nosniff',
  };

  if (request.method === 'OPTIONS') {
    return new Response(null, {
      status: 204,
      headers: {
        ...corsHeaders,
        'cache-control': 'public, max-age=86400',
      },
    });
  }

  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return Response.json(
      { error: 'method_not_allowed' },
      {
        status: 405,
        headers: {
          ...corsHeaders,
          allow: 'GET, HEAD, OPTIONS',
          'cache-control': 'no-store',
        },
      },
    );
  }

  const spec = buildOpenApiSpec({ origin: url.origin, version });
  const body = `${JSON.stringify(spec, null, 2)}\n`;
  const contentType = resolveOpenApiContentType(request.headers.get('accept'));

  return new Response(request.method === 'HEAD' ? null : body, {
    status: 200,
    headers: {
      ...corsHeaders,
      'content-type': contentType,
      'cache-control': 'public, max-age=300',
      vary: 'Accept',
    },
  });
}
