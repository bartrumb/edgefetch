/** What happens to a node's reply: filling in or storing bodies, trace notes, spans, and recording the fetch. */
import { replyEvents } from '../activity-log';
import { hydrateReplyBodiesFromR2, storeReplyBodies } from '../artifact-hydrate';
import type { Env } from '../env';
import { executeIngestPipeline, writeJobManifestToR2 } from '../ingest';
import { fetchSpans } from '../otlp-export';
import { bypassedHosts } from '../robots-bypass';
import { callCoreWasm } from '../wasm-bridge';
import type { DispatchSpans, HubFetchCall, HubFetchDeps } from './hub-fetch';

/** The body the caller gets: stored privately for a tenant, or filled back in from R2 for the owner. */
export async function shapeReplyBody(
  env: Env,
  call: HubFetchCall,
  status: number,
  rawCompletedBody: string,
): Promise<{ bodyText: string; hydrateR2Ms: number }> {
  const {
    storeMissingArtifacts, isPrivateTenant, artifactPolicy, resolvedRetention, wantsIncludeBody, hydrateInline,
    maxInlineBodyBytesOpt, rawBase64RequestIds, tenantUserId,
  } = call;
  // A node without artifact upload stores no artifact itself; keep each body pageable for the
  // caller only. Ingest still sees the untouched reply so no etag-less cache record shadows a real one.
  const callerReplyBody =
    storeMissingArtifacts && status === 200 && !isPrivateTenant && env.ARTIFACTS && artifactPolicy
      ? await storeReplyBodies(rawCompletedBody, env.ARTIFACTS, { retention: artifactPolicy.retention })
      : rawCompletedBody;
  let bodyText = callerReplyBody;
  let hydrateR2Ms = 0;
  if (status === 200 && isPrivateTenant && env.ARTIFACTS && resolvedRetention) {
    const tenant = { userId: tenantUserId, keepBodies: hydrateInline };
    bodyText = await storeReplyBodies(rawCompletedBody, env.ARTIFACTS, { retention: resolvedRetention, tenant });
  } else if (status === 200 && env.ARTIFACTS && wantsIncludeBody && hydrateInline) {
    const hydStart = Date.now();
    bodyText = await hydrateReplyBodiesFromR2(
      callerReplyBody,
      env.ARTIFACTS,
      undefined,
      maxInlineBodyBytesOpt,
      rawBase64RequestIds.size > 0 ? rawBase64RequestIds : undefined,
    );
    hydrateR2Ms = Date.now() - hydStart;
  }
  return { bodyText, hydrateR2Ms };
}

/** Says in the trace for which sites the node bypassed robots.txt on this reply. */
export function recordBypass(status: number, bodyText: string, { span, dispatchSpan, activeParent }: DispatchSpans): void {
  if (status < 200 || status >= 400) return;
  const trace: unknown[] = [];
  try {
    const parsed = JSON.parse(bodyText) as { results?: unknown } | null;
    if (Array.isArray(parsed?.results)) {
      for (const item of parsed.results) {
        if (item && typeof item === 'object' && Array.isArray((item as { trace?: unknown }).trace)) {
          trace.push(...((item as { trace: unknown[] }).trace));
        }
      }
    }
  } catch {
    return;
  }
  if (trace.length === 0) return;
  const hosts = bypassedHosts(trace);
  if (hosts.length === 0) return;
  for (const s of [span, dispatchSpan, activeParent]) {
    s?.setAttribute('edgefetch.robots.bypassed', true);
    s?.setAttribute('edgefetch.robots.bypass_host', hosts.join(','));
  }
}

/** Queues the reply for ingest (the owner's only) and writes the activity log. */
export async function persistFetch(
  d: HubFetchDeps,
  call: HubFetchCall,
  reply: { status: number; via: string; rawCompletedBody: string; bodyText: string },
): Promise<void> {
  const { env, hub } = d;
  const { isPrivateTenant, effectiveRetentionPref, resolvedCollectionId, crawlId, pendingEvents, source, target } = call;
  const { status, via, rawCompletedBody, bodyText } = reply;
  if (!isPrivateTenant && status === 200 && effectiveRetentionPref !== 'off' && env.ARTIFACTS && env.META) {
    const ingestJobId = `job_${crypto.randomUUID().replace(/-/g, '')}`;
    const siteMatch = /^agent:([a-z0-9_-]+)/i.exec(via);
    try {
      const written = await writeJobManifestToR2({
        bucket: env.ARTIFACTS,
        jobId: ingestJobId,
        via,
        ...(siteMatch?.[1] ? { siteId: siteMatch[1] } : {}),
        ...(resolvedCollectionId ? { collectionId: resolvedCollectionId } : {}),
        ...(crawlId ? { crawlId } : {}),
        rawReplyText: rawCompletedBody,
      });
      if (written.ok) {
        const wfParams = {
          manifestKey: written.manifestKey,
          jobId: ingestJobId,
          ...(siteMatch?.[1] ? { siteId: siteMatch[1] } : {}),
          ...(resolvedCollectionId ? { collectionId: resolvedCollectionId } : {}),
          via,
        };
        if (env.INGEST && !crawlId) {
          try {
            await env.INGEST.create({ id: `ingest-${ingestJobId}`, params: wfParams });
          } catch (wfErr) {
            const wfMsg = wfErr instanceof Error ? wfErr.message : String(wfErr);
            if (!/already exists|duplicate/i.test(wfMsg)) {
              pendingEvents.push({
                level: 'warn',
                category: 'crawl',
                event: 'ingest_workflow_error',
                summary: `Failed to enqueue IngestWorkflow for ${ingestJobId}: ${wfMsg.slice(0, 140)}`,
                details: { jobId: ingestJobId, manifestKey: written.manifestKey },
              });
            }
          }
        } else {
          await executeIngestPipeline(env, wfParams, undefined, {
            onArtifactRejected: ({ blobSha256, reason, siteId }) => {
              pendingEvents.push({
                level: 'warn',
                category: 'crawl',
                event: 'artifact_verification_failed',
                summary: `Rejected unverified artifact ${blobSha256.slice(0, 12)} (${reason})`,
                details: { jobId: ingestJobId, blobSha256, reason, siteId: siteId ?? null },
              });
            },
          });
        }
      }
    } catch (manifestErr) {
      const mMsg = manifestErr instanceof Error ? manifestErr.message : String(manifestErr);
      pendingEvents.push({
        level: 'warn',
        category: 'crawl',
        event: 'ingest_manifest_error',
        summary: `Failed to write R2 ingest manifest: ${mMsg.slice(0, 140)}`,
      });
    }
  }
  pendingEvents.push(...replyEvents({ source, target, via, httpStatus: status }, bodyText));
  await hub()
    .recordHubEvents(pendingEvents)
    .catch(() => undefined);
}

/** One child span per fetched URL. */
export function recordChildSpans(call: HubFetchCall, spans: DispatchSpans, via: string, bodyText: string): void {
  const { source } = call;
  const { localTracer, dispatchSpan } = spans;
  if (!localTracer.suppressed && localTracer.sampled) {
    const workdaySpecForSpans = /:ats:(workday-(?:board|job))$/.exec(source)?.[1];
    localTracer.recordSpans(
      fetchSpans({
        traceId: localTracer.traceId,
        parentSpanId: dispatchSpan.spanId,
        via,
        endTimeMs: Date.now(),
        replyText: bodyText,
        ...(workdaySpecForSpans
          ? {
              // A guessed Workday site answering its unknown-site 422 (or another definitive CXS miss)
              // is an expected probe result, not a fetch error (Go: jobs.IsWorkdayDefinitiveMiss).
              isExpectedMiss: (it: { status: number; contentType: string; body: string }) =>
                callCoreWasm<{ ok: boolean }>('jobs_workday_miss', {
                  specId: workdaySpecForSpans,
                  status: it.status,
                  contentType: it.contentType,
                  body: it.body,
                }).ok,
            }
          : {}),
      }),
    );
  }
}
