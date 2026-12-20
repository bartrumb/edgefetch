/** Batch scrape jobs: start, status and cancel. */
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from '../batch-scrape';
import { SCRAPE_LIMIT, takePlaces } from '../caller-limits';
import { callerRoute, refusal } from './caller-route';

const overLimit = refusal(429, 'user_quota_exceeded', SCRAPE_LIMIT.message);

export const handleBatchScrapeStart = callerRoute(
  { path: '/v1/batch/scrape', methods: { POST: 'fetch' }, span: 'edgefetch.batch_scrape' },
  async ({ payload, userId, principal, isPrivate }, { url, askNode, trackedCtx }) => {
    // Each page of the batch takes its own place; here it only has to have a chance.
    const probe = takePlaces(SCRAPE_LIMIT, userId);
    if (!probe) return overLimit;
    probe();
    const out = await startOrExecuteBatchScrape({
      payload,
      selfHost: url.hostname,
      userId,
      executeScrape: async (page) => {
        const release = takePlaces(SCRAPE_LIMIT, userId);
        if (!release) return { status: 429, body: { ...overLimit.body, ...(isPrivate ? { visibility: 'private' } : {}) } };
        try {
          const { status, body, retryAfter } = await askNode({ path: '/v1/scrape', payload: page, userId, source: `batch-scrape:${principal}` });
          return { status, body, ...(retryAfter ? { retryAfter } : {}) };
        } finally {
          release();
        }
      },
      ...(trackedCtx ? { waitUntil: (work: Promise<unknown>) => trackedCtx.waitUntil(work) } : {}),
    });
    if (!out.ok) return refusal(out.status, out.error, out.message);
    const { id, status, total, completed, failed, retryable, data, errors } = out.job;
    return {
      status: out.status,
      body: {
        ...{ ok: true, id, status, total, completed, failed, retryable, url: `${url.origin}/v1/batch/scrape/${id}` },
        ...(payload.sync === true ? { data, errors } : {}),
      },
    };
  },
);

export const handleBatchScrapeJob = callerRoute(
  { path: '/v1/batch/scrape/:id', methods: { GET: 'read', DELETE: 'fetch' }, span: 'edgefetch.batch_scrape' },
  async ({ method, id, userId }) => {
    const job = getBatchScrapeStatus(id, userId);
    const isPrivate = job?.visibility === 'private';
    if (method === 'DELETE') {
      const ok = cancelBatchScrape(id, userId);
      return { status: ok ? 200 : 404, body: { ok, id, status: 'cancelled' }, isPrivate };
    }
    if (!job) return refusal(404, 'batch_not_found');
    const { visibility: _visibility, ...rest } = job;
    return { body: { ok: true, ...rest }, isPrivate };
  },
);
