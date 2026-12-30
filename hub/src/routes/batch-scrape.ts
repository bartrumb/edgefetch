/** Batch scrape jobs: start, status and cancel. */
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from '../batch-scrape';
import { SCRAPE_LIMIT, takePlaces } from '../caller-limits';
import { callCoreWasm } from '../wasm-bridge';
import { callerRoute, refusal } from './caller-route';

const overLimit = () => refusal(429, 'user_quota_exceeded', SCRAPE_LIMIT.message);

export const handleBatchScrapeStart = callerRoute(
  { path: '/v1/batch/scrape', methods: { POST: 'fetch' }, span: 'edgefetch.batch_scrape' },
  async ({ payload, userId, principal, isPrivate }, { url, askNode, trackedCtx }) => {
    // Each page of the batch takes its own place; here it only has to have a chance.
    const probe = takePlaces(SCRAPE_LIMIT, userId);
    if (!probe) return overLimit();
    probe();
    const out = await startOrExecuteBatchScrape({
      payload,
      selfHost: url.hostname,
      userId,
      executeScrape: async (page) => {
        const release = takePlaces(SCRAPE_LIMIT, userId);
        if (!release) return { status: 429, body: { ...overLimit().body, ...(isPrivate ? { visibility: 'private' } : {}) } };
        try {
          const { status, body, retryAfter } = await askNode({ path: '/v1/scrape', payload: page, userId, source: `batch-scrape:${principal}` });
          return { status, body, ...(retryAfter ? { retryAfter } : {}) };
        } finally {
          release();
        }
      },
      ...(trackedCtx ? { waitUntil: (work: Promise<unknown>) => trackedCtx.waitUntil(work) } : {}),
    });
    if (!out.ok) {
      if (!out.job) return refusal(out.status, out.error, out.message);
      const { id, status, total, completed, failed, retryable, visibility, data, errors } = out.job;
      return {
        status: out.status,
        body: {
          ok: false,
          error: out.error,
          message: out.message,
          id,
          status,
          url: `${url.origin}/v1/batch/scrape/${id}`,
          total,
          completed,
          failed,
          retryable,
          data,
          errors,
        },
        isPrivate: visibility === 'private',
      };
    }
    const { id, status, total, completed, failed, retryable, visibility, data, errors } = out.job;
    const reply = callCoreWasm<{ includeData: boolean; body: Record<string, unknown> }>('batch_reply', {
      action: 'start',
      found: true,
      origin: url.origin,
      sync: out.syncRequested,
      id,
      status,
      visibility,
      total,
      completed,
      failed,
      retryable,
    });
    return {
      status: out.status,
      body: { ...reply.body, ...(reply.includeData ? { data, errors } : {}) },
    };
  },
);

export const handleBatchScrapeJob = callerRoute(
  { path: '/v1/batch/scrape/:id', methods: { GET: 'read', DELETE: 'fetch' }, span: 'edgefetch.batch_scrape' },
  async ({ method, id, userId }) => {
    const job = getBatchScrapeStatus(id, userId);
    if (method === 'DELETE') {
      const priorStatus = job?.status ?? '';
      const found = cancelBatchScrape(id, userId);
      const reply = callCoreWasm<{ httpStatus: number; isPrivate: boolean; body: Record<string, unknown> }>('batch_reply', {
        action: 'cancel',
        found,
        id,
        status: priorStatus,
        visibility: job?.visibility ?? '',
      });
      return { status: reply.httpStatus, body: reply.body, isPrivate: reply.isPrivate };
    }
    const reply = callCoreWasm<{ httpStatus: number; isPrivate: boolean; includeData?: boolean; body: Record<string, unknown> }>('batch_reply', {
      action: 'status',
      found: Boolean(job),
      id,
      ...(job
        ? {
            userId: job.userId,
            visibility: job.visibility,
            status: job.status,
            total: job.total,
            completed: job.completed,
            failed: job.failed,
            retryable: job.retryable,
            createdAt: job.createdAt,
            updatedAt: job.updatedAt,
            expiresAt: job.expiresAt,
          }
        : {}),
    });
    return {
      status: reply.httpStatus,
      body: reply.includeData && job ? { ...reply.body, data: job.data, errors: job.errors } : reply.body,
      isPrivate: reply.isPrivate,
    };
  },
);
