/** Records the requests a node made to sites while it answered a call: in the activity log, the fetch history and the trace. */
import { type HubEventInput, replyEvents } from './activity-log';
import { type ManifestResultItem, trackManifestChunkInMetaD1 } from './ingest';
import { getActiveRequestTracer, setActiveSpanAttribute } from './otel';
import { fetchSpans } from './otlp-export';
import { bypassedHosts } from './robots-bypass';
import type { OptionalStorageBindings } from './storage';
import { callCoreWasm } from './wasm-bridge';

/** Matches `FetchReport` (internal/crawl/report.go). */
export interface NodeFetch extends ManifestResultItem {
  rendered?: boolean;
  trace?: unknown[];
}

export async function recordNodeFetches(
  deps: { env: OptionalStorageBindings; recordEvents?: ((events: HubEventInput[]) => Promise<void>) | undefined },
  answer: { fetches: NodeFetch[]; via: string; siteId: string; source: string; isPrivate: boolean; ephemeral?: boolean },
): Promise<void> {
  const { fetches, via, siteId, source, isPrivate, ephemeral = false } = answer;
  if (fetches.length === 0) return;
  const replyText = JSON.stringify({ results: fetches });

  const tracer = getActiveRequestTracer();
  const parent = tracer?.getTraceHeaders()['x-span-id'];
  if (tracer && parent) {
    tracer.recordSpans(fetchSpans({ traceId: tracer.traceId, parentSpanId: parent, via, endTimeMs: Date.now(), replyText }));
  }

  const bypassed = bypassedHosts(fetches.flatMap((f) => f.trace ?? []));
  if (bypassed.length > 0) {
    setActiveSpanAttribute('edgefetch.robots.bypassed', true);
    setActiveSpanAttribute('edgefetch.robots.bypass_host', bypassed.join(','));
  }

  if (ephemeral) {
    // Ephemeral requests leave zero fetch history; only record the host-only bypass notice when triggered.
    if (bypassed.length > 0 && deps.recordEvents) {
      try {
        await deps.recordEvents([
          {
            level: 'warn',
            category: 'crawl',
            event: 'robots_bypass_used',
            summary: `Owner-allowlisted robots.txt bypass used for ${bypassed.join(', ')}`,
            details: { hosts: bypassed.join(','), source, via },
          },
        ]);
      } catch (reason) {
        console.warn(JSON.stringify({ msg: 'edgefetch.node_fetches_not_recorded', error: String(reason) }));
      }
    }
    return;
  }

  const events = replyEvents({ source, target: 'agent', via, httpStatus: 200 }, replyText);
  // Go owns the tracked-fetch cap and `render-N`/`fetch-N` request IDs (`internal/ingest`).
  const { jobId, ids } = callCoreWasm<{ jobId: string; ids: string[] }>('ingest_tracked_fetches', {
    rendered: fetches.map((f) => Boolean(f.rendered)),
    uuid: crypto.randomUUID(),
  });
  const rows = ids.map((id, i) => ({ ...fetches[i]!, id }));
  const work = [
    deps.recordEvents?.(events),
    deps.env.META && !isPrivate
      ? trackManifestChunkInMetaD1(deps.env.META, { jobId, via, siteId, fetchedAt: Date.now() }, rows)
      : undefined,
  ];
  for (const done of await Promise.allSettled(work)) {
    if (done.status === 'rejected') console.warn(JSON.stringify({ msg: 'edgefetch.node_fetches_not_recorded', error: String(done.reason) }));
  }
}
