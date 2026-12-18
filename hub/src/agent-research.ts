/**
 * Drives a `/v1/agent` run over the web. The run is the Go state machine `agentloop.Research`, stepped through WASM
 * (`agent_research_step`): it holds the budgets and the URL constraint, picks every request and LLM turn, and writes the
 * answer. This file only performs what it asks for, with the caller's own rights.
 */
import type { AgentMcpAnswer, AgentMcps } from './agent-mcp';
import { type AgentRunRecord, isAgentRunStopped } from './agent-store';
import { completeLlmTurn, type LlmChatCompletionResult, type LlmMessage, type LlmToolDefinition, type ResolvedLlmConfig } from './llm';
import type { AskNode, NodeCall } from './node-processing';
import { type ActiveSpanHandle, getActiveRequestTracer, type RequestTracer } from './otel';
import { sanitizeErrorMessageForSpan, sanitizeUrlForSpan } from './span-redaction';
import { D1FtsSearchIndex, resolveUserCollectionId } from './search-index';
import { readArtifactPage, searchArtifact } from './artifact-read';
import { type OptionalStorageBindings, storeMarkdown } from './storage';
import { callCoreWasm } from './wasm-bridge';
import { executeSearchCall, type SearchBindings, type SearchRequestPayload } from './web-search';

type Json = Record<string, unknown>;

interface ResearchCall {
  op: string;
  payload: Json;
  tool: string;
  query?: string;
  keepNothing?: boolean;
}

interface ResearchReply {
  status: number;
  via?: string;
  body?: Json;
  mcp?: AgentMcpAnswer;
  startedAt?: number;
  durationMs?: number;
}

/** What the run wants next: one of `llm`, `calls`, `synthesis` and `done`. */
interface ResearchAction {
  llm?: { messages: LlmMessage[]; tools?: LlmToolDefinition[]; jsonMode?: boolean; temperature: number; maxTokens: number; timeoutMs: number };
  calls?: ResearchCall[];
  synthesis?: boolean;
  done?: boolean;
  close?: ResearchCall[];
  notices?: Array<{ event: string; data: Json }>;
}

/** The run as Go left it. Only its record is read here. */
interface ResearchState {
  record: AgentRunRecord;
}

export interface ResearchRefusal {
  status: number;
  error: string;
  message: string;
}

export interface StartedResearch {
  state: ResearchState;
  action: ResearchAction;
}

/** `start` is `agentloop.ResearchInput`. Nothing is requested, spent or stored when it refuses. */
export function startResearch(start: Json): (StartedResearch & { refusal?: null }) | { refusal: ResearchRefusal } {
  return callCoreWasm('agent_research_step', { start: { ...start, utf16: true, nowMs: Date.now() } });
}

export interface ResearchHost {
  env: OptionalStorageBindings & SearchBindings;
  askNode: AskNode;
  mcps: AgentMcps;
  llmConfig: ResolvedLlmConfig | null;
  llmFetchFn: typeof fetch | undefined;
  principal: string;
  userId: string;
  tracer: RequestTracer | null;
  persist: () => Promise<void>;
  emit: ((event: string, data: Json) => void) | undefined;
}

/** Runs a started research to its end. `record` follows the run, and whoever holds it sees its progress. */
export async function runResearch(started: StartedResearch, record: AgentRunRecord, host: ResearchHost): Promise<void> {
  let { state, action } = started;
  const tracer = () => getActiveRequestTracer() ?? host.tracer;

  const publish = async () => {
    for (const n of action.notices ?? []) host.emit?.(n.event, n.data);
    await Promise.all((action.close ?? []).map((c) => perform(c, host).catch(() => undefined)));
  };
  const step = async (event: Json) => {
    // A run that was cancelled meanwhile must not be stored as running again.
    const cancelled = isAgentRunStopped(record);
    ({ state, action } = callCoreWasm<StartedResearch>('agent_research_step', { state, event: { ...event, cancelled, nowMs: Date.now() } }));
    Object.assign(record, state.record);
    await publish();
    if (!action.calls?.length) await host.persist();
  };
  // What the calls of a failed round did answer: one of them may have opened a browser session.
  let unread: ResearchReply[] = [];
  const turn = async (): Promise<Json> => {
    const startedAt = Date.now();
    if (action.llm) return { startedAt, llm: await askModel(action.llm, record, host, tracer()) };
    const settled = await Promise.allSettled((action.calls ?? []).map((c) => answer(c, record, host, tracer())));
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
    span?.setStatus(false, sanitizeErrorMessageForSpan(err, 'unhandled_agent_exception'));
    span?.end();
    // The run closes its browser session and keeps what it has.
    await step({ error: err instanceof Error ? err.message : String(err), replies: unread });
  }
}

function askModel(
  turn: NonNullable<ResearchAction['llm']>,
  record: AgentRunRecord,
  host: ResearchHost,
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
async function answer(call: ResearchCall, record: AgentRunRecord, host: ResearchHost, tracer: RequestTracer | null): Promise<ResearchReply> {
  const startedAt = Date.now();
  const run = async (span?: ActiveSpanHandle): Promise<ResearchReply> => {
    const reply = await perform(call, host);
    const adapter = adaptersOf(reply);
    if (adapter) tracer?.setAttribute('edgefetch.adapter_id', adapter);
    span?.setAttributes({
      'http.response.status_code': reply.status,
      'edgefetch.adapter_id': adapter,
      'url.full': typeof call.payload.url === 'string' ? sanitizeUrlForSpan(call.payload.url) : undefined,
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
function adaptersOf({ body }: ResearchReply): string | undefined {
  if (typeof body?.extractorId === 'string') return body.extractorId;
  if (!Array.isArray(body?.jobs)) return undefined;
  const sources = body.jobs.map((j: { source?: unknown }) => j.source).filter((s) => typeof s === 'string' && s !== '');
  return [...new Set(sources)].join(',') || undefined;
}

/** Performs one request of the run. */
async function perform(call: ResearchCall, host: ResearchHost): Promise<ResearchReply> {
  const { op, payload } = call;
  const { env, userId } = host;
  const source = `agent:${host.principal}:${op}`;
  switch (op) {
    case 'search':
      return executeSearchCall({
        payload: payload as unknown as SearchRequestPayload,
        env,
        askNode: host.askNode,
        source,
        userId,
        ...(host.tracer ? { tracer: host.tracer } : {}),
      });
    case 'search_collection':
      return searchCollection(payload, host);
    case 'read_artifact':
    case 'search_artifact':
      return readStored(call, host);
    case 'query_mcp':
      return { status: 200, mcp: await host.mcps.query(payload) };
    case 'scrape': {
      const mcp = await host.mcps.scrape(String(payload.url), call.query);
      if (mcp) return { status: 200, mcp };
    }
  }
  const reply = await host.askNode({
    path: `/v1/${op}` as NodeCall['path'],
    payload,
    userId,
    principal: host.principal,
    source,
    keepNothing: Boolean(call.keepNothing),
  });
  const { body } = reply;
  // The model reads a long page on from its stored copy.
  if (op === 'scrape' && reply.status === 200 && !call.keepNothing && !body.markdownArtifactId && !body.artifactId) {
    const markdown = typeof body.markdown === 'string' ? body.markdown : '';
    if (markdown && env.ARTIFACTS) {
      body.markdownArtifactId = await storeMarkdown({ bucket: env.ARTIFACTS, userId, privateOnly: false, markdown }).catch(() => undefined);
    }
  }
  return { status: reply.status, via: reply.via, body };
}

async function searchCollection(payload: Json, { env, userId, tracer }: ResearchHost): Promise<ResearchReply> {
  const found = resolveUserCollectionId(String(payload.collectionId), userId, payload.visibility === 'private' ? 'private' : 'public');
  if (!found.ok) return { status: found.status, body: { ok: false, error: found.error, message: found.message } };
  const hits = await new D1FtsSearchIndex(env.SEARCH!).searchCollection({
    collectionId: found.scopedId,
    query: String(payload.query),
    limit: Number(payload.limit),
    ...(tracer ? { tracer } : {}),
  });
  return { status: 200, body: { hits } };
}

async function readStored({ op, payload }: ResearchCall, { env, userId }: ResearchHost): Promise<ResearchReply> {
  const lookup: Omit<Parameters<typeof searchArtifact>[0], 'args'> = {
    bucket: env.ARTIFACTS!,
    ...(env.META ? { metaDb: env.META } : {}),
    blobSha256: String(payload.artifactId),
    ...(payload.format === 'raw' || payload.format === 'markdown' ? { format: payload.format } : {}),
    userId,
    ...(payload.visibility === 'private' ? { visibility: 'private' as const } : {}),
  };
  if (op === 'search_artifact') {
    const found = await searchArtifact({ ...lookup, args: payload, forAgent: true });
    return found.ok ? { status: 200, body: found.result } : { status: found.status, body: { ...found } };
  }
  const read = await readArtifactPage({ ...lookup, offset: Number(payload.offset), limit: Number(payload.limit) });
  return read.ok ? { status: 200, body: { ...read.page } } : { status: read.status, body: { ...read } };
}
