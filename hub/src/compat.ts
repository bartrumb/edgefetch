/**
 * Firecrawl v2 (`/v2/*` and `/compat/firecrawl/v2/*`) and Tavily (`/compat/tavily/*`) as their SDKs expect them, so that
 * `new Firecrawl({ apiUrl: "https://<hub>" })` works unchanged. Go maps the calls and their answers (internal/compat);
 * this signs the caller in and runs the route that does the work.
 */

import { agentReply, cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from './agent-runner';
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from './batch-scrape';
import { hasCookieHeader } from './caller-input';
import { extractRefusal, inPlaces, MAP_LIMIT, SCRAPE_LIMIT, takeExtractPlaces, takePlaces } from './caller-limits';
import { cancelCrawlJob, createCrawlJob, getCrawlJobStatus, previewCrawlParams, startCrawl } from './crawl-job';
import type { GitHubAuthEnv } from './github-auth';
import type { LlmEnvBindings } from './llm';
import type { McpVaultStore } from './mcp-vault';
import type { AskNode } from './node-processing';
import { authorizeMcpRequest, type OAuthStore } from './oauth';
import { oauthLimits } from './oauth/rules';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import type { RouteContext } from './routes/context';
import { readBodyTextCapped } from './safe-input';
import { scrapeInPlace } from './scrape';
import type { OptionalStorageBindings } from './storage';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';
import { executeSearchCall, type SearchBindings } from './web-search';

type Json = Record<string, unknown>;

interface CompatParams {
  request: Request;
  url: URL;
  env: OptionalStorageBindings &
    SearchBindings &
    LlmEnvBindings &
    GitHubAuthEnv & {
      MCP_TOKEN?: string;
      WEBHOOK_SECRET?: string;
      VAULT_MASTER_KEY?: string;
      SAFE_PUBLIC_FETCH?: typeof fetch;
      SAFE_FETCH?: typeof fetch;
    };
  oauthStore: OAuthStore;
  vaultStore?: McpVaultStore;
  askNode: AskNode;
  waitUntil?: (p: Promise<unknown>) => void;
  tracer?: RequestTracer | TraceContext;
  /** The gate with this hub's access rules. */
  authorize?: typeof authorizeMcpRequest;
  federationPolicyOpts?: RouteContext['federationPolicyOpts'];
  resolveEffectiveBypassAllowlist?: RouteContext['resolveEffectiveBypassAllowlist'];
  safePublicFetch?: typeof fetch;
}

/** `compat.Shape` */
interface Shape {
  set?: Json;
  keep?: boolean;
  take?: Record<string, string>;
  whole?: string;
  group?: string;
  groups?: string[];
  imagePositions?: boolean;
  results?: Record<string, string[]>;
  seconds?: string;
  status?: Record<string, string>;
}

interface Refusal {
  status: number;
  body: Json;
  private: boolean;
}

/** `compat.Plan` */
interface Plan {
  refusal?: Refusal;
  key?: string;
  wrongKey?: Refusal;
  action: string;
  source?: string;
  id?: string;
  payload?: Json;
  private: boolean;
  address?: string;
  offset: number;
  limit: number;
  good: Shape;
  failed: Shape;
}

interface CompatCall extends Omit<CompatParams, 'tracer'> {
  tracer: RequestTracer | null;
  userId: string | undefined;
  principal: string;
  mayFetch: boolean;
  mayCallMcp: boolean;
  payload: Json;
  id: string;
  plan: Plan;
}

interface Answer {
  status: number;
  body: Json;
  retryAfter?: string;
  isPrivate?: boolean;
}

const notFound = (resource: string): Answer =>
  callCoreWasm<{ status: number; body: Json }>('compat_job_reply', { kind: 'not_found', resource });

function sendRefusal(body: Json, status: number, isPrivate: boolean): Response {
  const wait = status === 429 ? oauthLimits().callerLimits.defaultRetryAfterSec : undefined;
  return Response.json(body, {
    status,
    headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store', ...(wait ? { 'retry-after': wait } : {}) },
  });
}

const COMPAT_SHAPE_MAX_BYTES = 3_500_000;
const utf8Encoder = new TextEncoder();

function compactAnswerForShape(answer: Json, shape: Shape, nonce: string, blobs: Map<string, unknown>): Json {
  const stash = (value: unknown): string => {
    const token = `${nonce}${blobs.size}__`;
    blobs.set(token, value);
    return token;
  };
  const compactItems = (items: unknown[]) =>
    items.map((item) => {
      if (!item || typeof item !== 'object' || Array.isArray(item)) {
        if (typeof item === 'string' && item.length > 64) return stash(item);
        if (item && typeof item === 'object') return { [nonce]: stash(item) };
        return item;
      }
      const rec: Json = {};
      for (const [rk, rv] of Object.entries(item as Json)) {
        if (typeof rv === 'string' && rv.length > 64) rec[rk] = stash(rv);
        else if (rv !== null && typeof rv === 'object') rec[rk] = { [nonce]: stash(rv) };
        else rec[rk] = rv;
      }
      return rec;
    });
  const compact: Json = {};
  for (const [k, v] of Object.entries(answer)) {
    if ((k === 'results' || (shape.groups?.includes(k) ?? false)) && shape.results && Array.isArray(v)) {
      compact[k] = compactItems(v);
    } else if (k === 'status' && typeof v === 'string' && v.length <= 64) {
      compact[k] = v;
    } else if ((typeof v === 'string' && v.length > 64) || (v !== null && typeof v === 'object')) {
      compact[k] = stash(v);
    } else {
      compact[k] = v;
    }
  }
  return compact;
}

function restorePlaceholders(value: unknown, nonce: string, blobs: Map<string, unknown>): unknown {
  if (typeof value === 'string') return blobs.has(value) ? blobs.get(value) : value;
  if (Array.isArray(value)) return value.map((item) => restorePlaceholders(item, nonce, blobs));
  if (value && typeof value === 'object') {
    const rec = value as Json;
    if (Object.hasOwn(rec, nonce) && typeof rec[nonce] === 'string' && blobs.has(rec[nonce])) {
      return blobs.get(rec[nonce]);
    }
    const out: Json = {};
    for (const [k, v] of Object.entries(rec)) out[k] = restorePlaceholders(v, nonce, blobs);
    return out;
  }
  return value;
}

/** Applies Go `compat.FormatResponse` while keeping oversized page payloads below the 4 MiB WASM buffer limit. */
function sendFormatted(
  shape: Shape,
  answer: Json,
  seconds: number,
  status: number,
  isPrivate: boolean,
  retryAfter?: string,
): Response {
  const meta = { shape, seconds, status, isPrivate, retryAfter: retryAfter ?? '' };
  const rawBytes = utf8Encoder.encode(JSON.stringify(answer));
  if (rawBytes.byteLength <= COMPAT_SHAPE_MAX_BYTES) {
    const shaped = callCoreWasmRaw<{ body: Json; headers: Record<string, string> }>('compat_shape', meta, rawBytes);
    return Response.json(shaped.body, { status, headers: shaped.headers });
  }
  const nonce = `__ef_blob_${crypto.randomUUID()}_`;
  const blobs = new Map<string, unknown>();
  const compactJson = JSON.stringify(compactAnswerForShape(answer, shape, nonce, blobs));
  const shaped = callCoreWasmRaw<{ body: Json; headers: Record<string, string> }>('compat_shape', meta, compactJson);
  return Response.json(restorePlaceholders(shaped.body, nonce, blobs), { status, headers: shaped.headers });
}

const withMapSlot = (c: CompatCall, run: () => Promise<Answer>): Promise<Answer> =>
  inPlaces(takePlaces(MAP_LIMIT, c.userId), MAP_LIMIT.message, run);

const withExtractSlots = (c: CompatCall, run: () => Promise<Answer>): Promise<Answer> =>
  inPlaces(takeExtractPlaces(c.userId, c.payload), extractRefusal(), run);

/** The address under which a client asks for a job that has started. */
const addressOf = (c: CompatCall, id: string) => `${c.url.origin}${c.plan.address}${id}`;

async function crawl(c: CompatCall): Promise<Answer> {
  const { env, askNode, userId, waitUntil, payload } = c;
  const selfHost = c.url.hostname;
  if (c.plan.private) payload.visibility = 'private';
  const created = await createCrawlJob({
    payload,
    metaDb: env.META,
    selfHost,
    userId,
    ...(c.resolveEffectiveBypassAllowlist ? { robotsBypassHosts: c.resolveEffectiveBypassAllowlist } : {}),
  });
  if (!created.ok) return { status: created.status, body: { error: created.error, message: created.message } };
  const finished = await startCrawl({ crawl: created, userId, env, askNode, selfHost, sync: payload.sync === true, waitUntil });
  return callCoreWasm<{ status: number; body: Json }>('compat_job_reply', {
    kind: 'crawl_start',
    origin: c.url.origin,
    address: c.plan.address ?? '',
    crawlId: created.crawlId,
    ...(finished
      ? {
          finished: {
            status: finished.status,
            fetchedCount: finished.fetchedCount,
            ...(finished.httpStatus ? { httpStatus: finished.httpStatus } : {}),
            ...(finished.error ? { error: finished.error } : {}),
          },
        }
      : {}),
  });
}

const overScrapeLimit = (): Answer => ({ status: 429, body: { ok: false, error: 'user_quota_exceeded', message: SCRAPE_LIMIT.message } });

async function batchScrape(c: CompatCall): Promise<Answer> {
  const { userId } = c;
  // Each page of the batch takes its own place; here it only has to have a chance.
  const probe = takePlaces(SCRAPE_LIMIT, userId);
  if (!probe) return overScrapeLimit();
  probe();
  const out = await startOrExecuteBatchScrape({
    payload: c.payload,
    selfHost: c.url.hostname,
    userId,
    executeScrape: (payload) =>
      inPlaces(takePlaces(SCRAPE_LIMIT, userId), SCRAPE_LIMIT.message, () =>
        c.askNode({ path: '/v1/scrape', payload, userId, source: 'compat:firecrawl:batch-scrape' }),
      ),
    ...(c.waitUntil ? { waitUntil: c.waitUntil } : {}),
    ...(c.tracer ? { tracer: c.tracer } : {}),
  });
  if (!out.ok) return { status: out.status, body: { error: out.error, message: out.message } };
  return { status: 200, body: { ...out.job, url: addressOf(c, out.job.id) } };
}

async function batchStatus(c: CompatCall): Promise<Answer> {
  const job = getBatchScrapeStatus(c.id, c.userId);
  if (!job) return notFound('batch');
  const { status, total, completed, data, errors, visibility } = job;
  const reply = callCoreWasm<{ status: number; body: Json }>('compat_job_reply', {
    kind: 'batch_status',
    status,
    total,
    completed,
    expiresAtMs: job.expiresAt,
    data: [],
    errors,
    visibility: visibility ?? '',
  });
  reply.body.data = data;
  return reply;
}

async function agent(c: CompatCall): Promise<Answer | Response> {
  const out = await startOrExecuteAgentCall({
    payload: c.payload,
    env: c.env,
    askNode: c.askNode,
    selfHost: c.url.hostname,
    principal: c.principal,
    userId: c.userId,
    ...(c.vaultStore ? { vaultStore: c.vaultStore } : {}),
    ...(c.federationPolicyOpts ? c.federationPolicyOpts() : {}),
    wantSseStream: (c.request.headers.get('accept') ?? '').toLowerCase().includes('text/event-stream'),
    ...(c.waitUntil ? { waitUntil: c.waitUntil } : {}),
    ...(c.tracer ? { tracer: c.tracer } : {}),
  });
  return out.kind === 'sse' ? out.response : out;
}

async function storedAgent(c: CompatCall, read: (run: NonNullable<Awaited<ReturnType<typeof loadAgentRun>>>) => Json): Promise<Answer> {
  const run = await loadAgentRun(c.id, c.env.META, c.userId);
  return run ? { status: 200, body: read(run) } : notFound('agent');
}

const ACTIONS: Record<string, (c: CompatCall, source: string) => Promise<Answer | Response>> = {
  scrape: (c, source) => scrapeInPlace(c, c.payload, c.userId ?? 'owner', source, c.mayCallMcp),
  map: (c, source) => withMapSlot(c, () => c.askNode({ path: '/v1/map', payload: c.payload, userId: c.userId, source })),
  extract: (c, source) => withExtractSlots(c, () => c.askNode({ path: '/v1/extract', payload: c.payload, userId: c.userId, source })),
  search: (c, source) =>
    executeSearchCall({
      payload: c.payload,
      env: c.env,
      askNode: c.mayFetch ? c.askNode : undefined,
      userId: c.userId,
      source,
      directSurface: true,
      selfHost: c.url.hostname,
      ...(c.mayFetch ? {} : { callerScopes: ['crawl:read'] }),
      ...(c.tracer ? { tracer: c.tracer } : {}),
    }),
  crawl_preview: async (c) => previewCrawlParams(c.payload, c.url.hostname),
  crawl,
  crawl_status: async ({ id, env, userId, plan: { offset, limit } }) => {
    const st = await getCrawlJobStatus({ crawlId: id, metaDb: env.META, bucket: env.ARTIFACTS, offset, limit, userId });
    return st.ok ? { status: 200, body: { ...st.crawl } } : { status: st.status, body: { error: st.error } };
  },
  crawl_cancel: async (c) => {
    const out = await cancelCrawlJob(c.id, c.env.META, c.userId);
    return out.ok ? { status: out.status, body: { ...out } } : { ...notFound('crawl'), status: out.status };
  },
  batch: batchScrape,
  batch_status: batchStatus,
  batch_cancel: async ({ id, userId }) => {
    const visibility = getBatchScrapeStatus(id, userId)?.visibility;
    return cancelBatchScrape(id, userId) ? { status: 200, body: { visibility } } : notFound('batch');
  },
  agent,
  agent_status: (c) => storedAgent(c, formatPublicAgentResponse),
  agent_trace: (c) => storedAgent(c, (run) => agentReply(run, 'trace')),
  agent_cancel: async (c) => {
    const out = await cancelAgentRun(c.id, c.env.META, c.userId);
    return out.ok ? { status: out.status, body: { ...out } } : notFound('agent');
  },
};

export async function handleCompatRoutes(params: CompatParams): Promise<Response | null> {
  const tracer = getActiveRequestTracer(params.tracer);
  const run = () => handle(params, tracer);
  return tracer ? tracer.run(run) : run();
}

async function handle(params: CompatParams, tracer: RequestTracer | null): Promise<Response | null> {
  const { request, url, env, authorize = authorizeMcpRequest } = params;
  let auth = await authorize({
    request,
    origin: url.origin,
    ownerSecret: env.CALLER_TOKEN,
    mcpToken: env.MCP_TOKEN,
    githubAuthEnv: env,
    store: params.oauthStore,
  });
  const routeMeta = callCoreWasm<{ readsBody: boolean; maxBodyBytes: number }>('compat_route_meta', {
    method: request.method,
    path: url.pathname,
    authOk: auth.ok,
    authErr: auth.ok ? '' : (auth.error ?? ''),
    scopes: auth.ok ? auth.scopes : [],
  });
  const reads = routeMeta.readsBody;
  const body = reads ? await readBodyTextCapped(request, routeMeta.maxBodyBytes) : null;
  const openPlan = (currentAuth: typeof auth) =>
    callCoreWasmRaw<{ plan: Plan | null }>(
      'compat_open',
      {
        method: request.method,
        path: url.pathname,
        query: url.search,
        accept: request.headers.get('accept') ?? '',
        scopes: currentAuth.ok ? currentAuth.scopes : currentAuth.error === 'insufficient_scope' ? [] : null,
        userId: currentAuth.ok ? currentAuth.userId : '',
        hasCookie: hasCookieHeader(request),
        ...(body && !body.ok ? { bodyProblem: body.error } : {}),
      },
      body?.ok ? body.text : '',
    ).plan;

  let plan = openPlan(auth);
  if (!plan) return null;

  if (!auth.ok && plan.key) {
    const headers = new Headers(request.headers);
    headers.delete('authorization');
    headers.set('x-api-key', plan.key);
    const keyRequest = new Request(request.url, { method: request.method, headers });
    auth = await authorize({
      request: keyRequest,
      origin: url.origin,
      ownerSecret: env.CALLER_TOKEN,
      mcpToken: env.MCP_TOKEN,
      githubAuthEnv: env,
      store: params.oauthStore,
    });
    if (!auth.ok && auth.error !== 'insufficient_scope') {
      const refusal = plan.wrongKey ?? plan.refusal;
      if (refusal) return sendRefusal(refusal.body, refusal.status, refusal.private);
    }
    plan = openPlan(auth);
    if (!plan) return null;
  }

  if (plan.refusal) {
    if (!reads) void request.body?.cancel().catch(() => undefined);
    return sendRefusal(plan.refusal.body, plan.refusal.status, plan.refusal.private);
  }
  if (!auth.ok) {
    const refusal = plan.wrongKey ?? { status: 401, body: { success: false, error: 'unauthorized' }, private: false };
    return sendRefusal(refusal.body, refusal.status, refusal.private);
  }

  const startedAt = Date.now();
  const answer = await ACTIONS[plan.action]!(
    {
      ...params,
      tracer,
      plan,
      payload: plan.payload ?? {},
      id: plan.id ?? '',
      userId: auth.userId,
      principal: auth.principal,
      mayFetch: auth.scopes.includes('crawl:fetch'),
      mayCallMcp: auth.scopes.includes('mcp:call'),
    },
    plan.source ?? `compat:firecrawl:${plan.action}`,
  );
  if (answer instanceof Response) return answer;
  const isPrivate = plan.private || answer.isPrivate || answer.body.visibility === 'private';
  return sendFormatted(
    answer.status < 400 ? plan.good : plan.failed,
    answer.body,
    (Date.now() - startedAt) / 1000,
    answer.status,
    isPrivate,
    answer.retryAfter,
  );
}
