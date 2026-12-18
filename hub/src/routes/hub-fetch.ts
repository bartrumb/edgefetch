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
import { MAX_ARTIFACT_SET_BYTES } from '../artifact-set';
import type { Env } from '../env';
import type { AskNode } from '../node-processing';
import { getActiveCallerAuthContext } from '../oauth';
import { type ActiveSpanHandle, getActiveRequestTracer, RequestTracer } from '../otel';
import { validateCallRobotsPolicy } from '../overflow';
import { resolveUserCollectionId } from '../search-index';
import { type ArtifactRetention, MAX_ARTIFACT_CONTENT_BYTES, sanitizeStorageUserId } from '../storage';
import {
  annotateReply,
  persistFetch,
  recordChildSpans,
  recordReplyAttributes,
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
  askNode: AskNode;
  trackedCtx: RequestTelemetry['trackedCtx'];
  flushTracerWithTelemetry: RequestTelemetry['flushTracerWithTelemetry'];
  resolveEffectiveBypassAllowlist: () => Promise<string[]>;
}

/** What one fetch was asked to do, fixed before it is dispatched. */
export interface HubFetchCall extends CallOptions, StoragePlan {
  target: FetchTarget;
  site: string | undefined;
  source: string;
  crawlId: string | undefined;
  hydrateInline: boolean;
  storeMissingArtifacts: boolean;
  tenantUserId: string;
  isPrivateTenant: boolean;
  bypassAllowlist: string[];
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
  ) =>
    (tracing as unknown as { enterSpan<T>(n: string, fn: (s: { setAttribute(k: string, v: unknown): void }) => T): T }).enterSpan(
      'edgefetch.dispatch',
      async (span) => {
        const bypassAllowlist = body.includes('false') ? await resolveEffectiveBypassAllowlist() : [];
        const robotsCheck = validateCallRobotsPolicy(body, bypassAllowlist);
        if (!robotsCheck.ok) {
          return {
            status: 400,
            via: 'hub',
            bodyText: JSON.stringify({ error: robotsCheck.error, message: robotsCheck.message }),
            retryAfter: undefined as string | undefined,
            stageTimingsMs: undefined as
              | { dispatchMs: number; hydrateR2Ms: number; totalHubMs: number; hostQueueMs?: number; nodeQueueMs?: number }
              | undefined,
          };
        }
        const activeCaller = getActiveCallerAuthContext();
        const tenantUserId = activeCaller?.userId ? sanitizeStorageUserId(activeCaller.userId) : 'owner';
        const isPrivateTenant = tenantUserId !== 'owner' && tenantUserId !== 'anonymous';

        const options = readCallOptions(env, body, { tenantUserId, isPrivateTenant, artifactRetention, storeMissingArtifacts });
        const plan = planStorage(env, options, { tenantUserId, isPrivateTenant, artifactRetention, collectionId });
        const call: HubFetchCall = {
          ...options,
          ...plan,
          target,
          site,
          source,
          crawlId,
          hydrateInline,
          storeMissingArtifacts,
          tenantUserId,
          isPrivateTenant,
          bypassAllowlist,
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
  return Object.assign(executeHubFetch, { askNode: d.askNode });
}

/** The parts of the call body that the hub acts on itself. */
interface CallOptions {
  /** The call as sent to the node; `storeLarge` may have been switched on. */
  body: string;
  wantsIncludeBody: boolean;
  maxInlineBodyBytesOpt: number | undefined;
  bodyRetentionOpt: ArtifactRetention | 'off' | undefined;
  bodyCollectionId: string | undefined;
  mayStoreSets: boolean;
  wantsPrivateSet: boolean;
  /** Requests whose body must stay base64. */
  rawBase64RequestIds: Set<string>;
}

interface StorageRequest {
  tenantUserId: string;
  isPrivateTenant: boolean;
  artifactRetention: ArtifactRetention | 'off' | undefined;
}

function readCallOptions(env: Env, body: string, p: StorageRequest & { storeMissingArtifacts: boolean }): CallOptions {
  const { tenantUserId, isPrivateTenant, artifactRetention, storeMissingArtifacts } = p;
  let wantsIncludeBody = false;
  let maxInlineBodyBytesOpt: number | undefined;
  let bodyRetentionOpt: ArtifactRetention | 'off' | undefined;
  let bodyCollectionId: string | undefined;
  let mayStoreSets = false;
  let wantsPrivateSet = false;
  let bodyChanged = false;
  const rawBase64RequestIds = new Set<string>();
  try {
    const parsedCall = JSON.parse(body) as {
      options?: {
        includeBody?: boolean;
        maxInlineBodyBytes?: number;
        artifactRetention?: string;
        collectionId?: string;
      };
      requests?: Array<{
        id?: unknown;
        kind?: unknown;
        formats?: unknown;
        storeLarge?: unknown;
        siteDoc?: unknown;
      }>;
    };
    wantsIncludeBody = Boolean(parsedCall.options?.includeBody);
    if (
      typeof parsedCall.options?.maxInlineBodyBytes === 'number' &&
      Number.isFinite(parsedCall.options.maxInlineBodyBytes) &&
      parsedCall.options.maxInlineBodyBytes > 0
    ) {
      maxInlineBodyBytesOpt = Math.floor(parsedCall.options.maxInlineBodyBytes);
    }
    const rawOptRet = parsedCall.options?.artifactRetention;
    if (rawOptRet === 'stored' || rawOptRet === 'transient' || rawOptRet === 'off') {
      bodyRetentionOpt = rawOptRet;
    }
    const rawColl = parsedCall.options?.collectionId;
    if (typeof rawColl === 'string' && rawColl.trim()) {
      const resolvedBodyColl = resolveUserCollectionId(
        rawColl.trim(),
        tenantUserId,
        isPrivateTenant ? 'private' : 'public',
      );
      if (resolvedBodyColl.ok) {
        bodyCollectionId = resolvedBodyColl.scopedId;
      }
    }
    if (Array.isArray(parsedCall.requests)) {
      const storesLarge = storeMissingArtifacts && wantsIncludeBody;
      for (const reqItem of parsedCall.requests) {
        if (!reqItem || typeof reqItem !== 'object') continue;
        // A private scrape turns retention off and still asks to keep a large file, for its caller only.
        wantsPrivateSet ||= !storeMissingArtifacts && artifactRetention === 'off' && reqItem.storeLarge === true;
        // A body over the byte cap is stored as an artifact set instead of failing with too_large.
        // So is the raw feed a site adapter turned into a document on the node.
        if (env.ARTIFACTS && reqItem.storeLarge !== true && (storesLarge || reqItem.siteDoc)) {
          reqItem.storeLarge = true;
          bodyChanged = true;
        }
        mayStoreSets ||= reqItem.storeLarge === true;
        if (typeof reqItem.id !== 'string' || !reqItem.id) continue;
        const isBinaryKind = reqItem.kind === 'binary';
        const hasRawBase64Format =
          Array.isArray(reqItem.formats) &&
          reqItem.formats.some((f) => f === 'rawBase64' || f === 'base64');
        if (isBinaryKind || hasRawBase64Format) {
          rawBase64RequestIds.add(reqItem.id);
        }
      }
      if (bodyChanged) body = JSON.stringify(parsedCall);
    }
  } catch {
    wantsIncludeBody = false;
  }
  return {
    body,
    wantsIncludeBody,
    maxInlineBodyBytesOpt,
    bodyRetentionOpt,
    bodyCollectionId,
    mayStoreSets,
    wantsPrivateSet,
    rawBase64RequestIds,
  };
}

/** Where the fetched body may be kept, and for how long. */
interface StoragePlan {
  resolvedCollectionId: string | undefined;
  effectiveRetentionPref: ArtifactRetention | 'off' | undefined;
  resolvedRetention: ArtifactRetention | undefined;
  artifactPolicy: ArtifactDispatchPolicy | undefined;
}

function planStorage(env: Env, options: CallOptions, p: StorageRequest & { collectionId: string | undefined }): StoragePlan {
  const { tenantUserId, isPrivateTenant, artifactRetention, collectionId } = p;
  const { bodyCollectionId, bodyRetentionOpt, wantsIncludeBody, mayStoreSets, wantsPrivateSet } = options;
  const resolvedCollectionId = collectionId ?? bodyCollectionId;
  const effectiveRetentionPref = artifactRetention ?? bodyRetentionOpt ?? (resolvedCollectionId && env.ARTIFACTS && env.META ? 'stored' : undefined);
  const resolvedRetention: ArtifactRetention | undefined =
    effectiveRetentionPref === 'off'
      ? undefined
      : effectiveRetentionPref ?? (env.ARTIFACTS && wantsIncludeBody ? 'transient' : undefined);
  const setPolicy = mayStoreSets ? { sets: { maxBytes: MAX_ARTIFACT_SET_BYTES } } : {};
  const artifactPolicy: ArtifactDispatchPolicy | undefined =
    env.ARTIFACTS && wantsPrivateSet && wantsIncludeBody
      ? {
          mode: 'sets',
          retention: 'transient',
          maxContentBytes: MAX_ARTIFACT_CONTENT_BYTES,
          ...setPolicy,
          setUserId: tenantUserId,
        }
      : !env.ARTIFACTS || !resolvedRetention || !(wantsIncludeBody || effectiveRetentionPref === 'stored')
      ? undefined
      : !isPrivateTenant
        ? { mode: 'r2', retention: resolvedRetention, maxContentBytes: MAX_ARTIFACT_CONTENT_BYTES, ...setPolicy }
        : mayStoreSets
          ? {
              mode: 'sets',
              retention: resolvedRetention,
              maxContentBytes: MAX_ARTIFACT_CONTENT_BYTES,
              ...setPolicy,
              setUserId: tenantUserId,
            }
          : undefined;
  return { resolvedCollectionId, effectiveRetentionPref, resolvedRetention, artifactPolicy };
}

/** Sends the call to a node, then shapes, records and times the reply. */
async function dispatchCall(d: HubFetchDeps, call: HubFetchCall, spans: DispatchSpans) {
  const { env, dispatchAcrossShards, trackedCtx } = d;
  const { target, site, source, body, crawlId, artifactPolicy, bypassedHosts, resolvedCollectionId, effectiveRetentionPref } = call;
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
        artifactPolicy,
        bypassedHosts.length > 0 ? bypassedHosts : undefined,
      ),
  });
  const dispatchMs = Date.now() - dispatchStartMs;
  const via = res.headers.get('x-crawler-via') ?? target;
  const queueWait = parseQueueWaitHeader(res.headers.get(QUEUE_WAIT_HEADER));
  const retryAfter = res.headers.get('retry-after');
  const rawCompletedBody = await res.text();
  const shaped = await shapeReplyBody(env, call, res.status, rawCompletedBody);
  const { hydrateR2Ms } = shaped;
  const { bodyText, effectivePackSeq, recordedBypassHostsSet } = annotateReply(env, call, res.status, shaped.bodyText);
  recordReplyAttributes(call, spans, effectivePackSeq, [...recordedBypassHostsSet]);

  // Move R2 manifest write + Cloudflare Workflows `INGEST.create(...)` + activity-log RPC off the
  // synchronous HTTP response path into `ctx.waitUntil(...)` whenever `env.INGEST` and `ctx.waitUntil` are bound!
  // Multi-tenant isolation: NEVER persist non-owner (`isPrivateTenant`) fetches into shared `META` (`pages`/`fetches`/`artifacts`/`documents`)!
  const runPostFetchPersistence = () => persistFetch(d, call, { status: res.status, via, rawCompletedBody, bodyText });

  if (
    trackedCtx?.waitUntil &&
    ((env.INGEST && !crawlId && !resolvedCollectionId) || effectiveRetentionPref === 'off')
  ) {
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
