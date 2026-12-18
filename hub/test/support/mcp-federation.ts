// Test support: not part of the Worker.
import { callCoreWasm, callCoreWasmRaw } from '../../src/wasm-bridge';

export const MAX_MCP_CONTENT_BLOCKS = 64;

export const MAX_MCP_BLOCK_TEXT_CHARS = 64 * 1024;

export const MAX_MCP_RPC_ERROR_DATA_BYTES = 4 * 1024;

export function neutralizeUntrustedMcpBoundaryTags(input: string): string {
  if (!input || !/untrusted_/i.test(input)) return input;
  return callCoreWasm<{ out: string }>('mcp_fed_neutralize_boundary_tags', { input }).out;
}

/**
 * Early-aborting O(maxBytes) JSON serializer + Go WASM size estimator with cycle detection.
 */
export function measureJsonSizeCapped(rawValue: unknown, maxBytes: number): number {
  let acc = 0;
  const seen = new WeakSet<object>();
  const chunks: string[] = [];

  const emit = (node: unknown): void => {
    if (acc > maxBytes) return;
    if (node === null || node === undefined) {
      acc += 4;
      chunks.push('null');
      return;
    }
    const t = typeof node;
    if (t === 'boolean') {
      const s = (node as boolean) ? 'true' : 'false';
      acc += s.length;
      chunks.push(s);
      return;
    }
    if (t === 'number') {
      const s = Number.isFinite(node as number) ? String(node) : 'null';
      acc += String(node).length;
      chunks.push(s);
      return;
    }
    if (t === 'bigint') {
      const s = String(node);
      acc += s.length;
      chunks.push(JSON.stringify({ '\u0000ef_bigint': s }));
      return;
    }
    if (t === 'string') {
      acc += (node as string).length + 2;
      if (acc > maxBytes) return;
      chunks.push(JSON.stringify(node));
      return;
    }
    if (t !== 'object') {
      acc += 4;
      chunks.push('null');
      return;
    }
    const obj = node as object;
    if (seen.has(obj)) {
      acc = maxBytes + 1;
      return;
    }
    seen.add(obj);
    try {
      if (Array.isArray(obj)) {
        acc += 2;
        chunks.push('[');
        for (let i = 0; i < obj.length; i++) {
          if (i > 0) {
            acc += 1;
            chunks.push(',');
          }
          emit(obj[i]);
          if (acc > maxBytes) return;
        }
        chunks.push(']');
        return;
      }
      acc += 2;
      chunks.push('{');
      let first = true;
      for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
        if (!first) {
          acc += 1;
          chunks.push(',');
        }
        first = false;
        acc += k.length + 3;
        if (acc > maxBytes) return;
        chunks.push(JSON.stringify(k), ':');
        emit(v);
        if (acc > maxBytes) return;
      }
      chunks.push('}');
    } finally {
      seen.delete(obj);
    }
  };

  emit(rawValue);
  if (acc > maxBytes) return acc;
  return callCoreWasmRaw<{ size: number }>('mcp_fed_measure_json_size', { maxBytes }, chunks.join('')).size;
}
