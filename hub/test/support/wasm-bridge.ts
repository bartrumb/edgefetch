// Test support: not part of the Worker.
import { cachedReactor, reactorGeneration } from '../../src/wasm-bridge.ts';

export function isWasmReactorGenerationCurrent(generation: number): boolean {
  return cachedReactor !== null && generation > 0 && reactorGeneration === generation;
}
