/**
 * Calls a language model over `fetch` or the Workers AI binding. Go (`internal/agentloop`) chooses the model and its key,
 * checks the address, writes the request, reads the answer and knows the questions.
 */

import { readTextCapped } from './bytes';
import { errorText, getActiveRequestTracer, type ActiveSpanHandle, type RequestTracer, type TraceContext } from './otel';
import type { SpanAttributes } from './otlp-export';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const MAX_LLM_RESPONSE_BYTES = 4 * 1024 * 1024; // 4 MiB ceiling on LLM API JSON responses

export type LlmProvider =
  | 'openai'
  | 'ollama'
  | 'lmstudio'
  | 'vllm'
  | 'openrouter'
  | 'anthropic'
  | 'gemini'
  | 'workers-ai';

export interface LlmEnvBindings {
  EDGEFETCH_LLM_PROVIDER?: string;
  EDGEFETCH_LLM_BASE_URL?: string;
  EDGEFETCH_LLM_API_KEY?: string;
  EDGEFETCH_LLM_MODEL?: string;
  EDGEFETCH_ALLOW_LOCAL_LLM_OVERRIDE?: string;
  OLLAMA_HOST?: string;
  OPENAI_API_KEY?: string;
  OPENROUTER_API_KEY?: string;
  ANTHROPIC_API_KEY?: string;
  GEMINI_API_KEY?: string;
  SAFE_FETCH?: typeof fetch;
  SAFE_PUBLIC_FETCH?: typeof fetch;
  AI?: {
    run: (model: string, inputs: Record<string, unknown>) => Promise<unknown>;
    /** Cloudflare Web Search API on the Workers AI binding (used by `web-search.ts`). */
    websearch?: (opts: Record<string, unknown>) => Promise<Response>;
  };
}

export interface ResolvedLlmConfig {
  provider: LlmProvider;
  baseUrl: string;
  apiKey?: string;
  model: string;
  isOfflineLocal: boolean;
  safeFetch?: typeof fetch;
  workersAi?: LlmEnvBindings['AI'];
}

export interface LlmToolDefinition {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
}

export interface LlmToolCall {
  id: string;
  name: string;
  arguments: Record<string, unknown>;
}

export type LlmMessage =
  | { role: 'system'; content: string }
  | { role: 'user'; content: string }
  | { role: 'assistant'; content: string; toolCalls?: LlmToolCall[] }
  | { role: 'tool'; toolCallId: string; name: string; content: string };

export interface LlmChatCompletionResult {
  ok: boolean;
  content: string;
  toolCalls: LlmToolCall[];
  usage?: {
    promptTokens?: number;
    completionTokens?: number;
    totalTokens?: number;
  };
  error?: string;
}

/** `agentloop.ResolvedLLMConfig` */
export interface LlmConfigFromGo {
  provider: LlmProvider;
  baseUrl: string;
  apiKey?: string;
  model: string;
  isOfflineLocal: boolean;
  useSafePublicFetch?: boolean;
}

/** `agentloop.LLMEnvConfig` */
export function llmEnvForGo(env: LlmEnvBindings): Record<string, unknown> {
  const {
    EDGEFETCH_LLM_PROVIDER, EDGEFETCH_LLM_BASE_URL, EDGEFETCH_LLM_API_KEY, EDGEFETCH_LLM_MODEL, EDGEFETCH_ALLOW_LOCAL_LLM_OVERRIDE,
    OLLAMA_HOST, OPENAI_API_KEY, OPENROUTER_API_KEY, ANTHROPIC_API_KEY, GEMINI_API_KEY, AI,
  } = env;
  return {
    EDGEFETCH_LLM_PROVIDER, EDGEFETCH_LLM_BASE_URL, EDGEFETCH_LLM_API_KEY, EDGEFETCH_LLM_MODEL, EDGEFETCH_ALLOW_LOCAL_LLM_OVERRIDE,
    OLLAMA_HOST, OPENAI_API_KEY, OPENROUTER_API_KEY, ANTHROPIC_API_KEY, GEMINI_API_KEY,
    hasWorkersAi: Boolean(AI),
  };
}

/** Adds the bindings that the calls to a model go through. */
export function bindLlmConfig(env: LlmEnvBindings, { useSafePublicFetch, ...config }: LlmConfigFromGo): ResolvedLlmConfig {
  const safeFetch = useSafePublicFetch ? (env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH) : env.SAFE_FETCH;
  return { ...config, ...(safeFetch ? { safeFetch } : {}), ...(env.AI ? { workersAi: env.AI } : {}) };
}

export function resolveLlmConfig(params: {
  env: LlmEnvBindings;
  requestLlm?: unknown;
  selfHost?: string;
}): { ok: true; config: ResolvedLlmConfig | null } | { ok: false; error: string; message: string } {
  const { env, requestLlm, selfHost } = params;
  const resolved = callCoreWasm<{ ok: true; config: LlmConfigFromGo | null } | { ok: false; error: string; message: string }>(
    'llm_resolve_config',
    { env: llmEnvForGo(env), requestLlm, selfHost },
  );
  if (!resolved.ok) return resolved;
  return { ok: true, config: resolved.config && bindLlmConfig(env, resolved.config) };
}

export async function completeLlmTurn(params: {
  config: ResolvedLlmConfig;
  messages: LlmMessage[];
  tools?: LlmToolDefinition[];
  jsonMode?: boolean;
  temperature?: number;
  maxTokens?: number;
  timeoutMs?: number;
  fetchFn?: typeof fetch;
  tracer?: RequestTracer | TraceContext;
  traceAttributes?: SpanAttributes;
}): Promise<LlmChatCompletionResult> {
  const { config, messages, tools = [], jsonMode = false } = params;
  const fetchFn = params.fetchFn ?? config.safeFetch ?? fetch;
  const allowedToolNames = tools.map((t) => t.name);
  const activeTracer = getActiveRequestTracer(params.tracer);

  const reqSpec = callCoreWasm<{
    kind: 'http' | 'workers-ai';
    endpoint: string;
    headers?: Record<string, string>;
    body?: string;
    timeoutMs: number;
    workersAiInput?: Record<string, unknown>;
  }>('llm_build_request', {
    config: {
      provider: config.provider,
      baseUrl: config.baseUrl,
      ...(config.apiKey ? { apiKey: config.apiKey } : {}),
      model: config.model,
      isOfflineLocal: Boolean(config.isOfflineLocal),
    },
    messages,
    tools,
    jsonMode,
    ...(params.temperature !== undefined ? { temperature: params.temperature } : {}),
    ...(params.maxTokens !== undefined ? { maxTokens: params.maxTokens } : {}),
    ...(params.timeoutMs !== undefined ? { timeoutMs: params.timeoutMs } : {}),
  });

  const runTurn = async (span?: ActiveSpanHandle): Promise<LlmChatCompletionResult> => {
    if (config.provider === 'workers-ai' && config.workersAi) {
      span?.setAttribute('url.full', 'workers-ai://binding');
      const timeoutMs = Number.isFinite(reqSpec.timeoutMs) && reqSpec.timeoutMs > 0 ? reqSpec.timeoutMs : 30_000;
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        const aiCall = Promise.resolve(config.workersAi.run(config.model, reqSpec.workersAiInput ?? {}));
        aiCall.catch(() => undefined);
        const rawOut = await Promise.race([
          aiCall,
          new Promise<never>((_, reject) => {
            timer = setTimeout(() => reject(new Error(`workers-ai request timed out after ${timeoutMs}ms`)), timeoutMs);
          }),
        ]);
        return callCoreWasm<LlmChatCompletionResult>('llm_parse_workers_ai', {
          rawOut: rawOut && typeof rawOut === 'object' && !Array.isArray(rawOut) ? rawOut : {},
          allowedToolNames,
        });
      } catch (err) {
        return { ok: false, content: '', toolCalls: [], error: err instanceof Error ? err.message : String(err) };
      } finally {
        clearTimeout(timer);
      }
    }

    span?.setAttribute('url.full', reqSpec.endpoint);
    span?.setAttribute('http.request.method', 'POST');
    try {
      const res = await fetchFn(reqSpec.endpoint, {
        method: 'POST',
        headers: reqSpec.headers ?? { 'content-type': 'application/json' },
        body: reqSpec.body ?? '{}',
        redirect: 'manual',
        signal: AbortSignal.timeout(reqSpec.timeoutMs),
      });
      span?.setAttribute('http.response.status_code', res.status);
      if (res.status >= 300 && res.status < 400) {
        await res.body?.cancel().catch(() => undefined);
        return callCoreWasmRaw<LlmChatCompletionResult>(
          'llm_parse_response',
          { provider: config.provider, status: res.status, allowedToolNames },
          '',
        );
      }
      const rawText = await readTextCapped(res, MAX_LLM_RESPONSE_BYTES);
      return callCoreWasmRaw<LlmChatCompletionResult>(
        'llm_parse_response',
        { provider: config.provider, status: res.status, allowedToolNames },
        rawText,
      );
    } catch (err) {
      return { ok: false, content: '', toolCalls: [], error: err instanceof Error ? err.message : String(err) };
    }
  };

  if (!activeTracer) {
    return runTurn();
  }
  return activeTracer.withSpan(
    'edgefetch.llm.turn',
    {
      kind: 3,
      attributes: {
        'gen_ai.system': config.provider,
        'gen_ai.request.model': config.model,
        'edgefetch.llm.is_offline_local': Boolean(config.isOfflineLocal),
        ...(params.traceAttributes ?? {}),
      },
    },
    async (span) => {
      const out = await runTurn(span);
      span.setAttribute('edgefetch.llm.tool_call_count', out.toolCalls.length);
      span.setAttribute('edgefetch.llm.has_text', Boolean(out.content));
      if (out.usage) {
        if (out.usage.promptTokens !== undefined) span.setAttribute('gen_ai.usage.input_tokens', out.usage.promptTokens);
        if (out.usage.completionTokens !== undefined) span.setAttribute('gen_ai.usage.output_tokens', out.usage.completionTokens);
        if (out.usage.totalTokens !== undefined) span.setAttribute('gen_ai.usage.total_tokens', out.usage.totalTokens);
      }
      if (!out.ok) {
        span.setStatus(false, errorText(out.error, 'llm_error'));
      }
      return out;
    },
  );
}

/** `agentloop.PageTurn` */
interface PageTurn {
  messages: LlmMessage[];
  jsonMode: boolean;
  maxTokens: number;
  temperature: number;
  timeoutMs: number;
}

interface PageTurnParams {
  markdown: string;
  title?: string;
  llmConfig: ResolvedLlmConfig | null;
  fetchFn?: typeof fetch;
  tracer?: RequestTracer | TraceContext;
}

/** Asks the model about a page that is already read. Null without a model, without text, or when the model failed. */
async function askAboutPage(params: PageTurnParams, request: Record<string, unknown>): Promise<string | null> {
  const { markdown, title, llmConfig, fetchFn, tracer } = params;
  if (!llmConfig) return null;
  // Go cuts the text to what the question may hold. This cut only keeps a huge page from being copied to the engine.
  const text = markdown.slice(0, 64_000);
  const { turn } = callCoreWasm<{ turn: PageTurn | null }>('llm_page_turn', { ...request, markdown: text, title: title ?? '' });
  if (!turn) return null;
  const res = await completeLlmTurn({ config: llmConfig, ...turn, ...(fetchFn ? { fetchFn } : {}), ...(tracer ? { tracer } : {}) });
  return res.ok ? res.content : null;
}

export async function summarizeMarkdownWithOptionalLlm(params: PageTurnParams): Promise<{ summary: string; viaLlm: boolean }> {
  const answer = await askAboutPage(params, { mode: 'summarize' });
  const summary = answer ? callCoreWasmRaw<{ summary: string }>('llm_page_answer', { mode: 'summarize' }, answer).summary : '';
  return { summary, viaLlm: summary !== '' };
}

export async function extractJsonWithOptionalLlm(
  params: PageTurnParams & {
    url: string;
    prompt?: string;
    schema?: Record<string, unknown>;
    /** What was found without a model. The model's fields go over it. */
    heuristicFallback: Record<string, unknown>;
  },
): Promise<{ data: Record<string, unknown>; viaLlm: boolean }> {
  const { url, prompt, schema, heuristicFallback: found } = params;
  const mode = 'extract_json';
  const answer = await askAboutPage(params, { mode, url, prompt: prompt ?? '', ...(schema ? { schema } : {}) });
  const fields = answer
    ? callCoreWasmRaw<{ fields: Record<string, unknown> | null }>('llm_page_answer', { mode, found }, answer).fields
    : null;
  return { data: fields ?? found, viaLlm: fields !== null };
}
