/** The MCP `crawl` tool: start, poll or cancel. */
import { isPrivateRequestPayload } from '../../caller-input';
import {
  cancelCrawlJob,
  createCrawlJob,
  getCrawlJobStatus,
  SMALL_CRAWL_SYNC_LIMIT,
  startCrawl,
  waitForSmallCrawl,
} from '../../crawl-job';
import { markPrivate, type McpServerDeps } from '../../mcp-call';
import { resolveUserCollectionId } from '../../search-index';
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
    const crawlArgs: Record<string, unknown> = { ...args };
    const isPrivateCrawlReq = isPrivateRequestPayload(crawlArgs, userId);
    let displayCollectionId: string | undefined;
    if (typeof crawlArgs.collectionId === 'string' && crawlArgs.collectionId.trim()) {
      const resolvedColl = resolveUserCollectionId(
        crawlArgs.collectionId,
        userId,
        isPrivateCrawlReq ? 'private' : 'public',
      );
      if (!resolvedColl.ok) {
        return { status: resolvedColl.status, body: { ok: false, error: resolvedColl.error, message: resolvedColl.message } };
      }
      crawlArgs.collectionId = resolvedColl.scopedId;
      displayCollectionId = resolvedColl.displayId;
    }
    if (isPrivateCrawlReq && crawlArgs.visibility !== 'private') {
      crawlArgs.visibility = 'private';
    }
    const created = await createCrawlJob({
      payload: crawlArgs,
      metaDb: env.META,
      selfHost: url.hostname,
      userId,
      robotsBypassAllowlist: await resolveEffectiveBypassAllowlist(),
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
    if (crawlArgs.async !== true && created.options.limit <= SMALL_CRAWL_SYNC_LIMIT) {
      const done = await waitForSmallCrawl({
        crawlId: created.crawlId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        userId,
      });
      if (done) {
        return { status: 200, body: done };
      }
    }
    return {
      status: 202,
      body: markPrivate(
        {
          ok: true,
          crawlId: created.crawlId,
          status: 'queued',
          collectionId: displayCollectionId ?? created.options.collectionId,
          pollHint: 'Call crawl with { crawlId } to poll progress',
        },
        isPrivateCrawlReq,
      ),
    };
  };
}
