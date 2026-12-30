/**
 * Catalogs of whole shops. A node reads the shop, and internal/catalog reads calls, filters products and compares runs.
 * This file keeps the runs: the summary in D1, the products and hashes as files in R2. What cannot be stored there stays in
 * this isolate's memory.
 */
import { cookiesRefused, isPrivateRequestPayload } from './caller-input';
import { cloudflareNativeSpanSink } from './cf-native-spans';
import type { AskNode, NodeAnswer } from './node-processing';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import type { OtelEnvConfig } from './otlp-export';
import { ensureTable } from './d1-schema';
import { sanitizeStorageUserId, writeArtifactToR2, type OptionalStorageBindings } from './storage';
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
  emptyReason?: string;
  note?: string;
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
  /** Internal R2 object key (`catalog/cat_...ndjson` or `private/...`); never returned as caller-facing `artifactId`. */
  storageRef?: string;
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
  | { ok: true; catalogId?: undefined; plan: { rawPlatform: string; initialPlatform: string }; run: Summary };

/** `run` is for a call that starts one. */
const readCall = (
  call: object,
  selfHost = '',
  run?: { catalogId: string; private: boolean; now: string },
  requireId = false,
) => callCoreWasm<ReadCall>('catalog_read_call', { call, selfHost, run, requireId });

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

/** By catalog ID, oldest first. */
const RUNS = new Map<string, Run>();

/** Keeps a run and forgets old ones when there is no room. */
function rememberRun(run: Run): void {
  RUNS.delete(run.summary.catalogId);
  RUNS.set(run.summary.catalogId, run);
  if (RUNS.size === 1) return;
  const runs = [...RUNS.values()];
  const held = runs.map((r) => ({ userId: r.userId, size: (r.products?.length ?? 0) + (r.hashes?.length ?? 0) }));
  const { forget } = callCoreWasm<{ forget: number[] }>('catalog_runs_to_forget', { held });
  for (const i of forget) RUNS.delete(runs[i]!.summary.catalogId);
}

// ── Runs in D1 and R2 ────────────────────────────────────────────────────────────────────────────────────────────────

/** D1 refuses a value over 2 MB. */
const MAX_HASHES_COLUMN_CHARS = 1_000_000;

async function catalogTable(env: Env | undefined): Promise<D1Database | undefined> {
  const db = env?.META as D1Database | undefined;
  if (!db) return undefined;
  await ensureTable(db, 'catalog_runs', {
    create: `CREATE TABLE IF NOT EXISTS catalog_runs (
        catalog_id TEXT PRIMARY KEY, user_id TEXT NOT NULL DEFAULT 'owner', origin TEXT NOT NULL,
        platform TEXT NOT NULL, collection TEXT NOT NULL DEFAULT '', status TEXT NOT NULL,
        products_count INTEGER NOT NULL DEFAULT 0, variants_count INTEGER NOT NULL DEFAULT 0,
        pages_read INTEGER NOT NULL DEFAULT 0, artifact_id TEXT, hashes_json TEXT,
        summary_json TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
      )`,
    columns: [{ column: 'user_id', alterSql: "ALTER TABLE catalog_runs ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" }],
  });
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
          run.storageRef ?? s.artifactId ?? null, hashes, JSON.stringify({ ...s, _ownerUserId: run.userId, ...(run.storageRef ? { _storageRef: run.storageRef } : {}) }), s.createdAt, s.updatedAt,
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
  const { _ownerUserId, _storageRef, ...summary } = JSON.parse(row.summary_json) as Summary & { _ownerUserId?: string; _storageRef?: string };
  return { userId, summary, ...(typeof _storageRef === 'string' && _storageRef ? { storageRef: _storageRef } : {}) };
}

const readText = async (env: Env | undefined, key: string) => (await (env?.ARTIFACTS as R2Bucket | undefined)?.get(key))?.text();
const hashesKeyOf = (productsKey: string) => callCoreWasm<{ key: string }>('catalog_hashes_key', { productsKey }).key;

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
  const runs = [...RUNS.values()].filter((r) => r.userId === userId).reverse();
  if (runs.length === 0) return undefined;
  const { at } = callCoreWasm<{ at: number }>('catalog_baseline', { runs: runs.map((r) => r.summary), run: summary });
  const run = runs[at];
  const ref = run?.storageRef ?? (run?.summary.artifactId?.includes('/') ? run.summary.artifactId : undefined);
  return run && { products: run.summary.products, hashes: run.hashes ?? (await hashesIn(ref)) };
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

const catalogRefusal = (kind: string, catalogId = ''): Answer => callCoreWasm<Answer>('catalog_refusal', { kind, catalogId });

async function withRun(caller: Caller, call: object, answer: (run: Run, read: ReadCall & { catalogId: string }) => Promise<Answer>): Promise<Answer> {
  const read = readCall(call, '', undefined, true);
  if (!read.ok) return { status: 400, body: { ok: false, error: read.error, message: read.message } };
  if (read.catalogId === undefined) return catalogRefusal('missing_catalog_id');
  let run: Run | undefined;
  try {
    run = await findRun(caller.env, read.catalogId, tenantOf(caller).ownerKey);
  } catch {
    return catalogRefusal('storage_unavailable');
  }
  return run ? answer(run, read) : catalogRefusal('catalog_not_found', read.catalogId);
}

const runVisibility = ({ userId, summary }: Run) =>
  callCoreWasm<{ isPrivate: boolean; visibility?: 'private' }>('catalog_status_reply', {
    userId,
    visibility: summary.visibility ?? '',
  });

export async function getCatalogStatus({ catalogId, ...caller }: Caller & { catalogId: string }): Promise<Answer> {
  return withRun(caller, { catalogId }, async (run) => {
    const { visibility } = runVisibility(run);
    const body: Record<string, unknown> = { ...run.summary, ...(visibility ? { visibility } : {}) };
    if (typeof body.artifactId === 'string' && body.artifactId.includes('/')) {
      delete body.artifactId;
    }
    return { status: 200, body };
  });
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
    const storageKey = run.storageRef ?? (artifactId && artifactId.includes('/') ? artifactId : undefined);
    try {
      const stored = storageKey ? (await (env?.ARTIFACTS as R2Bucket | undefined)?.get(storageKey))?.body : undefined;
      const body = stored ?? (run.products !== undefined || summary.products === 0 ? new Blob([run.products ?? '']).stream() : undefined);
      if (!body) return catalogRefusal('catalog_records_unavailable');
      let before: Omit<RecordsPage, 'records'> | undefined;
      const records: unknown[] = [];
      for await (const piece of piecesOf(body as ReadableStream<Uint8Array>)) {
        const { filter } = read as { filter: object };
        const { records: found, ...page } = callCoreWasmRaw<RecordsPage>('catalog_page', { filter, run: summary, before }, piece);
        records.push(...found);
        before = page;
      }
      const { visibility } = runVisibility(run);
      return {
        status: 200,
        body: { ok: true, ...(visibility ? { visibility } : {}), catalogId, status, platform, origin, ...before, records },
      };
    } catch {
      return catalogRefusal('catalog_records_unavailable');
    }
  });
}

// ── Making a run ─────────────────────────────────────────────────────────────────────────────────────────────────────

const ACTIVE = new Set<{ bucket: string; isOwner: boolean; since: number }>();

function checkRoomFor(next: { bucket: string; isOwner: boolean }): { hasRoom: boolean; refusal?: Answer } {
  const active = [...ACTIVE];
  if (active.length === 0) return { hasRoom: true };
  return callCoreWasm<{ hasRoom: boolean; refusal?: Answer }>('catalog_has_room', { active, next, now: Date.now() });
}

/** Keeps what a node answered, compared with the caller's last complete run. */
async function keepAnswer(env: Env | undefined, run: Run, answer: NodeAnswer): Promise<void> {
  const hasCatalog = answer.status === 200 && Boolean(answer.catalog);
  const before = hasCatalog ? await runBefore(env, run) : undefined;
  const finished = callCoreWasm<{
    failed: boolean;
    shouldDiff: boolean;
    summary: Summary;
    productsKey?: string;
    hashesKey?: string;
  }>('catalog_finish_run', {
    userId: run.userId,
    runSummary: run.summary,
    answerStatus: answer.status,
    hasCatalog,
    answerBody: answer.body,
    beforeProducts: before ? before.products : null,
    now: new Date().toISOString(),
  });
  if (finished.failed) {
    run.summary = finished.summary;
    return saveRun(env, run);
  }
  const summary = finished.summary;
  const products = answer.catalog!.products;
  const hashes = JSON.stringify(answer.catalog!.hashes);
  if (before?.hashes && finished.shouldDiff) {
    try {
      summary.diff = diffOf(before.hashes, hashes);
    } catch (err) {
      console.warn(JSON.stringify({ msg: 'edgefetch.catalog_not_compared', error: err instanceof Error ? err.message : String(err) }));
    }
  }

  const bucket = env?.ARTIFACTS as R2Bucket | undefined;
  const put = async (name: string, text: string, type: string) =>
    Boolean(await bucket?.put(name, text, { httpMetadata: { contentType: `${type}; charset=utf-8` } }).then(() => true, () => false));
  if (products && finished.productsKey && (await put(finished.productsKey, products, 'application/x-ndjson'))) {
    run.storageRef = finished.productsKey;
  }
  if (products && bucket) {
    const rawBytes = new TextEncoder().encode(products);
    const storedArt = await writeArtifactToR2({
      bucket,
      rawBytes,
      retention: 'transient',
      userId: run.userId,
      privateOnly: run.userId !== 'owner' || summary.visibility === 'private',
    }).catch(() => undefined);
    if (storedArt) {
      summary.artifactId = storedArt.blobSha256;
    }
  }
  const hasHashesFile =
    run.storageRef !== undefined && finished.hashesKey !== undefined && (await put(finished.hashesKey, hashes, 'application/json'));
  run.summary = summary;
  if (products && !run.storageRef) run.products = products;
  if (products && !hasHashesFile) run.hashes = hashes;
  await saveRun(env, run);
}

export async function executeCatalogCall(params: Caller & {
  payload: object;
  askNode: AskNode;
  /** What the activity log calls the request. */
  source?: string;
  selfHost?: string;
  ctx?: { waitUntil?: (promise: Promise<unknown>) => void };
  tracer?: RequestTracer | TraceContext;
}): Promise<Answer> {
  const { env, askNode } = params;
  const payload = params.payload as Record<string, unknown>;
  const refused = cookiesRefused(payload);
  if (refused) return { status: 400, body: refused };

  const caller = { env, userId: params.userId, principal: params.principal };
  const { ownerKey, concurrencyBucketKey: bucket, isOwner } = tenantOf(caller);
  const read = readCall(payload, params.selfHost, {
    catalogId: `cat_${crypto.randomUUID().replace(/-/g, '').slice(0, 16)}`,
    private: isPrivateRequestPayload(payload, ownerKey),
    now: new Date().toISOString(),
  });
  if (!read.ok) return { status: 400, body: { ok: false, error: read.error, message: read.message } };
  if (read.catalogId !== undefined) {
    const { catalogId } = read;
    return read.wantsRecords ? getCatalogRecords({ ...payload, ...caller, catalogId }) : getCatalogStatus({ ...caller, catalogId });
  }

  const { plan } = read;
  const room = checkRoomFor({ bucket, isOwner });
  if (!room.hasRoom) return room.refusal!;
  const slot = { bucket, isOwner, since: Date.now() };
  ACTIVE.add(slot);

  const tracer = getActiveRequestTracer(params.tracer);
  const waitUntil = payload.sync === false ? params.ctx?.waitUntil : undefined;
  if (!waitUntil || plan.rawPlatform !== 'auto' || plan.initialPlatform === 'woocommerce') {
    tracer?.setAttribute('edgefetch.adapter_id', plan.initialPlatform);
  }
  tracer?.setAttribute('edgefetch.catalog.sync', payload.sync !== false);

  const run: Run = { userId: ownerKey, summary: read.run };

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
    } catch (err) {
      run.summary.ok = false;
      run.summary.status = 'partial';
      run.summary.reason = err instanceof Error ? err.message.slice(0, 200) : 'catalog_pull_failed';
      run.summary.updatedAt = new Date().toISOString();
      await saveRun(env, run).catch(() => undefined);
    } finally {
      ACTIVE.delete(slot);
    }
  };

  await saveRun(env, run);
  if (!waitUntil) {
    await (tracer ? tracer.run(() => pull(tracer)) : pull());
    const { status } = callCoreWasm<{ status: number }>('catalog_sync_status', {
      ok: run.summary.ok,
      pagesRead: run.summary.pagesRead ?? 0,
      reason: run.summary.reason ?? '',
    });
    const outBody: Record<string, unknown> = { ...run.summary };
    if (run.summary.ok && run.summary.products > 0) {
      const inlineLimit = 25;
      const pageRes = await getCatalogRecords({
        ...caller,
        catalogId: run.summary.catalogId,
        offset: 0,
        limit: inlineLimit,
        ...(run.summary.fields ? { fields: run.summary.fields } : typeof payload.fields === 'string' ? { fields: payload.fields } : {}),
      });
      if (pageRes.status === 200 && Array.isArray(pageRes.body.records)) {
        const returned = typeof pageRes.body.returned === 'number' ? pageRes.body.returned : pageRes.body.records.length;
        const hasMore = pageRes.body.hasMore === true;
        outBody.records = pageRes.body.records;
        outBody.returned = returned;
        outBody.hasMore = hasMore;
        if (hasMore) {
          const nextFields = run.summary.fields ?? (typeof payload.fields === 'string' ? payload.fields : undefined);
          outBody.nextCall = {
            tool: 'catalog',
            arguments: {
              catalogId: run.summary.catalogId,
              offset: returned,
              limit: inlineLimit,
              ...(nextFields ? { fields: nextFields } : {}),
            },
          };
        }
      }
    }
    return { status, body: outBody };
  }
  const started = { ...run.summary };
  const attributes = { 'edgefetch.adapter_id': plan.initialPlatform, 'edgefetch.catalog.sync': false };
  const traced = tracer ? tracer.withSpan('edgefetch.catalog.run', { kind: 1, attributes }, (_span, runTracer) => pull(runTracer)) : pull();
  waitUntil(traced.finally(() => sendSpans(env, tracer)));
  return { status: 202, body: started };
}

/** Sends the spans of a run that went on after its request was answered. */
async function sendSpans(env: Env | undefined, tracer: RequestTracer | null): Promise<void> {
  if (!tracer || !env) return;
  const otelEnv = env as OtelEnvConfig & { SAFE_FETCH?: typeof fetch };
  const nativeSpanSink = cloudflareNativeSpanSink(env as { EDGEFETCH_CF_NATIVE_SPANS?: string });
  await tracer
    .flush({
      env: otelEnv,
      ...(otelEnv.SAFE_FETCH ? { fetchFn: otelEnv.SAFE_FETCH } : {}),
      ...(nativeSpanSink ? { nativeSpanSink } : {}),
    })
    .catch(() => false);
}

export function resetCatalogStateForTests(): void {
  RUNS.clear();
  ACTIVE.clear();
}
