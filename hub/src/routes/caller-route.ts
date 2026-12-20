/** The one way into every `/v1` route: who calls, whether they may, what they sent, and who may see the answer. */
import { isPrivateRequestPayload, refuseCookies } from '../caller-input';
import { takePlaces, type UserLimit } from '../caller-limits';
import { MAX_CALL_UTF8_BYTES } from '../fetch-dispatch';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse, type UserRole } from '../oauth';
import { readBodyTextCapped, safeDecodeURIComponent } from '../safe-input';
import { sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';

type Payload = Record<string, unknown>;

/** Any one of these lets the caller in. */
const SCOPES = {
  fetch: ['crawl:fetch'],
  read: ['crawl:read', 'crawl:fetch'],
  connector: ['crawl:read', 'crawl:fetch', 'mcp:call'],
};

interface CallerRoute {
  /** The whole path; `:id` is the part the handler gets. */
  path: string;
  /** The methods answered, with what each one needs. Other methods are not this route. */
  methods: Partial<Record<'GET' | 'POST' | 'DELETE', keyof typeof SCOPES>>;
  span: string;
  /** Tells apart the operations that share a span name. */
  op?: string;
  /** `MCP_TOKEN` opens the route too. */
  mcpToken?: true;
  /** Pages are never read with a visitor's session cookies, so a request that carries any is refused, unless this says the route reads none. */
  ignoresCookies?: true;
  maxBodyBytes?: number;
  /** Every caller gets the same answer, so it is not marked as private to one. */
  sameForAll?: true;
  /** How many of these one user may have running. */
  limit?: UserLimit;
  /** For routes that a browser page of any origin may call. */
  cors?: Record<string, string>;
  /** Match `:id` across slashes and match any optional suffix case-insensitively (used by `/v1/artifacts/:id(/search)?`). */
  greedyId?: true;
}

export interface Call {
  userId: string;
  principal: string;
  role: UserRole;
  scopes: readonly string[];
  method: string;
  /** The `:id` of the path. */
  id: string;
  /** The JSON body of a POST. */
  payload: Payload;
  /** Only this caller may see the answer. */
  isPrivate: boolean;
}

interface Reply {
  status?: number;
  body: object;
  /** Who did the work, for the `x-crawler-via` header. */
  via?: string | undefined;
  retryAfter?: string | null | undefined;
  /** Private although the call itself was not, such as a stored job. */
  isPrivate?: boolean;
}

export const refusal = (status: number, error: string, message?: string): Reply => ({
  status,
  body: { ok: false, error, ...(message ? { message } : {}) },
});

function respond(reply: Reply, callIsPrivate: boolean, cors?: Record<string, string>): Response {
  const { status = 200, body, via, retryAfter } = reply;
  const isPrivate = callIsPrivate || reply.isPrivate || (body as { visibility?: unknown }).visibility === 'private';
  const wait = retryAfter || (status === 429 ? '2' : '');
  return Response.json(isPrivate ? { ...body, visibility: 'private' } : body, {
    status,
    headers: {
      ...cors,
      'cache-control': isPrivate ? 'private, no-store' : 'no-store',
      ...(via ? { 'x-crawler-via': via } : {}),
      ...(wait ? { 'retry-after': wait } : {}),
    },
  });
}

async function readPayload(request: Request, maxBytes: number): Promise<Payload | Reply> {
  const body = await readBodyTextCapped(request, maxBytes);
  if (!body.ok && body.error === 'too_large') {
    const limitText = maxBytes >= 1 << 20 ? `${maxBytes >> 20} MiB` : `${maxBytes >> 10} KiB`;
    return refusal(413, 'payload_too_large', `The body may have at most ${limitText}.`);
  }
  try {
    const parsed: unknown = JSON.parse(body.ok ? body.text : '');
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) return { payload: parsed };
  } catch {
    // Not JSON.
  }
  return refusal(400, 'bad_json', 'The body must be a JSON object.');
}

export function callerRoute(
  route: CallerRoute,
  handle: (call: Call, c: RouteContext) => Promise<Reply | Response>,
): (c: RouteContext) => Promise<Response | null> {
  const idExpr = route.greedyId ? '(.+?)' : '([^/]+)';
  const expr = route.path
    .replace(':id', idExpr)
    .replace('(/search)?', route.greedyId ? '(\\/[Ss][Ee][Aa][Rr][Cc][Hh])?' : '(/search)?');
  const pattern = new RegExp(`^${expr}$`);
  return async (c) => {
    const { request, url, env } = c;
    const scope = Object.hasOwn(route.methods, request.method) ? route.methods[request.method as 'GET'] : undefined;
    const match = scope && pattern.exec(url.pathname);
    if (!match) return null;
    return c.withRouteSpan(route.span, route.op ? { 'edgefetch.op': route.op } : {}, async () => {
      const auth = await c.authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        ...(route.mcpToken ? { mcpToken: env.MCP_TOKEN } : {}),
        store: c.oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth, route.cors);
      const { principal, role, scopes } = auth;
      const call: Call = {
        // Looked up in Go, so only for a route that asks.
        get userId() {
          return resolveCallerUserId(auth);
        },
        principal,
        role,
        scopes,
        method: request.method,
        id: '',
        payload: {},
        isPrivate: false,
      };
      const mayEnter = SCOPES[scope].some((needed) => scopes.includes(needed));
      // A refusal is about this caller, even where the answer would be the same for all.
      if (!route.sameForAll || !mayEnter) call.isPrivate = sanitizeStorageUserId(call.userId) !== 'owner';
      const answer = (reply: Reply) => respond(reply, call.isPrivate, route.cors);

      if (!mayEnter) return answer(refusal(403, 'insufficient_scope'));
      const id = safeDecodeURIComponent(match[1] ?? '');
      if (id === null) return answer(refusal(400, 'bad_request', 'Malformed URL path parameter'));
      call.id = id.trim();

      if (request.method === 'POST') {
        const read = await readPayload(request, route.maxBodyBytes ?? MAX_CALL_UTF8_BYTES);
        if (!('payload' in read)) return answer(read as Reply);
        call.payload = read.payload as Payload;
        call.isPrivate = isPrivateRequestPayload(call.payload, call.userId);
        const cookies = route.ignoresCookies ? null : refuseCookies(request, call.payload, call.isPrivate);
        if (cookies) return cookies;
      }

      const release = route.limit ? takePlaces(route.limit, call.userId) : () => undefined;
      if (!release) return answer(refusal(429, 'user_quota_exceeded', route.limit!.message));
      try {
        const reply = await handle(call, c);
        return reply instanceof Response ? reply : answer(reply);
      } finally {
        release();
      }
    });
  };
}

/** A whole number from the query string, kept between min and max. */
export function numberParam(url: URL, name: string, fallback: number, min: number, max: number): number {
  const value = Number(url.searchParams.get(name) ?? fallback);
  return Number.isFinite(value) ? Math.min(max, Math.max(min, Math.floor(value))) : fallback;
}

export const flagParam = (url: URL, name: string): boolean => ['true', '1'].includes(url.searchParams.get(name) ?? '');
