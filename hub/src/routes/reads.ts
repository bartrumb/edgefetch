/** Read-only information about the hub: capabilities, extractors, host health and search spend. */
import { listAdapters } from '../adapters';
import { queryHostGapRadar } from '../gap-radar';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { buildCapabilities } from '../capabilities';
import { sanitizeStorageUserId } from '../storage';
import { HUB_VERSION } from '../update-check';
import { readSearchSpend } from '../search-store';
import type { RouteContext } from './context';

export async function handleCapabilities(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'GET' && url.pathname === '/v1/capabilities') {
    return withRouteSpan('edgefetch.capabilities', {}, async () => {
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
      return Response.json(buildCapabilities(env, HUB_VERSION), {
        status: 200,
        headers: { 'cache-control': 'no-store' },
      });
    });
  }

  return null;
}

export async function handleExtractors(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'GET' && url.pathname === '/v1/extractors') {
    return withRouteSpan('edgefetch.extractors', {}, async () => {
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
      const category = url.searchParams.get('category') ?? undefined;
      const extractors = listAdapters(category);
      const categories: Record<string, number> = {};
      for (const ex of extractors) {
        categories[ex.category] = (categories[ex.category] ?? 0) + 1;
      }
      return Response.json(
        { ok: true, total: extractors.length, categories, extractors },
        { status: 200, headers: { 'cache-control': 'no-store' } },
      );
    });
  }

  return null;
}

/** Host health; members get an empty list. */
export async function handleHosts(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, hub } = c;

  if (request.method === 'GET' && url.pathname === '/v1/hosts') {
    return withRouteSpan('edgefetch.hosts', {}, async () => {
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
      if (auth.role !== 'owner') {
        return Response.json(
          { ok: true, visibility: 'private' as const, hosts: [] },
          { status: 200, headers: { 'cache-control': 'private, no-store' } },
        );
      }
      const rawLimit = Number(url.searchParams.get('limit') ?? 100);
      const safeLimit = Number.isFinite(rawLimit) ? Math.max(1, Math.min(500, Math.floor(rawLimit))) : 100;
      const hosts = await hub().listHostHealth(safeLimit);
      return Response.json({ ok: true, hosts }, { status: 200, headers: { 'cache-control': 'no-store' } });
    });
  }

  return null;
}

/** What the search providers cost; owners only. */
export async function handleSearchSpend(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'GET' && url.pathname === '/v1/search/spend') {
    return withRouteSpan('edgefetch.search_spend', {}, async () => {
      const auth = await authorizeMcpRequest({ request, origin: url.origin, ownerSecret: env.CALLER_TOKEN, store: oauthStore });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
        return Response.json({ error: 'insufficient_scope' }, { status: 403, headers: { 'cache-control': 'no-store' } });
      }
      if (auth.role !== 'owner') {
        return Response.json({ ok: false, error: 'owner_only' }, { status: 403, headers: { 'cache-control': 'no-store' } });
      }
      if (!env.META) return Response.json({ ok: false, error: 'meta_not_bound' }, { status: 503 });
      const rawDays = Number(url.searchParams.get('days') ?? 30);
      const days = Number.isFinite(rawDays) ? Math.max(1, Math.min(400, Math.floor(rawDays))) : 30;
      return Response.json(
        { ok: true, days, spend: await readSearchSpend(env.META, days) },
        { headers: { 'cache-control': 'no-store' } },
      );
    });
  }

  return null;
}

/** Hosts that fail often and have no adapter; members get an empty list. */
export async function handleHostGaps(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'GET' && url.pathname === '/v1/hosts/gaps') {
    return withRouteSpan('edgefetch.hosts_gaps', {}, async () => {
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
      const rawDays = Number(url.searchParams.get('days') ?? 7);
      const safeDays = Number.isFinite(rawDays) ? Math.max(1, Math.min(90, Math.floor(rawDays))) : 7;
      const rawLimit = Number(url.searchParams.get('limit') ?? 25);
      const safeLimit = Number.isFinite(rawLimit) ? Math.max(1, Math.min(100, Math.floor(rawLimit))) : 25;
      const onlyUnadapted =
        url.searchParams.get('unadapted') === 'true' || url.searchParams.get('unadapted') === '1';
      if (auth.role !== 'owner') {
        return Response.json(
          {
            ok: true,
            visibility: 'private' as const,
            configured: Boolean(env.META),
            windowDays: safeDays,
            sinceMs: Date.now() - safeDays * 86_400_000,
            hosts: [],
          },
          { status: 200, headers: { 'cache-control': 'private, no-store' } },
        );
      }
      const radar = await queryHostGapRadar({
        metaDb: env.META,
        days: safeDays,
        limit: safeLimit,
        onlyUnadapted,
      });
      return Response.json(radar, { status: 200, headers: { 'cache-control': 'no-store' } });
    });
  }

  return null;
}
