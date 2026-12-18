// Test support: not part of the Worker.
import { FRAMEWORK_DETECT_WINDOW_CHARS } from '../../src/framework-detect.ts';
import { callCoreWasm } from '../../src/wasm-bridge';

export function scanGeneratorMetaTagsLinear(html: string, maxChars = FRAMEWORK_DETECT_WINDOW_CHARS): string[] {
  const s = String(html ?? '');
  if (!s) return [];
  const cap = Math.max(0, maxChars);
  return (
    callCoreWasm<{ generators: string[] | null }>('scan_generator_metas', {
      html: s.length > cap ? s.slice(0, cap) : s,
      maxChars,
    }).generators ?? []
  );
}
