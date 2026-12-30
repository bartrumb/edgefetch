/** The MCP `crawl` tool: start, poll or cancel. */
import {
  cancelCrawlJob,
  createCrawlJob,
  getCrawlJobStatus,
  startCrawl,
  waitForSmallCrawl,
} from '../../crawl-job';
import type { McpServerDeps } from '../../mcp-call';
import { callCoreWasm } from '../../wasm-bridge';
import type { RouteContext } from '../context';

export function crawlTool(c: RouteContext): NonNullable<McpServerDeps['executeCrawl']> {
  const { env, url, resolveEffectiveBypassAllowlist, askNode, trackedCtx } = c;

  return async ({ args, userId }) => {
    const plan = callCoreWasm<{ existingId?: string; cancel: boolean; offset: number; limit?: number; async: boolean }>('crawl_mcp_plan', {
      action: 'read',
      args,
    });
    if (plan.existingId) {
      if (plan.cancel) {
        const cRes = await cancelCrawlJob(plan.existingId, env.META, userId);
        return callCoreWasm<{ status: number; body: Record<string, unknown> }>('crawl_mcp_plan', {
          action: 'cancel',
          ok: cRes.ok,
          status: cRes.status,
          crawlId: plan.existingId,
          userId: userId ?? '',
          visibility: cRes.visibility ?? '',
          crawlStatus: cRes.crawlStatus ?? '',
        });
      }
      const st = await getCrawlJobStatus({
        crawlId: plan.existingId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        offset: plan.offset,
        ...(plan.limit !== undefined ? { limit: plan.limit } : {}),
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
    const { wait } = callCoreWasm<{ wait: boolean }>('crawl_mcp_plan', {
      action: 'should_wait',
      async: plan.async,
      limit: created.options.limit,
    });
    if (wait) {
      const done = await waitForSmallCrawl({
        crawlId: created.crawlId,
        metaDb: env.META,
        bucket: env.ARTIFACTS,
        userId,
      });
      if (done) {
        const judged = callCoreWasm<{ status: number; isFailure: boolean; blocked?: Record<string, unknown> }>('crawl_mcp_plan', {
          action: 'sync_done',
          crawlStatus: String(done.crawl.status ?? ''),
          fetchedCount: Number(done.crawl.fetchedCount) || 0,
          ...(done.errorStatus !== undefined ? { errorStatus: done.errorStatus } : {}),
          ...(done.blocked ? { blocked: done.blocked } : {}),
        });
        const blocked = judged.blocked ?? done.blocked;
        const payloadBody = { ...done.crawl, ...(blocked && !done.crawl.blocked ? { blocked } : {}) };
        if (judged.isFailure) return { status: judged.status, body: { ok: false, error: 'crawl_failed', ...payloadBody } };
        return { status: judged.status, body: payloadBody };
      }
    }
    return callCoreWasm<{ status: number; body: Record<string, unknown> }>('crawl_mcp_plan', {
      action: 'queued',
      crawlId: created.crawlId,
      collection: created.collection,
      visibility: created.options.visibility ?? '',
    });
  };
}
