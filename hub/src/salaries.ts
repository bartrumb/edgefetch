/**
 * The stored pay ranges behind the `salaries` tool and `POST /v1/salaries`. Every `jobs` search records the ranges
 * employers posted as rows in META, one per posting. Go (`internal/jobs`) reads the call and makes the report.
 */

import { callCoreWasm } from './wasm-bridge';

const SALARY_OBS_DDL =
  'CREATE TABLE IF NOT EXISTS jobs_salary_observations (' +
  'url TEXT PRIMARY KEY, title_family TEXT NOT NULL, seniority TEXT NOT NULL, company_key TEXT NOT NULL, ' +
  'location_bucket TEXT NOT NULL, currency TEXT NOT NULL, seen_at INTEGER NOT NULL, obs_json TEXT NOT NULL)';
const SALARY_OBS_INDEX_DDL =
  'CREATE INDEX IF NOT EXISTS jobs_salary_observations_family ON jobs_salary_observations (title_family, seen_at)';
/** One D1 batch holds no more rows than this. */
const MAX_SALARY_OBSERVATIONS_WRITE = 100;

const salaryTablesReady = new WeakSet<object>();
async function ensureSalaryTables(metaDb: D1Database): Promise<boolean> {
  const key = metaDb as unknown as object;
  if (salaryTablesReady.has(key)) return true;
  try {
    await metaDb.prepare(SALARY_OBS_DDL).run();
    await metaDb.prepare(SALARY_OBS_INDEX_DDL).run();
    salaryTablesReady.add(key);
    return true;
  } catch (err) {
    console.warn(JSON.stringify({ msg: 'edgefetch.salaries_ddl_failed', error: err instanceof Error ? err.message : String(err) }));
    return false;
  }
}

/** One normalized pay observation (shape owned by Go `jobs.SalaryObservation`). */
export interface SalaryObservation {
  url: string;
  titleFamily: string;
  seniority: string;
  companyKey: string;
  locationBucket: string;
  currency: string;
  seenAt: number;
  [k: string]: unknown;
}

/** Stores observations, made here or by the node that ran the search. Best-effort. */
export async function storeSalaryObservations(metaDb: D1Database | undefined, seen: readonly SalaryObservation[]): Promise<number> {
  const observations = seen.slice(0, MAX_SALARY_OBSERVATIONS_WRITE);
  if (!metaDb || observations.length === 0 || !(await ensureSalaryTables(metaDb))) return 0;
  const stmts = observations.map((o) =>
    metaDb
      .prepare(
        `INSERT INTO jobs_salary_observations (url, title_family, seniority, company_key, location_bucket, currency, seen_at, obs_json)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(url) DO UPDATE SET title_family = excluded.title_family, seniority = excluded.seniority,
           company_key = excluded.company_key, location_bucket = excluded.location_bucket, currency = excluded.currency,
           seen_at = excluded.seen_at, obs_json = excluded.obs_json`,
      )
      .bind(o.url, o.titleFamily, o.seniority, o.companyKey, o.locationBucket, o.currency, o.seenAt, JSON.stringify(o)),
  );
  try {
    await metaDb.batch(stmts);
    return observations.length;
  } catch (err) {
    console.warn(JSON.stringify({ msg: 'edgefetch.salaries_write_failed', error: err instanceof Error ? err.message : String(err) }));
    return 0;
  }
}

/** The newest stored observations of one kind of job. */
async function readSalaryObservations(metaDb: D1Database, titleFamily: string, sinceMs: number, most: number): Promise<SalaryObservation[]> {
  if (!(await ensureSalaryTables(metaDb))) return [];
  const rows = await metaDb
    .prepare(
      'SELECT obs_json FROM jobs_salary_observations WHERE title_family = ? AND seen_at >= ? ORDER BY seen_at DESC LIMIT ?',
    )
    .bind(titleFamily, sinceMs, most)
    .all<{ obs_json: string }>()
    .catch((err) => {
      console.warn(JSON.stringify({ msg: 'edgefetch.salaries_read_failed', error: err instanceof Error ? err.message : String(err) }));
      return null;
    });
  const out: SalaryObservation[] = [];
  for (const r of rows?.results ?? []) {
    try {
      const parsed = JSON.parse(r.obs_json) as SalaryObservation;
      if (parsed && typeof parsed.url === 'string') out.push(parsed);
    } catch {
      // skip corrupt rows; Go re-validates every row anyway
    }
  }
  return out;
}

export interface SalariesToolPayload {
  title?: string;
  location?: string;
  seniority?: string;
  company?: string;
  currency?: string;
  basis?: 'base' | 'total' | 'ote' | 'all';
  maxAgeDays?: number;
  /** Run a live jobs search first to collect fresh observations (also automatic when data is thin). */
  refresh?: boolean;
  /** Include the rendered markdown summary table alongside structured percentiles (default: true). */
  includeMarkdown?: boolean;
}

/** The caller's request as Go read it (`jobs.SalaryRequest`). */
interface SalaryRequest {
  title: string;
  location?: string;
  company?: string;
  sinceMs: number;
  query: { titleFamily: string };
}

/**
 * Answers `salaries` from the stored observations. Go checks the call, makes the report and says when a jobs search should
 * look for more first. `runJobsSearch` runs that search; the jobs tool records what it finds.
 */
export async function executeSalariesCall(params: {
  payload: SalariesToolPayload;
  env: { META?: D1Database };
  runJobsSearch?: (payload: Record<string, unknown>) => Promise<unknown>;
  now?: number;
}): Promise<{ status: number; body: Record<string, unknown> }> {
  const { META } = params.env;
  const { request, refusal, maxStored } = callCoreWasm<{
    request: SalaryRequest | null;
    refusal: { status: number; error: string; message: string } | null;
    maxStored: number;
  }>('salary_request', { payload: params.payload, nowMs: params.now ?? Date.now() });
  if (!request) {
    const { status = 400, ...why } = refusal ?? {};
    return { status, body: { ok: false, ...why } };
  }
  if (!META) {
    return { status: 503, body: { ok: false, error: 'storage_unavailable', message: 'Salary observations need the META D1 binding.' } };
  }
  const answer = async (refreshed: boolean) =>
    callCoreWasm<{ answer: Record<string, unknown>; needsSearch: boolean; refreshJobsPayload?: Record<string, unknown> }>('salary_answer', {
      request,
      stored: await readSalaryObservations(META, request.query.titleFamily, request.sinceMs, maxStored),
      refreshed,
    });

  let found = await answer(false);
  let refreshErr = '';
  let refreshStatus = 502;
  if (found.needsSearch && params.runJobsSearch && found.refreshJobsPayload) {
    try {
      const refreshed = await params.runJobsSearch(found.refreshJobsPayload);
      const reply = refreshed && typeof refreshed === 'object' ? (refreshed as { status?: unknown; body?: unknown }) : null;
      const body = reply?.body && typeof reply.body === 'object' ? (reply.body as { ok?: unknown; error?: unknown; message?: unknown }) : null;
      const succeeded = !reply || ((reply.status === undefined || reply.status === 200) && body?.ok !== false);
      if (succeeded) {
        found = await answer(true);
      } else {
        if (typeof reply?.status === 'number' && reply.status >= 400) refreshStatus = reply.status;
        refreshErr = String(body?.message || body?.error || `HTTP ${reply?.status ?? 502}`);
      }
    } catch (err) {
      refreshErr = err instanceof Error ? err.message : String(err);
    }
  }
  const formatAnswer = (body: Record<string, unknown>) => {
    if (params.payload.includeMarkdown === false && 'markdown' in body) {
      const { markdown: _markdown, ...rest } = body;
      return rest;
    }
    return body;
  };
  if (refreshErr) {
    if (Number(found.answer.matched ?? 0) === 0) {
      return { status: refreshStatus, body: { ...formatAnswer(found.answer), ok: false, error: 'refresh_failed', message: refreshErr } };
    }
    return { status: 200, body: { ...formatAnswer(found.answer), refreshError: refreshErr } };
  }
  return { status: 200, body: formatAnswer(found.answer) };
}
