/**
 * Drives a `/v1/agent` run. The run is a Go state machine, `agentloop.Research` or `agentloop.Question`, stepped through
 * WASM (`agent_step`): it holds the budgets and what the run may reach, picks every request and LLM turn, and writes the
 * answer. This file only performs what it asks for, with the caller's own rights.
 */
import type { AgentMcpAnswer, AgentMcps } from './agent-mcp';
import { type AgentRunRecord, isAgentRunStopped, persistAgentRun } from './agent-store';
import { completeLlmTurn, type LlmChatCompletionResult, type LlmMessage, type LlmToolDefinition, type ResolvedLlmConfig } from './llm';
import type { AskNode, NodeCall } from './node-processing';
import { type ActiveSpanHandle, errorText, getActiveRequestTracer, type RequestTracer } from './otel';
import { D1FtsSearchIndex, resolveUserCollectionId } from './search-index';
import { readArtifactPage, searchArtifact } from './artifact-read';
import { type OptionalStorageBindings, storeMarkdown } from './storage';
import { callCoreWasm } from './wasm-bridge';
import { executeSearchCall, type SearchBindings } from './web-search';

type Json = Record<string, unknown>;

interface RunCall {
  op: string;
  payload: Json;
  tool: string;
  query?: string;
  keepNothing?: boolean;
  /** Set once the run holds private data: the only connected servers that may read the page. */
  onlyServers?: string[];
}

interface RunReply {
  status: number;
  via?: string;
  body?: Json;
  mcp?: AgentMcpAnswer;
  startedAt?: number;
  durationMs?: number;
}

/** What the run wants next (`agentloop.ResearchAction`): one of `llm`, `calls`, `synthesis`, `done` and `refusal`. */
interface RunAction {
  llm?: { messages: LlmMessage[]; tools?: LlmToolDefinition[]; jsonMode?: boolean; temperature: number; maxTokens: number; timeoutMs: number };
  calls?: RunCall[];
  /** One call after the other. */
  inOrder?: boolean;
  /** The run has not begun: its calls find out whether it may. */
  check?: boolean;
  refusal?: RunRefusal;
  synthesis?: boolean;
  done?: boolean;
  close?: RunCall[];
  notices?: Array<{ event: string; data: Json }>;
}

interface RunRefusal {
  status: number;
  error: string;
  message: string;
}

/** The run as Go left it. Only its record is read here. */
interface RunState {
  question?: { record: AgentRunRecord };
  research?: { record: AgentRunRecord };
}

interface RunStep {
  state: RunState;
  action: RunAction;
  refusalReply?: { status: number; body: Json };
  startedWebhook?: Json;
}

export interface StartedRun extends Omit<RunStep, 'refusalReply'> {
  record: AgentRunRecord;
}

export interface RunHost {
  env: OptionalStorageBindings & SearchBindings;
  askNode: AskNode;
  /** A question about an artifact has none. */
  mcps?: AgentMcps;
  llmConfig: ResolvedLlmConfig | null;
  llmFetchFn: typeof fetch | undefined;
  principal: string;
  userId: string;
  tracer: RequestTracer | null;
  ephemeral?: boolean;
  isPrivate?: boolean;
  selfHost?: string;
}

const agentStep = (payload: Json) => callCoreWasm<RunStep>('agent_step', payload);
const recordOf = ({ question, research }: RunState) => (question ?? research)!.record;

/** Starts `agentloop.QuestionInput` or `agentloop.ResearchInput`. Nothing is spent or stored when it refuses. */
export async function startRun(
  kind: 'question' | 'research',
  input: Json,
  host: RunHost,
): Promise<StartedRun | { refusalReply: { status: number; body: Json } }> {
  const { env, userId } = host;
  const runHost: RunHost = {
    ...host,
    ephemeral: Boolean(host.ephemeral || input.zeroDataRetention === true || input.ephemeral === true),
    isPrivate: Boolean(host.isPrivate || input.private === true || input.visibility === 'private'),
  };
  const start = { ...input, userId, hasArtifacts: Boolean(env.ARTIFACTS), utf16: true, nowMs: Date.now() };
  let step = agentStep({ start: { [kind]: start } });
  const { startedWebhook } = step;
  while (step.action.check) {
    const replies: RunReply[] = [];
    for (const c of step.action.calls ?? []) replies.push(await perform(c, runHost));
    step = agentStep({ state: step.state, event: { replies, nowMs: Date.now() } });
  }
  if (step.action.refusal && step.refusalReply) return { refusalReply: step.refusalReply };
  return { state: step.state, action: step.action, record: recordOf(step.state), ...(startedWebhook ? { startedWebhook } : {}) };
}

/** Runs to the end. The record follows the run, and whoever holds it sees its progress. */
export async function finishRun(started: StartedRun, host: RunHost, emit?: (event: string, data: Json) => void): Promise<void> {
  const { record } = started;
  const runHost: RunHost = {
    ...host,
    ephemeral: Boolean(host.ephemeral || record.zeroDataRetention),
    isPrivate: Boolean(host.isPrivate || record.visibility === 'private'),
  };
  let { state, action } = started;
  const tracer = () => getActiveRequestTracer() ?? runHost.tracer;

  const publish = async () => {
    for (const n of action.notices ?? []) emit?.(n.event, n.data);
    await Promise.all((action.close ?? []).map((c) => perform(c, runHost).catch(() => undefined)));
  };
  const step = async (event: Json) => {
    // A run that was cancelled meanwhile must not be stored as running again.
    const cancelled = isAgentRunStopped(record);
    ({ state, action } = agentStep({ state, event: { ...event, cancelled, nowMs: Date.now() } }));
    Object.assign(record, recordOf(state));
    await publish();
    if (!action.calls?.length && !runHost.ephemeral) await persistAgentRun(record, runHost.env.META);
  };
  // What the calls of a failed round did answer: one of them may have opened a browser session.
  let unread: RunReply[] = [];
  const turn = async (): Promise<Json> => {
    const startedAt = Date.now();
    if (action.llm) return { startedAt, llm: await askModel(action.llm, record, runHost, tracer()) };
    if (action.inOrder) {
      const replies: RunReply[] = [];
      for (const c of action.calls ?? []) replies.push(await answer(c, record, runHost, tracer()));
      return { startedAt, replies };
    }
    const settled = await Promise.allSettled((action.calls ?? []).map((c) => answer(c, record, runHost, tracer())));
    const replies = settled.flatMap((s) => (s.status === 'fulfilled' ? [s.value] : []));
    const failed = settled.find((s) => s.status === 'rejected');
    if (failed) {
      unread = replies;
      throw failed.reason;
    }
    return { startedAt, replies };
  };

  try {
    await publish();
    while (!action.done && !action.synthesis) await step(await turn());
    if (action.synthesis) {
      const writeAnswer = async (span?: ActiveSpanHandle) => {
        while (!action.done) await step(await turn());
        span?.setAttributes({ 'agent.partial': Boolean(record.partial), 'agent.schema_valid': record.schemaValid });
      };
      const attributes = { 'agent.id': record.id, 'agent.llm_used': record.llmUsed };
      await (tracer()?.withSpan('edgefetch.agent.synthesis', { kind: 1, attributes }, writeAnswer) ?? writeAnswer());
    }
  } catch (err) {
    const span = tracer()?.startSpan('edgefetch.agent.error', { kind: 1, attributes: { 'agent.id': record.id } });
    span?.setStatus(false, errorText(err, 'unhandled_agent_exception'));
    span?.end();
    // The run closes its browser session and keeps what it has.
    await step({ error: err instanceof Error ? err.message : String(err), replies: unread });
  }
}

function askModel(
  turn: NonNullable<RunAction['llm']>,
  record: AgentRunRecord,
  host: RunHost,
  tracer: RequestTracer | null,
): Promise<LlmChatCompletionResult> {
  return completeLlmTurn({
    ...turn,
    config: host.llmConfig!,
    ...(host.llmFetchFn ? { fetchFn: host.llmFetchFn } : {}),
    ...(tracer ? { tracer } : {}),
    traceAttributes: { 'agent.id': record.id, 'agent.step': record.stepsUsed, 'agent.tool_count': turn.tools?.length ?? 0 },
  });
}

/** Performs a call under its span. */
async function answer(call: RunCall, record: AgentRunRecord, host: RunHost, tracer: RequestTracer | null): Promise<RunReply> {
  const startedAt = Date.now();
  const run = async (span?: ActiveSpanHandle): Promise<RunReply> => {
    const reply = await perform(call, host);
    const adapter = adaptersOf(reply);
    if (adapter) tracer?.setAttribute('edgefetch.adapter_id', adapter);
    span?.setAttributes({
      'http.response.status_code': reply.status,
      'edgefetch.adapter_id': adapter,
      'url.full': typeof call.payload.url === 'string' ? call.payload.url : undefined,
      'mcp.server': reply.mcp?.evidence?.mcpServer,
      'mcp.tool': reply.mcp?.evidence?.mcpTool,
    });
    if (reply.status !== 200) span?.setStatus(false, `${call.op}_http_${reply.status}`);
    return { ...reply, startedAt, durationMs: Date.now() - startedAt };
  };
  const attributes = { 'agent.id': record.id, 'agent.tool.name': call.tool };
  return tracer ? tracer.withSpan('edgefetch.agent.tool_call', { kind: 1, attributes }, run) : run();
}

/** The adapters a page or a list of jobs came from. */
function adaptersOf({ body }: RunReply): string | undefined {
  if (!body) return undefined;
  const extractorId = typeof body.extractorId === 'string' ? body.extractorId.slice(0, 256) : '';
  const jobSources = Array.isArray(body.jobs)
    ? body.jobs
        .slice(0, 200)
        .map((j: { source?: unknown }) => (typeof j?.source === 'string' ? j.source.slice(0, 128) : ''))
        .filter(Boolean)
    : [];
  if (!extractorId && jobSources.length === 0) return undefined;
  const { adapter } = callCoreWasm<{ adapter: string }>('agent_reply_adapter', { extractorId, jobSources });
  return adapter || undefined;
}

/** Performs one request of the run. */
async function perform(call: RunCall, host: RunHost): Promise<RunReply> {
  const { op, payload } = call;
  const { env, userId } = host;
  const source = `agent:${host.principal}:${op}`;
  const ephemeral = Boolean(call.keepNothing || host.ephemeral || payload.ephemeral === true);
  const isPrivate = Boolean(host.isPrivate || payload.visibility === 'private');
  const effectivePayload: Json = {
    ...payload,
    ...(ephemeral ? { ephemeral: true } : {}),
    ...(isPrivate ? { visibility: 'private' } : {}),
  };
  switch (op) {
    case 'search': {
      const searchEnv = ephemeral ? { ...env, META: undefined, ARTIFACTS: undefined } : env;
      const searchAskNode: AskNode = (nodeCall) => {
        const subPayload = {
          ...(nodeCall.payload as Json),
          ...(ephemeral ? { ephemeral: true } : {}),
          ...(isPrivate ? { visibility: 'private' } : {}),
        };
        return host.askNode({
          ...nodeCall,
          payload: subPayload,
          keepNothing: Boolean(nodeCall.keepNothing || ephemeral),
        });
      };
      return executeSearchCall({
        payload: effectivePayload,
        env: searchEnv,
        askNode: searchAskNode,
        source,
        userId,
        ...(host.selfHost ? { selfHost: host.selfHost } : {}),
        ...(host.tracer ? { tracer: host.tracer } : {}),
      });
    }
    case 'search_collection':
      return searchCollection(effectivePayload, host);
    case 'read_artifact':
    case 'search_artifact':
      return readStored({ ...call, payload: effectivePayload }, host);
    case 'query_mcp':
      return { status: 200, mcp: await host.mcps!.query(effectivePayload) };
    case 'scrape': {
      const mcp = await host.mcps?.scrape(String(effectivePayload.url), call.query, call.onlyServers);
      if (mcp) return { status: 200, mcp };
    }
  }
  const reply = await host.askNode({
    path: `/v1/${op}` as NodeCall['path'],
    payload: effectivePayload,
    userId,
    principal: host.principal,
    source,
    keepNothing: ephemeral,
  });
  const { body } = reply;
  // The model reads a long page on from its stored copy.
  if (op === 'scrape' && reply.status === 200 && !ephemeral && !body.markdownArtifactId && !body.artifactId) {
    const markdown = typeof body.markdown === 'string' ? body.markdown : '';
    if (markdown && env.ARTIFACTS) {
      const privateOnly = isPrivate || body.visibility === 'private' || effectivePayload.visibility === 'private';
      body.markdownArtifactId = await storeMarkdown({ bucket: env.ARTIFACTS, userId, privateOnly, markdown }).catch(() => undefined);
    }
  }
  return { status: reply.status, via: reply.via, body };
}

async function searchCollection(payload: Json, { env, userId, tracer, isPrivate }: RunHost): Promise<RunReply> {
  const requested = String(payload.collectionId);
  const visibility = isPrivate || payload.visibility === 'private' ? 'private' : 'public';
  const found = resolveUserCollectionId(requested, userId, visibility);
  if (!found.ok) return { status: found.status, body: { ok: false, error: found.error, message: found.message } };
  const rawHits = await new D1FtsSearchIndex(env.SEARCH!).searchCollection({
    collectionId: found.scopedId,
    query: String(payload.query),
    limit: Number(payload.limit),
    ...(tracer ? { tracer } : {}),
  });
  const hits = rawHits.map((h) => ({ ...h, collectionId: found.displayId }));
  return { status: 200, body: { collectionId: found.displayId, hits } };
}

async function readStored({ op, payload }: RunCall, { env, userId }: RunHost): Promise<RunReply> {
  const lookup: Omit<Parameters<typeof searchArtifact>[0], 'args'> = {
    bucket: env.ARTIFACTS!,
    ...(env.META ? { metaDb: env.META } : {}),
    blobSha256: String(payload.artifactId),
    ...(payload.format === 'raw' || payload.format === 'markdown' ? { format: payload.format } : {}),
    userId,
    ...(payload.visibility === 'private' || payload.visibility === 'public' ? { visibility: payload.visibility } : {}),
  };
  if (op === 'search_artifact') {
    const found = await searchArtifact({ ...lookup, args: payload, forAgent: true });
    return found.ok ? { status: 200, body: found.result } : { status: found.status, body: { ...found } };
  }
  const read = await readArtifactPage({ ...lookup, offset: Number(payload.offset), limit: Number(payload.limit) });
  return read.ok ? { status: 200, body: { ...read.page } } : { status: read.status, body: { ...read } };
}
