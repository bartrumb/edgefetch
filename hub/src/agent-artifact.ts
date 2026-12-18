/**
 * Artifact questions: `/v1/agent` with `artifactId`. The run is the Go state machine `agentloop.ArtifactQA`, stepped
 * through WASM (`agent_artifact_step`): it picks every artifact access and LLM turn, holds the caps and checks the
 * quotes. This file only performs those actions, always on the one artifact and with the caller's own rights.
 */

import { type AgentRunRecord, type AgentTraceSpan, isAgentRunStopped } from './agent-store';
import { completeLlmTurn, type LlmMessage, type LlmToolDefinition, redactLlmConfigForLog, type ResolvedLlmConfig } from './llm';
import type { RequestTracer } from './otel';
import { readArtifactPage, searchArtifact } from './artifact-read';
import { callCoreWasm } from './wasm-bridge';

interface ArtifactCall {
  offset: number;
  limit?: number;
  search?: Record<string, unknown>;
}

interface ArtifactAction {
  calls?: ArtifactCall[];
  llm?: { messages: LlmMessage[]; tools: LlmToolDefinition[]; maxTokens: number };
  result?: Partial<AgentRunRecord>;
  error?: { status: number; error: string; message: string };
  refused?: Array<{ tool: string; error: string }>;
}

type RunProgress = Pick<
  AgentRunRecord,
  'artifactId' | 'effort' | 'maxSteps' | 'maxPages' | 'stepsUsed' | 'pagesRead' | 'artifactChars' | 'outputTokens'
>;

type ArtifactLookup = Omit<Parameters<typeof searchArtifact>[0], 'args'>;

export interface ArtifactQuestion {
  state: RunProgress;
  action: ArtifactAction;
  lookup: ArtifactLookup;
}

const step = (payload: Record<string, unknown>) =>
  callCoreWasm<{ state: RunProgress; action: ArtifactAction }>('agent_artifact_step', payload);

/** One at a time: each access may hold a few blocks of a set in memory. */
async function* access(lookup: ArtifactLookup, calls: ArtifactCall[] = []) {
  for (const call of calls) {
    const startedAt = Date.now();
    const reply = call.search
      ? await searchArtifact({ ...lookup, args: call.search, forAgent: true })
      : await readArtifactPage({ ...lookup, offset: call.offset, limit: call.limit });
    yield { call, reply, startedAt };
  }
}

const AGENT_RUN_TTL_MS = 24 * 60 * 60_000;

const progressOf = (s: RunProgress): RunProgress => ({
  artifactId: s.artifactId,
  effort: s.effort,
  maxSteps: s.maxSteps,
  maxPages: s.maxPages,
  stepsUsed: s.stepsUsed,
  pagesRead: s.pagesRead,
  artifactChars: s.artifactChars,
  outputTokens: s.outputTokens,
});

/** Checks the request and the caller's access to the artifact. Nothing is spent or stored when it refuses. */
export async function startArtifactQuestion(params: {
  payload: Record<string, unknown>;
  hasLlm: boolean;
  env: { ARTIFACTS?: R2Bucket; META?: D1Database };
  userId?: string;
}): Promise<ArtifactQuestion | { error: NonNullable<ArtifactAction['error']> }> {
  const { payload, env } = params;
  const num = (k: string) => (typeof payload[k] === 'number' && Number.isFinite(payload[k]) ? { [k]: payload[k] } : {});
  const { state, action } = step({
    start: {
      artifactId: typeof payload.artifactId === 'string' ? payload.artifactId : '',
      question: payload.prompt,
      effort: typeof payload.effort === 'string' ? payload.effort : '',
      ...num('maxSteps'),
      ...num('maxPages'),
      ...num('maxCredits'),
      ...(payload.schema && typeof payload.schema === 'object' && !Array.isArray(payload.schema) ? { schema: payload.schema } : {}),
      zeroDataRetention: Boolean(payload.zeroDataRetention),
      hasLlm: params.hasLlm,
      utf16: true,
      request: payload,
    },
  });
  if (action.error) return { error: action.error };
  if (!env.ARTIFACTS) {
    return { error: { status: 503, error: 'artifacts_not_configured', message: 'Artifact storage is not configured on this hub.' } };
  }
  const lookup: ArtifactLookup = {
    bucket: env.ARTIFACTS,
    ...(env.META ? { metaDb: env.META } : {}),
    blobSha256: state.artifactId!,
    ...(params.userId ? { userId: params.userId } : {}),
    ...(payload.visibility === 'private' || payload.visibility === 'public' ? { visibility: payload.visibility } : {}),
  };
  const replies: unknown[] = [];
  for await (const { reply } of access(lookup, action.calls)) replies.push(reply);
  const first = step({ state, event: { replies } });
  return first.action.error ? { error: first.action.error } : { ...first, lookup };
}

export function artifactRunRecord(p: {
  id: string;
  userId: string;
  payload: Record<string, unknown>;
  isPrivate: boolean;
  question: ArtifactQuestion;
  llmConfig: ResolvedLlmConfig;
}): AgentRunRecord {
  const now = Date.now();
  return {
    ...progressOf(p.question.state),
    id: p.id,
    userId: p.userId,
    threadId: p.id,
    status: 'processing',
    prompt: String(p.payload.prompt).trim(),
    urls: [],
    strictConstrainToURLs: false,
    zeroDataRetention: Boolean(p.payload.zeroDataRetention),
    ...(p.isPrivate ? { visibility: 'private' as const } : {}),
    llmUsed: true,
    llmInfo: redactLlmConfigForLog(p.llmConfig),
    routedAdapters: [],
    sources: [{ url: `artifact://${p.question.state.artifactId}` }],
    createdAt: now,
    updatedAt: now,
    expiresAt: now + AGENT_RUN_TTL_MS,
    trace: [],
  };
}

interface ArtifactRun {
  question: ArtifactQuestion;
  record: AgentRunRecord;
  llmConfig: ResolvedLlmConfig;
  llmFetchFn?: typeof fetch;
  tracer?: RequestTracer;
  emit?: (event: string, data: Record<string, unknown>) => void;
  persist: () => Promise<unknown>;
}

/** Runs the question to its end, writes the outcome to `record` and stores it. */
export async function runArtifactQuestion(params: ArtifactRun): Promise<void> {
  const { record } = params;
  try {
    Object.assign(record, await answerQuestion(params));
  } catch (err) {
    Object.assign(record, { status: 'failed', stopReason: 'failed', error: err instanceof Error ? err.message : String(err) });
  }
  record.finishedAt = record.updatedAt = Date.now();
  await params.persist();
}

async function answerQuestion(params: ArtifactRun): Promise<Partial<AgentRunRecord>> {
  const { record, llmConfig, emit } = params;
  const pushSpan = (span: Omit<AgentTraceSpan, 'sequence' | 'spanId'>) => {
    const sequence = record.trace.length + 1;
    const full: AgentTraceSpan = { sequence, spanId: `sp_${sequence}`, ...span };
    record.trace.push(full);
    emit?.('agent.trace', { ...full });
  };
  const { id, threadId, effort, maxSteps, maxPages, llmUsed } = record;
  emit?.('agent.started', { id, threadId, effort, maxSteps, maxPages, routedAdapters: [], llmUsed });
  const { lookup } = params.question;
  let { state, action } = params.question;
  while (!action.result) {
    if (isAgentRunStopped(record)) return { status: 'cancelled', stopReason: 'cancelled' };
    const startedAt = Date.now();
    for (const r of action.refused ?? []) {
      pushSpan({ kind: 'tool_call', name: r.tool, status: 'error', startedAt, durationMs: 0, outputPreview: { error: r.error } });
    }
    let event: Record<string, unknown>;
    if (action.llm) {
      const llm = await completeLlmTurn({
        config: llmConfig,
        ...action.llm,
        temperature: 0.1,
        ...(params.llmFetchFn ? { fetchFn: params.llmFetchFn } : {}),
        ...(params.tracer ? { tracer: params.tracer } : {}),
        traceAttributes: { 'agent.id': record.id, 'agent.step': state.stepsUsed },
      });
      pushSpan({
        kind: 'llm_turn',
        name: `${llmConfig.provider}:${llmConfig.model}`,
        status: llm.ok ? 'ok' : 'error',
        startedAt,
        durationMs: Date.now() - startedAt,
        input: { step: state.stepsUsed },
        outputPreview: { toolCalls: llm.toolCalls.length, hasText: Boolean(llm.content), usage: llm.usage, error: llm.error },
      });
      event = { llm };
    } else {
      const replies: unknown[] = [];
      for await (const { call, reply: r, startedAt: t0 } of access(lookup, action.calls)) {
        replies.push(r);
        pushSpan({
          kind: 'tool_call',
          name: call.search ? 'search_artifact' : 'read_artifact',
          status: r.ok ? 'ok' : 'error',
          startedAt: t0,
          durationMs: Date.now() - t0,
          input: { ...call },
          outputPreview: !r.ok
            ? { status: r.status, error: r.error }
            : 'page' in r
              ? { offset: r.page.offset, chars: r.page.content.length }
              : { totalMatches: r.result.totalMatches },
        });
      }
      event = { replies };
    }
    ({ state, action } = step({ state, event }));
    Object.assign(record, progressOf(state));
    await params.persist();
  }
  return action.result;
}
