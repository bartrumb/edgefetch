/** The raw owner routes: `/fetch`, `/fetch/batch` and the node list at `/agents`. */
import { MAX_CALL_UTF8_BYTES, parseFetchTarget } from '../agent-hub';
import { buildDetectOnlyResponseBody, classifyDetectOnly } from '../detect-only';
import { authorizeRawCallerRequest } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import {
  type ArtifactRetention,
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
} from '../storage';
import { checkAndRecordWikipediaArticleQuota, parseWikipediaArticleUrl } from '../wikipedia';
import type { RouteContext } from './context';

export async function handleRawFetch(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, env, oauthStore, executeHubFetch } = c;

  if (request.method === 'POST' && (url.pathname === '/fetch' || url.pathname === '/fetch/batch')) {
    return withRouteSpan('edgefetch.fetch', {}, async () => {
      // Security invariant: raw `/fetch` and `/fetch/batch` take only owner-level credentials: `CALLER_TOKEN`
      // (or `CALLER_TOKEN_PREVIOUS`) or a named caller key with the `fetch` scope. OAuth user tokens (`efa_*` /
      // `efu_*`) MUST use `/v1/*` or `/mcp` where per-user ownership, header stripping, and robots policy apply.
      const rawAuth = await authorizeRawCallerRequest({
        request,
        callerToken: env.CALLER_TOKEN,
        callerTokenPrevious: env.CALLER_TOKEN_PREVIOUS,
        store: oauthStore,
        scope: 'fetch',
      });
      if (!rawAuth.ok) {
        return Response.json({ error: rawAuth.error }, { status: rawAuth.status, headers: { 'cache-control': 'no-store' } });
      }
      const parsedTarget = parseFetchTarget(url);
      if (!parsedTarget.ok) return Response.json({ error: 'bad_target', message: parsedTarget.message }, { status: 400, headers: { 'cache-control': 'no-store' } });
      const cappedFetch = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedFetch.ok) {
        return Response.json(
          { error: cappedFetch.error === 'too_large' ? 'payload_too_large' : 'bad_json' },
          { status: cappedFetch.error === 'too_large' ? 413 : 400, headers: { 'cache-control': 'no-store' } },
        );
      }
      let body = cappedFetch.text;
      try {
        const parsedRaw = JSON.parse(body);
        if (!parsedRaw || typeof parsedRaw !== 'object' || Array.isArray(parsedRaw)) {
          return Response.json({ error: 'bad_json' }, { status: 400, headers: { 'cache-control': 'no-store' } });
        }
        const parsedReq = parsedRaw as Record<string, unknown>;
        if (
          hasInboundHttpCookieHeader(request) ||
          findCallerCookieRejection(parsedReq).rejected ||
          findCallerCookieRejection(parsedReq.options).rejected
        ) {
          return Response.json(buildSessionCookieRejectedBody(false), {
            status: 400,
            headers: { 'cache-control': 'no-store' },
          });
        }
        if (url.pathname === '/fetch') {
          if (typeof parsedReq.url === 'string') {
            const detectOnlyHit = classifyDetectOnly(parsedReq.url);
            if (detectOnlyHit && !detectOnlyHit.allowJsonLdFallback) {
              return Response.json(buildDetectOnlyResponseBody(detectOnlyHit), {
                status: 422,
                headers: { 'cache-control': 'no-store' },
              });
            }
            const wikiArt = parseWikipediaArticleUrl(parsedReq.url);
            if (wikiArt) {
              const q = checkAndRecordWikipediaArticleQuota({ callerKey: 'owner', host: wikiArt.host });
              if (!q.allowed) {
                return Response.json(q.block, {
                  status: 429,
                  headers: { 'cache-control': 'no-store', 'retry-after': '60' },
                });
              }
            }
          }
        } else {
          const rawItems: unknown[] = Array.isArray(parsedReq.requests)
            ? (parsedReq.requests as unknown[])
            : Array.isArray(parsedReq.urls)
              ? (parsedReq.urls as unknown[])
              : [];
          for (const item of rawItems) {
            if (
              item &&
              typeof item === 'object' &&
              !Array.isArray(item) &&
              (findCallerCookieRejection(item).rejected ||
                findCallerCookieRejection((item as Record<string, unknown>).options).rejected)
            ) {
              return Response.json(buildSessionCookieRejectedBody(false), {
                status: 400,
                headers: { 'cache-control': 'no-store' },
              });
            }
            const rawItemUrl =
              item && typeof item === 'object' && !Array.isArray(item)
                ? (item as Record<string, unknown>).url
                : item;
            if (typeof rawItemUrl === 'string') {
              const detectOnlyHit = classifyDetectOnly(rawItemUrl);
              if (detectOnlyHit && !detectOnlyHit.allowJsonLdFallback) {
                return Response.json(buildDetectOnlyResponseBody(detectOnlyHit), {
                  status: 422,
                  headers: { 'cache-control': 'no-store' },
                });
              }
              const wikiArt = parseWikipediaArticleUrl(rawItemUrl);
              if (wikiArt) {
                const q = checkAndRecordWikipediaArticleQuota({ callerKey: 'owner', host: wikiArt.host });
                if (!q.allowed) {
                  return Response.json(q.block, {
                    status: 429,
                    headers: { 'cache-control': 'no-store', 'retry-after': '60' },
                  });
                }
              }
            }
          }
          if (Array.isArray(parsedReq.urls) && !Array.isArray(parsedReq.requests)) {
            body = JSON.stringify({
              maxSeconds: typeof parsedReq.maxSeconds === 'number' ? parsedReq.maxSeconds : 60,
              options: {
                includeBody: true,
                respectRobots: true,
                concurrency: 4,
                ...(parsedReq.options && typeof parsedReq.options === 'object' ? (parsedReq.options as object) : {}),
              },
              requests: (parsedReq.urls as unknown[]).map((u, idx) => ({
                id: `b-${idx + 1}`,
                url: String(u),
                kind: 'page',
              })),
            });
          }
        }
      } catch {
        return Response.json({ error: 'bad_json' }, { status: 400, headers: { 'cache-control': 'no-store' } });
      }
      const rawRetention = url.searchParams.get('artifacts');
      const artifactRetention: ArtifactRetention | 'off' | undefined =
        rawRetention === 'stored'
          ? 'stored'
          : rawRetention === 'transient'
            ? 'transient'
            : rawRetention === 'off'
              ? 'off'
              : undefined;
      const hydrateInline = url.searchParams.get('hydrate') !== 'false' && url.searchParams.get('hydrate') !== '0';
      const out = await executeHubFetch(
        parsedTarget.target,
        body,
        parsedTarget.site,
        'rest',
        artifactRetention,
        hydrateInline,
        undefined,
        undefined,
        true,
      );
      return new Response(out.bodyText, {
        status: out.status,
        headers: {
          'content-type': 'application/json',
          'x-crawler-via': out.via,
          'cache-control': 'no-store',
          ...(out.retryAfter ? { 'retry-after': out.retryAfter } : {}),
        },
      });
    });
  }

  return null;
}

export async function handleAgentList(c: RouteContext): Promise<Response | null> {
  const { request, url, env, oauthStore, withRouteSpan, mergeAgentsAcrossShards } = c;

  if (request.method === 'GET' && url.pathname === '/agents') {
    // Owner tokens, or a named caller key with the `admin-read` scope.
    const agentsAuth = await authorizeRawCallerRequest({
      request,
      callerToken: env.CALLER_TOKEN,
      callerTokenPrevious: env.CALLER_TOKEN_PREVIOUS,
      store: oauthStore,
      scope: 'admin-read',
    });
    if (!agentsAuth.ok) {
      return Response.json({ error: agentsAuth.error }, { status: agentsAuth.status, headers: { 'cache-control': 'no-store' } });
    }
    return withRouteSpan('edgefetch.agents', {}, async () => Response.json(await mergeAgentsAcrossShards()));
  }

  return null;
}
