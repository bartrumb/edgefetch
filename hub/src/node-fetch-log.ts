/** Records the requests a node made to sites while it answered a call: in the activity log, the fetch history and the trace. */
import { buildCrawlActivityEvents, type HubEventInput } from './activity-log';
import { type ManifestResultItem, trackManifestChunkInMetaD1 } from './ingest';
import { buildCrawlChildSpans } from './crawl-spans';
import { getActiveRequestTracer, setActiveSpanAttribute } from './otel';
import { extractRobotsBypassHostsFromTrace } from './robots-bypass';
import type { OptionalStorageBindings } from './storage';

/** Matches `FetchReport` (internal/crawl/report.go). */
export interface NodeFetch extends ManifestResultItem {
  rendered?: boolean;
  trace?: unknown[];
}

const MAX_TRACKED_FETCHES = 100;

export async function recordNodeFetches(
  deps: { env: OptionalStorageBindings; recordEvents?: ((events: HubEventInput[]) => Promise<void>) | undefined },
  answer: { fetches: NodeFetch[]; via: string; siteId: string; source: string; isPrivate: boolean },
): Promise<void> {
  const { fetches, via, siteId, source, isPrivate } = answer;
  if (fetches.length === 0) return;
  const replyText = JSON.stringify({ results: fetches });

  const tracer = getActiveRequestTracer();
  const parent = tracer?.getTraceHeaders()['x-span-id'];
  if (tracer && parent) {
    tracer.recordSpans(buildCrawlChildSpans({ traceId: tracer.traceId, parentSpanId: parent, via, endTimeMs: Date.now(), replyText }));
  }

  const events = buildCrawlActivityEvents({ source, target: 'agent', via, httpStatus: 200, replyText });
  const bypassed = extractRobotsBypassHostsFromTrace(fetches.flatMap((f) => f.trace ?? []));
  if (bypassed.length > 0) {
    const hosts = bypassed.join(',');
    setActiveSpanAttribute('edgefetch.robots.bypassed', true);
    setActiveSpanAttribute('edgefetch.robots.bypass_host', hosts);
    events.unshift({
      level: 'warn',
      category: 'crawl',
      event: 'robots_bypass_used',
      summary: `Owner-allowlisted robots.txt bypass used for ${bypassed.join(', ')}`,
      details: { hosts, source },
    });
  }
  // A node numbers the requests of each step from one. A job's rows need ids of their own; `render-` marks browser time.
  const rows = fetches.slice(0, MAX_TRACKED_FETCHES).map((f, i) => ({ ...f, id: `${f.rendered ? 'render' : 'fetch'}-${i + 1}` }));
  const jobId = `job_${crypto.randomUUID().replace(/-/g, '')}`;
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
