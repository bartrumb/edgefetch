/** The MCP `crawl` tool: start, poll or cancel. */
import {
  cancelCrawlJob,
  createCrawlJob,
  executeCrawlJob,
  getCrawlJobStatus,
  SMALL_CRAWL_SYNC_LIMIT,
  waitForSmallCrawl,
} from '../../map-crawl';
import type { McpServerDeps } from '../../mcp';
import { resolveCallerUserId } from '../../mcp-vault';
import { resolveUserCollectionId } from '../../search-index';
import { isPrivateRequestPayload, sanitizeStorageUserId } from '../../storage';
import type { RouteContext } from '../context';

export function crawlTool(c: RouteContext): NonNullable<McpServerDeps['executeCrawl']> {
  const { env, url, resolveEffectiveBypassAllowlist, executeHubFetch, trackedCtx } = c;

  return async ({ args, principal, userId }) => {
    const effectiveUserId = userId ?? resolveCallerUserId({ principal });
    const existingId = typeof args.crawlId === 'string' ? args.crawlId.trim() : '';
    if (existingId) {
      if (args.cancel === true) {
        const cRes = await cancelCrawlJob(existingId, env.META, effectiveUserId);
        const isPrivCancel = sanitizeStorageUserId(effectiveUserId) !== 'owner' || cRes.visibility === 'private';
        return {
          status: cRes.status,
          body: {
            ok: cRes.ok,
            ...(isPrivCancel ? { visibility: 'private' as const } : {}),
            crawlId: existingId,
            status: 'cancelled',
          },
        };
      }
      const st = await getCrawlJobStatus({
        crawlId: existingId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        offset: typeof args.offset === 'number' ? args.offset : 0,
        ...(typeof args.limit === 'number' && Number.isFinite(args.limit) ? { limit: args.limit } : {}),
        userId: effectiveUserId,
      });
      return st.ok ? { status: 200, body: st.crawl } : { status: st.status, body: { ok: false, error: st.error } };
    }
    const crawlArgs: Record<string, unknown> = { ...args };
    const isPrivateCrawlReq = isPrivateRequestPayload(crawlArgs, effectiveUserId);
    let displayCollectionId: string | undefined;
    if (typeof crawlArgs.collectionId === 'string' && crawlArgs.collectionId.trim()) {
      const resolvedColl = resolveUserCollectionId(
        crawlArgs.collectionId,
        effectiveUserId,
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
      userId: effectiveUserId,
      robotsBypassAllowlist: await resolveEffectiveBypassAllowlist(),
    });
    if (!created.ok) {
      return { status: created.status, body: { ok: false, error: created.error, message: created.message } };
    }
    const resolvedCollectionId = displayCollectionId ?? created.options.collectionId;
    const pollHint = 'Call crawl with { crawlId } to poll progress';

    let dispatchedViaWorkflow = false;
    if (env.CRAWL) {
      try {
        await env.CRAWL.create({
          id: created.crawlId,
          params: {
            crawlId: created.crawlId,
            rootUrl: created.rootUrl,
            userId: effectiveUserId,
            options: created.options,
            selfHost: url.hostname,
          },
        });
        dispatchedViaWorkflow = true;
      } catch {
        dispatchedViaWorkflow = false;
      }
    }
    if (!dispatchedViaWorkflow) {
      const jobPromise = executeCrawlJob({
        crawlId: created.crawlId,
        rootUrl: created.rootUrl,
        userId: effectiveUserId,
        options: created.options,
        env,
        executeHubFetch,
        selfHost: url.hostname,
        waitUntilBounded: Boolean(trackedCtx?.waitUntil),
      });
      if (trackedCtx?.waitUntil) {
        trackedCtx.waitUntil(jobPromise);
      } else {
        await jobPromise;
      }
    }
    // Small crawls (the tool's documented contract): wait for the pages instead of returning a crawlId,
    // unless the caller asked for `async: true`. Past the wait, fall through to the usual queued response.
    if (crawlArgs.async !== true && created.options.limit <= SMALL_CRAWL_SYNC_LIMIT) {
      const done = await waitForSmallCrawl({
        crawlId: created.crawlId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        userId: effectiveUserId,
      });
      if (done) {
        return { status: 200, body: done };
      }
    }
    return {
      status: 202,
      body: {
        ok: true,
        ...(isPrivateCrawlReq ? { visibility: 'private' as const } : {}),
        crawlId: created.crawlId,
        status: 'queued',
        collectionId: resolvedCollectionId,
        pollHint,
      },
    };
  };
}
