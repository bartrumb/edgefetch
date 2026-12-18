// Test support: not part of the Worker.
import { cachedReactor, reactorGeneration } from '../../src/wasm-bridge.ts';

export const WASM_STARTUP_WARN_BYTES = Math.round(14 * 1024 * 1024);

 // 14,680,064 B (14.00 MiB)
export const WASM_STARTUP_HARD_LIMIT_BYTES = 16 * 1024 * 1024;

 // 16,777,216 B (16.00 MiB)

export interface WasmStartupMemoryCheck {
  status: 'ok' | 'warn' | 'fail';
  initialMemoryBytes: number;
  mib: string;
  headroomKiB: string;
  message: string;
  githubActionsAnnotation: string | null;
}

export function evaluateWasmStartupMemoryBudget(initialMemoryBytes: number): WasmStartupMemoryCheck {
  const mib = (initialMemoryBytes / (1024 * 1024)).toFixed(2);
  const headroomKiB = ((WASM_STARTUP_HARD_LIMIT_BYTES - initialMemoryBytes) / 1024).toFixed(1);
  if (initialMemoryBytes > WASM_STARTUP_HARD_LIMIT_BYTES) {
    const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 16.00 MiB (${WASM_STARTUP_HARD_LIMIT_BYTES} B) hard startup budget.`;
    return {
      status: 'fail',
      initialMemoryBytes,
      mib,
      headroomKiB,
      message: msg,
      githubActionsAnnotation: `::error title=WASM Startup Memory Budget Exceeded::${msg}`,
    };
  }
  if (initialMemoryBytes > WASM_STARTUP_WARN_BYTES) {
    const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 14.00 MiB (${WASM_STARTUP_WARN_BYTES} B) warning threshold (only ${headroomKiB} KiB headroom below 16.00 MiB ceiling).`;
    return {
      status: 'warn',
      initialMemoryBytes,
      mib,
      headroomKiB,
      message: msg,
      githubActionsAnnotation: `::warning title=WASM Startup Memory Headroom Low::${msg}`,
    };
  }
  const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), ${headroomKiB} KiB headroom below 16.00 MiB ceiling (warn > 14.00 MiB).`;
  return {
    status: 'ok',
    initialMemoryBytes,
    mib,
    headroomKiB,
    message: msg,
    githubActionsAnnotation: null,
  };
}

export function isWasmReactorGenerationCurrent(generation: number): boolean {
  return cachedReactor !== null && generation > 0 && reactorGeneration === generation;
}
