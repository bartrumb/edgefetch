/** `POST /v1/map`. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import {
  executeMapCall,
  type MapRequestPayload,
  MAX_CONCURRENT_MAPS_PER_USER,
  tryAcquireUserMapSlot,
} from '../map-crawl';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { answerOnNode } from '../node-processing';
import { readBodyTextCapped } from '../safe-input';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from '../storage';
import type { RouteContext } from './context';
import { userQuotaExceededResponse } from './quotas';

export async function handleMap(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, executeHubFetch, rotatedShardNames, hubShard } = c;

  if (request.method === 'POST' && url.pathname === '/v1/map') {
    return withRouteSpan('edgefetch.map', {}, async () => {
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
      const cappedMap = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedMap.ok) {
        return Response.json(
          {
            error: cappedMap.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedMap.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: MapRequestPayload;
      try {
        const parsed = JSON.parse(cappedMap.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: callerHdrs },
          );
        }
        payload = parsed as MapRequestPayload;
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
      const releaseMapSlot = tryAcquireUserMapSlot(callerUserId);
      if (!releaseMapSlot) {
        return userQuotaExceededResponse(
          `Per-user concurrent map limit (${MAX_CONCURRENT_MAPS_PER_USER}) exceeded.`,
          isPrivateReq,
        );
      }
      try {
        const onNode = await answerOnNode({
          env, request, url, payload: payload as unknown as Record<string, unknown>, callerUserId,
          shards: () => rotatedShardNames().map((n) => hubShard(n)),
        });
        if (onNode) return onNode;
        const out = await executeMapCall({
          payload,
          executeHubFetch,
          selfHost: url.hostname,
          source: `map:${auth.principal}`,
          env,
        });
        const isPrivOut = isPrivateReq || (out.body as { visibility?: string }).visibility === 'private';
        return Response.json(
          { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
          {
            status: out.status,
            headers: { 'cache-control': isPrivOut ? 'private, no-store' : 'no-store', 'x-crawler-via': out.via },
          },
        );
      } finally {
        releaseMapSlot();
      }
    });
  }

  return null;
}
