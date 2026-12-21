/** Batch scrapes: one job for up to 100 URLs, kept in this Worker instance for a day. */
import { isMemberJobRateOver, recordMemberJobStart } from './caller-limits';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { normalizeAddress } from './public-url';
import { sanitizeStorageUserId } from './storage';
import { callCoreWasm } from './wasm-bridge';

export interface BatchScrapeJobRecord {
  id: string;
  userId: string;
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
interface BatchDecision {
  refusal?: { status: number; error: string; message: string };
  batch: {
    urls: string[];
    invalid: Array<{ url: string; error: string }>;
    concurrency: number;
    private: boolean;
    /** The scrape options that apply to every address. */
    item: Record<string, unknown>;
  };
  /** The jobs that make room for this one. */
  drop: string[];
}

/** Starts a batch scrape. Go reads the request and decides which jobs to keep (`internal/crawljob`). */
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

  const now = Date.now();
  const batchId = `bch_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`;
  const held = [...inMemoryBatchJobs.values()];
  const { refusal, batch, drop } = callCoreWasm<BatchDecision>('batch_request', {
    payload: { ...payload, ...(Array.isArray(payload.urls) ? { urls: payload.urls.map(normalizeAddress) } : {}) },
    selfHost,
    userId: effectiveUserId,
    isMember: isMemberCaller,
    overRate: isMemberCaller && isMemberJobRateOver(`batch:${effectiveUserId}`, now),
    running: held.filter((j) => j.userId === effectiveUserId && j.status === 'scraping').length,
    kept: [...held.map(({ id, userId, createdAt }) => ({ id, user: userId, at: createdAt })), { id: batchId, user: effectiveUserId, at: now }],
    now,
  });
  if (refusal) return { ok: false, ...refusal };
  if (isMemberCaller) recordMemberJobStart(`batch:${effectiveUserId}`, now);
  for (const id of drop) inMemoryBatchJobs.delete(id);

  const { urls, invalid, concurrency, item } = batch;
  const job: BatchScrapeJobRecord = {
    id: batchId,
    userId: effectiveUserId,
    visibility: batch.private ? 'private' : 'public',
    status: 'scraping',
    total: urls.length,
    completed: 0,
    failed: invalid.length,
    retryable: 0,
    createdAt: now,
    updatedAt: now,
    expiresAt: now + 24 * 60 * 60_000,
    data: [],
    errors: invalid,
  };
  inMemoryBatchJobs.set(batchId, job);

  const runBatchCore = async () => {
    for (let i = 0; i < urls.length && job.status !== 'cancelled'; i += concurrency) {
      const chunk = urls.slice(i, i + concurrency);
      const answers = await Promise.all(
        chunk.map((url) => {
          const runOne = () => executeScrape({ ...item, url });
          return activeTracer ? activeTracer.run(runOne) : runOne();
        }),
      );
      const { problems } = callCoreWasm<{ problems: string[] }>('job_problems', {
        answers: answers.map(({ status, body }) => ({
          status, body: { ok: body.ok, problem: body.problem, message: body.message, error: body.error },
        })),
      });
      problems.forEach((error, n) => {
        if (error) job.errors.push({ url: chunk[n]!, error });
        else job.data.push(answers[n]!.body);
      });
      job.completed = job.data.length;
      job.failed = job.errors.length;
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
  if (job.userId !== effectiveUserId) {
    return null;
  }
  return job;
}

export function cancelBatchScrape(batchId: string, userId?: string): boolean {
  const job = inMemoryBatchJobs.get(batchId);
  if (!job) return false;
  const effectiveUserId = sanitizeStorageUserId(userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');
  if (job.userId !== effectiveUserId) {
    return false;
  }
  if (job.status === 'scraping') {
    job.status = 'cancelled';
    job.updatedAt = Date.now();
  }
  return true;
}
