// Pages of many megabytes, compressed data files and pages built to be slow. The time limits need the one-at-a-time pass.

import assert from 'node:assert/strict';
import test from 'node:test';

import { callCoreWasmRaw } from '../src/wasm-bridge';
import { PERF_SCALE } from './perf-budget';

test('shell and challenge checks stay linear on hostile pages', () => {
  const hostileStyles20k = '<style>'.repeat(20_000);
  const hostileStylesBounded = `</style>${'<style>'.repeat(2_000)}`;
  const meta = { requests: [{ url: 'https://example.com/' }], now: 1_000, deadlineAt: 61_000 };

  // Warm up WASM/WAF once outside measurement
  callCoreWasmRaw('node_reply_judge', meta, JSON.stringify([{ status: 429, outcome: 'rate_limited', bodyStart: '<style>'.repeat(1_000) }]));

  for (const [label, body] of [
    ['20k <style>', hostileStyles20k],
    ['bounded </style> + 2k <style>', hostileStylesBounded],
  ] as const) {
    const raw = JSON.stringify([{ status: 429, outcome: 'rate_limited', bodyStart: body }]);
    let bestWafMs = Infinity;
    for (let i = 0; i < 5; i++) {
      const tWaf0 = performance.now();
      const out = callCoreWasmRaw<{ results: Array<{ coolNodeMs?: number }> }>('node_reply_judge', meta, raw);
      const dtWaf = performance.now() - tWaf0;
      assert.ok((out.results[0]?.coolNodeMs ?? 0) > 0, `expected non-challenge plain 429 for ${label}`);
      if (dtWaf < bestWafMs) bestWafMs = dtWaf;
    }
    assert.ok(bestWafMs < 5 * PERF_SCALE, `node_reply_judge 429 (${label}) best-of-5 took ${bestWafMs.toFixed(2)}ms (>= 5ms)`);
  }
});
