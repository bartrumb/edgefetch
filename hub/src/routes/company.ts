/** `POST /v1/company` and `POST /v1/salaries`. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import { sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';
import { inFlightScrapesByUser, MAX_CONCURRENT_SCRAPES_PER_USER, tryAcquireUserConcurrencySlot } from './quotas';
import { makeVerticalExecutors } from './vertical-executors';

export async function handleCompany(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'POST' && url.pathname === '/v1/company') {
    return withRouteSpan('edgefetch.company', {}, async () => {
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
      const capped = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!capped.ok) {
        return Response.json({ error: 'payload_too_large' }, { status: 413, headers: callerHdrs });
      }
      let args: Record<string, unknown>;
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('not an object');
        args = parsed as Record<string, unknown>;
      } catch {
        return Response.json({ error: 'invalid_json' }, { status: 400, headers: callerHdrs });
      }
      const tier = (auth as { role?: string }).role ?? (callerUserId === 'owner' ? 'owner' : 'member');
      const releaseSlot = tryAcquireUserConcurrencySlot(inFlightScrapesByUser, callerUserId, MAX_CONCURRENT_SCRAPES_PER_USER);
      if (!releaseSlot) {
        return Response.json({ ok: false, error: 'user_quota_exceeded' }, { status: 429, headers: callerHdrs });
      }
      try {
        const ex = makeVerticalExecutors(c, 'api:company', callerUserId, tier);
        const out = await ex.company(args);
        return Response.json(out.body, { status: out.status, headers: callerHdrs });
      } finally {
        releaseSlot();
      }
    });
  }

  return null;
}

export async function handleSalaries(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'POST' && url.pathname === '/v1/salaries') {
    return withRouteSpan('edgefetch.salaries', {}, async () => {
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
      const capped = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!capped.ok) {
        return Response.json({ error: 'payload_too_large' }, { status: 413, headers: callerHdrs });
      }
      let args: Record<string, unknown>;
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('not an object');
        args = parsed as Record<string, unknown>;
      } catch {
        return Response.json({ error: 'invalid_json' }, { status: 400, headers: callerHdrs });
      }
      const tier = (auth as { role?: string }).role ?? (callerUserId === 'owner' ? 'owner' : 'member');
      const releaseSlot = tryAcquireUserConcurrencySlot(inFlightScrapesByUser, callerUserId, MAX_CONCURRENT_SCRAPES_PER_USER);
      if (!releaseSlot) {
        return Response.json({ ok: false, error: 'user_quota_exceeded' }, { status: 429, headers: callerHdrs });
      }
      try {
        const ex = makeVerticalExecutors(c, 'api:salaries', callerUserId, tier);
        const out = await ex.salaries(args);
        return Response.json(out.body, { status: out.status, headers: callerHdrs });
      } finally {
        releaseSlot();
      }
    });
  }

  return null;
}
