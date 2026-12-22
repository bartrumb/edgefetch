/** Crawl jobs: preview, start, status and cancel. */
import { cancelCrawlJob, createCrawlJob, getCrawlJobStatus, previewCrawlParams, startCrawl } from '../crawl-job';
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
    if (finished && finished.status === 'failed' && finished.fetchedCount === 0) {
      return {
        status: finished.httpStatus === 503 ? 503 : 502,
        body: {
          ok: false,
          error: 'crawl_failed',
          ...(finished.error ? { message: finished.error } : {}),
          id: crawl.crawlId,
          status: finished.status,
          collectionId: crawl.collection,
          url: `${url.origin}/v1/crawl/${crawl.crawlId}`,
          ...(finished.trace?.length ? { trace: finished.trace } : {}),
        },
      };
    }
    return {
      status: finished ? 200 : 202,
      body: {
        ok: true,
        id: crawl.crawlId,
        status: finished?.status ?? 'queued',
        collectionId: crawl.collection,
        url: `${url.origin}/v1/crawl/${crawl.crawlId}`,
        ...(finished?.trace?.length ? { trace: finished.trace } : {}),
      },
    };
  },
);

export const handleCrawlJob = callerRoute(
  { path: '/v1/crawl/:id', methods: { GET: 'read', DELETE: 'fetch' }, span: 'edgefetch.crawl' },
  async ({ method, id, userId }, { env, url }) => {
    if (method === 'DELETE') {
      const { ok, status, visibility } = await cancelCrawlJob(id, env.META, userId);
      return { status, body: { ok, id, status: 'cancelled' }, isPrivate: visibility === 'private' };
    }
    const found = await getCrawlJobStatus({
      crawlId: id,
      metaDb: env.META,
      bucket: env.ARTIFACTS,
      offset: Number(url.searchParams.get('offset') ?? 0),
      limit: Number(url.searchParams.get('limit') ?? 25),
      userId,
    });
    return found.ok ? { body: { ok: true, ...found.crawl } } : refusal(found.status, found.error);
  },
);
