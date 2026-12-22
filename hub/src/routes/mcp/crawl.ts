/** The MCP `crawl` tool: start, poll or cancel. */
import {
  cancelCrawlJob,
  createCrawlJob,
  getCrawlJobStatus,
  SMALL_CRAWL_SYNC_LIMIT,
  startCrawl,
  waitForSmallCrawl,
} from '../../crawl-job';
import { markPrivate, type McpServerDeps } from '../../mcp-call';
import { sanitizeStorageUserId } from '../../storage';
import type { RouteContext } from '../context';

export function crawlTool(c: RouteContext): NonNullable<McpServerDeps['executeCrawl']> {
  const { env, url, resolveEffectiveBypassAllowlist, askNode, trackedCtx } = c;

  return async ({ args, userId }) => {
    const existingId = typeof args.crawlId === 'string' ? args.crawlId.trim() : '';
    if (existingId) {
      if (args.cancel === true) {
        const cRes = await cancelCrawlJob(existingId, env.META, userId);
        const isPrivCancel = sanitizeStorageUserId(userId) !== 'owner' || cRes.visibility === 'private';
        return { status: cRes.status, body: markPrivate({ ok: cRes.ok, crawlId: existingId, status: 'cancelled' }, isPrivCancel) };
      }
      const st = await getCrawlJobStatus({
        crawlId: existingId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        offset: typeof args.offset === 'number' ? args.offset : 0,
        ...(typeof args.limit === 'number' && Number.isFinite(args.limit) ? { limit: args.limit } : {}),
        userId,
      });
      return st.ok ? { status: 200, body: st.crawl } : { status: st.status, body: { ok: false, error: st.error } };
    }
    const created = await createCrawlJob({
      payload: args,
      metaDb: env.META,
      selfHost: url.hostname,
      userId,
      robotsBypassHosts: resolveEffectiveBypassAllowlist,
    });
    if (!created.ok) {
      return { status: created.status, body: { ok: false, error: created.error, message: created.message } };
    }
    await startCrawl({
      crawl: created,
      userId,
      env,
      askNode,
      selfHost: url.hostname,
      waitUntil: trackedCtx?.waitUntil ? (p) => trackedCtx.waitUntil(p) : undefined,
    });
    // Small crawls (the tool's documented contract): wait for the pages instead of returning a crawlId,
    // unless the caller asked for `async: true`. Past the wait, fall through to the usual queued response.
    if (args.async !== true && created.options.limit <= SMALL_CRAWL_SYNC_LIMIT) {
      const done = await waitForSmallCrawl({
        crawlId: created.crawlId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        userId,
      });
      if (done) {
        if (done.crawl.status === 'failed' && (Number(done.crawl.fetchedCount) || 0) === 0) {
          return { status: done.errorStatus === 503 ? 503 : 502, body: { ok: false, error: 'crawl_failed', ...done.crawl } };
        }
        return { status: 200, body: done.crawl };
      }
    }
    return {
      status: 202,
      body: markPrivate(
        {
          ok: true,
          crawlId: created.crawlId,
          status: 'queued',
          collectionId: created.collection,
          pollHint: 'Call crawl with { crawlId } to poll progress',
        },
        created.options.visibility === 'private',
      ),
    };
  };
}
