// Test support: not part of the Worker.
import { callCoreWasm } from '../../src/wasm-bridge';

export const MAX_MCP_CONTENT_BLOCKS = 64;

export const MAX_MCP_BLOCK_TEXT_CHARS = 64 * 1024;

export const MAX_MCP_RPC_ERROR_DATA_BYTES = 4 * 1024;

export function neutralizeUntrustedMcpBoundaryTags(input: string): string {
  if (!input || !/untrusted_/i.test(input)) return input;
  return callCoreWasm<{ out: string }>('mcp_fed_neutralize_boundary_tags', { input }).out;
}
