// Pages of many megabytes, compressed data files and pages built to be slow. The time limits need the one-at-a-time pass.

import assert from 'node:assert/strict';
import test from 'node:test';

import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';
import { callCoreWasmRaw } from '../src/wasm-bridge';
import { PERF_SCALE } from './perf-budget';

test('MusicBrainz is asked one request at a time, a second apart, under its own name', () => {
  const mbPol = resolveAdapterPolicyForUrl('https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json');
  assert.equal(mbPol.adapterId, 'musicbrainz-coverart');
  assert.equal(mbPol.userAgentProfile, 'musicbrainz');
  assert.equal(mbPol.maxConcurrent, 1);
  assert.ok((mbPol.minIntervalMs ?? 0) >= 1000);
  assert.equal(resolveUserAgentProfile('musicbrainz'), 'EdgeFetch (bot@edgefetch.dev; musicbrainz-client)');
});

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
