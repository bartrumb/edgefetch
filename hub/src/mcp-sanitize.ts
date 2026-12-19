/**
 * Cleans what remote MCP servers send before a person or a model sees it: secrets, hidden instructions, unsafe links and
 * oversized data. The rules are in Go (`internal/mcpfed`).
 */
import type { StoredMcpServerRow, VaultSecretPayload } from './mcp-vault';
import { callCoreWasmRaw } from './wasm-bridge';

/** What a request to a connected server answers. */
export interface QueryMcpCallOutput {
  status: number;
  body: Record<string, unknown>;
  /** The answer may be given again for a while. */
  mayKeep?: boolean;
}

/** Cleans one text of at most `maxChars`, and removes the credentials in `secret`. */
export function sanitizeConnectorText(raw: string, maxChars: number, baseUrl: string, secret: VaultSecretPayload | null): string {
  return callCoreWasmRaw<{ text: string }>(
    'mcp_fed_sanitize_connector_text',
    { maxChars, baseUrl, applyRedact: true, redactSecret: secret },
    raw,
  ).text;
}

/** Cleans a JSON value. */
export function sanitizeConnectorStructuredValue(value: unknown): { value: unknown; sanitized: boolean; fullySanitized: boolean } {
  return callCoreWasmRaw('mcp_fed_sanitize_structured', {}, JSON.stringify(value) ?? 'null');
}

/** The tool call that a reply belongs to. */
export interface ToolCallContext {
  row: StoredMcpServerRow;
  access: { callerId: string; selfHost: string };
  toolName: string;
  /** Relative links in the answer start here. */
  sanitizeBaseUrl: string;
  tokenRefreshed: boolean;
  extraSecrets: readonly string[];
}

/** A row without the parts that can be large or secret, for a call that needs only the server's identity. */
export const slimRow = (row: StoredMcpServerRow): StoredMcpServerRow => ({ ...row, cachedTools: [], encryptedCredentials: null });

export function sanitizeCallReply(
  rpc: Record<string, unknown>,
  call: ToolCallContext,
  secret: VaultSecretPayload | null,
): QueryMcpCallOutput {
  return callCoreWasmRaw<QueryMcpCallOutput>('mcp_fed_sanitize_call_result', { ...call, secret }, JSON.stringify(rpc));
}
