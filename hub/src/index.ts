/**
 * Reference Cloudflare Hub Worker + Hibernating WebSocket Durable Object (`AgentHubDO`) for EdgeFetch.
 *
 * Routing & security boundary:
 *  - Sends every fetch to the connected nodes. `agent-hub.ts` says how a node is picked.
 *  - The hub never fetches pages itself (only official-API calls that use a stored key leave from here). With no
 *    connected node a fetch fails with `503 no_agents`.
 *  - ONLY this Cloudflare Hub hosts inbound HTTP routes (`/admin`, `/mcp`, `/oauth/*`, `/fetch`, `/agents`). Edge nodes
 *    host ZERO inbound endpoints.
 *
 * This file prepares the request and tries the routes in order. The order matters: a route answers only what the ones
 * before it did not, and each route checks its own credentials.
 */
import { configureAdapterDiagnostics } from './adapter-diagnostics';
import { isCallerAuthorized } from './auth';
import type { Env } from './env';
import { applyHubSecretOverlayFromBinding } from './hub-secrets';
import { IngestWorkflow } from './ingest';
import { CrawlWorkflow } from './crawl-job';
import { annotateCallerAuthFailure, mcpAuthFailureResponse, runWithCallerAuthContext } from './oauth';
import { injectTraceHeaders } from './otel';
import { AccessPolicyDeniedSignal } from './routes/access';
import { handleAdmin, handleOAuth } from './routes/admin';
import { handleAgentRun, handleAgentStart, handleAgentTrace } from './routes/agent';
import { handleArtifactRead } from './routes/artifacts';
import { handleBatchScrapeJob, handleBatchScrapeStart } from './routes/batch-scrape';
import { handleCatalogRecords, handleCatalogStart, handleCatalogStatus } from './routes/catalog';
import { handleCompany, handleSalaries } from './routes/company';
import { handleCompat } from './routes/compat';
import { createHubContext, type HubContext, type RouteContext, withStores } from './routes/context';
import { handleCrawlJob, handleCrawlPreview, handleCrawlStart } from './routes/crawl';
import { handleIngestTab } from './routes/ingest-tab';
import { handleMcp } from './routes/mcp';
import { handleMcpCatalog, handleMcpQuery, handleMcpRegistry, handleMcpShared } from './routes/mcp-connectors';
import { handleNodeArtifactUpload, handleNodeRelayReply, handleNodeRelaySearch, handleNodeReply, handleNodeSocket } from './routes/node';
import { handleExtract, handleInteract, handleJobs, handleMap, handleScrape } from './routes/pages';
import { handlePublicRoutes } from './routes/public';
import { handleAgentList, handleRawFetch } from './routes/raw-fetch';
import { handleCapabilities, handleExtractors, handleHostGaps, handleHosts, handleSearchSpend } from './routes/reads';
import { handleCollectionSearch, handleSearch } from './routes/search';
import { runScheduled } from './scheduled';

export { AgentHubDO } from './agent-hub-do';
export { CrawlWorkflow, IngestWorkflow };

/** Open to anyone, or to a node with its token. */
const NODE_ROUTES: ReadonlyArray<(c: HubContext) => Promise<Response | null>> = [
  handlePublicRoutes,
  handleNodeSocket,
  handleNodeArtifactUpload,
  handleNodeRelayReply,
  handleNodeRelaySearch,
  handleNodeReply,
];

const ROUTES: ReadonlyArray<(c: RouteContext) => Promise<Response | null>> = [
  handleOAuth,
  handleMcp,
  handleAdmin,
  handleCapabilities,
  handleExtractors,
  handleHosts,
  handleSearchSpend,
  handleHostGaps,
  handleCompat,
  handleArtifactRead,
  handleMcpCatalog,
  handleMcpRegistry,
  handleMcpShared,
  handleMcpQuery,
  handleScrape,
  handleIngestTab,
  handleExtract,
  handleInteract,
  handleMap,
  handleSearch,
  handleCrawlPreview,
  handleBatchScrapeStart,
  handleBatchScrapeJob,
  handleAgentStart,
  handleAgentTrace,
  handleAgentRun,
  handleCrawlStart,
  handleCrawlJob,
  handleCollectionSearch,
  handleJobs,
  handleCompany,
  handleSalaries,
  handleCatalogStart,
  handleCatalogRecords,
  handleCatalogStatus,
  handleRawFetch,
  handleAgentList,
];

async function routeRequest(base: HubContext): Promise<Response> {
  for (const handle of NODE_ROUTES) {
    const res = await handle(base);
    if (res) return res;
  }
  const c = withStores(base);
  for (const handle of ROUTES) {
    const res = await handle(c);
    if (res) return res;
  }
  const { request, env, url } = base;
  if (url.pathname.startsWith('/v1/')) {
    const auth = await c.authorizeMcpRequest({
      request,
      origin: url.origin,
      ownerSecret: env.CALLER_TOKEN,
      store: c.oauthStore,
    });
    if (!auth.ok) return mcpAuthFailureResponse(auth);
    return Response.json({ error: 'not_found' }, { status: 404, headers: { 'cache-control': 'no-store' } });
  }
  if (!isCallerAuthorized(request, env.CALLER_TOKEN, env.CALLER_TOKEN_PREVIOUS)) {
    return Response.json({ error: 'unauthorized' }, { status: 401 });
  }
  return Response.json({ error: 'not_found' }, { status: 404 });
}

/** The request URL, with the configured public origin in place of the one the proxy used. */
function publicUrl(request: Request, env: Env): URL {
  const url = new URL(request.url);
  const raw = env.EDGEFETCH_PUBLIC_ORIGIN?.trim();
  if (raw && raw.length <= 2048) {
    try {
      const pub = new URL(raw);
      if ((pub.protocol === 'https:' || pub.protocol === 'http:') && !pub.username && !pub.password) {
        url.protocol = pub.protocol;
        url.host = pub.host;
      }
    } catch {
      // Bad setting: keep the request's own origin rather than failing every route.
    }
  }
  return url;
}

/** Ensures CORS responses that allow `Authorization` also allow `X-API-Key` for browser API-key callers. */
function ensureApiKeyCorsHeader(response: Response): Response {
  const allowHeaders = response.headers.get('access-control-allow-headers');
  if (!allowHeaders || /\bx-api-key\b/i.test(allowHeaders) || !/\bauthorization\b/i.test(allowHeaders)) {
    return response;
  }
  const headers = new Headers(response.headers);
  headers.set('access-control-allow-headers', `${allowHeaders}, X-API-Key`);
  return new Response(response.body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  });
}

export default {
  async fetch(request: Request, env: Env, ctx?: ExecutionContext): Promise<Response> {
    // Admin-managed provider-key overrides (hub_secrets) win over deployment env for this request. Bootstrap
    // secrets (CALLER_TOKEN, VAULT_MASTER_KEY, ...) can never be overridden, so auth is unaffected. No-op without
    // VAULT_MASTER_KEY; cached 30 s per isolate; never throws.
    const deploymentEnv: Env = env;
    configureAdapterDiagnostics(env);
    env = await applyHubSecretOverlayFromBinding(env);
    const url = publicUrl(request, env);
    const c = createHubContext({ request, url, env, deploymentEnv, ctx });
    const { rootTracer, flushTracerWithTelemetry } = c;

    let response!: Response;
    try {
      response = await rootTracer.run(() =>
        rootTracer.withSpan(
          'edgefetch.http',
          {
            kind: 2,
            attributes: {
              'http.request.method': request.method,
              'url.path': url.pathname,
            },
          },
          async (httpSpan) => {
            const res = await runWithCallerAuthContext(
              async () => {
                try {
                  return annotateCallerAuthFailure(url, await routeRequest(c));
                } catch (err) {
                  if (err instanceof AccessPolicyDeniedSignal) return err.response;
                  throw err;
                }
              },
              undefined,
              env,
            );
            httpSpan.setAttribute('http.response.status_code', res.status);
            httpSpan.setStatus(res.status < 500);
            return res;
          },
        ),
      );
    } catch (e) {
      console.error(
        JSON.stringify({
          msg: 'edgefetch.hub_unhandled_error',
          error: e instanceof Error ? e.message : String(e),
        }),
      );
      response = Response.json(
        {
          error: 'hub_unavailable',
          message: 'Internal hub error',
        },
        { status: 503, headers: { 'cache-control': 'no-store' } },
      );
    } finally {
      if (!rootTracer.suppressed && rootTracer.sampled) {
        const flushPromise = flushTracerWithTelemetry(rootTracer);
        if (ctx?.waitUntil) {
          ctx.waitUntil(flushPromise);
        } else {
          await flushPromise;
        }
      }
    }
    return injectTraceHeaders(ensureApiKeyCorsHeader(response), rootTracer);
  },

  async scheduled(_controller: ScheduledController, env: Env, _ctx?: ExecutionContext): Promise<void> {
    await runScheduled(env);
  },
};
