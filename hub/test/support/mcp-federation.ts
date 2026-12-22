// Test support: not part of the Worker.
import type { CachedMcpToolSchema } from '../../src/mcp-vault.ts';
import { callCoreWasm } from '../../src/wasm-bridge.ts';

export const MAX_MCP_CONTENT_BLOCKS = 64;

export const MAX_MCP_BLOCK_TEXT_CHARS = 64 * 1024;

export const MAX_MCP_RPC_ERROR_DATA_BYTES = 4 * 1024;

export function filterSafeCachedMcpTools(rawTools: unknown): CachedMcpToolSchema[] {
  if (!Array.isArray(rawTools) || rawTools.length === 0) return [];
  return callCoreWasm<{ tools: CachedMcpToolSchema[] }>('mcp_vault_filter_cached_tools', { tools: rawTools }).tools;
}
