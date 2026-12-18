/** `POST /v1/extract`. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import {
  countExtractPayloadUrls,
  MAX_CONCURRENT_EXTRACT_URLS_PER_USER,
  MAX_CONCURRENT_EXTRACTS_PER_USER,
  tryAcquireUserExtractSlots,
} from '../map-crawl';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { answerOnNode } from '../node-processing';
import { readBodyTextCapped } from '../safe-input';
import { executeExtractCall, type ExtractRequestPayload } from '../search-index';
import {
  buildSessionCookieRejectedBody,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from '../storage';
import type { RouteContext } from './context';
import { userQuotaExceededResponse } from './quotas';

export async function handleExtract(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, executeHubFetch, apiKeyVaultStore, vaultStore,
    rotatedShardNames, hubShard,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/extract') {
    return withRouteSpan('edgefetch.extract', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      if (!auth.scopes.includes('crawl:fetch')) {
        return Response.json(
          {
            error: 'insufficient_scope',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: 403, headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' } },
        );
      }
      if (hasInboundHttpCookieHeader(request)) {
        return Response.json(buildSessionCookieRejectedBody(isCallerPrivate), {
          status: 400,
          headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' },
        });
      }
      const cappedExtract = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedExtract.ok) {
        return Response.json(
          {
            error: cappedExtract.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          {
            status: cappedExtract.error === 'too_large' ? 413 : 400,
            headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' },
          },
        );
      }
      let payload: ExtractRequestPayload;
      try {
        const parsed = JSON.parse(cappedExtract.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' } },
          );
        }
        payload = parsed as ExtractRequestPayload;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' } },
        );
      }
      const rawPayloadObj = payload as unknown as Record<string, unknown>;
      const isPrivateExtractReq = isPrivateRequestPayload(rawPayloadObj, callerUserId);
      const hasInvalidUrls =
        !Array.isArray(rawPayloadObj.urls) || rawPayloadObj.urls.length === 0 || rawPayloadObj.urls.length > 20;
      const releaseExtractSlots = hasInvalidUrls
        ? () => undefined
        : tryAcquireUserExtractSlots(callerUserId, countExtractPayloadUrls(rawPayloadObj));
      if (!releaseExtractSlots) {
        return userQuotaExceededResponse(
          `Per-user concurrent extract limit (${MAX_CONCURRENT_EXTRACTS_PER_USER} requests / ${MAX_CONCURRENT_EXTRACT_URLS_PER_USER} URLs) exceeded.`,
          isPrivateExtractReq,
        );
      }
      try {
        const onNode = await answerOnNode({
          env, request, url, payload: rawPayloadObj, callerUserId,
          shards: () => rotatedShardNames().map((n) => hubShard(n)),
        });
        if (onNode) return onNode;
        const out = await executeExtractCall({
          payload,
          env,
          executeHubFetch,
          selfHost: url.hostname,
          source: `extract:${auth.principal}`,
          userId: callerUserId,
          ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
          mcpVaultStore: vaultStore,
        });
        const isPrivateExtract =
          (out.body as { visibility?: string }).visibility === 'private' || isPrivateExtractReq;
        return Response.json(out.body, {
          status: out.status,
          headers: {
            'cache-control': isPrivateExtract ? 'private, no-store' : 'no-store',
            'x-crawler-via': out.via,
            ...(out.retryAfter ? { 'retry-after': out.retryAfter } : {}),
          },
        });
      } finally {
        releaseExtractSlots();
      }
    });
  }

  return null;
}
