/** The Firecrawl- and Tavily-compatible routes in their spans. `../compat` answers them. */
import { handleCompatRoutes } from '../compat';
import { getActiveRequestTracer } from '../otel';
import type { RouteContext } from './context';
import { wrapSseResponseWithFlush } from './telemetry';

const PATHS = /^\/(?:(?:compat\/firecrawl\/)?v2|compat\/(tavily))\/([^/]*)/;
const SPANS = ['scrape', 'extract', 'map', 'crawl', 'batch', 'search', 'agent'];

export async function handleCompat(c: RouteContext): Promise<Response | null> {
  const { trackedCtx, flushTracerWithTelemetry, rootTracer, ctx } = c;
  const path = PATHS.exec(c.url.pathname);
  if (!path) return null;
  const [, tavily, name = ''] = path;
  const span = SPANS.includes(name) ? name.replace('batch', 'batch_scrape') : 'compat';
  return c.withRouteSpan(`edgefetch.${span}`, { 'edgefetch.compat': tavily ?? 'firecrawl_v2' }, async () => {
    const flush = () => flushTracerWithTelemetry(rootTracer).catch(() => false);
    const res = await handleCompatRoutes({
      ...c,
      authorize: c.authorizeMcpRequest,
      waitUntil: (work) => (trackedCtx ? trackedCtx.waitUntil(work) : void work.catch(() => undefined).finally(flush)),
      tracer: getActiveRequestTracer() ?? rootTracer,
    });
    if (!res) return Response.json({ success: false, error: 'not_found' }, { status: 404 });
    if (!(res.headers.get('content-type') ?? '').toLowerCase().includes('text/event-stream')) return res;
    return wrapSseResponseWithFlush(res, () => {
      const flushed = flush();
      ctx?.waitUntil(flushed);
      return flushed;
    });
  });
}
