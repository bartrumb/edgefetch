/**
 * Catalogs of whole shops. A node reads the shop, and internal/catalog reads calls, filters products and compares runs.
 * This file keeps the runs: the summary in D1, the products and hashes as files in R2. What cannot be stored there stays in
 * this isolate's memory.
 */
import { cookiesRefused, isPrivateRequestPayload } from './caller-input';
import { cloudflareNativeSpanSink } from './cf-native-spans';
import type { AskNode, NodeAnswer } from './node-processing';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer, type OtelEnvConfig, type RequestTracer, type TraceContext } from './otel';
import { ensureD1ColumnIfMissing } from './search-index';
import { sanitizeStorageUserId, type OptionalStorageBindings } from './storage';
import { callCoreWasm, callCoreWasmRaw, MAX_WASM_INPUT_BYTES } from './wasm-bridge';

type Env = OptionalStorageBindings & Record<string, unknown>;
type Answer = { status: number; body: Record<string, unknown> };

/** internal/catalog.CatalogStatusSummary */
interface Summary {
  ok: boolean;
  visibility?: 'private';
  catalogId: string;
  status: 'running' | 'cooling_down' | 'complete' | 'partial' | 'challenged';
  platform: string;
  origin: string;
  collection?: string;
  country?: string;
  currency?: string;
  fields?: string;
  products: number;
  variants: number;
  pages: number;
  pagesRead: number;
  pauseMs: number;
  durationMs: number;
  reason?: string;
  warning?: string;
  previousProducts?: number;
  artifactId?: string;
  diff?: Diff | null;
  createdAt: string;
  updatedAt: string;
}

interface Counts {
  added: number;
  removed: number;
  changed: number;
}
type Diff = Counts & { variantDiff: Counts };

interface Run {
  userId: string;
  summary: Summary;
  /** The products, one JSON document per line. Only set when no file holds them. */
  products?: string;
  /** The hashes as JSON. Only set when no file holds them. */
  hashes?: string;
}

interface Caller {
  env?: Env | undefined;
  userId?: string | undefined;
  principal?: string | undefined;
}

type ReadCall =
  | { ok: false; error: string; message: string }
  | { ok: true; catalogId: string; wantsRecords: boolean; filter: object }
  | {
      ok: true;
      catalogId?: undefined;
      plan: { origin: string; collection?: string; country?: string; fields: string; rawPlatform: string; initialPlatform: string; effectivePauseMs: number };
    };

const readCall = (call: object, selfHost = '') => callCoreWasm<ReadCall>('catalog_read_call', { call, selfHost });

function tenantOf({ userId, principal }: Caller) {
  const active = getActiveCallerAuthContext();
  return callCoreWasm<{ ownerKey: string; concurrencyBucketKey: string; isOwner: boolean }>('catalog_resolve_tenant', {
    cleanUserId: userId?.trim() ? sanitizeStorageUserId(userId.trim()) : '',
    principal: principal ?? '',
    activeUserId: active ? sanitizeStorageUserId(active.userId) : '',
    activeRole: active?.role ?? '',
  });
}

// ── Runs that only this isolate has ──────────────────────────────────────────────────────────────────────────────────

const MAX_CHARS = 32 * 1024 * 1024;
const MAX_CHARS_PER_MEMBER = 8 * 1024 * 1024;
const MAX_RUNS = 256;
const MAX_RUNS_PER_USER = 32;

/** By catalog ID, oldest first. */
const RUNS = new Map<string, Run>();

const sizeOf = (runs: Run[]) => runs.reduce((sum, run) => sum + (run.products?.length ?? 0) + (run.hashes?.length ?? 0), 0);
const runsOf = (userId: string) => [...RUNS.values()].filter((run) => run.userId === userId);

/**
 * Keeps a run and forgets old ones when there is no room. A run is forgotten as a whole: one without its products would
 * look like an empty shop.
 */
function rememberRun(run: Run): void {
  RUNS.delete(run.summary.catalogId);
  RUNS.set(run.summary.catalogId, run);
  const forgetOldest = (runs: Run[]): boolean => {
    const oldest = runs.find((other) => other !== run);
    return oldest !== undefined && RUNS.delete(oldest.summary.catalogId);
  };
  const isTooMuch = (runs: Run[], maxRuns: number, maxChars: number) => runs.length > maxRuns || sizeOf(runs) > maxChars;
  const maxChars = run.userId === 'owner' ? MAX_CHARS : MAX_CHARS_PER_MEMBER;
  while (isTooMuch(runsOf(run.userId), MAX_RUNS_PER_USER, maxChars) && forgetOldest(runsOf(run.userId)));
  while (isTooMuch([...RUNS.values()], MAX_RUNS, MAX_CHARS)) {
    const perUser = [...new Set([...RUNS.values()].map((other) => other.userId))].map(runsOf);
    const heaviest = perUser.reduce((a, b) => (sizeOf(b) > sizeOf(a) ? b : a));
    if (!forgetOldest(heaviest) && !forgetOldest([...RUNS.values()])) return;
  }
}

// ── Runs in D1 and R2 ────────────────────────────────────────────────────────────────────────────────────────────────

const HAS_TABLE = new WeakSet<object>();
/** D1 refuses a value over 2 MB. */
const MAX_HASHES_COLUMN_CHARS = 1_000_000;

async function catalogTable(env: Env | undefined): Promise<D1Database | undefined> {
  const db = env?.META as D1Database | undefined;
  if (!db || HAS_TABLE.has(db)) return db;
  await db
    .prepare(
      `CREATE TABLE IF NOT EXISTS catalog_runs (
        catalog_id TEXT PRIMARY KEY, user_id TEXT NOT NULL DEFAULT 'owner', origin TEXT NOT NULL,
        platform TEXT NOT NULL, collection TEXT NOT NULL DEFAULT '', status TEXT NOT NULL,
        products_count INTEGER NOT NULL DEFAULT 0, variants_count INTEGER NOT NULL DEFAULT 0,
        pages_read INTEGER NOT NULL DEFAULT 0, artifact_id TEXT, hashes_json TEXT,
        summary_json TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
      )`,
    )
    .run();
  await ensureD1ColumnIfMissing({
    db,
    table: 'catalog_runs',
    column: 'user_id',
    alterSql: "ALTER TABLE catalog_runs ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'",
  });
  HAS_TABLE.add(db);
  return db;
}

/** Saves a run's present state. It stays in memory too, unless D1 and R2 have all of it. */
async function saveRun(env: Env | undefined, run: Run): Promise<void> {
  const s = run.summary;
  const hashes = run.hashes && run.hashes.length <= MAX_HASHES_COLUMN_CHARS ? run.hashes : null;
  const isInD1 = await catalogTable(env)
    .then((db) =>
      db
        ?.prepare(
          `INSERT OR REPLACE INTO catalog_runs (
            catalog_id, user_id, origin, platform, collection, status, products_count, variants_count, pages_read,
            artifact_id, hashes_json, summary_json, created_at, updated_at
          ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        )
        .bind(
          s.catalogId, run.userId, s.origin, s.platform, s.collection ?? '', s.status, s.products, s.variants, s.pagesRead,
          s.artifactId ?? null, hashes, JSON.stringify({ ...s, _ownerUserId: run.userId }), s.createdAt, s.updatedAt,
        )
        .run(),
    )
    .catch((err: unknown) => {
      console.warn(JSON.stringify({ msg: 'edgefetch.catalog_not_stored', error: err instanceof Error ? err.message : String(err) }));
      return undefined;
    });
  if (isInD1 && run.products === undefined && run.hashes === undefined) RUNS.delete(s.catalogId);
  else rememberRun(run);
}

/** Rows from before the user_id column have their owner only in the summary. */
const ROW_IS_OF_USER = `user_id = ? AND coalesce(json_extract(summary_json, '$._ownerUserId'), 'owner') = user_id`;

async function findRun(env: Env | undefined, catalogId: string, userId: string): Promise<Run | undefined> {
  const run = RUNS.get(catalogId);
  if (run) return run.userId === userId ? run : undefined;
  const db = await catalogTable(env);
  const row = await db
    ?.prepare(`SELECT summary_json FROM catalog_runs WHERE catalog_id = ? AND json_valid(summary_json) AND ${ROW_IS_OF_USER}`)
    .bind(catalogId, userId)
    .first<{ summary_json: string }>();
  if (!row) return undefined;
  const { _ownerUserId, ...summary } = JSON.parse(row.summary_json) as Summary & { _ownerUserId?: string };
  return { userId, summary };
}

const readText = async (env: Env | undefined, key: string) => (await (env?.ARTIFACTS as R2Bucket | undefined)?.get(key))?.text();
const hashesKeyOf = (productsKey: string) => productsKey.replace(/\.ndjson$/, '.hashes.json');

/** The caller's last complete run of the same shop. */
async function runBefore(env: Env | undefined, { userId, summary }: Run): Promise<{ products: number; hashes?: string | undefined } | undefined> {
  const { origin, collection = '', visibility = '', catalogId } = summary;
  const db = await catalogTable(env).catch(() => undefined);
  const row = await db
    ?.prepare(
      `SELECT products_count, artifact_id, hashes_json FROM catalog_runs
       WHERE origin = ? AND collection = ? AND status = 'complete' AND catalog_id != ? AND json_valid(summary_json) AND ${ROW_IS_OF_USER}
         AND coalesce(json_extract(summary_json, '$.visibility'), '') = ? AND coalesce(json_extract(summary_json, '$.warning'), '') != 'shrink'
       ORDER BY created_at DESC LIMIT 1`,
    )
    .bind(origin, collection, catalogId, userId, visibility)
    .first<{ products_count: number; artifact_id: string | null; hashes_json: string | null }>()
    .catch(() => null);
  const hashesIn = async (file: string | null | undefined) => (file ? readText(env, hashesKeyOf(file)).catch(() => undefined) : undefined);
  if (row) return { products: row.products_count, hashes: row.hashes_json ?? (await hashesIn(row.artifact_id)) };
  const run = runsOf(userId)
    .reverse()
    .find(({ summary: s }) =>
      s.catalogId !== catalogId && s.origin === origin && (s.collection ?? '') === collection && (s.visibility ?? '') === visibility &&
      s.status === 'complete' && s.warning !== 'shrink');
  return run && { products: run.summary.products, hashes: run.hashes ?? (await hashesIn(run.summary.artifactId)) };
}

/** Compares the hashes of two runs, in as many calls as Go's input limit needs. */
export function diffOf(before: string, now: string): Diff {
  const call = (a: string, b: string) => callCoreWasmRaw<Diff>('catalog_diff', null, `${a}\n${b}`);
  const parts = Math.ceil(((before.length + now.length) * 3) / MAX_WASM_INPUT_BYTES);
  if (parts <= 1) return call(before, now);
  // The same product or variant is in the same part of both runs.
  const isInPart = (id: string, part: number) => [...id].reduce((sum, c) => sum + c.charCodeAt(0), 0) % parts === part;
  const pick = (hashes: object, part: number) => Object.fromEntries(Object.entries(hashes).filter(([id]) => isInPart(id, part)));
  const partOf = (json: string, part: number) => {
    const { products, variants } = JSON.parse(json) as NonNullable<NodeAnswer['catalog']>['hashes'];
    return JSON.stringify({ products: pick(products, part), variants: pick(variants, part) });
  };
  const add = (a: Counts, b: Counts): Counts => ({ added: a.added + b.added, removed: a.removed + b.removed, changed: a.changed + b.changed });
  return Array.from({ length: parts }, (_, part) => call(partOf(before, part), partOf(now, part))).reduce((a, b) => ({
    ...add(a, b),
    variantDiff: add(a.variantDiff, b.variantDiff),
  }));
}

// ── Looking at a run ─────────────────────────────────────────────────────────────────────────────────────────────────

const refusal = (status: number, error: string, message: string): Answer => ({ status, body: { ok: false, error, message } });

async function withRun(caller: Caller, call: object, answer: (run: Run, read: ReadCall & { catalogId: string }) => Promise<Answer>): Promise<Answer> {
  const read = readCall(call);
  if (!read.ok) return refusal(400, read.error, read.message);
  if (read.catalogId === undefined) return refusal(400, 'missing_catalog_id', 'Provide `catalogId`.');
  let run: Run | undefined;
  try {
    run = await findRun(caller.env, read.catalogId, tenantOf(caller).ownerKey);
  } catch {
    return refusal(503, 'storage_unavailable', 'The stored catalog runs cannot be read at the moment. Try again later.');
  }
  return run ? answer(run, read) : refusal(404, 'catalog_not_found', `No catalog run found with id "${read.catalogId}".`);
}

const isPrivateRun = ({ userId, summary }: Run) => userId !== 'owner' || summary.visibility === 'private';

export async function getCatalogStatus({ catalogId, ...caller }: Caller & { catalogId: string }): Promise<Answer> {
  return withRun(caller, { catalogId }, async (run) => ({
    status: 200,
    body: { ...run.summary, ...(isPrivateRun(run) ? { visibility: 'private' } : {}) },
  }));
}

/** Whole lines of a stored file, in pieces that fit one call to Go. */
async function* piecesOf(body: ReadableStream<Uint8Array>): AsyncGenerator<string> {
  const decoder = new TextDecoder();
  let text = '';
  for await (const chunk of body) {
    text += decoder.decode(chunk, { stream: true });
    const end = text.length > 1024 * 1024 ? text.lastIndexOf('\n') + 1 : 0;
    if (end > 0) yield text.slice(0, end);
    text = text.slice(end);
  }
  yield text + decoder.decode();
}

interface RecordsPage {
  records: unknown[];
  [count: string]: unknown;
}

/** A page of a run's products. The other fields of the call are the filter. */
export async function getCatalogRecords({ env, userId, principal, ...call }: Caller & { catalogId: string; [filter: string]: unknown }): Promise<Answer> {
  return withRun({ env, userId, principal }, call, async (run, read) => {
    const { summary } = run;
    const { artifactId, catalogId, status, platform, origin } = summary;
    const unavailable = refusal(503, 'catalog_records_unavailable', 'The products of this run cannot be read. Try again later, or run the catalog again.');
    try {
      const stored = artifactId ? (await (env?.ARTIFACTS as R2Bucket | undefined)?.get(artifactId))?.body : undefined;
      const body = stored ?? (run.products !== undefined || summary.products === 0 ? new Blob([run.products ?? '']).stream() : undefined);
      if (!body) return unavailable;
      let before: Omit<RecordsPage, 'records'> | undefined;
      const records: unknown[] = [];
      for await (const piece of piecesOf(body as ReadableStream<Uint8Array>)) {
        const { filter } = read as { filter: object };
        const { records: found, ...page } = callCoreWasmRaw<RecordsPage>('catalog_page', { filter, run: summary, before }, piece);
        records.push(...found);
        before = page;
      }
      const visibility = isPrivateRun(run) ? { visibility: 'private' } : {};
      return { status: 200, body: { ok: true, ...visibility, catalogId, status, platform, origin, ...before, records } };
    } catch {
      return unavailable;
    }
  });
}

// ── Making a run ─────────────────────────────────────────────────────────────────────────────────────────────────────

const MAX_ACTIVE = 8;
const MAX_ACTIVE_OF_MEMBERS = 6;
const MAX_ACTIVE_PER_CALLER = 2;
/** No node works on a catalog for this long. A run that is older was cut off before it could end. */
const MAX_ACTIVE_MS = 5 * 60_000;
const ACTIVE = new Set<{ bucket: string; isOwner: boolean; since: number }>();

function hasRoomFor(bucket: string, isOwner: boolean): boolean {
  const active = [...ACTIVE].filter((run) => Date.now() - run.since < MAX_ACTIVE_MS);
  return (
    active.length < MAX_ACTIVE &&
    (isOwner || active.filter((run) => !run.isOwner).length < MAX_ACTIVE_OF_MEMBERS) &&
    active.filter((run) => run.bucket === bucket).length < MAX_ACTIVE_PER_CALLER
  );
}

/** Keeps what a node answered, compared with the caller's last complete run. */
async function keepAnswer(env: Env | undefined, run: Run, answer: NodeAnswer): Promise<void> {
  const { catalogId, createdAt, origin, collection, visibility } = run.summary;
  if (answer.status !== 200 || !answer.catalog) {
    const reason = typeof answer.body.error === 'string' ? answer.body.error : `http_${answer.status}`;
    run.summary = { ...run.summary, ok: false, status: 'partial', reason, updatedAt: new Date().toISOString() };
    return saveRun(env, run);
  }
  // What was asked for, and the run's name, are this hub's to say.
  const asked = { catalogId, createdAt, origin, ...(collection ? { collection } : {}), ...(visibility ? { visibility } : {}) };
  const summary = { ...(answer.body as unknown as Summary), ...asked };
  const products = answer.catalog.products;
  const hashes = JSON.stringify(answer.catalog.hashes);
  const before = await runBefore(env, run);
  if (before && summary.products * 2 < before.products) {
    summary.warning = 'shrink';
    summary.previousProducts = before.products;
  }
  summary.diff = null;
  if (before?.hashes && summary.status === 'complete') {
    try {
      summary.diff = diffOf(before.hashes, hashes);
    } catch (err) {
      console.warn(JSON.stringify({ msg: 'edgefetch.catalog_not_compared', error: err instanceof Error ? err.message : String(err) }));
    }
  }

  const bucket = env?.ARTIFACTS as R2Bucket | undefined;
  const isShared = !visibility && (run.userId === 'owner' || run.userId === 'anonymous');
  const key = `${isShared ? 'catalog' : `private/${sanitizeStorageUserId(run.userId)}/catalog`}/${catalogId}.ndjson`;
  const put = async (name: string, text: string, type: string) =>
    Boolean(await bucket?.put(name, text, { httpMetadata: { contentType: `${type}; charset=utf-8` } }).then(() => true, () => false));
  if (products && (await put(key, products, 'application/x-ndjson'))) summary.artifactId = key;
  const hasHashesFile = summary.artifactId !== undefined && (await put(hashesKeyOf(key), hashes, 'application/json'));
  run.summary = summary;
  if (products && !summary.artifactId) run.products = products;
  if (products && !hasHashesFile) run.hashes = hashes;
  await saveRun(env, run);
}

export async function executeCatalogCall(params: Caller & {
  payload: object;
  askNode: AskNode;
  /** What the activity log calls the request. */
  source?: string;
  selfHost?: string;
  devTelemetrySetting?: string | boolean | null | (() => Promise<string | boolean | null>);
  ctx?: { waitUntil?: (promise: Promise<unknown>) => void };
  tracer?: RequestTracer | TraceContext;
}): Promise<Answer> {
  const { env, askNode } = params;
  const payload = params.payload as Record<string, unknown>;
  const refused = cookiesRefused(payload);
  if (refused) return { status: 400, body: refused };

  const read = readCall(payload, params.selfHost);
  if (!read.ok) return refusal(400, read.error, read.message);
  const caller = { env, userId: params.userId, principal: params.principal };
  if (read.catalogId !== undefined) {
    const { catalogId } = read;
    return read.wantsRecords ? getCatalogRecords({ ...payload, ...caller, catalogId }) : getCatalogStatus({ ...caller, catalogId });
  }

  const { plan } = read;
  const { ownerKey, concurrencyBucketKey: bucket, isOwner } = tenantOf(caller);
  if (!hasRoomFor(bucket, isOwner)) {
    return refusal(429, 'catalog_busy', 'Too many concurrent catalog pulls are active. Wait for an active run to finish or poll its catalogId.');
  }
  const slot = { bucket, isOwner, since: Date.now() };
  ACTIVE.add(slot);

  const tracer = getActiveRequestTracer(params.tracer);
  const waitUntil = payload.sync === false ? params.ctx?.waitUntil : undefined;
  if (!waitUntil || plan.rawPlatform !== 'auto' || plan.initialPlatform === 'woocommerce') {
    tracer?.setAttribute('edgefetch.adapter_id', plan.initialPlatform);
  }
  tracer?.setAttribute('edgefetch.catalog.sync', payload.sync !== false);

  const now = new Date().toISOString();
  const run: Run = {
    userId: ownerKey,
    summary: {
      ok: true,
      ...(isPrivateRequestPayload(payload, ownerKey) ? { visibility: 'private' as const } : {}),
      catalogId: `cat_${crypto.randomUUID().replace(/-/g, '').slice(0, 16)}`,
      status: 'running',
      platform: plan.initialPlatform,
      origin: plan.origin,
      ...(plan.collection ? { collection: plan.collection } : {}),
      ...(plan.country ? { country: plan.country } : {}),
      ...(plan.fields === 'lean' ? { fields: 'lean' } : {}),
      products: 0,
      variants: 0,
      pages: 0,
      pagesRead: 0,
      pauseMs: plan.effectivePauseMs,
      durationMs: 0,
      createdAt: now,
      updatedAt: now,
    },
  };

  const pull = async (pullTracer?: RequestTracer | TraceContext): Promise<void> => {
    try {
      const { sync: _sync, catalogId: _id, catalogJobId: _jobId, ...forNode } = payload; // a node answers once, when done
      const answer = await askNode({ path: '/v1/catalog', payload: forNode, userId: ownerKey, source: params.source ?? 'catalog' });
      await keepAnswer(env, run, answer);
      const span = getActiveRequestTracer(pullTracer);
      span?.setAttribute('edgefetch.adapter_id', run.summary.platform);
      span?.setAttribute('edgefetch.catalog.status', run.summary.status);
      span?.setAttribute('edgefetch.catalog.pages_read', run.summary.pagesRead);
      span?.setAttribute('edgefetch.catalog.products', run.summary.products);
    } finally {
      ACTIVE.delete(slot);
    }
  };

  await saveRun(env, run);
  if (!waitUntil) {
    await (tracer ? tracer.run(() => pull(tracer)) : pull());
    return { status: 200, body: { ...run.summary } };
  }
  const started = { ...run.summary };
  const attributes = { 'edgefetch.adapter_id': plan.initialPlatform, 'edgefetch.catalog.sync': false };
  const traced = tracer ? tracer.withSpan('edgefetch.catalog.run', { kind: 1, attributes }, (_span, runTracer) => pull(runTracer)) : pull();
  waitUntil(traced.finally(() => sendSpans(env, tracer, params.devTelemetrySetting)));
  return { status: 202, body: started };
}

/** Sends the spans of a run that went on after its request was answered. */
async function sendSpans(
  env: Env | undefined,
  tracer: RequestTracer | null,
  devTelemetrySetting: Parameters<typeof executeCatalogCall>[0]['devTelemetrySetting'],
): Promise<void> {
  if (!tracer || !env) return;
  const otelEnv = env as OtelEnvConfig & { SAFE_FETCH?: typeof fetch };
  const nativeSpanSink = cloudflareNativeSpanSink(env as { EDGEFETCH_CF_NATIVE_SPANS?: string });
  await tracer
    .flush({
      env: otelEnv,
      devTelemetrySetting: typeof devTelemetrySetting === 'function' ? await devTelemetrySetting().catch(() => null) : devTelemetrySetting,
      ...(otelEnv.SAFE_FETCH ? { fetchFn: otelEnv.SAFE_FETCH } : {}),
      ...(nativeSpanSink ? { nativeSpanSink } : {}),
    })
    .catch(() => false);
}

export function resetCatalogStateForTests(): void {
  RUNS.clear();
  ACTIVE.clear();
}
