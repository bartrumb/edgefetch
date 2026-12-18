/**
 * Importing the hub must not call the Go engine: a Worker pays for that at every cold start.
 *
 * Only `wasm-bridge.ts` is imported statically, so that the test measures the hub's module-level code.
 */
import assert from 'node:assert/strict';
import test from 'node:test';
import { countWasmCallsForTests } from '../src/wasm-bridge.ts';

test('importing the hub, openapi and telemetry makes no Go engine call', async () => {
  countWasmCallsForTests(true);
  try {
    await import('../src/index.ts');
    await import('../src/openapi.ts');
    await import('../src/dev-telemetry.ts');
  } finally {
    const calls = countWasmCallsForTests(false);
    assert.deepEqual(Object.fromEntries(calls), {}, 'module load must not call the engine');
  }
});
