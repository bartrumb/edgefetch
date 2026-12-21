/**
 * One fetch through the fleet: checks robots policy, decides what is stored, dispatches to a node, then shapes the reply
 * for the caller and records the fetch. Every route and MCP tool that fetches a page ends up here.
 */
import { tracing } from 'cloudflare:workers';
import type { HubEventInput } from '../activity-log';
import {
  type ArtifactDispatchPolicy,
  type FetchTarget,
  parseQueueWaitHeader,
  QUEUE_WAIT_HEADER,
  routeFetchToNodes,
} from '../agent-hub';
import type { Env } from '../env';
import { getActiveCallerAuthContext } from '../oauth';
import { type ActiveSpanHandle, getActiveRequestTracer, RequestTracer } from '../otel';
import { validateCallRobotsPolicy } from '../robots-bypass';
import { type ArtifactRetention, sanitizeStorageUserId } from '../storage';
import { callCoreWasmRaw } from '../wasm-bridge';
import {
  persistFetch,
  recordBypass,
  recordChildSpans,
  shapeReplyBody,
} from './hub-fetch-reply';
import type { Shards } from './shards';
import type { RequestTelemetry } from './telemetry';

type SpanAttributes = { setAttribute(k: string, v: unknown): void };

export interface HubFetchDeps {
  request: Request;
  env: Env;
  ctx: ExecutionContext | undefined;
  hub: Shards['hub'];
  dispatchAcrossShards: Shards['dispatchAcrossShards'];
  trackedCtx: RequestTelemetry['trackedCtx'];
  flushTracerWithTelemetry: RequestTelemetry['flushTracerWithTelemetry'];
  resolveEffectiveBypassAllowlist: () => Promise<string[]>;
}

/** What one fetch was asked to do, fixed before it is dispatched. */
export interface HubFetchCall extends StoragePlan {
  body: string;
  target: FetchTarget;
  site: string | undefined;
  source: string;
  crawlId: string | undefined;
  hydrateInline: boolean;
  storeMissingArtifacts: boolean;
  tenantUserId: string;
  isPrivateTenant: boolean;
  /** Allowlisted hosts whose robots.txt this call may ignore. */
  bypassedHosts: string[];
  /** Activity-log entries, written once the fetch is done. */
  pendingEvents: HubEventInput[];
}

/** The spans a dispatch reports to: Cloudflare's native one, ours, and the caller's if there is one. */
export interface DispatchSpans {
  span: SpanAttributes;
  dispatchSpan: ActiveSpanHandle;
  activeParent: ReturnType<typeof getActiveRequestTracer>;
  localTracer: RequestTracer;
  startedAtMs: number;
}

export type ExecuteHubFetch = ReturnType<typeof createHubFetch>;

interface HubFetchResult {
  status: number;
  via: string;
  bodyText: string;
  retryAfter?: string;
  stageTimingsMs?: { dispatchMs: number; hydrateR2Ms: number; totalHubMs: number; hostQueueMs?: number; nodeQueueMs?: number };
}

const refuse = (status: number, error: string, message: string): HubFetchResult => ({
  status,
  via: 'hub',
  bodyText: JSON.stringify({ error, message }),
});

export function createHubFetch(d: HubFetchDeps) {
  const { env, ctx, resolveEffectiveBypassAllowlist, flushTracerWithTelemetry, request } = d;
  const executeHubFetch = async (
    target: FetchTarget,
    body: string,
    site?: string,
    source = 'rest',
    artifactRetention?: ArtifactRetention | 'off',
    hydrateInline = true,
    collectionId?: string,
    crawlId?: string,
    // Only the direct fetch endpoints (REST /v1/fetch, MCP fetch_url/fetch_batch) ask for this. Internal
    // callers (scrape, crawl, catalog, agent) must keep seeing an artifact only when ingest owns it, because
    // `item.artifact` gates their FTS5 indexing and cache keys.
    storeMissingArtifacts = false,
  ): Promise<HubFetchResult> =>
    (tracing as unknown as { enterSpan<T>(n: string, fn: (s: { setAttribute(k: string, v: unknown): void }) => T): T }).enterSpan(
      'edgefetch.dispatch',
      async (span) => {
        const bypassAllowlist = body.includes('false') ? await resolveEffectiveBypassAllowlist() : [];
        const robotsCheck = validateCallRobotsPolicy(body, bypassAllowlist);
        if (!robotsCheck.ok) return refuse(400, robotsCheck.error, robotsCheck.message);
        const activeCaller = getActiveCallerAuthContext();
        const tenantUserId = activeCaller?.userId ? sanitizeStorageUserId(activeCaller.userId) : 'owner';
        const isPrivateTenant = tenantUserId !== 'owner' && tenantUserId !== 'anonymous';

        const { plan, refusal } = callCoreWasmRaw<StorageDecision>(
          'node_call_storage',
          {
            userId: tenantUserId,
            isMember: isPrivateTenant,
            retention: artifactRetention,
            collectionKey: collectionId,
            keepsBodies: storeMissingArtifacts,
            hasStore: Boolean(env.ARTIFACTS),
            hasIndex: Boolean(env.META),
          },
          body,
        );
        if (refusal) return refuse(refusal.status, refusal.code, refusal.message);
        const call: HubFetchCall = {
          ...plan,
          body: plan.body ?? body,
          target,
          site,
          source,
          crawlId,
          hydrateInline,
          storeMissingArtifacts,
          tenantUserId,
          isPrivateTenant,
          bypassedHosts: robotsCheck.bypassedHosts,
          pendingEvents: [],
        };

        const startedAtMs = Date.now();
        const activeParent = getActiveRequestTracer();
        const localTracer = activeParent ?? RequestTracer.fromRequest(request);

        const dispatchResult = await localTracer.run(() =>
          localTracer.withSpan(
            'edgefetch.dispatch',
            {
              kind: 2,
              startTimeMs: startedAtMs,
              attributes: {
                'crawler.target': target,
                'crawler.source': source,
              },
            },
            (dispatchSpan) => dispatchCall(d, call, { span, dispatchSpan, activeParent, localTracer, startedAtMs }),
          ),
        );

        if (!activeParent && !localTracer.suppressed && localTracer.sampled) {
          const flushPromise = flushTracerWithTelemetry(localTracer);
          if (ctx?.waitUntil) {
            ctx.waitUntil(flushPromise);
          } else {
            await flushPromise;
          }
        }
        return dispatchResult;
      },
    );
  return executeHubFetch;
}

/** What happens to the bodies of a call, decided in Go (`nodecall.Storage`). */
interface StoragePlan {
  /** The call to send instead, if it changed. */
  body?: string;
  includeBody: boolean;
  maxInlineBodyBytes?: number;
  /** Requests whose body must stay base64. */
  rawRequests: string[];
  collectionKey?: string;
  /** The retention that was asked for, and the one that applies. */
  asked?: ArtifactRetention | 'off';
  kept?: ArtifactRetention;
  policy?: ArtifactDispatchPolicy;
}

type StorageDecision = { plan: StoragePlan; refusal: { status: number; code: string; message: string } | null };

/** Sends the call to a node, then shapes, records and times the reply. */
async function dispatchCall(d: HubFetchDeps, call: HubFetchCall, spans: DispatchSpans): Promise<HubFetchResult> {
  const { env, dispatchAcrossShards, trackedCtx } = d;
  const { target, site, source, body, crawlId, policy, bypassedHosts, collectionKey, asked } = call;
  const { span, dispatchSpan, localTracer, startedAtMs } = spans;
  const trace = getActiveRequestTracer()?.getTraceHeaders() ?? localTracer.getTraceHeaders();
  const dispatchStartMs = Date.now();
  const res = await routeFetchToNodes({
    site,
    body,
    trace,
    callAgent: (b, t, s) =>
      dispatchAcrossShards(
        b,
        t,
        s,
        policy,
        bypassedHosts.length > 0 ? bypassedHosts : undefined,
      ),
  });
  const dispatchMs = Date.now() - dispatchStartMs;
  const via = res.headers.get('x-crawler-via') ?? target;
  const queueWait = parseQueueWaitHeader(res.headers.get(QUEUE_WAIT_HEADER));
  const retryAfter = res.headers.get('retry-after');
  const rawCompletedBody = await res.text();
  const { bodyText, hydrateR2Ms } = await shapeReplyBody(env, call, res.status, rawCompletedBody);
  recordBypass(res.status, bodyText, spans);

  // Move R2 manifest write + Cloudflare Workflows `INGEST.create(...)` + activity-log RPC off the
  // synchronous HTTP response path into `ctx.waitUntil(...)` whenever `env.INGEST` and `ctx.waitUntil` are bound!
  // Multi-tenant isolation: NEVER persist non-owner (`isPrivateTenant`) fetches into shared `META` (`pages`/`fetches`/`artifacts`/`documents`)!
  const runPostFetchPersistence = () => persistFetch(d, call, { status: res.status, via, rawCompletedBody, bodyText });

  if (trackedCtx?.waitUntil && ((env.INGEST && !crawlId && !collectionKey) || asked === 'off')) {
    trackedCtx.waitUntil(runPostFetchPersistence());
  } else {
    await runPostFetchPersistence();
  }

  dispatchSpan.setAttribute('crawler.via', via);
  dispatchSpan.setAttribute('http.response.status_code', res.status);
  dispatchSpan.setStatus(res.status >= 200 && res.status < 400);
  recordChildSpans(call, spans, via, bodyText);

  const totalHubMs = Date.now() - startedAtMs;
  const stageTimingsMs = {
    dispatchMs,
    hydrateR2Ms,
    totalHubMs,
    ...(queueWait ? { hostQueueMs: queueWait.hostMs, nodeQueueMs: queueWait.nodeMs } : {}),
  };
  if (queueWait) {
    for (const s of [span, dispatchSpan]) {
      s.setAttribute('edgefetch.queue.host_ms', queueWait.hostMs);
      s.setAttribute('edgefetch.queue.node_ms', queueWait.nodeMs);
    }
  }
  // This native span is the only Cloudflare copy of edgefetch.dispatch (NATIVELY_EMITTED_SPAN_NAMES):
  // carry the same link and timing attributes the native span sink adds to bridged spans.
  span.setAttribute('edgefetch.trace_id', localTracer.traceId);
  span.setAttribute('edgefetch.span_id', dispatchSpan.spanId);
  span.setAttribute('edgefetch.span.duration_ms', totalHubMs);
  span.setAttribute('edgefetch.span.status', res.status < 400 ? 'ok' : 'error');
  span.setAttribute('edgefetch.via', via);
  span.setAttribute('edgefetch.source', source.slice(0, 64));
  span.setAttribute('edgefetch.target', target);
  span.setAttribute('edgefetch.dispatch_ms', dispatchMs);
  span.setAttribute('http.response.status_code', res.status);
  return { status: res.status, via, bodyText, stageTimingsMs, ...(retryAfter ? { retryAfter } : {}) };
}
