/** What happens to a node's reply: filling in or storing bodies, trace notes, spans, and recording the fetch. */
import { buildCrawlActivityEvents } from '../activity-log';
import type { Env } from '../env';
import { executeIngestPipeline, writeJobManifestToR2 } from '../ingest';
import { buildCrawlChildSpans } from '../otel';
import { isHostInAllowlist } from '../overflow';
import { appendAdapterPackTrace, getActiveAdapterPackSeq } from '../pack-verify';
import { extractRobotsBypassHostsFromTrace } from '../robots-bypass';
import {
  type ArtifactRetention,
  hydrateReplyBodiesFromR2,
  MAX_ARTIFACT_CONTENT_BYTES,
  storeMissingReplyArtifacts,
  writePrivateArtifactToR2,
} from '../storage';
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
    maxInlineBodyBytesOpt, rawBase64RequestIds,
  } = call;
  // A node without artifact upload stores no artifact itself; keep each body pageable for the
  // caller only. Ingest still sees the untouched reply so no etag-less cache record shadows a real one.
  const callerReplyBody =
    storeMissingArtifacts && status === 200 && !isPrivateTenant && env.ARTIFACTS && artifactPolicy
      ? await storeMissingReplyArtifacts(rawCompletedBody, env.ARTIFACTS, artifactPolicy.retention)
      : rawCompletedBody;
  let bodyText = callerReplyBody;
  let hydrateR2Ms = 0;
  if (status === 200 && isPrivateTenant && env.ARTIFACTS && resolvedRetention) {
    bodyText = await storePrivateBodies(env.ARTIFACTS, call, resolvedRetention, rawCompletedBody);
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

/** Writes each body of a tenant's reply to that tenant's own R2 prefix. */
async function storePrivateBodies(
  bucket: NonNullable<Env['ARTIFACTS']>,
  call: HubFetchCall,
  resolvedRetention: ArtifactRetention,
  rawCompletedBody: string,
): Promise<string> {
  const { tenantUserId, hydrateInline } = call;
  let bodyText = rawCompletedBody;
  try {
    const parsedReply = JSON.parse(rawCompletedBody) as {
      results?: Array<Record<string, unknown>>;
      [k: string]: unknown;
    };
    if (Array.isArray(parsedReply.results)) {
      let mutated = false;
      for (const item of parsedReply.results) {
        if (!item || typeof item !== 'object' || item.outcome !== 'ok' || typeof item.body !== 'string' || item.artifactSet) {
          continue;
        }
        let rawBytes: Uint8Array;
        if (item.bodyEncoding === 'base64') {
          const bin = atob(item.body);
          rawBytes = new Uint8Array(bin.length);
          for (let i = 0; i < bin.length; i++) rawBytes[i] = bin.charCodeAt(i);
        } else {
          rawBytes = new TextEncoder().encode(item.body);
        }
        if (rawBytes.byteLength > MAX_ARTIFACT_CONTENT_BYTES) continue;
        const privArt = await writePrivateArtifactToR2({
          bucket,
          userId: tenantUserId,
          rawBytes,
          retention: resolvedRetention,
        });
        item.artifact = {
          blobSha256: privArt.blobSha256,
          contentSha256: privArt.contentSha256,
          contentBytes: rawBytes.byteLength,
          storedBytes: 0,
          encoding: 'gzip',
          retention: resolvedRetention,
          visibility: 'private',
        };
        if (!hydrateInline) {
          delete item.body;
          delete item.bodyEncoding;
          item.bodyOmitted = true;
        }
        mutated = true;
      }
      if (mutated) {
        bodyText = JSON.stringify(parsedReply);
      }
    }
  } catch {
    // Preserve raw bodyText if reply is non-JSON
  }
  return bodyText;
}

/** Stamps the adapter pack and any robots.txt bypass into the reply's trace. */
export function annotateReply(env: Env, call: HubFetchCall, status: number, replyBody: string) {
  const { bypassedHosts, bypassAllowlist } = call;
  let bodyText = replyBody;
  const hubPackSeq = getActiveAdapterPackSeq(env);
  let effectivePackSeq = hubPackSeq;
  const recordedBypassHostsSet = new Set<string>(bypassedHosts);
  if (status === 200) {
    try {
      const parsedReply = JSON.parse(bodyText) as {
        packSeq?: unknown;
        results?: Array<Record<string, unknown>>;
        trace?: unknown;
        [k: string]: unknown;
      };
      if (typeof parsedReply.packSeq === 'number' && Number.isSafeInteger(parsedReply.packSeq) && parsedReply.packSeq > 0) {
        effectivePackSeq = parsedReply.packSeq;
      }
      let mutatedReply = parsedReply.packSeq !== effectivePackSeq;
      parsedReply.packSeq = effectivePackSeq;
      if (Array.isArray(parsedReply.results)) {
        const aggregatedTrace: Array<Record<string, unknown>> = [];
        for (const item of parsedReply.results) {
          if (!item || typeof item !== 'object') continue;
          if (!Array.isArray(item.trace) && bypassedHosts.length > 0 && item.outcome !== 'not_tried') {
            const rawItemUrl = typeof item.url === 'string' ? item.url : '';
            if (rawItemUrl && isHostInAllowlist(rawItemUrl, bypassAllowlist)) {
              let canonItemHost = '';
              try {
                canonItemHost = new URL(rawItemUrl).hostname.toLowerCase().replace(/\.+$/, '');
              } catch {
                canonItemHost = '';
              }
              if (canonItemHost) {
                item.trace = [
                  {
                    step: 'robots_bypass',
                    outcome: 'robots_bypassed',
                    host: canonItemHost,
                    source: 'robots_bypass_hosts',
                    hop: 0,
                  },
                ];
                mutatedReply = true;
              }
            }
          }
          if (effectivePackSeq > 0) {
            const nextItemTrace = appendAdapterPackTrace(item.trace, effectivePackSeq);
            if (!Array.isArray(item.trace) || item.trace.length !== nextItemTrace.length) {
              item.trace = nextItemTrace;
              mutatedReply = true;
            }
          }
          if (Array.isArray(item.trace)) {
            for (const st of item.trace) {
              if (st && typeof st === 'object') {
                aggregatedTrace.push(st as Record<string, unknown>);
              }
            }
            for (const h of extractRobotsBypassHostsFromTrace(item.trace)) {
              recordedBypassHostsSet.add(h);
            }
          }
        }
        const finalBatchTrace =
          effectivePackSeq > 0
            ? appendAdapterPackTrace(parsedReply.trace ?? aggregatedTrace, effectivePackSeq)
            : aggregatedTrace;
        if (finalBatchTrace.length > 0 && !Array.isArray(parsedReply.trace)) {
          parsedReply.trace = finalBatchTrace;
          mutatedReply = true;
        } else if (effectivePackSeq > 0) {
          parsedReply.trace = finalBatchTrace;
          mutatedReply = true;
        }
      } else if (effectivePackSeq > 0) {
        parsedReply.trace = appendAdapterPackTrace(parsedReply.trace, effectivePackSeq);
        mutatedReply = true;
      }
      if (mutatedReply) {
        bodyText = JSON.stringify(parsedReply);
      }
    } catch {
      // Preserve bodyText if non-JSON
    }
  }
  return { bodyText, effectivePackSeq, recordedBypassHostsSet };
}

export function recordReplyAttributes(
  call: HubFetchCall,
  spans: DispatchSpans,
  effectivePackSeq: number,
  allBypassedHosts: string[],
): void {
  const { pendingEvents, source } = call;
  const { span, dispatchSpan, activeParent } = spans;
  span.setAttribute('edgefetch.pack_seq', effectivePackSeq);
  dispatchSpan.setAttribute('edgefetch.pack_seq', effectivePackSeq);
  activeParent?.setAttribute('edgefetch.pack_seq', effectivePackSeq);
  if (allBypassedHosts.length > 0) {
    pendingEvents.push({
      level: 'warn',
      category: 'crawl',
      event: 'robots_bypass_used',
      summary: `Owner-allowlisted robots.txt bypass used for ${allBypassedHosts.join(', ')}`,
      details: { hosts: allBypassedHosts.join(','), source },
    });
    const bypassHostAttr = allBypassedHosts.join(',');
    span.setAttribute('edgefetch.robots.bypassed', true);
    span.setAttribute('edgefetch.robots.bypass_host', bypassHostAttr);
    dispatchSpan.setAttribute('edgefetch.robots.bypassed', true);
    dispatchSpan.setAttribute('edgefetch.robots.bypass_host', bypassHostAttr);
    activeParent?.setAttribute('edgefetch.robots.bypassed', true);
    activeParent?.setAttribute('edgefetch.robots.bypass_host', bypassHostAttr);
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
  pendingEvents.push(...buildCrawlActivityEvents({ source, target, via, httpStatus: status, replyText: bodyText }));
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
      buildCrawlChildSpans({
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
                callCoreWasm<{ ok: boolean }>('jobs_probe_policy', {
                  kind: 'workday_definitive_miss',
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
