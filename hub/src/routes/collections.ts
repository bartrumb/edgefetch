/** Full-text search in a saved collection. */
import { MAX_CALL_UTF8_BYTES } from '../fetch-dispatch';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped, safeDecodeURIComponent } from '../safe-input';
import { D1FtsSearchIndex, resolveUserCollectionId } from '../search-index';
import { sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';

export async function handleCollectionSearch(c: RouteContext): Promise<Response | null> {
  const { url, request, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  const collectionSearchMatch = /^\/v1\/collections\/([^/]+)\/search$/.exec(url.pathname);
  if (collectionSearchMatch && (request.method === 'POST' || request.method === 'GET')) {
    return withRouteSpan('edgefetch.collection_search', {}, async () => {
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
      if (!env.SEARCH) {
        return Response.json(
          { error: 'search_not_configured', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 503, headers: callerHdrs },
        );
      }
      const rawCollectionId = safeDecodeURIComponent(collectionSearchMatch[1] ?? '');
      if (rawCollectionId === null) {
        return Response.json(
          {
            error: 'bad_request',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            message: 'Malformed URL path parameter',
          },
          { status: 400, headers: callerHdrs },
        );
      }
      let query = url.searchParams.get('q') ?? url.searchParams.get('query') ?? '';
      let limit = Number(url.searchParams.get('limit') ?? 10);
      let reqVisibility = url.searchParams.get('visibility') ?? '';
      if (request.method === 'POST') {
        const cappedColSearch = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
        if (!cappedColSearch.ok) {
          return Response.json(
            {
              error: cappedColSearch.error === 'too_large' ? 'payload_too_large' : 'bad_json',
              ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            },
            { status: cappedColSearch.error === 'too_large' ? 413 : 400, headers: callerHdrs },
          );
        }
        try {
          const parsed = JSON.parse(cappedColSearch.text);
          if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
            return Response.json(
              { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
              { status: 400, headers: callerHdrs },
            );
          }
          const bodyJson = parsed as { query?: unknown; q?: unknown; limit?: unknown; visibility?: unknown };
          if (typeof bodyJson.query === 'string') query = bodyJson.query;
          else if (typeof bodyJson.q === 'string') query = bodyJson.q;
          if (typeof bodyJson.limit === 'number' && Number.isFinite(bodyJson.limit)) limit = bodyJson.limit;
          if (typeof bodyJson.visibility === 'string') reqVisibility = bodyJson.visibility;
        } catch {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: callerHdrs },
          );
        }
      }
      const isPrivateColSearch = isCallerPrivate || reqVisibility.trim().toLowerCase() === 'private';
      const colHdrs = { 'cache-control': isPrivateColSearch ? 'private, no-store' : 'no-store' };
      const resolvedCol = resolveUserCollectionId(
        rawCollectionId.trim(),
        auth.userId,
        isPrivateColSearch ? 'private' : 'public',
      );
      if (!resolvedCol.ok) {
        return Response.json(
          {
            error: resolvedCol.error,
            message: resolvedCol.message,
            ...(isPrivateColSearch ? { visibility: 'private' as const } : {}),
          },
          { status: resolvedCol.status, headers: colHdrs },
        );
      }
      const idx = new D1FtsSearchIndex(env.SEARCH);
      const hits = await idx.searchCollection({
        collectionId: resolvedCol.scopedId,
        query,
        limit: Number.isFinite(limit) ? limit : 10,
      });
      return Response.json(
        {
          ok: true,
          ...(isPrivateColSearch ? { visibility: 'private' as const } : {}),
          collectionId: resolvedCol.displayId,
          query,
          hits: hits.map((h) => ({ ...h, collectionId: resolvedCol.displayId })),
        },
        { status: 200, headers: colHdrs },
      );
    });
  }

  return null;
}
