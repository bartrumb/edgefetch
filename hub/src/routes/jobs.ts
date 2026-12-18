/** `POST /v1/jobs`. */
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
import type { RouteContext } from './context';
import {
  inFlightScrapesByUser,
  MAX_CONCURRENT_SCRAPES_PER_USER,
  tryAcquireUserConcurrencySlot,
  userQuotaExceededResponse,
} from './quotas';

export async function handleJobs(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, askNode,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/jobs') {
    return withRouteSpan('edgefetch.jobs', {}, async () => {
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
      const cappedJobs = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedJobs.ok) {
        return Response.json(
          {
            error: cappedJobs.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedJobs.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: Record<string, unknown>;
      try {
        const parsed = JSON.parse(cappedJobs.text);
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
      if (hasInboundHttpCookieHeader(request) || findCallerCookieRejection(payload).rejected) {
        return Response.json(buildSessionCookieRejectedBody(isPrivateReq), {
          status: 400,
          headers: { 'cache-control': isPrivateReq ? 'private, no-store' : 'no-store' },
        });
      }
      const releaseScrapeSlot = tryAcquireUserConcurrencySlot(
        inFlightScrapesByUser,
        callerUserId,
        MAX_CONCURRENT_SCRAPES_PER_USER,
      );
      if (!releaseScrapeSlot) {
        return userQuotaExceededResponse(
          `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
          isPrivateReq,
        );
      }
      try {
        const out = await askNode({ path: '/v1/jobs', payload, userId: callerUserId, source: `jobs:${auth.principal}` });
        const isPrivOut = isPrivateReq || (out.body as { visibility?: string }).visibility === 'private';
        return Response.json(
          { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
          {
            status: out.status,
            headers: {
              'cache-control': isPrivOut ? 'private, no-store' : 'no-store',
              ...(out.retryAfter ? { 'retry-after': out.retryAfter } : out.status === 429 ? { 'retry-after': '2' } : {}),
            },
          },
        );
      } finally {
        releaseScrapeSlot();
      }
    });
  }

  return null;
}
