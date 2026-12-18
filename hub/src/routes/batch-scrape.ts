/** Batch scrape jobs: start, status and cancel. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from '../map-crawl';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { appendAdapterPackTrace, getActiveAdapterPackSeq } from '../pack-verify';
import { readBodyTextCapped, safeDecodeURIComponent } from '../safe-input';
import { executeScrapeCall, type ScrapeRequestPayload } from '../scrape';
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

export async function handleBatchScrapeStart(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, executeHubFetch, apiKeyVaultStore, vaultStore,
    trackedCtx,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/batch/scrape') {
    return withRouteSpan('edgefetch.batch_scrape', {}, async () => {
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
      const cappedBatch = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedBatch.ok) {
        return Response.json(
          {
            error: cappedBatch.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedBatch.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: Record<string, unknown>;
      try {
        const parsed = JSON.parse(cappedBatch.text);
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
      const batchHdrs = { 'cache-control': isPrivateReq ? 'private, no-store' : 'no-store' };
      if (hasInboundHttpCookieHeader(request) || findCallerCookieRejection(payload).rejected) {
        return Response.json(buildSessionCookieRejectedBody(isPrivateReq), {
          status: 400,
          headers: batchHdrs,
        });
      }
      if ((inFlightScrapesByUser.get(callerUserId) ?? 0) >= MAX_CONCURRENT_SCRAPES_PER_USER) {
        return userQuotaExceededResponse(
          `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
          isPrivateReq,
        );
      }
      const batchOut = await startOrExecuteBatchScrape({
        payload,
        selfHost: url.hostname,
        userId: auth.userId,
        executeScrape: async (scArgs) => {
          const releaseBatchItemSlot = tryAcquireUserConcurrencySlot(
            inFlightScrapesByUser,
            callerUserId,
            MAX_CONCURRENT_SCRAPES_PER_USER,
          );
          if (!releaseBatchItemSlot) {
            return {
              status: 429,
              body: {
                ok: false,
                ...(isPrivateReq ? { visibility: 'private' as const } : {}),
                error: 'user_quota_exceeded',
                message: `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
              },
            };
          }
          try {
            const res = await executeScrapeCall({
              payload: scArgs as ScrapeRequestPayload,
              env,
              executeHubFetch,
              selfHost: url.hostname,
              source: `batch-scrape:${auth.principal}`,
              userId: auth.userId,
              ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
              mcpVaultStore: vaultStore,
            });
            return { status: res.status, body: res.body, ...(res.retryAfter ? { retryAfter: res.retryAfter } : {}) };
          } finally {
            releaseBatchItemSlot();
          }
        },
        ...(trackedCtx?.waitUntil ? { waitUntil: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } : {}),
      });
      if (!batchOut.ok) {
        return Response.json(
          {
            ok: false,
            ...(isPrivateReq ? { visibility: 'private' as const } : {}),
            error: batchOut.error,
            message: batchOut.message,
          },
          {
            status: batchOut.status,
            headers: batchOut.status === 429 ? { ...batchHdrs, 'retry-after': '2' } : batchHdrs,
          },
        );
      }
      const batchPackSeq = getActiveAdapterPackSeq(env);
      return Response.json(
        {
          ok: true,
          packSeq: batchPackSeq,
          ...(isPrivateReq ? { visibility: 'private' as const } : {}),
          id: batchOut.job.id,
          status: batchOut.job.status,
          total: batchOut.job.total,
          completed: batchOut.job.completed,
          failed: batchOut.job.failed,
          retryable: batchOut.job.retryable,
          url: `${url.origin}/v1/batch/scrape/${batchOut.job.id}`,
          ...(payload.sync === true ? { data: batchOut.job.data, errors: batchOut.job.errors } : {}),
          ...(batchPackSeq > 0 ? { trace: appendAdapterPackTrace(undefined, batchPackSeq) } : {}),
        },
        { status: batchOut.status, headers: batchHdrs },
      );
    });
  }

  return null;
}

/** Status (GET) or cancel (DELETE). */
export async function handleBatchScrapeJob(c: RouteContext): Promise<Response | null> {
  const { url, withRouteSpan, authorizeMcpRequest, request, env, oauthStore } = c;

  const batchRouteMatch = /^\/v1\/batch\/scrape\/([^/]+)$/.exec(url.pathname);
  if (batchRouteMatch) {
    return withRouteSpan('edgefetch.batch_scrape', {}, async () => {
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
      const rawBatchId = safeDecodeURIComponent(batchRouteMatch[1] ?? '');
      if (rawBatchId === null) {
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
      const batchId = rawBatchId.trim();
      if (request.method === 'GET') {
        if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
          return Response.json(
            { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: 'insufficient_scope' },
            { status: 403, headers: callerHdrs },
          );
        }
        const job = getBatchScrapeStatus(batchId, auth.userId);
        if (!job) {
          return Response.json(
            { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: 'batch_not_found' },
            { status: 404, headers: callerHdrs },
          );
        }
        const isPrivBatch = isCallerPrivate || job.visibility === 'private';
        const { visibility: _jobVis, ...restJob } = job;
        const batchGetPackSeq = getActiveAdapterPackSeq(env);
        return Response.json(
          {
            ok: true,
            packSeq: batchGetPackSeq,
            ...(isPrivBatch ? { visibility: 'private' as const } : {}),
            ...restJob,
            ...(batchGetPackSeq > 0 ? { trace: appendAdapterPackTrace(undefined, batchGetPackSeq) } : {}),
          },
          { status: 200, headers: { 'cache-control': isPrivBatch ? 'private, no-store' : 'no-store' } },
        );
      }
      if (request.method === 'DELETE') {
        if (!auth.scopes.includes('crawl:fetch')) {
          return Response.json(
            { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: 'insufficient_scope' },
            { status: 403, headers: callerHdrs },
          );
        }
        const existingJob = getBatchScrapeStatus(batchId, auth.userId);
        const ok = cancelBatchScrape(batchId, auth.userId);
        const isPrivBatch = isCallerPrivate || existingJob?.visibility === 'private';
        return Response.json(
          { ok, ...(isPrivBatch ? { visibility: 'private' as const } : {}), id: batchId, status: 'cancelled' },
          { status: ok ? 200 : 404, headers: { 'cache-control': isPrivBatch ? 'private, no-store' : 'no-store' } },
        );
      }
      return Response.json(
        { error: 'not_found', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
        { status: 404, headers: callerHdrs },
      );
    });
  }

  return null;
}
