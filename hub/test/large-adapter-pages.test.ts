// Pages of many megabytes, compressed data files and pages built to be slow. The time limits need the one-at-a-time pass.

import assert from 'node:assert/strict';
import test from 'node:test';

import { classifyWafAndChallenge } from '../src/waf';
import { PERF_SCALE } from './perf-budget';

test('shell and challenge checks stay linear on hostile pages', () => {
  const hostileStyles20k = '<style>'.repeat(20_000);
  const hostileStylesBounded = `</style>${'<style>'.repeat(2_000)}`;

  // Warm up WASM/WAF once outside measurement
  assert.equal(classifyWafAndChallenge({ status: 406, rawBody: '<style>'.repeat(1_000) }), null);

  for (const [label, body] of [
    ['20k <style>', hostileStyles20k],
    ['bounded </style> + 2k <style>', hostileStylesBounded],
  ] as const) {
    let bestWafMs = Infinity;
    for (let i = 0; i < 5; i++) {
      const tWaf0 = performance.now();
      const wafOut = classifyWafAndChallenge({ status: 406, rawBody: body });
      const dtWaf = performance.now() - tWaf0;
      assert.equal(wafOut, null, `expected null for ${label}`);
      if (dtWaf < bestWafMs) bestWafMs = dtWaf;
    }
    assert.ok(bestWafMs < 5 * PERF_SCALE, `classifyWafAndChallenge 406 (${label}) best-of-5 took ${bestWafMs.toFixed(2)}ms (>= 5ms)`);
  }
});
