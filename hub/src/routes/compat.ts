/** The Firecrawl- and Tavily-compatible routes in their spans. `../compat` answers them. */
import { handleCompatRoutes } from '../compat';
import { askOnce } from '../oauth/rules';
import { getActiveRequestTracer } from '../otel';
import type { RouteContext } from './context';
import { wrapSseResponseWithFlush } from './telemetry';

interface CompatRouteMeta {
  matched: boolean;
  span: string;
  compat: string;
}

export async function handleCompat(c: RouteContext): Promise<Response | null> {
  const { pathname } = c.url;
  // Prefix guard keeps non-compat routes (including /agents and /v1/ingest-tab) from invoking WASM.
  if (!pathname.startsWith('/v2/') && !pathname.startsWith('/compat/')) return null;
  const meta = askOnce<CompatRouteMeta>('compat_route_meta', { method: c.request.method, path: pathname });
  if (!meta.matched) return null;
  const { trackedCtx, flushTracerWithTelemetry, rootTracer, ctx } = c;
  return c.withRouteSpan(meta.span, { 'edgefetch.compat': meta.compat }, async () => {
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
