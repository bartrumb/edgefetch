/**
 * Starts `/v1/agent` runs: has Go check the request, then runs it and answers with the result, an event stream or the ID
 * of a background run. The runs themselves are in `agent-research.ts` and `agent-artifact.ts`.
 */
import type { AccessPolicyStore } from './access-policy';
import { artifactRunRecord, runArtifactQuestion, startArtifactQuestion } from './agent-artifact';
import { type AgentMcps, connectAgentMcps, type McpWishes } from './agent-mcp';
import { runResearch, startResearch } from './agent-research';
import { type AgentRunRecord, forgetAgentRunStop, formatPublicAgentResponse, loadAgentRun, persistAgentRun, stopAgentRun } from './agent-store';
import { bindLlmConfig, type LlmConfigFromGo, type LlmEnvBindings, llmEnvForGo } from './llm';
import { type McpVaultStore, resolveCallerUserId } from './mcp-vault';
import type { AskNode } from './node-processing';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { type OptionalStorageBindings } from './storage';
import { callCoreWasm } from './wasm-bridge';
import type { SearchBindings } from './web-search';
import { deliverSignedWebhook, type WebhookConfig, type WebhookEventType } from './webhook';

export { cancelAgentRun, formatPublicAgentResponse, loadAgentRun } from './agent-store';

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

/** `agentloop.AgentPlan` */
interface AgentPlan {
  llm: LlmConfigFromGo | null;
  llmInfo?: Json;
  webhook?: WebhookConfig;
  question?: Json & { zeroDataRetention?: boolean; question: string };
  research?: Json & { prompt: string; seedUrls?: string[] };
  mcp?: McpWishes;
  threadId?: string;
  private: boolean;
  answer: 'wait' | 'stream' | 'later';
  includeTrace: boolean;
}

/** A stored run as its caller sees it: just started, or its steps (`steps` names them once). */
export function agentReply(record: AgentRunRecord, view: 'started' | 'trace' | 'steps'): Json {
  return callCoreWasm<{ reply: Json }>('agent_reply', { record, view }).reply;
}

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
  const { payload, env, selfHost, principal = 'api', wantSseStream } = params;
  const userId = params.userId ?? resolveCallerUserId({ principal });
  const auth = getActiveCallerAuthContext();
  const checked = callCoreWasm<{ plan: AgentPlan; refusal?: undefined } | { refusal: { status: number; body: Json } }>('agent_plan', {
    payload,
    userId,
    mayCallMcp: !(auth?.principal ?? principal).startsWith('oauth:') || Boolean(auth?.scopes.includes('mcp:call')),
    activeRuns: activeAgentRunsByUser.get(userId) ?? 0,
    wantsStream: Boolean(wantSseStream),
    env: llmEnvForGo(env),
    selfHost,
  });
  if (checked.refusal) return { kind: 'json', ...checked.refusal };
  const { plan } = checked;

  const release = takeRunSlot(userId);
  let released = false;
  try {
    const started = await beginRun(params, plan, { userId, principal });
    if ('kind' in started) return started;
    await persistAgentRun(started.record, env.META);
    released = true;
    return await deliver(params, plan, (emit) => finishRun(params, started, plan.webhook, emit).finally(release), started.record);
  } finally {
    if (!released) release();
  }
}

/** Counts one more run of the user. The returned function ends it. */
function takeRunSlot(userId: string): () => void {
  activeAgentRunsByUser.set(userId, (activeAgentRunsByUser.get(userId) ?? 0) + 1);
  return () => {
    const left = (activeAgentRunsByUser.get(userId) ?? 1) - 1;
    if (left > 0) activeAgentRunsByUser.set(userId, left);
    else activeAgentRunsByUser.delete(userId);
  };
}

const refused = ({ status, error, message }: { status: number; error: string; message: string }): JsonAnswer => ({
  kind: 'json',
  status,
  body: { ok: false, success: false, error, message },
});

/** Makes the first step, which asks for nothing yet. */
async function beginRun(params: AgentCallParams, plan: AgentPlan, caller: { userId: string; principal: string }): Promise<StartedRun | JsonAnswer> {
  const { payload, env, selfHost, llmFetchFn } = params;
  const { userId, principal } = caller;
  const tracer = getActiveRequestTracer(params.tracer);
  const llmConfig = plan.llm ? bindLlmConfig(env, plan.llm) : null;
  const agentId = `agt_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`;

  if (plan.question) {
    const { visibility } = payload;
    const question = await startArtifactQuestion({ start: plan.question, visibility, env, userId });
    if ('error' in question) return refused(question.error);
    const rec = artifactRunRecord({
      id: agentId,
      userId,
      prompt: plan.question.question,
      keepsNothing: Boolean(plan.question.zeroDataRetention),
      isPrivate: plan.private,
      question,
      llmInfo: plan.llmInfo,
    });
    return {
      record: rec,
      run: (emit) =>
        runArtifactQuestion({
          question,
          record: rec,
          llmConfig: llmConfig!,
          ...(llmFetchFn ? { llmFetchFn } : {}),
          ...(tracer ? { tracer } : {}),
          ...(emit ? { emit } : {}),
          persist: () => persistAgentRun(rec, env.META),
        }),
    };
  }

  const research = plan.research!;
  const mcps = await connectAgentMcps({
    wishes: plan.mcp!,
    userId,
    prompt: research.prompt,
    urls: research.seedUrls ?? [],
    vaultStore: params.vaultStore,
    vaultMasterKey: env.VAULT_MASTER_KEY,
    fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch,
    selfHost,
    accessPolicy: params.accessPolicy,
    accessPolicyCacheKey: params.accessPolicyCacheKey,
  });
  const routerStart = Date.now();
  const started = startResearch({
    ...research,
    agentId,
    hasSearchCollection: Boolean(env.SEARCH),
    hasArtifacts: Boolean(env.ARTIFACTS),
    ...(plan.llm ? { llm: { name: `${plan.llm.provider}:${plan.llm.model}`, info: plan.llmInfo } } : {}),
    connectedMcps: mcps.servers.map(({ id, slug, cachedTools }) => ({ id, slug, cachedTools })),
    routedMcps: mcps.routed,
    priorThread: plan.threadId ? await loadAgentRun(plan.threadId, env.META, userId) : null,
  });
  if (started.refusal) return refused(started.refusal);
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
        llmConfig,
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
  { env, selfHost, tracer }: AgentCallParams,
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
  await notify('agent.started', { agentId: rec.id, status: 'processing', prompt: rec.prompt.slice(0, 200) });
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
  { waitUntil, ...params }: AgentCallParams,
  plan: AgentPlan,
  finish: (emit?: Emit) => Promise<AgentRunRecord>,
  rec: AgentRunRecord,
): Promise<JsonAnswer | { kind: 'sse'; response: Response }> {
  const tracer = getActiveRequestTracer(params.tracer);
  const run = (emit?: Emit) => (tracer ? tracer.run(() => finish(emit)) : finish(emit));
  if (plan.answer === 'stream') return { kind: 'sse', response: streamRun(run, rec) };
  if (plan.answer === 'later') {
    const running = run();
    if (waitUntil) waitUntil(running);
    else void running.catch(() => undefined);
    return { kind: 'json', status: 202, body: agentReply(rec, 'started') };
  }
  const done = await run();
  return { kind: 'json', status: done.status === 'failed' ? 502 : 200, body: formatPublicAgentResponse(done, plan.includeTrace) };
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
