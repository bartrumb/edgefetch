/** Shopify and WooCommerce catalogs: start, records and status. */
import { MAX_CALL_UTF8_BYTES } from '../fetch-dispatch';
import { isPrivateRequestPayload, refuseCookies } from '../caller-input';
import { executeCatalogCall, getCatalogRecords, getCatalogStatus } from '../catalog';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped, safeDecodeURIComponent } from '../safe-input';
import { type OptionalStorageBindings, sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';

export async function handleCatalogStart(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, getCachedDevTelemetrySetting, trackedCtx,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/catalog') {
    return withRouteSpan('edgefetch.catalog', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      const callerHdrs = { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' };
      if (!auth.scopes.includes('crawl:fetch')) {
        return Response.json(
          { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: callerHdrs },
        );
      }
      const cappedCat = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedCat.ok) {
        return Response.json(
          {
            error: cappedCat.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedCat.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: Record<string, unknown>;
      try {
        const parsed = JSON.parse(cappedCat.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: callerHdrs },
          );
        }
        payload = parsed as Record<string, unknown>;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: callerHdrs },
        );
      }
      const isPrivateReq = isPrivateRequestPayload(payload, callerUserId);
      const cookieRefusal = refuseCookies(request, payload, isPrivateReq);
      if (cookieRefusal) return cookieRefusal;
      const out = await executeCatalogCall({
        payload,
        env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
        askNode: c.askNode,
        source: `catalog:${auth.principal}`,
        selfHost: url.hostname,
        principal: auth.principal,
        userId: auth.userId,
        devTelemetrySetting: getCachedDevTelemetrySetting,
        ...(trackedCtx?.waitUntil ? { ctx: { waitUntil: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } } : {}),
      });
      const isPrivOut = isPrivateReq || (out.body as { visibility?: string }).visibility === 'private';
      return Response.json(
        { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
        {
          status: out.status,
          headers: {
            'cache-control': isPrivOut ? 'private, no-store' : 'no-store',
            ...(out.status === 429 ? { 'retry-after': '2' } : {}),
          },
        },
      );
    });
  }

  return null;
}

export async function handleCatalogRecords(c: RouteContext): Promise<Response | null> {
  const { url, request, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  const catalogRecordsMatch = /^\/v1\/catalog\/([^/]+)\/records$/.exec(url.pathname);
  if (catalogRecordsMatch && request.method === 'GET') {
    return withRouteSpan('edgefetch.catalog', { 'edgefetch.op': 'records' }, async () => {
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
      const rawCatalogId = safeDecodeURIComponent(catalogRecordsMatch[1] ?? '');
      if (rawCatalogId === null) {
        return Response.json(
          {
            ok: false,
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            error: 'bad_request',
            message: 'Malformed URL path parameter',
          },
          { status: 400, headers: callerHdrs },
        );
      }
      const catalogId = rawCatalogId.trim();
      const query = url.searchParams;
      const out = await getCatalogRecords({
        offset: query.get('offset') ?? 0,
        limit: query.get('limit') ?? undefined,
        vendor: query.getAll('vendor'),
        productType: query.getAll('productType'),
        availableOnly: ['true', '1'].includes(query.get('availableOnly') ?? ''),
        query: query.get('query') ?? query.get('q') ?? undefined,
        fields: query.get('fields') ?? undefined,
        catalogId,
        userId: auth.userId,
        env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      });
      const isPrivOut = isCallerPrivate || (out.body as { visibility?: string }).visibility === 'private';
      return Response.json(
        { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
        {
          status: out.status,
          headers: { 'cache-control': isPrivOut ? 'private, no-store' : 'no-store' },
        },
      );
    });
  }

  return null;
}

export async function handleCatalogStatus(c: RouteContext): Promise<Response | null> {
  const { url, request, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  const catalogStatusMatch = /^\/v1\/catalog\/([^/]+)$/.exec(url.pathname);
  if (catalogStatusMatch && request.method === 'GET') {
    return withRouteSpan('edgefetch.catalog', { 'edgefetch.op': 'status' }, async () => {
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
      const rawCatalogId = safeDecodeURIComponent(catalogStatusMatch[1] ?? '');
      if (rawCatalogId === null) {
        return Response.json(
          {
            ok: false,
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            error: 'bad_request',
            message: 'Malformed URL path parameter',
          },
          { status: 400, headers: callerHdrs },
        );
      }
      const catalogId = rawCatalogId.trim();
      const out = await getCatalogStatus({
        catalogId,
        userId: auth.userId,
        env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      });
      const isPrivOut = isCallerPrivate || (out.body as { visibility?: string }).visibility === 'private';
      return Response.json(
        { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
        {
          status: out.status,
          headers: { 'cache-control': isPrivOut ? 'private, no-store' : 'no-store' },
        },
      );
    });
  }

  return null;
}
