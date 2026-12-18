/** `POST /v1/scrape`. */
import { extractPrimaryHost, MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { tryScrapeViaConnectedMcp } from '../mcp-federation';
import { parseAllowedMcpTools, resolveCallerUserId } from '../mcp-vault';
import { nodeProcessingEnabled, processOnNode, scrapeNeedsHub } from '../node-processing';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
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

export async function handleScrape(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, rotatedShardNames, hubShard, vaultStore,
    federationPolicyOpts, safePublicFetch, executeHubFetch, apiKeyVaultStore,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/scrape') {
    return withRouteSpan('edgefetch.scrape', {}, async () => {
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
      const cappedScrape = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedScrape.ok) {
        return Response.json(
          {
            error: cappedScrape.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          {
            status: cappedScrape.error === 'too_large' ? 413 : 400,
            headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' },
          },
        );
      }
      let payload: ScrapeRequestPayload;
      try {
        const parsed = JSON.parse(cappedScrape.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' } },
          );
        }
        payload = parsed as ScrapeRequestPayload;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' } },
        );
      }
      const hasMcpCallScope = !auth.principal.startsWith('oauth:') || auth.scopes.includes('mcp:call');
      const { interact: _smuggledInteract, sessionId: _smuggledSessionId, ...cleanScrapeObj } =
        payload as unknown as Record<string, unknown>;
      const isPrivateScrapeReq = isPrivateRequestPayload(cleanScrapeObj, callerUserId);
      const hasScrapeAllowedMcpTools = cleanScrapeObj.allowedMcpTools !== undefined;
      if (
        (cleanScrapeObj.preferMcp === true || cleanScrapeObj.useConnectedMcp === true || hasScrapeAllowedMcpTools) &&
        !hasMcpCallScope
      ) {
        return Response.json(
          {
            ok: false,
            ...(isPrivateScrapeReq ? { visibility: 'private' } : {}),
            error: 'insufficient_scope',
            message: 'Scope mcp:call is required to route scrape through connected MCP servers.',
          },
          { status: 403, headers: { 'cache-control': isPrivateScrapeReq ? 'private, no-store' : 'no-store' } },
        );
      }
      // Node processing: an owner-level scrape that needs nothing hub-only is answered by a node's
      // built-in Go hub. With no eligible node, or the switch off, it is processed here.
      if (nodeProcessingEnabled(env) && scrapeNeedsHub(cleanScrapeObj, callerUserId) === null) {
        const fwdHeaders = new Headers({ 'content-type': 'application/json' });
        for (const h of ['accept', 'traceparent', 'tracestate']) {
          const v = request.headers.get(h);
          if (v) fwdHeaders.set(h, v);
        }
        const onNode = await processOnNode({
          shards: rotatedShardNames(extractPrimaryHost(cleanScrapeObj.url) ?? undefined).map((n) => hubShard(n)),
          url,
          method: 'POST',
          headers: fwdHeaders,
          bodyText: JSON.stringify(cleanScrapeObj),
        });
        if (onNode) return onNode;
      }
      if (hasScrapeAllowedMcpTools) {
        const parsedAllowed = parseAllowedMcpTools(cleanScrapeObj.allowedMcpTools);
        if (!parsedAllowed.ok) {
          return Response.json(
            {
              ok: false,
              ...(isPrivateScrapeReq ? { visibility: 'private' } : {}),
              error: parsedAllowed.error,
              message: parsedAllowed.message,
            },
            { status: 400, headers: { 'cache-control': isPrivateScrapeReq ? 'private, no-store' : 'no-store' } },
          );
        }
      }
      const releaseScrapeSlot = tryAcquireUserConcurrencySlot(
        inFlightScrapesByUser,
        callerUserId,
        MAX_CONCURRENT_SCRAPES_PER_USER,
      );
      if (!releaseScrapeSlot) {
        return userQuotaExceededResponse(
          `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
          isPrivateScrapeReq,
        );
      }
      try {
        const cookieRejection = findCallerCookieRejection(cleanScrapeObj);
        if (cookieRejection.rejected) {
          return Response.json(buildSessionCookieRejectedBody(isPrivateScrapeReq), {
            status: 400,
            headers: { 'cache-control': isPrivateScrapeReq ? 'private, no-store' : 'no-store' },
          });
        }
        if (cleanScrapeObj.auth || cleanScrapeObj.preferMcp === true || callerUserId !== 'owner') {
          cleanScrapeObj.visibility = 'private';
        }
        const cleanPayload = cleanScrapeObj as ScrapeRequestPayload;
        if (
          hasMcpCallScope &&
          typeof cleanPayload.url === 'string' &&
          cleanPayload.url.trim() &&
          cleanScrapeObj.useConnectedMcp !== false
        ) {
          const mcpOut = await tryScrapeViaConnectedMcp({
            userId: callerUserId,
            targetUrl: cleanPayload.url.trim(),
            ...(typeof cleanPayload.query === 'string' ? { query: cleanPayload.query } : {}),
            preferMcp: cleanScrapeObj.preferMcp === true,
            requireExplicitReadOnlyHint: true,
            ...(hasScrapeAllowedMcpTools
              ? { allowedMcpTools: cleanScrapeObj.allowedMcpTools as ReadonlyArray<string> }
              : {}),
            vaultStore,
            ...federationPolicyOpts(),
            vaultMasterKey: env.VAULT_MASTER_KEY,
            fetchFn: safePublicFetch,
            selfHost: url.hostname,
          });
          if (mcpOut) {
            return Response.json(mcpOut.body, {
              status: mcpOut.status,
              headers: {
                'cache-control': 'private, no-store',
                'x-crawler-via': mcpOut.via,
              },
            });
          }
        }
        const out = await executeScrapeCall({
          payload: cleanPayload,
          env,
          executeHubFetch,
          selfHost: url.hostname,
          source: `scrape:${auth.principal}`,
          userId: auth.userId,
          ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
          mcpVaultStore: vaultStore,
        });
        const isPrivateScrape =
          (out.body as { visibility?: string }).visibility === 'private' ||
          isPrivateRequestPayload(cleanPayload, callerUserId);
        // `via` in the body as well as the header, matching the MCP scrape tool, for clients that read JSON only.
        return Response.json({ via: out.via, ...out.body }, {
          status: out.status,
          headers: {
            'cache-control': isPrivateScrape ? 'private, no-store' : 'no-store',
            'x-crawler-via': out.via,
            ...(out.retryAfter ? { 'retry-after': out.retryAfter } : {}),
          },
        });
      } finally {
        releaseScrapeSlot();
      }
    });
  }

  return null;
}
