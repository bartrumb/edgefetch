/**
 * Crawls. This hub keeps the record of a crawl, its pages and its webhooks; nodes read the pages and decide which links to
 * follow (internal/hub/crawl_run.go), in steps of under a minute.
 */
import { sha256Hex } from './bytes';
import { WorkflowEntrypoint, type WorkflowEvent, type WorkflowStep } from 'cloudflare:workers';
import { NonRetryableError } from 'cloudflare:workflows';
import type { HubEventInput } from './activity-log';
import { configureAdapterDiagnostics } from './adapter-diagnostics';
import { isMember, isMemberJobRateOver, recordMemberJobStart } from './caller-limits';
import { ensureTable } from './d1-schema';
import { applyHubSecretOverlayFromBinding } from './hub-secrets';
import { hubShardNames } from './hub-shards';
import { indexPage } from './node-page';
import { type AskNode, createAskNode, type NodeRelayStub } from './node-processing';
import { getActiveCallerAuthContext } from './oauth';
import { setActiveSpanAttribute } from './otel';
import { normalizeAddress } from './public-url';
import { bypassedHosts, getEffectiveRobotsBypassHosts } from './robots-bypass';
import { collectionKey } from './search-index';
import {
  type ArtifactVisibility,
  type OptionalStorageBindings,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
} from './storage';
import { callCoreWasm } from './wasm-bridge';
import { deliverSignedWebhook, type WebhookConfig, type WebhookEventType } from './webhook';

export interface CrawlJobOptions {
  userId?: string;
  visibility?: ArtifactVisibility;
  respectRobots?: boolean;
  limit: number;
  maxDepth: number;
  allowSubdomains: boolean;
  allowExternalLinks: boolean;
  crawlEntireDomain: boolean;
  regexOnFullURL: boolean;
  ignoreQueryParameters: boolean;
  deduplicateSimilarURLs: boolean;
  sitemap: 'include' | 'skip' | 'only';
  delayMs?: number;
  includePaths: string[];
  excludePaths: string[];
  collectionId?: string;
  renderMode?: 'off' | 'auto' | 'always';
  webhook?: WebhookConfig;
  target: 'auto' | 'agent';
  site?: string;
}

const crawlsTable = (db: D1Database) =>
  ensureTable(db, 'crawls', {
    columns: [{ column: 'user_id', alterSql: "ALTER TABLE crawls ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" }],
    index: 'CREATE INDEX IF NOT EXISTS crawls_user_idx ON crawls(user_id, created_at DESC)',
  });

const crawlPagesTable = (db: D1Database) =>
  ensureTable(db, 'private_crawl_pages', {
    create: `CREATE TABLE IF NOT EXISTS private_crawl_pages (
         id INTEGER PRIMARY KEY AUTOINCREMENT,
         crawl_id TEXT NOT NULL,
         user_id TEXT NOT NULL,
         url TEXT NOT NULL,
         status INTEGER NOT NULL,
         outcome TEXT NOT NULL,
         title TEXT,
         content_sha256 TEXT,
         r2_key TEXT,
         markdown_inline TEXT,
         fetched_at INTEGER NOT NULL,
         warnings_json TEXT,
         blocked_json TEXT
       )`,
    columns: [
      { column: 'warnings_json', alterSql: 'ALTER TABLE private_crawl_pages ADD COLUMN warnings_json TEXT' },
      { column: 'blocked_json', alterSql: 'ALTER TABLE private_crawl_pages ADD COLUMN blocked_json TEXT' },
    ],
    index: 'CREATE INDEX IF NOT EXISTS private_crawl_pages_idx ON private_crawl_pages(crawl_id, user_id, fetched_at ASC)',
  });

export async function createCrawlJob(params: {
  payload: Record<string, unknown>;
  metaDb?: D1Database;
  selfHost?: string;
  userId?: string;
  /** The sites whose robots.txt the owner lets callers ignore. */
  robotsBypassHosts?: () => Promise<string[]>;
  now?: number;
}): Promise<
  | { ok: true; crawlId: string; rootUrl: string; options: CrawlJobOptions; collection: string }
  | { ok: false; status: number; error: string; message: string }
> {
  const { payload, metaDb, selfHost, robotsBypassHosts, now = Date.now() } = params;
  const effectiveUserId = sanitizeStorageUserId(params.userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');
  const isMemberCaller = isMember(effectiveUserId);
  if (metaDb) await crawlsTable(metaDb);
  const running = isMemberCaller && metaDb ? await memberRunningCrawls(metaDb, effectiveUserId) : 0;
  const overRate = isMemberCaller && Boolean(metaDb) && isMemberJobRateOver(`crawl:${effectiveUserId}`, now);

  const { webhook } = payload as { webhook?: { url?: unknown } };
  const asked = {
    ...payload,
    url: normalizeAddress(payload.url),
    ...(webhook && typeof webhook === 'object' && !Array.isArray(webhook) ? { webhook: { ...webhook, url: normalizeAddress(webhook.url) } } : {}),
  };
  const bypassHosts =
    payload.respectRobots === false || payload.robots === false ? ((await robotsBypassHosts?.()) ?? []) : undefined;
  const { refusal, crawlId, rootUrl, options, stored, collection } = callCoreWasm<{
    refusal?: Refusal;
    crawlId: string;
    rootUrl: string;
    options: CrawlJobOptions;
    stored: unknown;
    collection: string;
  }>('crawl_request', {
    payload: asked,
    selfHost,
    userId: effectiveUserId,
    rawUuid: crypto.randomUUID(),
    canStore: Boolean(metaDb),
    isMember: isMemberCaller,
    overRate,
    running,
    ...(bypassHosts !== undefined ? { robotsBypassHosts: bypassHosts } : {}),
  });
  if (refusal) return { ok: false, ...refusal };
  if (isMemberCaller) recordMemberJobStart(`crawl:${effectiveUserId}`, now);

  await metaDb!
    .prepare(
      `INSERT INTO crawls (id, user_id, root_url, status, options_json, discovered_count, fetched_count, failed_count, created_at, updated_at)
       VALUES (?, ?, ?, 'queued', ?, 1, 0, 0, ?, ?)`,
    )
    .bind(crawlId, effectiveUserId, rootUrl, JSON.stringify(stored), now, now)
    .run();

  return { ok: true, crawlId, rootUrl, options, collection };
}

interface Refusal {
  status: number;
  error: string;
  message: string;
}

/** How many crawls a member currently has queued or running. */
async function memberRunningCrawls(db: D1Database, userId: string): Promise<number> {
  const row = await db
    .prepare("SELECT COUNT(*) AS c FROM crawls WHERE user_id = ? AND status IN ('queued', 'running')")
    .bind(userId)
    .first<{ c: number }>()
    .catch(() => null);
  return row?.c ?? 0;
}

/** What a crawl has done so far. `state` is the node's own: the pages still to read and those already seen. */
interface CrawlProgress {
  done: boolean;
  state?: unknown;
  discovered: number;
  fetched: number;
  failed: number;
  trace: Array<Record<string, unknown>>;
  blocked?: Record<string, unknown>;
}

interface CrawlRun {
  crawlId: string;
  rootUrl: string;
  options: CrawlJobOptions;
  userId?: string | undefined;
  env: OptionalStorageBindings & { WEBHOOK_SECRET?: string };
  askNode: AskNode;
  selfHost?: string | undefined;
  webhookFetchFn?: typeof fetch;
}

/** No node could read the next pages now. */
class CrawlStepFailed extends Error {
  readonly httpStatus?: number;
  readonly blocked?: Record<string, unknown>;
  constructor(message: string, httpStatus?: number, blocked?: Record<string, unknown>) {
    super(message);
    this.httpStatus = httpStatus;
    this.blocked = blocked;
  }
}

interface CrawlFailureDetails {
  problem: string;
  httpStatus?: number;
  blocked?: Record<string, unknown>;
}

function extractCrawlFailure(err: unknown): CrawlFailureDetails {
  const problem = err instanceof Error ? err.message : String(err);
  if (err instanceof CrawlStepFailed) {
    return {
      problem,
      ...(err.httpStatus !== undefined ? { httpStatus: err.httpStatus } : {}),
      ...(err.blocked ? { blocked: err.blocked } : {}),
    };
  }
  const obj = err && typeof err === 'object' ? (err as { httpStatus?: unknown; blocked?: unknown }) : undefined;
  const httpStatus = typeof obj?.httpStatus === 'number' ? obj.httpStatus : undefined;
  const blocked =
    obj?.blocked && typeof obj.blocked === 'object' && !Array.isArray(obj.blocked)
      ? (obj.blocked as Record<string, unknown>)
      : undefined;
  return {
    problem,
    ...(httpStatus !== undefined ? { httpStatus } : {}),
    ...(blocked ? { blocked } : {}),
  };
}

function userOf(run: CrawlRun): string {
  return sanitizeStorageUserId(run.userId ?? run.options.userId ?? 'owner');
}

async function sendCrawlEvent(run: CrawlRun, event: WebhookEventType, data: Record<string, unknown>): Promise<void> {
  if (!run.options.webhook) return;
  const env = run.env as { SAFE_PUBLIC_FETCH?: typeof fetch; SAFE_FETCH?: typeof fetch };
  const fetchFn = run.webhookFetchFn ?? env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
  await deliverSignedWebhook({
    webhook: run.options.webhook,
    event,
    crawlId: run.crawlId,
    data,
    ...(run.selfHost ? { selfHost: run.selfHost } : {}),
    ...(fetchFn ? { fetchFn } : {}),
  });
}

/** Marks a crawl as running. Null when it was cancelled before it began. */
async function beginCrawl(run: CrawlRun): Promise<CrawlProgress | null> {
  const db = run.env.META!;
  await crawlsTable(db);
  await crawlPagesTable(db);
  await db.prepare("UPDATE crawls SET status = 'running', updated_at = ? WHERE id = ? AND status != 'cancelled'").bind(Date.now(), run.crawlId).run();
  if (await isCancelled(run)) return null;
  await sendCrawlEvent(run, 'crawl.started', { rootUrl: run.rootUrl, limit: run.options.limit, maxDepth: run.options.maxDepth });
  return { done: false, discovered: 1, fetched: 0, failed: 0, trace: [] };
}

async function isCancelled(run: CrawlRun): Promise<boolean> {
  const row = await run.env.META!.prepare('SELECT status FROM crawls WHERE id = ? LIMIT 1').bind(run.crawlId).first<{ status: string }>();
  return row?.status === 'cancelled';
}

/** Has a node read the next pages of a crawl, and stores them. */
async function crawlStep(run: CrawlRun, progress: CrawlProgress, seconds: number): Promise<CrawlProgress> {
  const { options, env } = run;
  const userId = userOf(run);
  const { userId: _user, webhook: _webhook, collectionId: _collection, delayMs, ...crawl } = options;
  const answer = await run.askNode({
    path: '/v1/crawl',
    payload: { ...crawl, url: run.rootUrl, ...(delayMs !== undefined ? { delay: delayMs / 1_000 } : {}) },
    userId,
    source: 'crawl',
    crawl: { seconds, ...(progress.state !== undefined ? { state: progress.state } : {}) },
  });
  const { data, state, ...reply } = answer.body;
  const pages = (data ?? []) as NodeCrawlPage[];
  const { state: _before, ...soFar } = progress;
  const step = callCoreWasm<{
    progress: CrawlProgress;
    problem: string;
    mayRetry: boolean;
    maxPagesToStore?: number;
    maxErrorsToStore?: number;
    blocked?: Record<string, unknown>;
  }>('crawl_step', {
    progress: soFar,
    answer: { status: answer.status, pages: pages.length, reply },
    limit: options.limit,
  });
  if (step.problem) {
    const err = step.mayRetry ? new CrawlStepFailed(step.problem, answer.status, step.blocked) : new NonRetryableError(step.problem);
    if (!step.mayRetry) {
      const tagged = err as unknown as { httpStatus?: number; blocked?: Record<string, unknown> };
      tagged.httpStatus = answer.status;
      if (step.blocked) tagged.blocked = step.blocked;
    }
    throw err;
  }

  const next: CrawlProgress = { ...step.progress, state };
  const pagesToStore = typeof step.maxPagesToStore === 'number' && step.maxPagesToStore >= 0
    ? pages.slice(0, step.maxPagesToStore)
    : pages;
  for (const page of pagesToStore) await storeCrawledPage(run, userId, page);
  const db = env.META!;
  const rawErrors = (reply.errors ?? []) as Array<{ url: string; status?: number; outcome?: string; error?: string; blocked?: Record<string, unknown> }>;
  const errorsToStore = typeof step.maxErrorsToStore === 'number' && step.maxErrorsToStore >= 0
    ? rawErrors.slice(0, step.maxErrorsToStore)
    : rawErrors;
  for (const e of errorsToStore) {
    await insertCrawlPage(db, {
      crawlId: run.crawlId,
      userId,
      url: e.url,
      status: e.status ?? 0,
      outcome: e.outcome || e.error || 'error',
      ...(e.blocked && typeof e.blocked === 'object' && !Array.isArray(e.blocked) ? { blocked: e.blocked } : {}),
    });
  }
  await db
    .prepare('UPDATE crawls SET discovered_count = ?, fetched_count = ?, failed_count = ?, updated_at = ? WHERE id = ?')
    .bind(next.discovered, next.fetched, next.failed, Date.now(), run.crawlId)
    .run();
  return next;
}

/** A page of a crawl step: the scrape reply a node would give for it. */
interface NodeCrawlPage {
  url: string;
  status: number;
  title?: string;
  markdown?: string;
  contentState?: string;
  warnings?: string[];
  metadata?: { title?: string };
}

async function storeCrawledPage(run: CrawlRun, userId: string, page: NodeCrawlPage): Promise<void> {
  const { env, options } = run;
  const markdown = (page.markdown ?? '').trim();
  const sha = markdown ? await sha256Hex(markdown) : undefined;
  const prep = callCoreWasm<{
    isPrivate: boolean;
    title?: string;
    r2Key?: string;
    inlineMaxChars: number;
    previewMaxChars: number;
    indexOwner: string;
  }>('crawl_prepare_page', {
    userId,
    visibility: options.visibility ?? '',
    pageTitle: page.title ?? '',
    metaTitle: page.metadata?.title ?? '',
    contentSha256: sha ?? '',
    pipelineVersion: SCRAPE_PIPELINE_VERSION,
  });
  let r2Key: string | undefined;
  if (markdown && prep.r2Key && env.ARTIFACTS) {
    r2Key = await env.ARTIFACTS.put(prep.r2Key, markdown, { httpMetadata: { contentType: 'text/markdown; charset=utf-8' } }).then(
      () => prep.r2Key,
      () => undefined,
    );
  }
  await insertCrawlPage(env.META!, {
    crawlId: run.crawlId,
    userId,
    url: page.url,
    status: page.status,
    outcome: 'ok',
    ...(page.warnings?.length ? { warnings: page.warnings } : {}),
    ...(prep.title ? { title: prep.title } : {}),
    ...(sha ? { sha } : {}),
    ...(r2Key ? { r2Key } : { inline: markdown.slice(0, prep.inlineMaxChars) }),
  });
  if (env.SEARCH && options.collectionId) {
    await indexPage(env.SEARCH, {
      collectionId: collectionKey(options.collectionId, userId, prep.isPrivate),
      page: { url: page.url, markdown, ...(prep.title ? { title: prep.title } : {}), ...(page.contentState ? { contentState: page.contentState } : {}) },
      owner: prep.indexOwner,
      now: Date.now(),
    });
  }
  await sendCrawlEvent(run, 'crawl.page', {
    url: page.url,
    status: page.status,
    title: prep.title,
    markdownPreview: markdown.slice(0, prep.previewMaxChars),
  });
}

/** A repeated step stores no page twice. */
async function insertCrawlPage(
  db: D1Database,
  p: {
    crawlId: string;
    userId: string;
    url: string;
    status: number;
    outcome: string;
    title?: string;
    sha?: string;
    r2Key?: string;
    inline?: string;
    warnings?: string[];
    blocked?: Record<string, unknown>;
  },
): Promise<void> {
  await db
    .prepare(
      `INSERT INTO private_crawl_pages (crawl_id, user_id, url, status, outcome, title, content_sha256, r2_key, markdown_inline, fetched_at, warnings_json, blocked_json)
       SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
       WHERE NOT EXISTS (SELECT 1 FROM private_crawl_pages WHERE crawl_id = ? AND user_id = ? AND url = ?)`,
    )
    .bind(
      p.crawlId,
      p.userId,
      p.url,
      p.status,
      p.outcome,
      p.title ?? null,
      p.sha ?? null,
      p.r2Key ?? null,
      p.inline ?? null,
      Date.now(),
      p.warnings ? JSON.stringify(p.warnings) : null,
      p.blocked ? JSON.stringify(p.blocked) : null,
      p.crawlId,
      p.userId,
      p.url,
    )
    .run();
}

async function finishCrawl(
  run: CrawlRun,
  progress: CrawlProgress,
  problem?: string,
  httpStatus?: number,
  blockedOverride?: Record<string, unknown>,
): Promise<CrawlOutcome> {
  const { options, crawlId, rootUrl } = run;
  const counts = { fetchedCount: progress.fetched, failedCount: progress.failed, discoveredCount: progress.discovered };
  if (await isCancelled(run)) return { status: 'cancelled', ...counts };
  const endProblem = problem ?? (progress.fetched === 0 && progress.failed > 0 ? 'All crawl targets failed.' : undefined);
  const status = endProblem === undefined ? 'completed' : 'failed';
  const now = Date.now();
  const traceJson = progress.trace.length > 0 ? JSON.stringify(progress.trace) : null;
  const errStatus = httpStatus ?? null;
  const blocked = blockedOverride ?? progress.blocked;
  const blockedJson = blocked && Object.keys(blocked).length > 0 ? JSON.stringify(blocked) : null;
  const jsonSetArgs: string[] = [];
  const extraBinds: Array<string | number> = [];
  if (traceJson !== null) {
    jsonSetArgs.push("'$.trace', json(?)");
    extraBinds.push(traceJson);
  }
  if (errStatus !== null) {
    jsonSetArgs.push("'$.errorStatus', ?");
    extraBinds.push(errStatus);
  }
  if (blockedJson !== null) {
    jsonSetArgs.push("'$.blocked', json(?)");
    extraBinds.push(blockedJson);
  }
  const optionsExpr = jsonSetArgs.length > 0 ? `json_set(options_json, ${jsonSetArgs.join(', ')})` : 'options_json';
  await run.env
    .META!.prepare(
      `UPDATE crawls
       SET status = ?,
           options_json = ${optionsExpr},
           discovered_count = ?, fetched_count = ?, failed_count = ?, updated_at = ?, finished_at = ?
       WHERE id = ? AND status != 'cancelled'`,
    )
    .bind(status, ...extraBinds, progress.discovered, progress.fetched, progress.failed, now, now, crawlId)
    .run();
  const bypassed = bypassedHosts(progress.trace);
  if (bypassed.length > 0) {
    setActiveSpanAttribute('edgefetch.robots.bypassed', true);
    setActiveSpanAttribute('edgefetch.robots.bypass_host', bypassed.join(','));
  }
  if (options.webhook) {
    const { collectionId } = options;
    const { event, data } = callCoreWasm<{ event: WebhookEventType; data: Record<string, unknown> }>('crawl_end', {
      rootUrl, collectionId, userId: userOf(run), counts: progress, problem: endProblem,
    });
    await sendCrawlEvent(run, event, data);
  }
  return {
    status,
    ...counts,
    ...(endProblem !== undefined ? { error: endProblem } : {}),
    ...(httpStatus !== undefined ? { httpStatus } : {}),
    ...(progress.trace.length > 0 ? { trace: progress.trace } : {}),
    ...(blocked && Object.keys(blocked).length > 0 ? { blocked } : {}),
  };
}

export interface CrawlOutcome {
  status: 'completed' | 'cancelled' | 'failed';
  fetchedCount: number;
  failedCount: number;
  discoveredCount: number;
  error?: string;
  httpStatus?: number;
  trace?: Array<Record<string, unknown>>;
  blocked?: Record<string, unknown>;
}

/** Runs a crawl inside one request, for at most `maxRuntimeMs`. A hub with Workflows uses CrawlWorkflow instead. */
export async function executeCrawlJob(params: CrawlRun & { maxRuntimeMs?: number }): Promise<CrawlOutcome> {
  const until = Date.now() + (params.maxRuntimeMs ?? 120_000);
  let progress = await beginCrawl(params);
  if (!progress) return { status: 'cancelled', fetchedCount: 0, failedCount: 0, discoveredCount: 1 };
  try {
    while (!progress.done) {
      if (await isCancelled(params)) break;
      const budget = callCoreWasm<{ stop: boolean; problem?: string; stepSeconds: number }>('crawl_step_budget', {
        remainingMs: until - Date.now(),
        hasState: progress.state !== undefined,
        fetched: progress.fetched,
      });
      if (budget.stop) {
        if (budget.problem) throw new Error(budget.problem);
        break;
      }
      progress = await crawlStep(params, progress, budget.stepSeconds);
    }
    return await finishCrawl(params, progress);
  } catch (err) {
    const { problem, httpStatus, blocked } = extractCrawlFailure(err);
    return finishCrawl(params, progress, problem, httpStatus, blocked);
  }
}

/** A waitUntil() task is stopped 30 seconds after the response. */
const BACKGROUND_CRAWL_MS = 23_000;

/** Starts a crawl that was created: as a Workflow if this hub has them, else in this request. Returns its outcome if `sync`. */
export async function startCrawl(params: {
  crawl: { crawlId: string; rootUrl: string; options: CrawlJobOptions };
  userId?: string | undefined;
  env: CrawlRun['env'] & { CRAWL?: { create(opts: { id: string; params: CrawlWorkflowParams }): Promise<unknown> } };
  askNode: AskNode;
  selfHost: string;
  sync?: boolean;
  waitUntil?: ((work: Promise<unknown>) => void) | undefined;
}): Promise<CrawlOutcome | undefined> {
  const { crawl, userId, env, askNode, selfHost, sync, waitUntil } = params;
  if (!sync && env.CRAWL) {
    try {
      await env.CRAWL.create({ id: crawl.crawlId, params: { ...crawl, selfHost, ...(userId !== undefined ? { userId } : {}) } });
      return undefined;
    } catch (err) {
      console.warn(JSON.stringify({ msg: 'edgefetch.crawl_workflow_not_started', error: String(err) }));
    }
  }
  const run = { ...crawl, userId, env, askNode, selfHost };
  if (sync) return executeCrawlJob(run);
  if (waitUntil) waitUntil(executeCrawlJob({ ...run, maxRuntimeMs: BACKGROUND_CRAWL_MS }));
  else await executeCrawlJob(run);
  return undefined;
}

export interface CrawlWorkflowParams {
  crawlId: string;
  rootUrl: string;
  userId?: string;
  options?: CrawlJobOptions;
  selfHost?: string;
}

/** Runs a crawl one saved step at a time. A step that found no node is tried again for about ten minutes. */
export class CrawlWorkflow extends WorkflowEntrypoint<CrawlWorkflowEnv, CrawlWorkflowParams> {
  override async run(event: WorkflowEvent<CrawlWorkflowParams>, step: WorkflowStep): Promise<{ crawlId: string; status: string }> {
    const { crawlId, rootUrl, options, userId, selfHost } = event.payload;
    const env = await applyHubSecretOverlayFromBinding(this.env);
    configureAdapterDiagnostics(env);
    if (!env.META) return { crawlId, status: 'unconfigured' };
    if (!rootUrl || !options) return { crawlId, status: 'missing' };
    const { AGENT_HUB } = env;
    const { META: metaDb } = env;
    const shard = (name: string) => AGENT_HUB.get(AGENT_HUB.idFromName(name));
    const shards = hubShardNames(env.HUB_SHARDS);
    const askNode = createAskNode({
      env,
      shardsFor: () => shards.map(shard),
      robotsBypassHosts: () =>
        getEffectiveRobotsBypassHosts({
          ...(AGENT_HUB
            ? {
                getHubSetting: (k) => shard(shards[0]).getHubSetting?.(k) ?? Promise.resolve(null),
                cacheScope: AGENT_HUB,
              }
            : {}),
          metaDb,
          envRaw: env.ROBOTS_BYPASS_HOSTS,
        }),
      selfHost,
      recordEvents: (events) => shard(shards[0]).recordHubEvents(events),
    });
    const run: CrawlRun = { crawlId, rootUrl, options, userId, env, askNode, selfHost };

    let progress = fromStep(await step.do('begin', async () => JSON.stringify(await beginCrawl(run))));
    if (!progress) return { crawlId, status: 'cancelled' };
    let problem: string | undefined;
    let httpStatus: number | undefined;
    let blocked: Record<string, unknown> | undefined;
    const { stepSeconds } = callCoreWasm<{ stepSeconds: number }>('crawl_step_budget', {
      remainingMs: 60_000,
      hasState: false,
      fetched: 0,
    });
    try {
      for (let n = 1; !progress.done; n++) {
        const before: CrawlProgress = progress;
        const saved = await step.do(
          `read pages ${n}`,
          { retries: { limit: 6, delay: '10 seconds', backoff: 'exponential' }, timeout: '3 minutes' },
          async () => {
            if (await isCancelled(run)) return JSON.stringify({ ...before, done: true });
            try {
              return JSON.stringify(await crawlStep(run, before, stepSeconds));
            } catch (err) {
              if (err instanceof NonRetryableError) {
                return JSON.stringify({ terminalFailure: extractCrawlFailure(err) });
              }
              throw err;
            }
          },
        );
        const parsed = fromCrawlStep(saved);
        if (parsed && 'terminalFailure' in parsed) {
          ({ problem, httpStatus, blocked } = parsed.terminalFailure);
          break;
        }
        progress = parsed ?? before;
      }
    } catch (err) {
      ({ problem, httpStatus, blocked } = extractCrawlFailure(err));
    }
    const last = progress;
    const status = await step.do(
      'finish',
      async () => (await finishCrawl(run, last, problem, httpStatus, blocked)).status,
    );
    return { crawlId, status };
  }
}

type WorkflowStepSaved = CrawlProgress | { terminalFailure: CrawlFailureDetails };

/** What a step saved. */
function fromStep(saved: string): CrawlProgress | null {
  return JSON.parse(saved) as CrawlProgress | null;
}

function fromCrawlStep(saved: string): WorkflowStepSaved | null {
  return JSON.parse(saved) as WorkflowStepSaved | null;
}

interface CrawlWorkflowEnv extends OptionalStorageBindings {
  AGENT_HUB: {
    idFromName(name: string): unknown;
    get(id: unknown): NodeRelayStub & {
      recordHubEvents(events: HubEventInput[]): Promise<void>;
      getHubSetting?(key: string): Promise<string | null>;
    };
  };
  HUB_SHARDS?: string;
  ROBOTS_BYPASS_HOSTS?: string;
  WEBHOOK_SECRET?: string;
  EDGEFETCH_ADAPTER_DIAGNOSTICS?: string;
}

/**
 * Polls a just-dispatched crawl until it reaches a terminal status or `waitMs` elapses. Returns the same body a
 * `{ crawlId }` poll returns (pages included) once the crawl is done, or `null` if it is still running, so the caller
 * can answer with the usual queued response.
 */
export async function waitForSmallCrawl(params: {
  crawlId: string;
  metaDb?: D1Database;
  bucket?: R2Bucket;
  userId?: string;
  waitMs?: number;
  now?: () => number;
  sleep?: (ms: number) => Promise<void>;
}): Promise<{ crawl: Record<string, unknown>; errorStatus?: number; blocked?: Record<string, unknown> } | null> {
  const now = params.now ?? Date.now;
  const sleep = params.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  const startMs = now();
  const waitLimit =
    params.waitMs ??
    callCoreWasm<{ defaultWaitMs: number }>('crawl_poll_step', { status: '', delayMs: 0, remainingMs: 1 }).defaultWaitMs;
  let delayMs = 0;
  for (;;) {
    const st = await getCrawlJobStatus({
      crawlId: params.crawlId,
      metaDb: params.metaDb,
      bucket: params.bucket,
      userId: params.userId,
    });
    if (!st.ok) return null;
    const poll = callCoreWasm<{ terminal: boolean; giveUp: boolean; sleepMs: number; nextDelayMs: number }>('crawl_poll_step', {
      status: String(st.crawl.status),
      delayMs,
      remainingMs: startMs + waitLimit - now(),
    });
    if (poll.terminal) {
      return {
        crawl: st.crawl,
        ...(st.errorStatus !== undefined ? { errorStatus: st.errorStatus } : {}),
        ...(st.blocked ? { blocked: st.blocked } : {}),
      };
    }
    if (poll.giveUp) return null;
    await sleep(poll.sleepMs);
    delayMs = poll.nextDelayMs;
  }
}

export async function getCrawlJobStatus(params: {
  crawlId: string;
  metaDb?: D1Database;
  bucket?: R2Bucket;
  userId?: string;
  offset?: number;
  limit?: number;
  offsetStr?: string;
  limitStr?: string;
  now?: number;
}): Promise<
  | { ok: true; crawl: Record<string, unknown>; errorStatus?: number; blocked?: Record<string, unknown> }
  | { ok: false; status: number; error: string }
> {
  const { crawlId, metaDb, bucket, offset, limit, offsetStr, limitStr, now = Date.now() } = params;
  if (!metaDb) return { ok: false, status: 503, error: 'tracking_not_configured' };
  await crawlsTable(metaDb);
  const effectiveUserId = sanitizeStorageUserId(params.userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');

  const row = await metaDb
    .prepare(
      `SELECT id, user_id, root_url, status, options_json, discovered_count, fetched_count, failed_count, created_at, updated_at, finished_at
       FROM crawls WHERE id = ? AND user_id = ? LIMIT 1`,
    )
    .bind(crawlId, effectiveUserId)
    .first<{
      id: string;
      user_id?: string;
      root_url: string;
      status: string;
      options_json: string;
      discovered_count: number;
      fetched_count: number;
      failed_count: number;
      created_at: number;
      updated_at: number;
      finished_at: number | null;
    }>();
  if (!row) return { ok: false, status: 404, error: 'crawl_not_found' };

  await crawlPagesTable(metaDb);

  const crawlPagesAgg = await metaDb
    .prepare(
      `SELECT
         SUM(CASE WHEN outcome = 'ok' THEN 1 ELSE 0 END) AS ok_cnt,
         SUM(CASE WHEN outcome != 'ok' THEN 1 ELSE 0 END) AS fail_cnt,
         MAX(fetched_at) AS last_fetched_at
       FROM private_crawl_pages
       WHERE crawl_id = ? AND user_id = ?`,
    )
    .bind(crawlId, effectiveUserId)
    .first<{ ok_cnt: number | null; fail_cnt: number | null; last_fetched_at: number | null }>()
    .catch(() => null);

  const { record, ended, reply, isPrivate, allowedKeyPrefix, errorStatus, blocked: crawlBlocked, ...range } = callCoreWasm<CrawlState>('crawl_status', {
    record: {
      id: row.id,
      userId: effectiveUserId,
      rootUrl: row.root_url,
      status: row.status,
      counts: { discovered: row.discovered_count, fetched: row.fetched_count, failed: row.failed_count },
      createdAt: row.created_at,
      updatedAt: row.updated_at,
      finishedAt: row.finished_at,
    },
    optionsJson: row.options_json ?? '{}',
    stored: { fetched: crawlPagesAgg?.ok_cnt ?? 0, failed: crawlPagesAgg?.fail_cnt ?? 0, lastFetchedAt: crawlPagesAgg?.last_fetched_at ?? 0 },
    ...(offset !== undefined ? { offset } : {}),
    ...(limit !== undefined ? { limit } : {}),
    ...(offsetStr !== undefined ? { offsetStr } : {}),
    ...(limitStr !== undefined ? { limitStr } : {}),
    now,
  });
  if (ended) {
    const { counts } = record;
    await metaDb
      .prepare(
        `UPDATE crawls
         SET status = ?, discovered_count = ?, fetched_count = ?, failed_count = ?, updated_at = ?, finished_at = ?
         WHERE id = ? AND status IN ('queued', 'running')`,
      )
      .bind(record.status, counts.discovered, counts.fetched, counts.failed, record.updatedAt, record.finishedAt, crawlId)
      .run()
      .catch(() => undefined);
  }

  const rows =
    (
      await metaDb
        .prepare(
          `SELECT url, status, outcome, title, r2_key, markdown_inline, fetched_at, warnings_json, blocked_json
           FROM private_crawl_pages
           WHERE crawl_id = ? AND user_id = ?
           ORDER BY fetched_at ASC, id ASC
           LIMIT ? OFFSET ?`,
        )
        .bind(crawlId, effectiveUserId, range.limit, range.offset)
        .all<{
          url: string;
          status: number;
          outcome: string;
          title: string | null;
          r2_key: string | null;
          markdown_inline: string | null;
          fetched_at: number;
          warnings_json: string | null;
          blocked_json: string | null;
        }>()
    ).results ?? [];
  let firstRowBlocked: Record<string, unknown> | undefined;
  const data = await Promise.all(
    rows.map(async (p) => {
      const stored = bucket && p.r2_key?.startsWith(allowedKeyPrefix) ? await bucket.get(p.r2_key) : null;
      const markdown = stored ? await stored.text() : p.markdown_inline;
      let parsedBlocked: Record<string, unknown> | undefined;
      if (p.blocked_json) {
        try {
          const b = JSON.parse(p.blocked_json) as unknown;
          if (b && typeof b === 'object' && !Array.isArray(b)) {
            parsedBlocked = b as Record<string, unknown>;
            if (!firstRowBlocked) firstRowBlocked = parsedBlocked;
          }
        } catch {
          // ignore malformed stored JSON
        }
      }
      return {
        url: p.url,
        status: p.status,
        outcome: p.outcome,
        ...(isPrivate ? { visibility: 'private' as const } : {}),
        ...(p.title ? { title: p.title } : {}),
        ...(markdown !== null ? { markdown } : {}),
        ...(p.warnings_json ? { warnings: JSON.parse(p.warnings_json) as string[] } : {}),
        ...(parsedBlocked ? { blocked: parsedBlocked } : {}),
        fetchedAt: p.fetched_at,
      };
    }),
  );
  const effectiveBlocked = crawlBlocked ?? firstRowBlocked;
  return {
    ok: true,
    crawl: { ...reply, ...(effectiveBlocked && !reply.blocked ? { blocked: effectiveBlocked } : {}), data },
    ...(errorStatus !== undefined ? { errorStatus } : {}),
    ...(effectiveBlocked ? { blocked: effectiveBlocked } : {}),
  };
}

/** A crawl as Go describes it (`internal/crawljob`): its record brought up to date, and the reply without the pages. */
interface CrawlState {
  record: { status: string; counts: { discovered: number; fetched: number; failed: number }; updatedAt: number; finishedAt: number | null };
  /** The crawl ended here: it has read all it may, or it stopped. */
  ended: boolean;
  reply: Record<string, unknown>;
  offset: number;
  limit: number;
  isPrivate: boolean;
  allowedKeyPrefix: string;
  errorStatus?: number;
  blocked?: Record<string, unknown>;
}

export async function cancelCrawlJob(
  crawlId: string,
  metaDb?: D1Database,
  userId?: string,
): Promise<{ ok: boolean; status: number; crawlStatus?: string; error?: string; visibility?: 'private' }> {
  if (!metaDb) return { ok: false, status: 503, error: 'storage_unavailable' };
  await crawlsTable(metaDb);
  const effectiveUserId = sanitizeStorageUserId(userId ?? getActiveCallerAuthContext()?.userId ?? 'owner');
  const now = Date.now();
  const res = await metaDb
    .prepare(
      `UPDATE crawls
       SET status = 'cancelled', updated_at = ?, finished_at = COALESCE(finished_at, ?)
       WHERE id = ? AND user_id = ? AND status IN ('queued', 'running')`,
    )
    .bind(now, now, crawlId, effectiveUserId)
    .run();
  const row = await metaDb
    .prepare('SELECT status, options_json FROM crawls WHERE id = ? AND user_id = ? LIMIT 1')
    .bind(crawlId, effectiveUserId)
    .first<{ status: string; options_json?: string }>();
  return callCoreWasm('crawl_cancel', {
    userId: effectiveUserId,
    optionsJson: row?.options_json ?? '{}',
    found: (res.meta?.changes ?? 0) > 0 || Boolean(row),
    status: row?.status ?? '',
  });
}

/** Turns instructions in plain words (`prompt`) into the parameters of a crawl. */
export function previewCrawlParams(payload: Record<string, unknown>, selfHost?: string): { status: number; body: Record<string, unknown> } {
  return callCoreWasm('crawl_preview', { payload: { ...payload, url: normalizeAddress(payload.url) }, selfHost });
}
