/** `POST /v1/interact`. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import { executeInteractCall, type InteractRequestPayload } from '../scrape';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from '../storage';
import { answerOnNode, interactNeedsHub } from '../node-processing';
import type { RouteContext } from './context';
import {
  inFlightInteractsByUser,
  MAX_CONCURRENT_INTERACTS_PER_USER,
  tryAcquireUserConcurrencySlot,
  userQuotaExceededResponse,
} from './quotas';

export async function handleInteract(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, executeHubFetch, sessionSecret, hubShard, rotatedShardNames } = c;

  if (request.method === 'POST' && url.pathname === '/v1/interact') {
    return withRouteSpan('edgefetch.interact', {}, async () => {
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
      const cappedInteract = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedInteract.ok) {
        return Response.json(
          {
            error: cappedInteract.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedInteract.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: InteractRequestPayload;
      try {
        const parsed = JSON.parse(cappedInteract.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: callerHdrs },
          );
        }
        payload = parsed as InteractRequestPayload;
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
      const releaseInteractSlot = tryAcquireUserConcurrencySlot(
        inFlightInteractsByUser,
        callerUserId,
        MAX_CONCURRENT_INTERACTS_PER_USER,
      );
      if (!releaseInteractSlot) {
        return userQuotaExceededResponse(
          `Per-user concurrent interact limit (${MAX_CONCURRENT_INTERACTS_PER_USER}) exceeded.`,
          isPrivateReq,
        );
      }
      try {
        const onNode = await answerOnNode({
          env, request, url, payload: payload as unknown as Record<string, unknown>, callerUserId, needsHub: interactNeedsHub,
          shards: () => rotatedShardNames().map((n) => hubShard(n)),
        });
        if (onNode) return onNode;
        const out = await executeInteractCall({
          payload,
          env,
          executeHubFetch,
          selfHost: url.hostname,
          source: `interact:${auth.principal}`,
          principal: auth.principal,
          userId: callerUserId,
          sessionSigningSecret: sessionSecret,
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
        releaseInteractSlot();
      }
    });
  }

  return null;
}
