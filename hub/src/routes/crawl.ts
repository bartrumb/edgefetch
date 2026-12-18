/** Crawl jobs: preview, start, status and cancel. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { cancelCrawlJob, createCrawlJob, executeCrawlJob, getCrawlJobStatus, previewCrawlParams } from '../map-crawl';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { appendAdapterPackTrace, getActiveAdapterPackSeq } from '../pack-verify';
import { readBodyTextCapped, safeDecodeURIComponent } from '../safe-input';
import { resolveUserCollectionId } from '../search-index';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from '../storage';
import type { RouteContext } from './context';

export async function handleCrawlPreview(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'POST' && url.pathname === '/v1/crawl/params-preview') {
    return withRouteSpan('edgefetch.crawl', { 'edgefetch.op': 'params_preview' }, async () => {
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
      const cappedPreview = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedPreview.ok) {
        return Response.json(
          {
            error: cappedPreview.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedPreview.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: Record<string, unknown>;
      try {
        const parsed = JSON.parse(cappedPreview.text);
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
      const prev = previewCrawlParams(payload, url.hostname);
      return Response.json(
        { ...prev.body, ...(isPrivateReq ? { visibility: 'private' as const } : {}) },
        { status: prev.status, headers: { 'cache-control': isPrivateReq ? 'private, no-store' : 'no-store' } },
      );
    });
  }

  return null;
}

export async function handleCrawlStart(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, resolveEffectiveBypassAllowlist,
    executeHubFetch, trackedCtx,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/crawl') {
    return withRouteSpan('edgefetch.crawl', {}, async () => {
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
      const cappedCrawl = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedCrawl.ok) {
        return Response.json(
          {
            error: cappedCrawl.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedCrawl.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: Record<string, unknown>;
      try {
        const parsed = JSON.parse(cappedCrawl.text);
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
      const crawlHdrs = { 'cache-control': isPrivateReq ? 'private, no-store' : 'no-store' };
      if (hasInboundHttpCookieHeader(request) || findCallerCookieRejection(payload).rejected) {
        return Response.json(buildSessionCookieRejectedBody(isPrivateReq), {
          status: 400,
          headers: crawlHdrs,
        });
      }
      let displayCollectionId: string | undefined;
      if (typeof payload.collectionId === 'string' && payload.collectionId.trim()) {
        const resolvedColl = resolveUserCollectionId(payload.collectionId, auth.userId, isPrivateReq ? 'private' : 'public');
        if (!resolvedColl.ok) {
          return Response.json(
            {
              ok: false,
              ...(isPrivateReq ? { visibility: 'private' as const } : {}),
              error: resolvedColl.error,
              message: resolvedColl.message,
            },
            { status: resolvedColl.status, headers: crawlHdrs },
          );
        }
        payload = { ...payload, collectionId: resolvedColl.scopedId };
        displayCollectionId = resolvedColl.displayId;
      }
      const created = await createCrawlJob({
        payload,
        metaDb: env.META,
        selfHost: url.hostname,
        userId: auth.userId,
        robotsBypassAllowlist: await resolveEffectiveBypassAllowlist(),
      });
      if (!created.ok) {
        return Response.json(
          {
            ok: false,
            ...(isPrivateReq ? { visibility: 'private' as const } : {}),
            error: created.error,
            message: created.message,
          },
          {
            status: created.status,
            headers: created.status === 429 ? { ...crawlHdrs, 'retry-after': '2' } : crawlHdrs,
          },
        );
      }
      let startedViaWorkflow = false;
      let syncCrawlTrace: Array<Record<string, unknown>> | undefined;
      if (payload.sync !== true && env.CRAWL) {
        try {
          await env.CRAWL.create({
            id: created.crawlId,
            params: {
              crawlId: created.crawlId,
              rootUrl: created.rootUrl,
              userId: auth.userId,
              options: created.options,
              selfHost: url.hostname,
            },
          });
          startedViaWorkflow = true;
        } catch {
          startedViaWorkflow = false;
        }
      }
      if (!startedViaWorkflow) {
        const jobPromise = executeCrawlJob({
          crawlId: created.crawlId,
          rootUrl: created.rootUrl,
          userId: auth.userId,
          options: created.options,
          env,
          executeHubFetch,
          selfHost: url.hostname,
        });
        if (payload.sync === true) {
          const syncOut = await jobPromise;
          syncCrawlTrace = syncOut.trace;
        } else if (trackedCtx?.waitUntil) {
          trackedCtx.waitUntil(jobPromise);
        } else {
          await jobPromise;
        }
      }
      const crawlPackSeq = getActiveAdapterPackSeq(env);
      const mergedCrawlTrace =
        crawlPackSeq > 0 ? appendAdapterPackTrace(syncCrawlTrace, crawlPackSeq) : syncCrawlTrace;
      return Response.json(
        {
          ok: true,
          packSeq: crawlPackSeq,
          ...(isPrivateReq ? { visibility: 'private' as const } : {}),
          id: created.crawlId,
          status: payload.sync === true ? 'completed' : 'queued',
          collectionId: displayCollectionId ?? created.options.collectionId,
          url: `${url.origin}/v1/crawl/${created.crawlId}`,
          ...(mergedCrawlTrace && mergedCrawlTrace.length > 0 ? { trace: mergedCrawlTrace } : {}),
        },
        { status: payload.sync === true ? 200 : 202, headers: crawlHdrs },
      );
    });
  }

  return null;
}

/** Status (GET) or cancel (DELETE). */
export async function handleCrawlJob(c: RouteContext): Promise<Response | null> {
  const { url, withRouteSpan, authorizeMcpRequest, request, env, oauthStore } = c;

  const crawlRouteMatch = /^\/v1\/crawl\/([^/]+)$/.exec(url.pathname);
  if (crawlRouteMatch) {
    return withRouteSpan('edgefetch.crawl', {}, async () => {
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
      const rawCrawlId = safeDecodeURIComponent(crawlRouteMatch[1] ?? '');
      if (rawCrawlId === null) {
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
      const crawlId = rawCrawlId.trim();
      if (request.method === 'GET') {
        if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
          return Response.json(
            { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 403, headers: callerHdrs },
          );
        }
        const st = await getCrawlJobStatus({
          crawlId,
          metaDb: env.META,
          bucket: env.ARTIFACTS,
          offset: Number(url.searchParams.get('offset') ?? 0),
          limit: Number(url.searchParams.get('limit') ?? 25),
          userId: auth.userId,
        });
        if (!st.ok) {
          return Response.json(
            { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: st.error },
            { status: st.status, headers: callerHdrs },
          );
        }
        const isCrawlPrivate = isCallerPrivate || st.crawl.visibility === 'private';
        const crawlStatusHdrs = { 'cache-control': isCrawlPrivate ? 'private, no-store' : 'no-store' };
        const crawlPackSeq = getActiveAdapterPackSeq(env);
        return Response.json(
          { ok: true, packSeq: crawlPackSeq, ...(isCrawlPrivate ? { visibility: 'private' as const } : {}), ...st.crawl },
          { status: 200, headers: crawlStatusHdrs },
        );
      }
      if (request.method === 'DELETE') {
        if (!auth.scopes.includes('crawl:fetch')) {
          return Response.json(
            { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 403, headers: callerHdrs },
          );
        }
        const cRes = await cancelCrawlJob(crawlId, env.META, auth.userId);
        const isCrawlPrivate = isCallerPrivate || cRes.visibility === 'private';
        return Response.json(
          { ok: cRes.ok, ...(isCrawlPrivate ? { visibility: 'private' as const } : {}), id: crawlId, status: 'cancelled' },
          { status: cRes.status, headers: { 'cache-control': isCrawlPrivate ? 'private, no-store' : 'no-store' } },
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
