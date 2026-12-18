/**
 * Crawls. This hub keeps the record of a crawl, its pages and its webhooks; nodes read the pages and decide which links to
 * follow (internal/hub/crawl_run.go), in steps of under a minute.
 */
import { WorkflowEntrypoint, type WorkflowEvent, type WorkflowStep } from 'cloudflare:workers';
import { NonRetryableError } from 'cloudflare:workflows';
import type { HubEventInput } from './activity-log';
import { configureAdapterDiagnostics } from './adapter-diagnostics';
import { checkMemberJobRateQuota } from './caller-limits';
import { hubShardNames } from './hub-shards';
import { indexPage } from './node-page';
import { type AskNode, createAskNode, type NodeRelayStub } from './node-processing';
import { getActiveCallerAuthContext } from './oauth';
import { setActiveSpanAttribute } from './otel';
import { validateCallRobotsPolicy } from './overflow';
import { appendAdapterPackTrace, getActiveAdapterPackSeq } from './pack-verify';
import { validatePublicHttpsUrl } from './public-url';
import { extractRobotsBypassHostsFromTrace, getEffectiveRobotsBypassHosts } from './robots-bypass';
import { compileSafeUserRegex } from './safe-input';
import { COLLECTION_ID_RE, ensureD1ColumnIfMissing, INTERNAL_COLLECTION_ID_RE, resolveUserCollectionId } from './search-index';
import {
  type ArtifactVisibility,
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  isPrivateRequestPayload,
  type OptionalStorageBindings,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  sha256HexString,
} from './storage';
import { deliverSignedWebhook, type WebhookConfig, type WebhookEventType } from './webhook';

/** A node reads pages for this long before it hands them over. */
const STEP_SECONDS = 45;
/** A crawl without news for this long has stopped. A step and its first retries take less. */
const STALLED_AFTER_MS = 10 * 60_000;
const MAX_MEMBER_ACTIVE_CRAWLS = 4;

const crawlsUserIdMigratedDbs = new WeakSet<object>();
const crawlsUserIdColumnVerifiedDbs = new WeakSet<object>();
const privateCrawlPagesMigratedDbs = new WeakSet<object>();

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

export function validateCrawlPathPatterns(
  rawList: unknown,
  fieldName: 'includePaths' | 'excludePaths',
): { ok: true; patterns: string[] } | { ok: false; status: 400; error: 'invalid_pattern'; message: string } {
  if (rawList === undefined || rawList === null) {
    return { ok: true, patterns: [] };
  }
  if (!Array.isArray(rawList)) {
    return {
      ok: false,
      status: 400,
      error: 'invalid_pattern',
      message: `${fieldName} must be an array of pattern strings`,
    };
  }
  if (rawList.length > 20) {
    return {
      ok: false,
      status: 400,
      error: 'invalid_pattern',
      message: `${fieldName} exceeds maximum of 20 patterns`,
    };
  }
  const patterns: string[] = [];
  for (let i = 0; i < rawList.length; i++) {
    const p = rawList[i];
    if (typeof p !== 'string' || !p.trim() || p.length > 160) {
      return {
        ok: false,
        status: 400,
        error: 'invalid_pattern',
        message: `${fieldName}[${i}] must be a non-empty pattern string up to 160 characters`,
      };
    }
    const trimmed = p.trim();
    const isPlainPrefix = trimmed.startsWith('/') && !/[\\^$*+?()[\]{}|]/.test(trimmed);
    if (!isPlainPrefix && !compileSafeUserRegex(trimmed)) {
      return {
        ok: false,
        status: 400,
        error: 'invalid_pattern',
        message: `${fieldName}[${i}] is an invalid or unsafe regular expression: ${trimmed.slice(0, 80)}`,
      };
    }
    patterns.push(trimmed);
  }
  return { ok: true, patterns };
}

async function ensureCrawlsUserIdColumn(metaDb: D1Database): Promise<void> {
  const key = metaDb as unknown as object;
  if (crawlsUserIdMigratedDbs.has(key)) return;
  await ensureD1ColumnIfMissing({
    db: metaDb,
    table: 'crawls',
    column: 'user_id',
    alterSql: "ALTER TABLE crawls ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'",
    cacheSet: crawlsUserIdColumnVerifiedDbs,
  });
  await metaDb
    .prepare('CREATE INDEX IF NOT EXISTS crawls_user_idx ON crawls(user_id, created_at DESC)')
    .run()
    .catch(() => undefined);
  crawlsUserIdMigratedDbs.add(key);
}

async function ensurePrivateCrawlPagesTable(metaDb: D1Database): Promise<void> {
  const key = metaDb as unknown as object;
  if (privateCrawlPagesMigratedDbs.has(key)) return;
  await metaDb
    .prepare(
      `CREATE TABLE IF NOT EXISTS private_crawl_pages (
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
         fetched_at INTEGER NOT NULL
       )`,
    )
    .run()
    .catch(() => undefined);
  await metaDb
    .prepare('CREATE INDEX IF NOT EXISTS private_crawl_pages_idx ON private_crawl_pages(crawl_id, user_id, fetched_at ASC)')
    .run()
    .catch(() => undefined);
  privateCrawlPagesMigratedDbs.add(key);
}

export async function createCrawlJob(params: {
  payload: Record<string, unknown>;
  metaDb?: D1Database;
  selfHost?: string;
  userId?: string;
  robotsBypassAllowlist?: ReadonlyArray<string>;
  now?: number;
}): Promise<
  | { ok: true; crawlId: string; rootUrl: string; options: CrawlJobOptions }
  | { ok: false; status: number; error: string; message: string }
> {
  const { payload, metaDb, selfHost, robotsBypassAllowlist, now = Date.now() } = params;
  const activeAuth = getActiveCallerAuthContext();
  const effectiveUserId = sanitizeStorageUserId(params.userId ?? activeAuth?.userId ?? 'owner');
  const isMemberCaller = activeAuth?.role === 'member' || (effectiveUserId !== 'owner' && activeAuth?.role !== 'owner');
  if (findCallerCookieRejection(payload).rejected) {
    const rejected = buildSessionCookieRejectedBody(isPrivateRequestPayload(payload, effectiveUserId));
    return {
      ok: false,
      status: 400,
      error: 'session_cookies_not_supported',
      message: String(rejected.message),
    };
  }
  const urlCheck = validatePublicHttpsUrl(payload.url, selfHost);
  if (!urlCheck.ok) {
    return { ok: false, status: 400, error: 'invalid_url', message: urlCheck.message };
  }
  const callerRespectRobots = !(payload.respectRobots === false || payload.robots === false);
  if (!callerRespectRobots) {
    const robCheck = validateCallRobotsPolicy(
      JSON.stringify({ options: { respectRobots: false }, requests: [{ url: urlCheck.url.toString() }] }),
      [...(robotsBypassAllowlist ?? [])],
    );
    if (!robCheck.ok) {
      return { ok: false, status: 400, error: 'robots_required', message: robCheck.message };
    }
  }
  const incCheck = validateCrawlPathPatterns(payload.includePaths, 'includePaths');
  if (!incCheck.ok) {
    return incCheck;
  }
  const excCheck = validateCrawlPathPatterns(payload.excludePaths, 'excludePaths');
  if (!excCheck.ok) {
    return excCheck;
  }
  if (!metaDb) {
    return { ok: false, status: 503, error: 'tracking_not_configured', message: 'Async crawl requires META D1 binding' };
  }
  await ensureCrawlsUserIdColumn(metaDb);

  if (isMemberCaller) {
    if (!checkMemberJobRateQuota(`crawl:${effectiveUserId}`, now)) {
      return {
        ok: false,
        status: 429,
        error: 'rate_limited',
        message: 'Per-user crawl rate quota exceeded. Please wait before starting additional crawls.',
      };
    }
    const activeRow = await metaDb
      .prepare("SELECT COUNT(*) AS c FROM crawls WHERE user_id = ? AND status IN ('queued', 'running')")
      .bind(effectiveUserId)
      .first<{ c: number }>()
      .catch(() => null);
    if ((activeRow?.c ?? 0) >= MAX_MEMBER_ACTIVE_CRAWLS) {
      return {
        ok: false,
        status: 429,
        error: 'rate_limited',
        message: `Per-user concurrent crawl limit (${MAX_MEMBER_ACTIVE_CRAWLS}) reached.`,
      };
    }
  }

  let webhook: WebhookConfig | undefined;
  if (payload.webhook && typeof payload.webhook === 'object') {
    const w = payload.webhook as Record<string, unknown>;
    const whCheck = validatePublicHttpsUrl(w.url, selfHost);
    if (!whCheck.ok) {
      return { ok: false, status: 400, error: 'invalid_webhook_url', message: whCheck.message };
    }
    const allowedEvents = ['crawl.started', 'crawl.page', 'crawl.completed', 'crawl.failed'] as const;
    const evs = Array.isArray(w.events)
      ? w.events.filter((e): e is (typeof allowedEvents)[number] => allowedEvents.includes(e as never))
      : undefined;
    webhook = {
      url: whCheck.url.toString(),
      ...(typeof w.secret === 'string' && w.secret.trim() ? { secret: w.secret.trim() } : {}),
      ...(evs && evs.length > 0 ? { events: evs } : {}),
      ...(w.metadata && typeof w.metadata === 'object' ? { metadata: w.metadata as Record<string, unknown> } : {}),
    };
  }

  const crawlId = `crw_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`;
  const rawColl = typeof payload.collectionId === 'string' ? payload.collectionId.trim() : crawlId;
  const rawMaxDepth =
    typeof payload.maxDepth === 'number' && Number.isFinite(payload.maxDepth)
      ? payload.maxDepth
      : typeof payload.maxDiscoveryDepth === 'number' && Number.isFinite(payload.maxDiscoveryDepth)
        ? payload.maxDiscoveryDepth
        : 2;
  const regexOnFullURL = Boolean(payload.regexOnFullURL);
  const rawSitemap = typeof payload.sitemap === 'string' ? payload.sitemap.trim().toLowerCase() : '';
  const sitemapMode: 'include' | 'skip' | 'only' =
    rawSitemap === 'skip' || payload.ignoreSitemap === true ? 'skip' : rawSitemap === 'only' ? 'only' : 'include';
  const delayMs =
    typeof payload.delay === 'number' && Number.isFinite(payload.delay) && payload.delay >= 0
      ? Math.min(30_000, Math.round(payload.delay * 1_000))
      : undefined;

  const isPrivateCrawl = isPrivateRequestPayload(payload, effectiveUserId);
  const options: CrawlJobOptions = {
    userId: effectiveUserId,
    visibility: isPrivateCrawl ? 'private' : 'public',
    ...(callerRespectRobots ? {} : { respectRobots: false }),
    limit: typeof payload.limit === 'number' && Number.isFinite(payload.limit) ? Math.min(200, Math.max(1, Math.floor(payload.limit))) : 25,
    maxDepth: Math.min(8, Math.max(0, Math.floor(rawMaxDepth))),
    allowSubdomains: Boolean(payload.allowSubdomains),
    allowExternalLinks: Boolean(payload.allowExternalLinks),
    crawlEntireDomain: typeof payload.crawlEntireDomain === 'boolean' ? payload.crawlEntireDomain : true,
    regexOnFullURL,
    ignoreQueryParameters: Boolean(payload.ignoreQueryParameters),
    deduplicateSimilarURLs: payload.deduplicateSimilarURLs !== false,
    sitemap: sitemapMode,
    ...(delayMs !== undefined ? { delayMs } : {}),
    includePaths: incCheck.patterns,
    excludePaths: excCheck.patterns,
    ...(COLLECTION_ID_RE.test(rawColl) || INTERNAL_COLLECTION_ID_RE.test(rawColl) ? { collectionId: rawColl } : {}),
    ...(payload.renderMode === 'auto' || payload.renderMode === 'always' || payload.renderMode === 'off'
      ? { renderMode: payload.renderMode }
      : {}),
    ...(webhook ? { webhook } : {}),
    target: payload.target === 'agent' ? 'agent' : 'auto',
    ...(typeof payload.site === 'string' && payload.site.trim() ? { site: payload.site.trim() } : {}),
  };

  await metaDb
    .prepare(
      `INSERT INTO crawls (id, user_id, root_url, status, options_json, discovered_count, fetched_count, failed_count, created_at, updated_at)
       VALUES (?, ?, ?, 'queued', ?, 1, 0, 0, ?, ?)`,
    )
    .bind(crawlId, effectiveUserId, urlCheck.url.toString(), JSON.stringify(storedCrawlOptions(options)), now, now)
    .run();

  return { ok: true, crawlId, rootUrl: urlCheck.url.toString(), options };
}

/** The options as stored: without the caller's webhook secret. */
function storedCrawlOptions(options: CrawlJobOptions): Record<string, unknown> {
  const { webhook } = options;
  return { ...options, ...(webhook?.secret ? { webhook: { ...webhook, secret: undefined, hasSecret: true } } : {}) };
}

function toDisplayCollectionId(rawStoredCollectionId: string | undefined, effectiveUserId: string): string | undefined {
  if (!rawStoredCollectionId || !rawStoredCollectionId.startsWith('private:')) {
    return rawStoredCollectionId;
  }
  const pm = /^private:([A-Za-z0-9_-]{1,64}):([A-Za-z0-9_.:-]{1,64})$/.exec(rawStoredCollectionId);
  if (pm && pm[1] === effectiveUserId && pm[2]) {
    return pm[2];
  }
  return rawStoredCollectionId;
}

/** What a crawl has done so far. `state` is the node's own: the pages still to read and those already seen. */
interface CrawlProgress {
  done: boolean;
  state?: unknown;
  discovered: number;
  fetched: number;
  failed: number;
  trace: Array<Record<string, unknown>>;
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
class CrawlStepFailed extends Error {}

const MAX_TRACE_STEPS = 200;

function userOf(run: CrawlRun): string {
  return sanitizeStorageUserId(run.userId ?? run.options.userId ?? 'owner');
}

async function sendCrawlEvent(run: CrawlRun, event: WebhookEventType, data: Record<string, unknown>): Promise<void> {
  if (!run.options.webhook) return;
  const env = run.env as { SAFE_PUBLIC_FETCH?: typeof fetch; SAFE_FETCH?: typeof fetch };
  const fetchFn = run.webhookFetchFn ?? env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
  await deliverSignedWebhook({
    webhook: run.options.webhook,
    ...(run.env.WEBHOOK_SECRET ? { defaultSecret: run.env.WEBHOOK_SECRET } : {}),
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
  await ensureCrawlsUserIdColumn(db);
  await ensurePrivateCrawlPagesTable(db);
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
  const { body } = answer;
  if (answer.status !== 200 || body.ok !== true) {
    const why = String(body.message ?? body.error ?? `HTTP ${answer.status}`);
    throw answer.status >= 500 || answer.status === 429 ? new CrawlStepFailed(why) : new NonRetryableError(why);
  }

  const pages = (body.data ?? []) as NodeCrawlPage[];
  const errors = (body.errors ?? []) as Array<{ url: string; status?: number; outcome?: string }>;
  for (const page of pages) await storeCrawledPage(run, userId, page);
  const db = env.META!;
  for (const e of errors) {
    await insertCrawlPage(db, { crawlId: run.crawlId, userId, url: e.url, status: e.status ?? 0, outcome: e.outcome || 'error' });
  }
  const next: CrawlProgress = {
    done: body.done === true,
    state: body.state,
    discovered: Math.max(progress.discovered, Number(body.total) || 0),
    fetched: progress.fetched + pages.length,
    failed: progress.failed + errors.length,
    trace: [...progress.trace, ...((body.trace ?? []) as CrawlProgress['trace'])].slice(0, MAX_TRACE_STEPS),
  };
  await db
    .prepare('UPDATE crawls SET discovered_count = ?, fetched_count = ?, failed_count = ?, updated_at = ? WHERE id = ?')
    .bind(next.discovered, next.fetched, next.failed, Date.now(), run.crawlId)
    .run();
  return next;
}

/** A page of a crawl step: the scrape reply a node would give for it. */
interface NodeCrawlPage {
  url: string;
  status?: number;
  title?: string;
  markdown?: string;
  contentState?: string;
  metadata?: { title?: string };
}

async function storeCrawledPage(run: CrawlRun, userId: string, page: NodeCrawlPage): Promise<void> {
  const { env, options } = run;
  const isPrivate = userId !== 'owner' || options.visibility === 'private';
  const markdown = (page.markdown ?? '').trim();
  const title = page.title ?? page.metadata?.title;
  const status = page.status ?? 200;
  let r2Key: string | undefined;
  let sha: string | undefined;
  if (markdown) {
    sha = await sha256HexString(markdown);
    if (env.ARTIFACTS) {
      const key = isPrivate
        ? r2PrivateDerivedKey(userId, SCRAPE_PIPELINE_VERSION, 'markdown', sha)
        : r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', sha);
      r2Key = await env.ARTIFACTS.put(key, markdown, { httpMetadata: { contentType: 'text/markdown; charset=utf-8' } }).then(() => key, () => undefined);
    }
  }
  await insertCrawlPage(env.META!, {
    crawlId: run.crawlId, userId, url: page.url, status, outcome: 'ok',
    ...(title ? { title } : {}), ...(sha ? { sha } : {}), ...(r2Key ? { r2Key } : { inline: markdown.slice(0, 262_144) }),
  });
  const collection = env.SEARCH && options.collectionId ? resolveUserCollectionId(options.collectionId, userId, isPrivate ? 'private' : 'public') : null;
  if (env.SEARCH && collection?.ok) {
    await indexPage(env.SEARCH, {
      collectionId: collection.scopedId,
      page: { url: page.url, markdown, ...(title ? { title } : {}), ...(page.contentState ? { contentState: page.contentState } : {}) },
      owner: isPrivate ? userId : '',
      now: Date.now(),
    });
  }
  await sendCrawlEvent(run, 'crawl.page', { url: page.url, status, title, markdownPreview: markdown.slice(0, 2_000) });
}

/** A repeated step stores no page twice. */
async function insertCrawlPage(
  db: D1Database,
  p: { crawlId: string; userId: string; url: string; status: number; outcome: string; title?: string; sha?: string; r2Key?: string; inline?: string },
): Promise<void> {
  await db
    .prepare(
      `INSERT INTO private_crawl_pages (crawl_id, user_id, url, status, outcome, title, content_sha256, r2_key, markdown_inline, fetched_at)
       SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10
       WHERE NOT EXISTS (SELECT 1 FROM private_crawl_pages WHERE crawl_id = ?1 AND user_id = ?2 AND url = ?3)`,
    )
    .bind(p.crawlId, p.userId, p.url, p.status, p.outcome, p.title ?? null, p.sha ?? null, p.r2Key ?? null, p.inline ?? null, Date.now())
    .run();
}

async function finishCrawl(run: CrawlRun, progress: CrawlProgress, problem?: string): Promise<CrawlOutcome> {
  const { options, crawlId } = run;
  const userId = userOf(run);
  const counts = { fetchedCount: progress.fetched, failedCount: progress.failed, discoveredCount: progress.discovered };
  if (await isCancelled(run)) return { status: 'cancelled', ...counts };
  const status = problem === undefined ? 'completed' : 'failed';
  const now = Date.now();
  await run.env
    .META!.prepare(
      `UPDATE crawls
       SET status = ?, options_json = ?, discovered_count = ?, fetched_count = ?, failed_count = ?, updated_at = ?, finished_at = ?
       WHERE id = ? AND status != 'cancelled'`,
    )
    .bind(
      status, JSON.stringify({ ...storedCrawlOptions(options), ...(progress.trace.length > 0 ? { trace: progress.trace } : {}) }),
      progress.discovered, progress.fetched, progress.failed, now, now, crawlId,
    )
    .run();
  const bypassed = extractRobotsBypassHostsFromTrace(progress.trace);
  if (bypassed.length > 0) {
    setActiveSpanAttribute('edgefetch.robots.bypassed', true);
    setActiveSpanAttribute('edgefetch.robots.bypass_host', bypassed.join(','));
  }
  await sendCrawlEvent(
    run,
    problem === undefined ? 'crawl.completed' : 'crawl.failed',
    problem === undefined
      ? { rootUrl: run.rootUrl, ...counts, collectionId: toDisplayCollectionId(options.collectionId, userId) }
      : { rootUrl: run.rootUrl, error: problem },
  );
  return { status, ...counts, ...(progress.trace.length > 0 ? { trace: progress.trace } : {}) };
}

export interface CrawlOutcome {
  status: 'completed' | 'cancelled' | 'failed';
  fetchedCount: number;
  failedCount: number;
  discoveredCount: number;
  trace?: Array<Record<string, unknown>>;
}

/** Runs a crawl inside one request, for at most `maxRuntimeMs`. A hub with Workflows uses CrawlWorkflow instead. */
export async function executeCrawlJob(params: CrawlRun & { maxRuntimeMs?: number }): Promise<CrawlOutcome> {
  const until = Date.now() + (params.maxRuntimeMs ?? 120_000);
  let progress = await beginCrawl(params);
  if (!progress) return { status: 'cancelled', fetchedCount: 0, failedCount: 0, discoveredCount: 1 };
  try {
    while (!progress.done) {
      const left = Math.floor((until - Date.now()) / 1_000);
      if ((left < 1 && progress.state !== undefined) || (await isCancelled(params))) break;
      progress = await crawlStep(params, progress, Math.min(STEP_SECONDS, Math.max(1, left)));
    }
    return await finishCrawl(params, progress);
  } catch (err) {
    return finishCrawl(params, progress, err instanceof Error ? err.message : String(err));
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
    const { env } = this;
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
      robotsBypassHosts: () => getEffectiveRobotsBypassHosts({ metaDb, envRaw: env.ROBOTS_BYPASS_HOSTS }),
      selfHost,
      recordEvents: (events) => shard(shards[0]).recordHubEvents(events),
    });
    const run: CrawlRun = { crawlId, rootUrl, options, userId, env, askNode, selfHost };

    let progress = fromStep(await step.do('begin', async () => JSON.stringify(await beginCrawl(run))));
    if (!progress) return { crawlId, status: 'cancelled' };
    let problem: string | undefined;
    try {
      for (let n = 1; !progress.done; n++) {
        const before: CrawlProgress = progress;
        const saved = await step.do(
          `read pages ${n}`,
          { retries: { limit: 6, delay: '10 seconds', backoff: 'exponential' }, timeout: '3 minutes' },
          async () => JSON.stringify((await isCancelled(run)) ? { ...before, done: true } : await crawlStep(run, before, STEP_SECONDS)),
        );
        progress = fromStep(saved) ?? before;
      }
    } catch (err) {
      problem = err instanceof Error ? err.message : String(err);
    }
    const last = progress;
    const status = await step.do('finish', async () => (await finishCrawl(run, last, problem)).status);
    return { crawlId, status };
  }
}

/** What a step saved. */
function fromStep(saved: string): CrawlProgress | null {
  return JSON.parse(saved) as CrawlProgress | null;
}

interface CrawlWorkflowEnv extends OptionalStorageBindings {
  AGENT_HUB: { idFromName(name: string): unknown; get(id: unknown): NodeRelayStub & { recordHubEvents(events: HubEventInput[]): Promise<void> } };
  HUB_SHARDS?: string;
  ROBOTS_BYPASS_HOSTS?: string;
  WEBHOOK_SECRET?: string;
}

/** Crawls with at most this many pages return their pages inline unless the caller sets `async: true`. */
export const SMALL_CRAWL_SYNC_LIMIT = 5;
/** How long a small crawl call waits for the crawl to finish before falling back to `{ status: 'queued', crawlId }`. */
export const SMALL_CRAWL_SYNC_WAIT_MS = 25_000;
const SMALL_CRAWL_TERMINAL_STATUSES = new Set(['completed', 'failed', 'cancelled']);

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
}): Promise<Record<string, unknown> | null> {
  const now = params.now ?? Date.now;
  const sleep = params.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  const deadline = now() + (params.waitMs ?? SMALL_CRAWL_SYNC_WAIT_MS);
  let delayMs = 250;
  for (;;) {
    const st = await getCrawlJobStatus({
      crawlId: params.crawlId,
      metaDb: params.metaDb,
      bucket: params.bucket,
      userId: params.userId,
    });
    if (!st.ok) return null;
    if (SMALL_CRAWL_TERMINAL_STATUSES.has(String(st.crawl.status))) return st.crawl;
    const remaining = deadline - now();
    if (remaining <= 0) return null;
    await sleep(Math.min(delayMs, remaining));
    delayMs = Math.min(delayMs * 2, 2_000);
  }
}

export async function getCrawlJobStatus(params: {
  crawlId: string;
  metaDb?: D1Database;
  bucket?: R2Bucket;
  userId?: string;
  offset?: number;
  limit?: number;
  now?: number;
}): Promise<{ ok: true; crawl: Record<string, unknown> } | { ok: false; status: number; error: string }> {
  const { crawlId, metaDb, bucket, offset = 0, limit = 25, now = Date.now() } = params;
  if (!metaDb) return { ok: false, status: 503, error: 'tracking_not_configured' };
  await ensureCrawlsUserIdColumn(metaDb);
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

  let parsedOpts: Record<string, unknown> = {};
  try {
    parsedOpts = JSON.parse(row.options_json) as Record<string, unknown>;
  } catch {
    // ignore
  }
  const configuredLimit =
    typeof parsedOpts.limit === 'number' && Number.isFinite(parsedOpts.limit) && parsedOpts.limit > 0
      ? Math.floor(parsedOpts.limit)
      : 25;

  const isPrivateCrawl = effectiveUserId !== 'owner' || parsedOpts.visibility === 'private';
  await ensurePrivateCrawlPagesTable(metaDb);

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

  const liveOk = Number(crawlPagesAgg?.ok_cnt ?? 0);
  const liveFail = Number(crawlPagesAgg?.fail_cnt ?? 0);
  const lastFetchedAt = Number(crawlPagesAgg?.last_fetched_at ?? 0);
  const effectiveFetched = Math.max(row.fetched_count, liveOk);
  const effectiveFailed = Math.max(row.failed_count, liveFail);
  const effectiveDiscovered = Math.max(row.discovered_count, effectiveFetched + effectiveFailed);
  let effectiveStatus = row.status;
  let effectiveUpdatedAt = Math.max(row.updated_at, lastFetchedAt);
  let effectiveFinishedAt = row.finished_at;

  if (
    (row.status === 'queued' || row.status === 'running') &&
    (effectiveFetched + effectiveFailed >= configuredLimit || now - effectiveUpdatedAt > STALLED_AFTER_MS)
  ) {
    effectiveStatus = effectiveFetched > 0 ? 'completed' : 'failed';
    effectiveUpdatedAt = now;
    effectiveFinishedAt = row.finished_at ?? (lastFetchedAt > 0 ? lastFetchedAt : now);
    await metaDb
      .prepare(
        `UPDATE crawls
         SET status = ?, discovered_count = ?, fetched_count = ?, failed_count = ?, updated_at = ?, finished_at = ?
         WHERE id = ? AND status IN ('queued', 'running')`,
      )
      .bind(
        effectiveStatus,
        effectiveDiscovered,
        effectiveFetched,
        effectiveFailed,
        effectiveUpdatedAt,
        effectiveFinishedAt,
        crawlId,
      )
      .run()
      .catch(() => undefined);
  }

  const safeOffset = Math.max(0, Math.floor(offset));
  const safeLimit = Math.min(50, Math.max(1, Math.floor(limit)));
  const rows =
    (
      await metaDb
        .prepare(
          `SELECT url, status, outcome, title, r2_key, markdown_inline, fetched_at
           FROM private_crawl_pages
           WHERE crawl_id = ? AND user_id = ?
           ORDER BY fetched_at ASC, id ASC
           LIMIT ? OFFSET ?`,
        )
        .bind(crawlId, effectiveUserId, safeLimit + 1, safeOffset)
        .all<{
          url: string;
          status: number;
          outcome: string;
          title: string | null;
          r2_key: string | null;
          markdown_inline: string | null;
          fetched_at: number;
        }>()
    ).results ?? [];
  const hasMoreRows = rows.length > safeLimit;
  const keyPrefix = isPrivateCrawl ? `private/${effectiveUserId}/` : 'derived/';
  const data = await Promise.all(
    rows.slice(0, safeLimit).map(async (p) => {
      const stored = bucket && p.r2_key?.startsWith(keyPrefix) ? await bucket.get(p.r2_key) : null;
      const markdown = stored ? await stored.text() : p.markdown_inline;
      return {
        url: p.url,
        status: p.status,
        outcome: p.outcome,
        ...(isPrivateCrawl ? { visibility: 'private' as const } : {}),
        ...(p.title ? { title: p.title } : {}),
        ...(markdown !== null ? { markdown } : {}),
        fetchedAt: p.fetched_at,
      };
    }),
  );

  const rawStoredCollectionId = typeof parsedOpts.collectionId === 'string' ? parsedOpts.collectionId : undefined;
  const displayCollectionId = toDisplayCollectionId(rawStoredCollectionId, effectiveUserId);

  const activeStatusPackSeq = getActiveAdapterPackSeq();
  return {
    ok: true,
    crawl: {
      packSeq: activeStatusPackSeq,
      id: row.id,
      rootUrl: row.root_url,
      status: effectiveStatus,
      ...(isPrivateCrawl ? { visibility: 'private' as const } : {}),
      collectionId: displayCollectionId,
      discoveredCount: effectiveDiscovered,
      fetchedCount: effectiveFetched,
      failedCount: effectiveFailed,
      ...(activeStatusPackSeq > 0 ? { trace: appendAdapterPackTrace(undefined, activeStatusPackSeq) } : {}),
      createdAt: row.created_at,
      updatedAt: effectiveUpdatedAt,
      finishedAt: effectiveFinishedAt,
      offset: safeOffset,
      limit: safeLimit,
      hasMore: hasMoreRows,
      nextOffset: hasMoreRows ? safeOffset + data.length : null,
      ...(Array.isArray(parsedOpts.trace) && parsedOpts.trace.length > 0 ? { trace: parsedOpts.trace } : {}),
      data,
    },
  };
}

export async function cancelCrawlJob(
  crawlId: string,
  metaDb?: D1Database,
  userId?: string,
): Promise<{ ok: boolean; status: number; visibility?: 'private' }> {
  if (!metaDb) return { ok: false, status: 503 };
  await ensureCrawlsUserIdColumn(metaDb);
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
  if ((res.meta?.changes ?? 0) === 0 && !row) {
    return { ok: false, status: 404 };
  }
  let isPrivateCrawl = effectiveUserId !== 'owner';
  if (!isPrivateCrawl && typeof row?.options_json === 'string') {
    try {
      const parsedOpts = JSON.parse(row.options_json) as Record<string, unknown>;
      if (parsedOpts?.visibility === 'private') isPrivateCrawl = true;
    } catch {
      // ignore malformed options_json
    }
  }
  return {
    ok: true,
    status: 200,
    ...(isPrivateCrawl ? { visibility: 'private' as const } : {}),
  };
}

/**
 * Translates natural-language crawl instructions (`prompt`) into structured `crawl` parameters
 * (`POST /v1/crawl/params-preview` & `/v2/crawl/params-preview`) with zero external dependencies.
 */
export function previewCrawlParams(payload: Record<string, unknown>, selfHost?: string): {
  ok: boolean;
  status: number;
  body: Record<string, unknown>;
} {
  const urlCheck = validatePublicHttpsUrl(payload.url, selfHost);
  if (!urlCheck.ok) {
    return { ok: false, status: 400, body: { ok: false, success: false, error: 'invalid_url', message: urlCheck.message } };
  }
  const prompt = typeof payload.prompt === 'string' ? payload.prompt.trim() : '';
  const lower = prompt.toLowerCase();

  const includePaths: string[] = [];
  const excludePaths: string[] = [];

  for (const m of prompt.matchAll(/(?:only|include|under)\s+((?:\/[a-zA-Z0-9._*-]+(?:\s*(?:,|and|or)\s*)?)+)/gi)) {
    for (const seg of m[1]!.split(/\s*(?:,|and|or)\s*/i)) {
      const clean = seg.trim();
      if (clean.startsWith('/') && !includePaths.includes(clean)) includePaths.push(clean);
    }
  }
  for (const m of prompt.matchAll(/(?:skip|exclude|ignore|avoid|without)\s+((?:\/[a-zA-Z0-9._*-]+(?:\s*(?:,|and|or)\s*)?)+)/gi)) {
    for (const seg of m[1]!.split(/\s*(?:,|and|or)\s*/i)) {
      const clean = seg.trim();
      if (clean.startsWith('/') && !excludePaths.includes(clean)) excludePaths.push(clean);
    }
  }

  const limitMatch = /\b(?:limit|max|up\s+to)\s+(\d{1,4})\s*(?:pages?|urls?)?\b/i.exec(prompt);
  const depthMatch = /\b(?:depth|levels?)\s*(?:of|:|=|up\s+to)?\s*(\d)\b/i.exec(prompt);
  const allowSubdomains = /\b(?:include|allow|across)\s+subdomains?\b/i.test(lower) && !/\bno\s+subdomains?\b/i.test(lower);
  const sitemapOnly = /\bsitemap\s+only\b/i.test(lower);
  const skipSitemap = /\b(?:skip|ignore|no)\s+sitemaps?\b/i.test(lower);

  const preview = {
    url: urlCheck.url.toString(),
    limit: limitMatch ? Math.min(200, Math.max(1, Number(limitMatch[1]))) : 25,
    maxDiscoveryDepth: depthMatch ? Math.min(8, Math.max(0, Number(depthMatch[1]))) : 2,
    allowSubdomains,
    crawlEntireDomain: includePaths.length === 0 && urlCheck.url.pathname === '/',
    sitemap: sitemapOnly ? 'only' : skipSitemap ? 'skip' : 'include',
    ...(includePaths.length > 0 ? { includePaths } : {}),
    ...(excludePaths.length > 0 ? { excludePaths } : {}),
  };

  return {
    ok: true,
    status: 200,
    body: {
      ok: true,
      success: true,
      data: preview,
    },
  };
}
