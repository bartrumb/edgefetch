/** The Firecrawl- and Tavily-compatible routes: access rules and quota here, the translation in `../compat`. */
import { loadAccessPolicySnapshot } from '../access-policy';
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { handleCompatRoutes } from '../compat';
import { resolveCallerUserId } from '../mcp-vault';
import { getActiveRequestTracer } from '../otel';
import { readBodyTextCapped } from '../safe-input';
import { isPrivateRequestPayload, sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';
import {
  inFlightScrapesByUser,
  MAX_CONCURRENT_SCRAPES_PER_USER,
  tryAcquireUserConcurrencySlot,
  userQuotaExceededResponse,
} from './quotas';
import { wrapSseResponseWithFlush } from './telemetry';

function resolveCompatSpanMeta(pathname: string): { spanName: string; flavor: 'firecrawl_v2' | 'tavily' } | null {
  if (pathname.startsWith('/compat/tavily/')) {
    if (pathname === '/compat/tavily/search') return { spanName: 'edgefetch.search', flavor: 'tavily' };
    if (pathname === '/compat/tavily/extract') return { spanName: 'edgefetch.extract', flavor: 'tavily' };
    if (pathname === '/compat/tavily/map') return { spanName: 'edgefetch.map', flavor: 'tavily' };
    return { spanName: 'edgefetch.compat', flavor: 'tavily' };
  }
  let sub: string | null = null;
  if (pathname.startsWith('/v2/')) sub = pathname.slice('/v2'.length);
  else if (pathname.startsWith('/compat/firecrawl/v2/')) sub = pathname.slice('/compat/firecrawl/v2'.length);
  if (sub === null) return null;
  if (sub === '/scrape') return { spanName: 'edgefetch.scrape', flavor: 'firecrawl_v2' };
  if (sub === '/extract' || sub.startsWith('/extract/')) return { spanName: 'edgefetch.extract', flavor: 'firecrawl_v2' };
  if (sub === '/map') return { spanName: 'edgefetch.map', flavor: 'firecrawl_v2' };
  if (sub === '/crawl' || sub.startsWith('/crawl/')) return { spanName: 'edgefetch.crawl', flavor: 'firecrawl_v2' };
  if (sub === '/batch/scrape' || sub.startsWith('/batch/scrape/')) return { spanName: 'edgefetch.batch_scrape', flavor: 'firecrawl_v2' };
  if (sub === '/search') return { spanName: 'edgefetch.search', flavor: 'firecrawl_v2' };
  if (sub === '/agent' || sub.startsWith('/agent/')) return { spanName: 'edgefetch.agent', flavor: 'firecrawl_v2' };
  return { spanName: 'edgefetch.compat', flavor: 'firecrawl_v2' };
}

export async function handleCompat(c: RouteContext): Promise<Response | null> {
  const {
    url, withRouteSpan, accessPolicyStore, accessPolicyCacheKey, authorizeMcpRequest, request, env, oauthStore,
    trackedCtx, flushTracerWithTelemetry, rootTracer, vaultStore, apiKeyVaultStore, executeHubFetch, ctx,
  } = c;

  const compatMeta = resolveCompatSpanMeta(url.pathname);
  if (compatMeta) {
    const compatRes = await withRouteSpan(compatMeta.spanName, { 'edgefetch.compat': compatMeta.flavor }, async () => {
      // Compat aliases authenticate inside handleCompatRoutes; when any access rule exists, pre-authorize through
      // the policy-gated authorizer so /v2 and /compat/* can't bypass a /v1 route rule (throws -> 403).
      const compatPolicyStore = accessPolicyStore();
      if (compatPolicyStore) {
        const compatSnap = await loadAccessPolicySnapshot({ store: compatPolicyStore, cacheKey: accessPolicyCacheKey }).catch(
          () => null,
        );
        if (!compatSnap || compatSnap.rules.length > 0) {
          await authorizeMcpRequest({
            request,
            origin: url.origin,
            ownerSecret: env.CALLER_TOKEN,
            ...(env.MCP_TOKEN ? { mcpToken: env.MCP_TOKEN } : {}),
            store: oauthStore,
          });
        }
      }
      let releaseCompatScrapeSlot: (() => void) | null = null;
      let preReadBody:
        | { ok: true; text: string; byteLength: number }
        | { ok: false; error: 'too_large' | 'read_error' }
        | undefined;
      if (
        request.method === 'POST' &&
        (compatMeta.spanName === 'edgefetch.scrape' || compatMeta.spanName === 'edgefetch.batch_scrape')
      ) {
        const preAuth = await authorizeMcpRequest({
          request,
          origin: url.origin,
          ownerSecret: env.CALLER_TOKEN,
          ...(env.MCP_TOKEN ? { mcpToken: env.MCP_TOKEN } : {}),
          store: oauthStore,
        });
        if (preAuth.ok && preAuth.scopes.includes('crawl:fetch')) {
          const callerUid = resolveCallerUserId(preAuth as { userId?: string; principal?: string });
          let parsedPreBody: Record<string, unknown> | null = null;
          let preBodyParsedAttempted = false;
          const readPreBodyOnce = async (): Promise<Record<string, unknown> | null> => {
            if (!preReadBody) {
              preReadBody = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
            }
            if (!preBodyParsedAttempted) {
              preBodyParsedAttempted = true;
              if (preReadBody.ok) {
                try {
                  const rawParsed = JSON.parse(preReadBody.text);
                  if (rawParsed && typeof rawParsed === 'object' && !Array.isArray(rawParsed)) {
                    parsedPreBody = rawParsed as Record<string, unknown>;
                  }
                } catch {
                  // let compat handler return 400
                }
              }
            }
            return parsedPreBody;
          };
          const resolveCompatPrePrivate = async (): Promise<boolean> => {
            if (sanitizeStorageUserId(callerUid) !== 'owner') return true;
            const parsed = await readPreBodyOnce();
            return isPrivateRequestPayload(parsed, callerUid);
          };
          const hasMcpCallScope = !preAuth.principal.startsWith('oauth:') || preAuth.scopes.includes('mcp:call');
          if (!hasMcpCallScope && compatMeta.spanName === 'edgefetch.scrape') {
            const parsed = await readPreBodyOnce();
            if (parsed && (parsed.preferMcp === true || parsed.useConnectedMcp === true)) {
              const isPriv = isPrivateRequestPayload(parsed, callerUid);
              return Response.json(
                {
                  ok: false,
                  success: false,
                  ...(isPriv ? { visibility: 'private' as const } : {}),
                  error: 'insufficient_scope',
                  message: 'Scope mcp:call is required to route scrape through connected MCP servers.',
                },
                { status: 403, headers: { 'cache-control': isPriv ? 'private, no-store' : 'no-store' } },
              );
            }
          }
          if (compatMeta.spanName === 'edgefetch.scrape') {
            releaseCompatScrapeSlot = tryAcquireUserConcurrencySlot(
              inFlightScrapesByUser,
              callerUid,
              MAX_CONCURRENT_SCRAPES_PER_USER,
            );
            if (!releaseCompatScrapeSlot) {
              const isPriv = await resolveCompatPrePrivate();
              void request.body?.cancel().catch(() => undefined);
              return userQuotaExceededResponse(
                `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
                isPriv,
              );
            }
          } else if ((inFlightScrapesByUser.get(callerUid) ?? 0) >= MAX_CONCURRENT_SCRAPES_PER_USER) {
            const isPriv = await resolveCompatPrePrivate();
            void request.body?.cancel().catch(() => undefined);
            return userQuotaExceededResponse(
              `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
              isPriv,
            );
          }
        }
      }
      try {
        const compatWaitUntil = trackedCtx?.waitUntil
          ? (p: Promise<unknown>) => trackedCtx.waitUntil(p)
          : (p: Promise<unknown>) => {
              void p
                .catch(() => undefined)
                .finally(() => flushTracerWithTelemetry(rootTracer).catch(() => false));
            };
        const res = await handleCompatRoutes({
          request,
          url,
          env,
          oauthStore,
          vaultStore,
          ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
          executeHubFetch,
          waitUntil: compatWaitUntil,
          tracer: getActiveRequestTracer() ?? rootTracer,
          ...(preReadBody ? { preReadBody } : {}),
        });
        if (res && (res.headers.get('content-type') ?? '').toLowerCase().includes('text/event-stream')) {
          return wrapSseResponseWithFlush(res, () => {
            const p = flushTracerWithTelemetry(rootTracer);
            if (ctx?.waitUntil) ctx.waitUntil(p);
            return p;
          });
        }
        if (res && res.status === 429 && !res.headers.get('retry-after')) {
          const hdrs = new Headers(res.headers);
          hdrs.set('retry-after', '2');
          return new Response(res.body, { status: 429, statusText: res.statusText, headers: hdrs });
        }
        return res ?? Response.json({ success: false, error: 'not_found' }, { status: 404 });
      } finally {
        releaseCompatScrapeSlot?.();
      }
    });
    if (compatRes) return compatRes;
  }

  return null;
}
