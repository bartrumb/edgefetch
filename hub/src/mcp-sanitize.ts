/**
 * Cleans what remote MCP servers send before a person or a model sees it: secrets, hidden instructions, unsafe links and
 * oversized data. The rules are in Go (`internal/mcpfed`).
 */
import type { CachedMcpToolSchema, VaultSecretPayload } from './mcp-vault';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const MAX_TEXT_CHARS = 4 * 1024 * 1024;
/** Nothing larger is worth parsing. Go applies the limit of each origin, 16 KiB for most. */
const MAX_TOOL_LIST_CHARS = 128 * 1024;

const STRUCTURED_LIMITS = {
  maxDepth: 12,
  maxEntriesPerContainer: 256,
  maxNodeBudget: 2_048,
  maxStringChars: 16 * 1024,
};

/** What a request to a connected server answers. */
export interface QueryMcpCallOutput {
  status: number;
  body: Record<string, unknown>;
}

export function formatFenceSafeUntrustedMcpEnvelope(params: {
  tag?: 'untrusted_mcp_output' | 'untrusted_mcp_tool_output';
  attributes?: Record<string, string | undefined>;
  content: string;
  maxChars?: number;
}): string {
  return callCoreWasm<{ out: string }>('mcp_fed_format_envelope', {
    tag: params.tag ?? 'untrusted_mcp_output',
    attributes: params.attributes ?? {},
    content: params.content ?? '',
    maxChars: typeof params.maxChars === 'number' && params.maxChars > 0 ? params.maxChars : 0,
  }).out;
}

export function sanitizeMcpMarkdownOutput(rawMarkdown: string, baseUrl?: string, maxChars = MAX_TEXT_CHARS): string {
  if (!rawMarkdown) return '';
  return callCoreWasmRaw<{ out: string }>('mcp_fed_sanitize_markdown', { baseUrl: baseUrl ?? '', maxChars }, rawMarkdown).out;
}

export interface SanitizedTextResult {
  text: string;
  detected: boolean;
  scrubbed: boolean;
  triggers: string[];
}

export function sanitizeRemoteMcpText(raw: string, maxChars = MAX_TEXT_CHARS): SanitizedTextResult {
  if (!raw) return { text: '', detected: false, scrubbed: false, triggers: [] };
  return callCoreWasmRaw<SanitizedTextResult>('mcp_fed_sanitize_remote_text', { maxChars }, raw);
}

export interface SanitizedConnectorTextResult extends SanitizedTextResult {
  sanitized: boolean;
  fullySanitized: boolean;
  truncated: boolean;
}

export interface SanitizedConnectorStructuredResult extends Omit<SanitizedConnectorTextResult, 'text'> {
  value: unknown;
}

/** Cleans one text. `extraSecrets` are removed as well as the credentials in `redactSecret`. */
export function sanitizeConnectorText(
  raw: string,
  maxChars = STRUCTURED_LIMITS.maxStringChars,
  baseUrl?: string,
  redactSecret?: VaultSecretPayload | null,
  extraSecrets: readonly string[] = [],
): SanitizedConnectorTextResult {
  const nothing = { text: '', detected: false, scrubbed: false, triggers: [] };
  if (typeof raw !== 'string') return { ...nothing, sanitized: false, fullySanitized: false, truncated: false };
  if (!raw) return { ...nothing, sanitized: true, fullySanitized: true, truncated: false };
  if (!Number.isFinite(maxChars) || maxChars <= 0) return { ...nothing, sanitized: false, fullySanitized: false, truncated: true };
  try {
    return callCoreWasmRaw<SanitizedConnectorTextResult>(
      'mcp_fed_sanitize_connector_text',
      {
        maxChars: Math.floor(maxChars),
        baseUrl: baseUrl ?? '',
        applyRedact: redactSecret !== undefined || extraSecrets.length > 0,
        redactSecret: redactSecret ?? null,
        extraSecrets,
      },
      raw,
    );
  } catch {
    return {
      ...nothing,
      text: '[sanitization_failed]',
      sanitized: false,
      fullySanitized: false,
      truncated: true,
      scrubbed: true,
    };
  }
}

/** Cleans a JSON value. */
export function sanitizeConnectorStructuredValue(
  value: unknown,
  opts: { baseUrl?: string; redactSecret?: VaultSecretPayload | null } = {},
): SanitizedConnectorStructuredResult {
  return callCoreWasmRaw<SanitizedConnectorStructuredResult>(
    'mcp_fed_sanitize_structured',
    {
      ...STRUCTURED_LIMITS,
      baseUrl: opts.baseUrl ?? '',
      applyRedact: opts.redactSecret !== undefined,
      redactSecret: opts.redactSecret ?? null,
    },
    JSON.stringify(value) ?? 'null',
  );
}

export interface SanitizedToolList {
  tools: CachedMcpToolSchema[];
  promptInjectionScrubbed: boolean;
  oversizedRejected?: boolean;
}

/** Rebuilds a tools/list answer from the parts that are safe. Known first-party origins may send larger lists. */
export function sanitizeRemoteMcpToolDefs(rawTools: unknown, origin = ''): SanitizedToolList {
  if (!Array.isArray(rawTools)) return { tools: [], promptInjectionScrubbed: false };
  const json = JSON.stringify(rawTools);
  if (json.length > MAX_TOOL_LIST_CHARS) return { tools: [], promptInjectionScrubbed: false, oversizedRejected: true };
  return callCoreWasmRaw<SanitizedToolList>('mcp_fed_sanitize_tool_defs', { origin }, json);
}

/** The tool call that a reply belongs to. */
export interface ToolCallContext {
  serverSlug: string;
  serverName: string;
  remoteOrigin: string;
  toolName: string;
  /** Relative links in the answer start here. */
  sanitizeBaseUrl: string;
  tokenRefreshed: boolean;
  extraSecrets: readonly string[];
}

export const callReplyMeta = (call: ToolCallContext, secret: VaultSecretPayload | null, selfHost: string | undefined) => ({
  ...call,
  selfHost: selfHost ?? '',
  activeSecret: secret,
});

export function sanitizeCallReply(
  rpc: Record<string, unknown>,
  call: ToolCallContext,
  secret: VaultSecretPayload | null,
  selfHost: string | undefined,
): QueryMcpCallOutput {
  return callCoreWasmRaw<QueryMcpCallOutput>(
    'mcp_fed_sanitize_call_result',
    callReplyMeta(call, secret, selfHost),
    JSON.stringify(rpc),
  );
}

export function extractMarkdownFromQueryMcpBody(body: Record<string, unknown>): string {
  return callCoreWasm<{ markdown: string }>('mcp_fed_extract_markdown', { body }).markdown;
}
