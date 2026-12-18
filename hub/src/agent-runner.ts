/**
 * Starts `/v1/agent` runs: checks the request, then runs it and answers with the result, an event stream or the ID of a
 * background run. The runs themselves are in `agent-research.ts` and `agent-artifact.ts`.
 */
import type { AccessPolicyStore } from './access-policy';
import { artifactRunRecord, runArtifactQuestion, startArtifactQuestion } from './agent-artifact';
import { type AgentMcps, connectAgentMcps, readMcpWishes } from './agent-mcp';
import { runResearch, startResearch } from './agent-research';
import { type AgentRunRecord, forgetAgentRunStop, formatPublicAgentResponse, loadAgentRun, persistAgentRun, stopAgentRun } from './agent-store';
import { type LlmEnvBindings, redactLlmConfigForLog, resolveLlmConfig } from './llm';
import { type McpVaultStore, resolveCallerUserId } from './mcp-vault';
import type { AskNode } from './node-processing';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { validatePublicHttpsTargetUrl } from './public-url';
import { buildSessionCookieRejectedBody, findCallerCookieRejection, isPrivateRequestPayload, type OptionalStorageBindings } from './storage';
import { callCoreWasm } from './wasm-bridge';
import type { SearchBindings } from './web-search';
import { deliverSignedWebhook, type WebhookConfig, type WebhookEventType } from './webhook';

export { cancelAgentRun, formatPublicAgentResponse, loadAgentRun } from './agent-store';

const MAX_CONCURRENT_AGENTS_PER_USER = 4;
const MAX_SEED_URLS = 25;
const activeAgentRunsByUser = new Map<string, number>();

type Json = Record<string, unknown>;
type Emit = (event: string, data: Json) => void;
type JsonAnswer = { kind: 'json'; status: number; body: Json };

interface RankedAdapterMatch {
  id: string;
  name: string;
  category: string;
  description: string;
  domains: readonly string[];
  exampleUrls: readonly string[];
  score: number;
}

export function findRelevantAdapters(params: { query: string; category?: string; limit?: number }): RankedAdapterMatch[] {
  return callCoreWasm<{ matches: RankedAdapterMatch[] }>('agent_find_adapters', { limit: 8, ...params }).matches;
}

const refuse = (status: number, error: string, message: string): JsonAnswer => ({
  kind: 'json',
  status,
  body: { ok: false, success: false, error, message },
});

const record = (v: unknown): Json | undefined => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Json) : undefined);
const number = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined);
const text = (v: unknown): string => (typeof v === 'string' ? v.trim() : '');

interface AgentCallParams {
  payload: Json;
  env: OptionalStorageBindings &
    SearchBindings &
    LlmEnvBindings & {
      WEBHOOK_SECRET?: string;
      VAULT_MASTER_KEY?: string;
      SAFE_PUBLIC_FETCH?: typeof fetch;
      SAFE_FETCH?: typeof fetch;
    };
  askNode: AskNode;
  selfHost?: string;
  principal?: string;
  userId?: string;
  vaultStore?: McpVaultStore;
  /** Hub access policy: lets the run use MCP servers other users shared with the caller (owner keeps credentials). */
  accessPolicy?: AccessPolicyStore;
  accessPolicyCacheKey?: string | object;
  waitUntil?: (p: Promise<unknown>) => void;
  wantSseStream?: boolean;
  llmFetchFn?: typeof fetch;
  tracer?: RequestTracer | TraceContext;
}

/** A run that has begun: its record, and what brings it to its end. */
interface StartedRun {
  record: AgentRunRecord;
  run: (emit?: Emit) => Promise<void>;
}

export async function startOrExecuteAgentCall(params: AgentCallParams): Promise<JsonAnswer | { kind: 'sse'; response: Response }> {
  const { payload, env, selfHost, principal = 'api' } = params;
  const userId = params.userId ?? resolveCallerUserId({ principal });
  if (findCallerCookieRejection(payload).rejected) {
    return { kind: 'json', status: 400, body: buildSessionCookieRejectedBody(isPrivateRequestPayload(payload, userId)) };
  }
  const urls: string[] = [];
  for (const raw of Array.isArray(payload.urls) ? payload.urls.slice(0, MAX_SEED_URLS) : []) {
    const check = validatePublicHttpsTargetUrl(raw, selfHost);
    if (!check.ok) return refuse(400, 'invalid_url', check.message);
    if (!urls.includes(check.normalized)) urls.push(check.normalized);
  }
  const webhook = readWebhook(payload.webhook, selfHost);
  if (webhook && 'kind' in webhook) return webhook;

  const release = takeRunSlot(userId);
  if (!release) {
    return refuse(
      429,
      'user_quota_exceeded',
      `Per-user concurrent agent limit (${MAX_CONCURRENT_AGENTS_PER_USER}) exceeded. Please wait for an active run to finish.`,
    );
  }
  let released = false;
  try {
    const started = await beginRun(params, { userId, principal, urls });
    if ('kind' in started) return started;
    await persistAgentRun(started.record, env.META);
    released = true;
    return await deliver(params, (emit) => finishRun(params, started, webhook, emit).finally(release), started.record);
  } finally {
    if (!released) release();
  }
}

/** Takes one of the user's run slots. The returned function gives it back, once. */
function takeRunSlot(userId: string): (() => void) | null {
  const active = activeAgentRunsByUser.get(userId) ?? 0;
  if (active >= MAX_CONCURRENT_AGENTS_PER_USER) return null;
  activeAgentRunsByUser.set(userId, active + 1);
  return () => {
    const left = (activeAgentRunsByUser.get(userId) ?? 1) - 1;
    if (left > 0) activeAgentRunsByUser.set(userId, left);
    else activeAgentRunsByUser.delete(userId);
  };
}

function readWebhook(raw: unknown, selfHost: string | undefined): WebhookConfig | JsonAnswer | undefined {
  const w = typeof raw === 'string' && raw ? { url: raw } : record(raw);
  if (!w) return undefined;
  const check = validatePublicHttpsTargetUrl(w.url, selfHost);
  if (!check.ok) return refuse(400, 'invalid_webhook_url', check.message);
  const secret = text(w.secret);
  const metadata = record(w.metadata);
  return { url: check.normalized, ...(secret ? { secret } : {}), ...(metadata ? { metadata } : {}) };
}

/** Checks the rest of the request and makes the first step, which asks for nothing yet. */
async function beginRun(
  params: AgentCallParams,
  caller: { userId: string; principal: string; urls: string[] },
): Promise<StartedRun | JsonAnswer> {
  const { payload, env, selfHost, llmFetchFn } = params;
  const { userId, principal, urls } = caller;
  const tracer = getActiveRequestTracer(params.tracer);
  const llm = resolveLlmConfig({ env, requestLlm: payload.llm, selfHost });
  if (!llm.ok) return refuse(400, llm.error, llm.message);
  if (!llm.config && payload.requireLlm === true) {
    return refuse(
      503,
      'llm_not_configured',
      'No LLM provider configured. Set EDGEFETCH_LLM_BASE_URL=http://127.0.0.1:11434/v1 (offline Ollama/LM Studio) or OPENAI_API_KEY / ANTHROPIC_API_KEY / GEMINI_API_KEY / Workers AI, or pass llm in the request.',
    );
  }
  const agentId = `agt_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`;
  const isPrivate = isPrivateRequestPayload(payload, userId);

  if (payload.artifactId !== undefined && payload.artifactId !== null) {
    const question = await startArtifactQuestion({ payload, hasLlm: Boolean(llm.config), env, userId });
    if ('error' in question) return refuse(question.error.status, question.error.error, question.error.message);
    const llmConfig = llm.config!;
    const rec = artifactRunRecord({ id: agentId, userId, payload, isPrivate, question, llmConfig });
    return {
      record: rec,
      run: (emit) =>
        runArtifactQuestion({
          question,
          record: rec,
          llmConfig,
          ...(llmFetchFn ? { llmFetchFn } : {}),
          ...(tracer ? { tracer } : {}),
          ...(emit ? { emit } : {}),
          persist: () => persistAgentRun(rec, env.META),
        }),
    };
  }

  const asked = readMcpWishes(payload, principal);
  if (!asked.ok) return refuse(asked.status, asked.error, asked.message);
  const prompt = text(payload.prompt);
  const mcps = await connectAgentMcps({
    wishes: asked.wishes,
    userId,
    prompt,
    urls,
    vaultStore: params.vaultStore,
    vaultMasterKey: env.VAULT_MASTER_KEY,
    fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch,
    selfHost,
    accessPolicy: params.accessPolicy,
    accessPolicyCacheKey: params.accessPolicyCacheKey,
  });
  const keepsNothing = Boolean(payload.zeroDataRetention);
  const threadId = text(payload.threadId);
  const location = record(payload.location);
  const routerStart = Date.now();
  const started = startResearch({
    agentId,
    userId,
    prompt,
    seedUrls: urls,
    strictConstrainToURLs: Boolean(payload.strictConstrainToURLs ?? payload.strictConstrainToUrls),
    effort: text(payload.effort),
    maxSteps: number(payload.maxSteps),
    maxPages: number(payload.maxPages),
    maxCredits: number(payload.maxCredits),
    zeroDataRetention: keepsNothing,
    private: isPrivate,
    safeSearch: Boolean(payload.safe),
    country: text(location?.country),
    languages: Array.isArray(location?.languages) ? location.languages.filter((l) => typeof l === 'string') : [],
    schema: record(payload.schema),
    hasSearchCollection: Boolean(env.SEARCH),
    hasArtifacts: Boolean(env.ARTIFACTS),
    ...(llm.config ? { llm: { name: `${llm.config.provider}:${llm.config.model}`, info: redactLlmConfigForLog(llm.config) } } : {}),
    connectedMcps: mcps.servers.map(({ id, slug, cachedTools }) => ({ id, slug, cachedTools })),
    routedMcps: mcps.routed,
    priorThread: threadId && !keepsNothing ? await loadAgentRun(threadId, env.META, userId) : null,
  });
  if (started.refusal) return refuse(started.refusal.status, started.refusal.error, started.refusal.message);
  // Progress is read from this object, so it stays the same one through the run.
  const rec = started.state.record;
  traceRouting(tracer, rec, mcps, routerStart);
  return {
    record: rec,
    run: (emit) =>
      runResearch(started, rec, {
        env,
        askNode: params.askNode,
        mcps,
        llmConfig: llm.config,
        llmFetchFn,
        principal,
        userId,
        tracer,
        persist: () => persistAgentRun(rec, env.META),
        emit,
      }),
  };
}

function traceRouting(tracer: RequestTracer | null, rec: AgentRunRecord, mcps: AgentMcps, startTimeMs: number): void {
  const span = tracer?.startSpan('edgefetch.agent.router', {
    kind: 1,
    startTimeMs,
    attributes: {
      'agent.id': rec.id,
      'agent.router.name': 'dynamic_adapter_router',
      'agent.router.match_count': rec.routedAdapters.length,
      'agent.router.matches': rec.routedAdapters.join(','),
      'agent.router.mcp_count': mcps.routed.length,
      'agent.seed_url_count': rec.urls.length,
    },
  });
  span?.setStatus(true);
  span?.end();
}

/** Runs to the end, and tells the webhook and the stream. */
async function finishRun(
  { env, selfHost, payload, tracer }: AgentCallParams,
  { record: rec, run }: StartedRun,
  webhook: WebhookConfig | undefined,
  emit: Emit | undefined,
): Promise<AgentRunRecord> {
  const notify = async (event: WebhookEventType, data: Json) => {
    if (!webhook) return;
    const fetchFn = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
    const active = getActiveRequestTracer(tracer);
    await deliverSignedWebhook({
      webhook,
      ...(env.WEBHOOK_SECRET ? { defaultSecret: env.WEBHOOK_SECRET } : {}),
      event,
      crawlId: rec.id,
      data,
      ...(selfHost ? { selfHost } : {}),
      ...(fetchFn ? { fetchFn } : {}),
      ...(active ? { tracer: active } : {}),
    }).catch(() => undefined);
  };
  await notify('agent.started', { agentId: rec.id, status: 'processing', prompt: text(payload.prompt).slice(0, 200) });
  await run(emit);
  forgetAgentRunStop(rec.id);
  const answer = formatPublicAgentResponse(rec);
  const ended = rec.status === 'completed' || rec.status === 'cancelled' ? rec.status : 'failed';
  await notify(`agent.${ended}`, answer);
  emit?.('agent.completed', answer);
  return rec;
}

/** Answers with the finished run, an event stream of it, or its ID when it goes on in the background. */
async function deliver(
  { payload, wantSseStream, waitUntil, ...params }: AgentCallParams,
  finish: (emit?: Emit) => Promise<AgentRunRecord>,
  rec: AgentRunRecord,
): Promise<JsonAnswer | { kind: 'sse'; response: Response }> {
  const tracer = getActiveRequestTracer(params.tracer);
  const run = (emit?: Emit) => (tracer ? tracer.run(() => finish(emit)) : finish(emit));
  if (wantSseStream || payload.stream === true) return { kind: 'sse', response: streamRun(run, rec) };
  if (payload.async === true && !rec.zeroDataRetention) {
    const running = run();
    if (waitUntil) waitUntil(running);
    else void running.catch(() => undefined);
    return {
      kind: 'json',
      status: 202,
      body: {
        ok: true,
        success: true,
        ...(rec.visibility === 'private' ? { visibility: 'private' } : {}),
        id: rec.id,
        threadId: rec.threadId,
        status: 'processing',
        routedAdapters: rec.routedAdapters,
        url: `/v1/agent/${rec.id}`,
        traceUrl: `/v1/agent/${rec.id}/trace`,
      },
    };
  }
  const done = await run();
  return { kind: 'json', status: done.status === 'failed' ? 502 : 200, body: formatPublicAgentResponse(done, Boolean(payload.includeTrace)) };
}

function streamRun(run: (emit: Emit) => Promise<AgentRunRecord>, rec: AgentRunRecord): Response {
  const encoder = new TextEncoder();
  let open = true;
  const stream = new ReadableStream<Uint8Array>({
    async start(controller) {
      const send: Emit = (event, data) => {
        if (open) controller.enqueue(encoder.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
      };
      await run(send);
      if (open) controller.close();
    },
    cancel() {
      open = false;
      stopAgentRun(rec.id);
    },
  });
  return new Response(stream, {
    headers: {
      'content-type': 'text/event-stream; charset=utf-8',
      'cache-control': rec.visibility === 'private' ? 'private, no-store' : 'no-store',
      connection: 'keep-alive',
    },
  });
}
