/** Batch scrapes: one job for up to 100 URLs, kept in this Worker instance for a day. */
import { checkMemberJobRateQuota } from './caller-limits';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { validatePublicHttpsTargetUrl } from './public-url';
import { buildSessionCookieRejectedBody, findCallerCookieRejection, isPrivateRequestPayload, sanitizeStorageUserId } from './storage';

export interface BatchScrapeJobRecord {
  id: string;
  userId?: string;
  visibility: 'public' | 'private';
  status: 'scraping' | 'completed' | 'cancelled' | 'failed';
  total: number;
  completed: number;
  failed: number;
  retryable: number;
  createdAt: number;
  updatedAt: number;
  expiresAt: number;
  data: Array<Record<string, unknown>>;
  errors: Array<{ url: string; error: string; status?: number }>;
}

const inMemoryBatchJobs = new Map<string, BatchScrapeJobRecord>();
const MAX_BATCH_JOBS = 128;
const MAX_BATCH_JOBS_PER_MEMBER = 16;
const MAX_ACTIVE_BATCHES_PER_MEMBER = 4;

export async function startOrExecuteBatchScrape(params: {
  payload: Record<string, unknown>;
  selfHost?: string;
  userId?: string;
  executeScrape: (scrapePayload: Record<string, unknown>) => Promise<{ status: number; body: Record<string, unknown> }>;
  waitUntil?: (p: Promise<unknown>) => void;
  tracer?: RequestTracer | TraceContext;
}): Promise<{ ok: true; status: number; job: BatchScrapeJobRecord } | { ok: false; status: number; error: string; message: string }> {
  const { payload, selfHost, executeScrape, waitUntil } = params;
  const activeAuth = getActiveCallerAuthContext();
  const effectiveUserId = sanitizeStorageUserId(params.userId ?? activeAuth?.userId ?? 'owner');
  const isMemberCaller = activeAuth?.role === 'member' || (effectiveUserId !== 'owner' && activeAuth?.role !== 'owner');
  const activeTracer = getActiveRequestTracer(params.tracer);
  if (findCallerCookieRejection(payload).rejected) {
    const rejected = buildSessionCookieRejectedBody(isPrivateRequestPayload(payload, effectiveUserId));
    return {
      ok: false,
      status: 400,
      error: 'session_cookies_not_supported',
      message: String(rejected.message),
    };
  }
  if (!Array.isArray(payload.urls) || payload.urls.length === 0) {
    return { ok: false, status: 400, error: 'missing_urls', message: 'urls must be a non-empty array of public https:// URLs' };
  }
  if (payload.urls.length > 100) {
    return { ok: false, status: 400, error: 'too_many_urls', message: 'maximum 100 URLs per batch/scrape job' };
  }

  const now = Date.now();
  for (const [k, existingJob] of inMemoryBatchJobs.entries()) {
    if (existingJob.expiresAt <= now) inMemoryBatchJobs.delete(k);
  }

  if (isMemberCaller) {
    if (!checkMemberJobRateQuota(`batch:${effectiveUserId}`, now)) {
      return {
        ok: false,
        status: 429,
        error: 'rate_limited',
        message: 'Per-user batch scrape rate quota exceeded. Please wait before starting more batches.',
      };
    }
    let activeForUser = 0;
    for (const j of inMemoryBatchJobs.values()) {
      if ((j.userId ?? 'owner') === effectiveUserId && j.status === 'scraping') activeForUser++;
    }
    if (activeForUser >= MAX_ACTIVE_BATCHES_PER_MEMBER) {
      return {
        ok: false,
        status: 429,
        error: 'rate_limited',
        message: `Per-user concurrent batch scrape limit (${MAX_ACTIVE_BATCHES_PER_MEMBER}) reached.`,
      };
    }
  }

  const validUrls: string[] = [];
  const invalidErrors: Array<{ url: string; error: string }> = [];
  const ignoreInvalidURLs = Boolean(payload.ignoreInvalidURLs);

  for (const rawU of payload.urls) {
    const check = validatePublicHttpsTargetUrl(rawU, selfHost);
    if (!check.ok) {
      if (!ignoreInvalidURLs) {
        return { ok: false, status: 400, error: 'invalid_url', message: check.message };
      }
      invalidErrors.push({ url: String(rawU), error: check.message });
    } else {
      check.url.hash = '';
      validUrls.push(check.url.toString());
    }
  }

  const batchId = `bch_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`;
  const {
    urls: _omitUrls,
    sync: _omitSync,
    ignoreInvalidURLs: _omitIgnore,
    interact: _omitInteract,
    sessionId: _omitSessionId,
    maxConcurrency,
    ...sharedScrapeOpts
  } = payload;
  const concurrency =
    typeof maxConcurrency === 'number' && Number.isFinite(maxConcurrency)
      ? Math.min(8, Math.max(1, Math.floor(maxConcurrency)))
      : 4;

  const isPrivateBatch = isPrivateRequestPayload(payload, effectiveUserId);
  const job: BatchScrapeJobRecord = {
    id: batchId,
    userId: effectiveUserId,
    visibility: isPrivateBatch ? 'private' : 'public',
    status: 'scraping',
    total: validUrls.length,
    completed: 0,
    failed: invalidErrors.length,
    retryable: 0,
    createdAt: now,
    updatedAt: now,
    expiresAt: now + 24 * 60 * 60_000,
    data: [],
    errors: invalidErrors,
  };

  // Per-tenant batch job retention: evict ONLY this tenant's oldest job first so one user can NEVER evict another tenant's batch job!
  if (effectiveUserId !== 'owner') {
    const ownKeys: string[] = [];
    for (const [k, j] of inMemoryBatchJobs.entries()) {
      if ((j.userId ?? 'owner') === effectiveUserId) ownKeys.push(k);
    }
    while (ownKeys.length >= MAX_BATCH_JOBS_PER_MEMBER) {
      const victim = ownKeys.shift();
      if (victim) inMemoryBatchJobs.delete(victim);
    }
  }
  if (inMemoryBatchJobs.size >= MAX_BATCH_JOBS) {
    // Evict oldest job belonging to the tenant with the most retained jobs
    const countsByUser = new Map<string, number>();
    for (const j of inMemoryBatchJobs.values()) {
      const uid = j.userId ?? 'owner';
      countsByUser.set(uid, (countsByUser.get(uid) ?? 0) + 1);
    }
    let heaviestUser = effectiveUserId;
    let maxCount = 0;
    for (const [uid, cnt] of countsByUser.entries()) {
      if (cnt > maxCount) {
        maxCount = cnt;
        heaviestUser = uid;
      }
    }
    for (const [k, j] of inMemoryBatchJobs.entries()) {
      if ((j.userId ?? 'owner') === heaviestUser) {
        inMemoryBatchJobs.delete(k);
        break;
      }
    }
  }
  inMemoryBatchJobs.set(batchId, job);

  const runBatchCore = async () => {
    for (let i = 0; i < validUrls.length; i += concurrency) {
      if (job.status === 'cancelled') break;
      const chunk = validUrls.slice(i, i + concurrency);
      const results = await Promise.all(
        chunk.map((u) => {
          const runOne = async () => {
            const out = await executeScrape({ ...sharedScrapeOpts, url: u });
            return { u, out };
          };
          return activeTracer ? activeTracer.run(runOne) : runOne();
        }),
      );
      for (const { u, out } of results) {
        if (out.status === 200) {
          job.completed++;
          job.data.push(out.body);
        } else {
          job.failed++;
          job.errors.push({
            url: u,
            error: String(out.body.problem ?? out.body.message ?? out.body.error ?? `HTTP ${out.status}`),
          });
        }
      }
      job.updatedAt = Date.now();
    }
    if (job.status !== 'cancelled') {
      job.status = 'completed';
      job.updatedAt = Date.now();
    }
  };
  const runBatch = () => (activeTracer ? activeTracer.run(runBatchCore) : runBatchCore());

  if (payload.sync === true || !waitUntil) {
    await runBatch();
    return { ok: true, status: 200, job };
  }
  waitUntil(runBatch());
  return { ok: true, status: 202, job };
}

export function getBatchScrapeStatus(batchId: string, userId?: string): BatchScrapeJobRecord | null {
  const job = inMemoryBatchJobs.get(batchId);
  if (!job) return null;
  if (job.expiresAt <= Date.now()) {
    inMemoryBatchJobs.delete(batchId);
    return null;
  }
  const effectiveUserId = sanitizeStorageUserId(userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');
  if ((job.userId ?? 'owner') !== effectiveUserId) {
    return null;
  }
  return job;
}

export function cancelBatchScrape(batchId: string, userId?: string): boolean {
  const job = inMemoryBatchJobs.get(batchId);
  if (!job) return false;
  const effectiveUserId = sanitizeStorageUserId(userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');
  if ((job.userId ?? 'owner') !== effectiveUserId) {
    return false;
  }
  job.status = 'cancelled';
  job.updatedAt = Date.now();
  return true;
}
