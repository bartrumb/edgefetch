/** Test-only wrappers for direct Markdown sanitizer WASM ops superseded in production by `clean_stored_markdown`. */
import { type Checkpoint, fitOneCall } from '../../src/markdown-checks.ts';
import { callCoreWasmRaw, callCoreWasmRawString } from '../../src/wasm-bridge.ts';

export function stripInvisible(text: string): string {
  return text && callCoreWasmRawString('strip_invisible', null, fitOneCall(text));
}

export function cleanDocument(markdown: string): string {
  return markdown && callCoreWasmRawString('full_artifact_markdown', null, fitOneCall(markdown));
}

export function checkpointsOf(markdown: string, stepChars = 16_384): Checkpoint[] {
  return callCoreWasmRaw<{ checkpoints: Checkpoint[] | null }>('slice_checkpoints', { stepChars }, markdown).checkpoints ?? [];
}
