/**
 * Firecrawl v2 (`/v2/*` and `/compat/firecrawl/v2/*`) and Tavily (`/compat/tavily/*`) as their SDKs expect them, so that
 * `new Firecrawl({ apiUrl: "https://<hub>" })` works unchanged. Go maps the calls and their answers (internal/compat);
 * this signs the caller in and runs the route that does the work.
 */

import { agentReply, cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from './agent-runner';
import { isValidSecretMatch } from './auth';
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from './batch-scrape';
import { hasCookieHeader } from './caller-input';
import {
  countExtractPayloadUrls,
  MAX_CONCURRENT_EXTRACT_URLS_PER_USER,
  MAX_CONCURRENT_EXTRACTS_PER_USER,
  MAX_CONCURRENT_MAPS_PER_USER,
  tryAcquireUserExtractSlots,
  tryAcquireUserMapSlot,
} from './caller-limits';
import { cancelCrawlJob, createCrawlJob, getCrawlJobStatus, previewCrawlParams, startCrawl } from './crawl-job';
import { MAX_CALL_UTF8_BYTES } from './fetch-dispatch';
import type { GitHubAuthEnv } from './github-auth';
import type { LlmEnvBindings } from './llm';
import type { McpVaultStore } from './mcp-vault';
import type { AskNode } from './node-processing';
import { authorizeMcpRequest, type OAuthStore } from './oauth';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { readBodyTextCapped } from './safe-input';
import { resolveUserCollectionId } from './search-index';
import type { OptionalStorageBindings } from './storage';
import { callCoreWasmRaw } from './wasm-bridge';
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
  preReadBody?: { ok: true; text: string; byteLength: number } | { ok: false; error: 'too_large' | 'read_error' };
}

/** `compat.Shape` */
interface Shape {
  set?: Json;
  keep?: boolean;
  take?: Record<string, string>;
  whole?: string;
  group?: string;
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
  payload: Json;
  id: string;
  plan: Plan;
}

interface Answer {
  status: number;
  body: Json;
  retryAfter?: string;
}

const notFound = (kind: string): Answer => ({ status: 404, body: { error: `${kind}_not_found` } });

function send(body: Json, status: number, isPrivate: boolean, retryAfter?: string): Response {
  const wait = retryAfter ?? (status === 429 ? '2' : undefined);
  return Response.json(body, {
    status,
    headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store', ...(wait ? { 'retry-after': wait } : {}) },
  });
}

/** Applies a shape to an answer, as `Shape.Reply` does in Go: an answer can be too large to pass to the engine. */
function shaped(shape: Shape, answer: Json, seconds: number): Json {
  const out: Json = shape.keep ? { ...answer } : {};
  for (const [field, from] of Object.entries(shape.take ?? {})) if (from in answer) out[field] = answer[from];
  if (shape.whole) out[shape.whole] = answer;
  const { results } = shape;
  if (results && Array.isArray(answer.results)) {
    out.results = answer.results.map((result: unknown) => {
      if (!result || typeof result !== 'object' || Array.isArray(result)) return result;
      const rec = result as Json;
      const added = Object.entries(results).map(([field, sources]) => [field, rec[field] || sources.map((s) => rec[s]).find(Boolean)]);
      return { ...rec, ...Object.fromEntries(added.filter(([, text]) => text)) };
    });
  }
  if (shape.group) out.data = { [shape.group]: out.results };
  if (shape.status && typeof out.status === 'string') out.status = shape.status[out.status] ?? out.status;
  if (shape.seconds) out[shape.seconds] = seconds;
  return { ...out, ...shape.set };
}

async function withMapSlot(c: CompatCall, run: () => Promise<Answer>): Promise<Answer> {
  const release = tryAcquireUserMapSlot(c.userId);
  return withSlot(release, `Per-user concurrent map limit (${MAX_CONCURRENT_MAPS_PER_USER}) exceeded.`, run);
}

async function withExtractSlots(c: CompatCall, run: () => Promise<Answer>): Promise<Answer> {
  const { urls } = c.payload;
  const isValid = Array.isArray(urls) && urls.length > 0 && urls.length <= 20;
  const release = isValid ? tryAcquireUserExtractSlots(c.userId, countExtractPayloadUrls(c.payload)) : () => undefined;
  const limits = `${MAX_CONCURRENT_EXTRACTS_PER_USER} requests / ${MAX_CONCURRENT_EXTRACT_URLS_PER_USER} URLs`;
  return withSlot(release, `Per-user concurrent extract limit (${limits}) exceeded.`, run);
}

async function withSlot(release: (() => void) | null, message: string, run: () => Promise<Answer>): Promise<Answer> {
  if (!release) return { status: 429, body: { ok: false, error: 'user_quota_exceeded', message } };
  try {
    return await run();
  } finally {
    release();
  }
}

/** The address under which a client asks for a job that has started. */
const addressOf = (c: CompatCall, id: string) => `${c.url.origin}${c.plan.address}${id}`;

async function crawl(c: CompatCall): Promise<Answer> {
  const { env, askNode, userId, waitUntil, payload } = c;
  const selfHost = c.url.hostname;
  if (typeof payload.collectionId === 'string' && payload.collectionId.trim()) {
    const scoped = resolveUserCollectionId(payload.collectionId, userId, c.plan.private ? 'private' : 'public');
    if (!scoped.ok) return { status: scoped.status, body: { error: scoped.error } };
    payload.collectionId = scoped.scopedId;
  }
  if (c.plan.private) payload.visibility = 'private';
  const created = await createCrawlJob({ payload, metaDb: env.META, selfHost, userId });
  if (!created.ok) return { status: created.status, body: { error: created.error, message: created.message } };
  await startCrawl({ crawl: created, userId, env, askNode, selfHost, sync: payload.sync === true, waitUntil });
  return { status: 200, body: { id: created.crawlId, url: addressOf(c, created.crawlId) } };
}

async function batchScrape(c: CompatCall): Promise<Answer> {
  const { userId } = c;
  const out = await startOrExecuteBatchScrape({
    payload: c.payload,
    selfHost: c.url.hostname,
    userId,
    executeScrape: async (payload) => {
      const res = await c.askNode({ path: '/v1/scrape', payload, userId, source: 'compat:firecrawl:batch-scrape' });
      return { status: res.status, body: res.body, ...(res.retryAfter ? { retryAfter: res.retryAfter } : {}) };
    },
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
  const expiresAt = new Date(job.expiresAt).toISOString();
  const body = { status, total, completed, creditsUsed: 0, expiresAt, data, visibility, ...(errors.length > 0 ? { errors } : {}) };
  return { status: 200, body };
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
  scrape: ({ askNode, payload, userId }, source) => askNode({ path: '/v1/scrape', payload, userId, source }),
  map: (c, source) => withMapSlot(c, () => c.askNode({ path: '/v1/map', payload: c.payload, userId: c.userId, source })),
  extract: (c, source) => withExtractSlots(c, () => c.askNode({ path: '/v1/extract', payload: c.payload, userId: c.userId, source })),
  search: (c, source) =>
    executeSearchCall({
      payload: c.payload,
      env: c.env,
      askNode: c.mayFetch ? c.askNode : undefined,
      userId: c.userId,
      source,
      defaultMode: 'rrf',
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
  const { request, url, env } = params;
  const auth = await authorizeMcpRequest({
    request,
    origin: url.origin,
    ownerSecret: env.CALLER_TOKEN,
    mcpToken: env.MCP_TOKEN,
    store: params.oauthStore,
  });
  // Tavily's SDKs send their key in the body, so that body is read before anybody is signed in.
  const mayHaveKeyInBody = url.pathname.startsWith('/compat/tavily/') && !auth.ok && auth.error !== 'insufficient_scope' && request.method === 'POST';
  const mayCrawl = auth.ok && auth.scopes.some((s) => s === 'crawl:read' || s === 'crawl:fetch');
  const reads = request.method === 'POST' && (mayCrawl || mayHaveKeyInBody);
  const body = reads ? (params.preReadBody ?? (await readBodyTextCapped(request, mayCrawl ? MAX_CALL_UTF8_BYTES : 64 * 1024))) : null;
  const { plan } = callCoreWasmRaw<{ plan: Plan | null }>(
    'compat_open',
    {
      method: request.method,
      path: url.pathname,
      query: url.search,
      accept: request.headers.get('accept') ?? '',
      scopes: auth.ok ? auth.scopes : auth.error === 'insufficient_scope' ? [] : null,
      userId: auth.ok ? auth.userId : '',
      hasCookie: hasCookieHeader(request),
      ...(body && !body.ok ? { bodyProblem: body.error } : {}),
    },
    body?.ok ? body.text : '',
  );
  if (!plan) return null;
  const refusal = plan.key && !isValidSecretMatch(plan.key, env.CALLER_TOKEN, env.MCP_TOKEN) ? plan.wrongKey : plan.refusal;
  if (refusal) {
    if (!reads) void request.body?.cancel().catch(() => undefined);
    return send(refusal.body, refusal.status, refusal.private);
  }

  const startedAt = Date.now();
  const service = url.pathname.startsWith('/compat/tavily/') ? 'tavily' : 'firecrawl';
  const answer = await ACTIONS[plan.action]!(
    {
      ...params,
      tracer,
      plan,
      payload: plan.payload ?? {},
      id: plan.id ?? '',
      userId: auth.ok ? auth.userId : 'owner',
      principal: auth.ok ? auth.principal : 'compat',
      mayFetch: !auth.ok || auth.scopes.includes('crawl:fetch'),
    },
    `compat:${service}:${plan.action}`,
  );
  if (answer instanceof Response) return answer;
  const isPrivate = plan.private || answer.body.visibility === 'private';
  const out = shaped(answer.status < 400 ? plan.good : plan.failed, answer.body, (Date.now() - startedAt) / 1000);
  return send({ ...out, ...(isPrivate ? { visibility: 'private' } : {}) }, answer.status, isPrivate, answer.retryAfter);
}
