/**
 * Starts `/v1/agent` runs: has Go check the request, then runs it and answers with the result, an event stream or the ID
 * of a background run. The run itself is in `agent-run.ts`.
 */
import type { AccessPolicyStore } from './access-policy';
import { type AgentMcps, connectAgentMcps, type McpWishes } from './agent-mcp';
import { finishRun, type RunHost, type StartedRun, startRun } from './agent-run';
import { type AgentRunRecord, forgetAgentRunStop, formatAgentReply, isAgentRunStopped, loadAgentRun, persistAgentRun, stopAgentRun } from './agent-store';
import { resolveOperatorUserAgent } from './keyed-fetch';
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

interface BegunRun {
  started: StartedRun;
  host: RunHost;
}

export async function startOrExecuteAgentCall(params: AgentCallParams): Promise<JsonAnswer | { kind: 'sse'; response: Response }> {
  const { payload, env, selfHost, principal = 'api', wantSseStream } = params;
  const userId = params.userId ?? resolveCallerUserId({ principal });
  const auth = getActiveCallerAuthContext();
  const checked = callCoreWasm<{ plan: AgentPlan; refusal?: undefined } | { refusal: { status: number; body: Json } }>('agent_plan', {
    payload,
    userId,
    principal: (auth?.principal ?? principal) || 'api',
    scopes: auth?.scopes ?? [],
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
    const begun = await beginRun(params, plan, { userId, principal });
    if ('kind' in begun) return begun;
    const { record } = begun.started;
    if (!begun.host.ephemeral) await persistAgentRun(record, env.META);
    released = true;
    return await deliver(params, plan, (emit) => runAndTell(params, begun, plan.webhook, emit).finally(release), record);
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

/** Makes the first step. */
async function beginRun(params: AgentCallParams, plan: AgentPlan, caller: { userId: string; principal: string }): Promise<BegunRun | JsonAnswer> {
  const { env, selfHost } = params;
  const { userId } = caller;
  const tracer = getActiveRequestTracer(params.tracer);
  const host: RunHost = {
    env,
    askNode: params.askNode,
    llmConfig: plan.llm ? bindLlmConfig(env, plan.llm) : null,
    llmFetchFn: params.llmFetchFn,
    tracer,
    ephemeral: Boolean(
      plan.question?.zeroDataRetention ||
        plan.research?.zeroDataRetention ||
        params.payload.ephemeral === true ||
        params.payload.zeroDataRetention === true,
    ),
    isPrivate: Boolean(plan.private || params.payload.visibility === 'private'),
    ...(selfHost ? { selfHost } : {}),
    ...caller,
  };
  const common = {
    agentId: `agt_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`,
    ...(plan.llm ? { llm: { name: `${plan.llm.provider}:${plan.llm.model}`, info: plan.llmInfo } } : {}),
  };
  if (plan.question) {
    const started = await startRun('question', { ...plan.question, ...common, private: plan.private }, host);
    return 'refusalReply' in started ? { kind: 'json', ...started.refusalReply } : { started, host };
  }

  const research = plan.research!;
  const auth = getActiveCallerAuthContext();
  const mcps = await connectAgentMcps({
    wishes: plan.mcp!,
    userId,
    ...(auth ? { scopes: auth.scopes } : {}),
    prompt: research.prompt,
    urls: research.seedUrls ?? [],
    vaultStore: params.vaultStore,
    vaultMasterKey: env.VAULT_MASTER_KEY,
    fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch,
    selfHost,
    accessPolicy: params.accessPolicy,
    accessPolicyCacheKey: params.accessPolicyCacheKey,
    ...(resolveOperatorUserAgent(env) ? { userAgent: resolveOperatorUserAgent(env) } : {}),
  });
  host.mcps = mcps;
  const routerStart = Date.now();
  const started = await startRun(
    'research',
    {
      ...research,
      ...common,
      hasSearchCollection: Boolean(env.SEARCH),
      connectedMcps: mcps.servers.map(({ id, slug, cachedTools }) => ({ id, slug, cachedTools })),
      routedMcps: mcps.routed,
      priorThread: plan.threadId ? await loadAgentRun(plan.threadId, env.META, userId) : null,
    },
    host,
  );
  if ('refusalReply' in started) return { kind: 'json', ...started.refusalReply };
  traceRouting(tracer, started.record, mcps, routerStart);
  return { started, host };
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
async function runAndTell(
  { env, selfHost, tracer }: AgentCallParams,
  { started, host }: BegunRun,
  webhook: WebhookConfig | undefined,
  emit: Emit | undefined,
): Promise<AgentRunRecord> {
  const rec = started.record;
  const notify = async (event: WebhookEventType, data: Json) => {
    if (!webhook) return;
    const fetchFn = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
    const active = getActiveRequestTracer(tracer);
    await deliverSignedWebhook({
      webhook,
      event,
      crawlId: rec.id,
      data,
      ...(selfHost ? { selfHost } : {}),
      ...(fetchFn ? { fetchFn } : {}),
      ...(active ? { tracer: active } : {}),
    }).catch(() => undefined);
  };
  if (started.startedWebhook) await notify('agent.started', started.startedWebhook);
  await finishRun(started, host, emit);
  const stopped = isAgentRunStopped(rec);
  forgetAgentRunStop(rec.id);
  if (stopped && rec.status !== 'cancelled') {
    rec.status = 'cancelled';
    rec.stopReason = 'cancelled';
  }
  const { out: answer, webhookEvent } = formatAgentReply(rec);
  if (rec.status !== 'cancelled') {
    await notify(webhookEvent, answer);
  }
  emit?.(rec.status === 'cancelled' ? 'agent.cancelled' : 'agent.completed', answer);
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
  const { out, httpStatus } = formatAgentReply(done, plan.includeTrace);
  return { kind: 'json', status: httpStatus, body: out };
}

function streamRun(run: (emit: Emit) => Promise<AgentRunRecord>, rec: AgentRunRecord): Response {
  const encoder = new TextEncoder();
  let open = true;
  const stream = new ReadableStream<Uint8Array>({
    async start(controller) {
      const send: Emit = (event, data) => {
        if (!open) return;
        try {
          controller.enqueue(encoder.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
        } catch {
          open = false;
          stopAgentRun(rec.id);
        }
      };
      await run(send);
      if (open) {
        try {
          controller.close();
        } catch {
          open = false;
          stopAgentRun(rec.id);
        }
      }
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
