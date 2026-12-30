/** Batch scrapes: one job for up to 100 URLs, kept in this Worker instance for a day. */
import { isMember, isMemberJobRateOver, recordMemberJobStart } from './caller-limits';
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

const userOf = (userId?: string) => sanitizeStorageUserId(userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');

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
  job: BatchScrapeJobRecord;
  syncRequested: boolean;
  runSync: boolean;
}

/** Starts a batch scrape. Go reads the request and decides which jobs to keep (`internal/crawljob`). */
export async function startOrExecuteBatchScrape(params: {
  payload: Record<string, unknown>;
  selfHost?: string;
  userId?: string;
  executeScrape: (scrapePayload: Record<string, unknown>) => Promise<{ status: number; body: Record<string, unknown> }>;
  waitUntil?: (p: Promise<unknown>) => void;
  tracer?: RequestTracer | TraceContext;
}): Promise<{ ok: true; status: number; syncRequested: boolean; job: BatchScrapeJobRecord } | { ok: false; status: number; error: string; message: string; job?: BatchScrapeJobRecord }> {
  const { payload, selfHost, executeScrape, waitUntil } = params;
  const effectiveUserId = userOf(params.userId);
  const isMemberCaller = isMember(effectiveUserId);
  const activeTracer = getActiveRequestTracer(params.tracer);

  const now = Date.now();
  const held = [...inMemoryBatchJobs.values()];
  const { refusal, batch, drop, job, syncRequested, runSync } = callCoreWasm<BatchDecision>('batch_request', {
    payload: { ...payload, ...(Array.isArray(payload.urls) ? { urls: payload.urls.map(normalizeAddress) } : {}) },
    selfHost,
    userId: effectiveUserId,
    rawUuid: crypto.randomUUID(),
    hasWaitUntil: Boolean(waitUntil),
    isMember: isMemberCaller,
    overRate: isMemberCaller && isMemberJobRateOver(`batch:${effectiveUserId}`, now),
    running: held.filter((j) => j.userId === effectiveUserId && j.status === 'scraping').length,
    kept: held.map(({ id, userId, createdAt }) => ({ id, user: userId, at: createdAt })),
    now,
  });
  if (refusal) return { ok: false, ...refusal };
  if (isMemberCaller) recordMemberJobStart(`batch:${effectiveUserId}`, now);
  for (const id of drop) inMemoryBatchJobs.delete(id);

  const { urls, concurrency, item } = batch;
  inMemoryBatchJobs.set(job.id, job);

  const runBatchCore = async () => {
    try {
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
        job.status = job.completed === 0 && job.failed > 0 ? 'failed' : 'completed';
        job.updatedAt = Date.now();
      }
    } catch (err) {
      if (job.status !== 'cancelled') {
        job.status = 'failed';
        job.errors.push({ url: urls[0] ?? '', error: err instanceof Error ? err.message : String(err) });
        job.failed = job.errors.length;
        job.updatedAt = Date.now();
      }
    }
  };
  const runBatch = () => (activeTracer ? activeTracer.run(runBatchCore) : runBatchCore());

  if (runSync) {
    await runBatch();
    return { ok: true, status: 200, syncRequested, job };
  }
  waitUntil!(runBatch());
  return { ok: true, status: 202, syncRequested, job };
}

export function getBatchScrapeStatus(batchId: string, userId?: string): BatchScrapeJobRecord | null {
  const job = inMemoryBatchJobs.get(batchId);
  if (job && job.expiresAt <= Date.now()) {
    inMemoryBatchJobs.delete(batchId);
    return null;
  }
  return job?.userId === userOf(userId) ? job : null;
}

export function cancelBatchScrape(batchId: string, userId?: string): boolean {
  const job = getBatchScrapeStatus(batchId, userId);
  if (!job) return false;
  const { nextJobStatus } = callCoreWasm<{ nextJobStatus: BatchScrapeJobRecord['status'] }>('batch_reply', {
    action: 'cancel',
    found: true,
    id: job.id,
    status: job.status,
  });
  if (nextJobStatus !== job.status) {
    job.status = nextJobStatus;
    job.updatedAt = Date.now();
  }
  return true;
}
