/** `POST /v1/search`. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from '../storage';
import { executeSearchCall, type SearchRequestPayload } from '../web-search';
import type { RouteContext } from './context';

export async function handleSearch(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, executeHubFetch } = c;

  if (request.method === 'POST' && url.pathname === '/v1/search') {
    return withRouteSpan('edgefetch.search', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
        const isPriv403 = sanitizeStorageUserId(resolveCallerUserId(auth as { userId?: string; principal?: string })) !== 'owner';
        return Response.json(
          { error: 'insufficient_scope', ...(isPriv403 ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: { 'cache-control': isPriv403 ? 'private, no-store' : 'no-store' } },
        );
      }
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      const callerHdrs = { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' };
      const cappedSearch = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedSearch.ok) {
        return Response.json(
          {
            error: cappedSearch.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedSearch.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: SearchRequestPayload;
      try {
        const parsed = JSON.parse(cappedSearch.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: callerHdrs },
          );
        }
        payload = parsed as SearchRequestPayload;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: callerHdrs },
        );
      }
      const isPrivateReq = isPrivateRequestPayload(payload, callerUserId);
      if (hasInboundHttpCookieHeader(request) || findCallerCookieRejection(payload).rejected) {
        return Response.json(buildSessionCookieRejectedBody(isPrivateReq), {
          status: 400,
          headers: { 'cache-control': isPrivateReq ? 'private, no-store' : 'no-store' },
        });
      }
      const out = await executeSearchCall({
        payload,
        env,
        executeHubFetch,
        source: `search:${auth.principal}`,
        defaultMode: 'rrf',
        userId: auth.userId,
        // crawl:read may search; only crawl:fetch may make the hub fetch caller-chosen sites (as /v1/map requires).
        allowLiveFetch: auth.scopes.includes('crawl:fetch'),
      });
      const isPrivOut = isPrivateReq || (out.body as { visibility?: string }).visibility === 'private';
      // `via` (the upstream search providers used) in the body too, matching the MCP search tool.
      return Response.json(
        { via: out.via, ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
        {
          status: out.status,
          headers: { 'cache-control': isPrivOut ? 'private, no-store' : 'no-store', 'x-crawler-via': out.via },
        },
      );
    });
  }

  return null;
}
