// Test support: not part of the Worker.
import { callCoreWasm } from '../../src/wasm-bridge';

export function redactLlmUrlForLog(rawUrl: string): string {
  if (!rawUrl || rawUrl.startsWith('workers-ai://')) return rawUrl;
  return callCoreWasm<{ out: string }>('llm_redact_url', { url: rawUrl }).out;
}
