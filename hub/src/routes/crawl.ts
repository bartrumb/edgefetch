/** Crawl jobs: preview, start, status and cancel. */
import { cancelCrawlJob, createCrawlJob, getCrawlJobStatus, previewCrawlParams, startCrawl } from '../crawl-job';
import { callCoreWasm } from '../wasm-bridge';
import { callerRoute, refusal } from './caller-route';

export const handleCrawlPreview = callerRoute(
  { path: '/v1/crawl/params-preview', methods: { POST: 'read' }, span: 'edgefetch.crawl', op: 'params_preview' },
  async ({ payload }, { url }) => previewCrawlParams(payload, url.hostname),
);

export const handleCrawlStart = callerRoute(
  { path: '/v1/crawl', methods: { POST: 'fetch' }, span: 'edgefetch.crawl' },
  async ({ payload, userId }, { env, url, askNode, trackedCtx, resolveEffectiveBypassAllowlist }) => {
    const crawl = await createCrawlJob({
      payload,
      metaDb: env.META,
      selfHost: url.hostname,
      userId,
      robotsBypassHosts: resolveEffectiveBypassAllowlist,
    });
    if (!crawl.ok) return refusal(crawl.status, crawl.error, crawl.message);
    const finished = await startCrawl({
      crawl,
      userId,
      env,
      askNode,
      selfHost: url.hostname,
      sync: payload.sync === true,
      waitUntil: trackedCtx ? (work) => trackedCtx.waitUntil(work) : undefined,
    });
    return callCoreWasm<{ status: number; body: Record<string, unknown> }>('crawl_start_reply', {
      crawlId: crawl.crawlId,
      origin: url.origin,
      collection: crawl.collection,
      ...(finished ? { finished } : {}),
    });
  },
);

export const handleCrawlJob = callerRoute(
  { path: '/v1/crawl/:id', methods: { GET: 'read', DELETE: 'fetch' }, span: 'edgefetch.crawl' },
  async ({ method, id, userId }, { env, url }) => {
    if (method === 'DELETE') {
      const { ok, status, crawlStatus, error, visibility } = await cancelCrawlJob(id, env.META, userId);
      if (!ok) return refusal(status, error ?? (status === 503 ? 'storage_unavailable' : 'crawl_not_found'));
      return { status, body: { ok: true, id, status: crawlStatus ?? 'cancelled' }, isPrivate: visibility === 'private' };
    }
    const offsetStr = url.searchParams.get('offset') ?? undefined;
    const limitStr = url.searchParams.get('limit') ?? undefined;
    const found = await getCrawlJobStatus({
      crawlId: id,
      metaDb: env.META,
      bucket: env.ARTIFACTS,
      ...(offsetStr !== undefined ? { offsetStr } : {}),
      ...(limitStr !== undefined ? { limitStr } : {}),
      userId,
    });
    return found.ok
      ? { body: { ok: true, ...found.crawl, ...(found.blocked && !found.crawl.blocked ? { blocked: found.blocked } : {}) } }
      : refusal(found.status, found.error);
  },
);
