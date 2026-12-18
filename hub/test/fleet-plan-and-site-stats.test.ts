import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';

import { callCoreWasm } from '../src/wasm-bridge';
import { createMemorySiteStatsStore } from './support/stores.ts';

interface GoldenVector {
  name: string;
  request: Record<string, unknown>;
  expected: Record<string, unknown>;
}

test('the fleet plan in WASM is identical to Go for every golden vector', () => {
  const goldenPath = resolve('..', 'internal', 'fleet', 'testdata', 'fleet_plan_golden.json');
  const vectors = JSON.parse(readFileSync(goldenPath, 'utf8')) as GoldenVector[];
  assert.ok(vectors.length >= 5, `expected >= 5 golden vectors, got ${vectors.length}`);

  for (const vec of vectors) {
    const wasmOut = callCoreWasm<Record<string, unknown>>('fleet_plan', vec.request);
    assert.deepEqual(wasmOut, vec.expected, `WASM fleet_plan mismatch on vector "${vec.name}"`);
  }
});

test('site statistics only grow, and are pruned above 512 entries', () => {
  let now = 1_700_000_000_000;
  const store = createMemorySiteStatsStore(() => ++now);

  // Populate exactly 512 entries — zero entries may be evicted at or below the cap.
  for (let i = 1; i <= 512; i++) {
    const siteId = `node-${String(i).padStart(4, '0')}`;
    store.setStats({ siteId, lastJobAt: 10_000 + i, jobsOk: i, jobsErr: 1 });
  }
  assert.equal(store.getStats('node-0001')?.lastJobAt, 10_001, 'must keep oldest entry at 512 cap');
  assert.equal(store.getStats('node-0512')?.lastJobAt, 10_512);

  // Out-of-order stale write on an existing entry must never move counters backwards or evict node-0001.
  store.setStats({ siteId: 'node-0256', lastJobAt: 500, jobsOk: 2, jobsErr: 0 });
  assert.deepEqual(store.getStats('node-0256'), {
    siteId: 'node-0256',
    lastJobAt: 10_256,
    jobsOk: 256,
    jobsErr: 1,
  });
  assert.equal(store.getStats('node-0001')?.lastJobAt, 10_001, 'updating existing entry at 512 must not evict oldest');

  // The store prunes on every 64th write, down to the 512 entries written last: 513 writes so far, 63 more.
  for (let i = 513; i <= 575; i++) {
    const siteId = `node-${String(i).padStart(4, '0')}`;
    store.setStats({ siteId, lastJobAt: 10_000 + i, jobsOk: i, jobsErr: 0 });
  }
  for (let i = 1; i <= 63; i++) {
    const evicted = `node-${String(i).padStart(4, '0')}`;
    assert.equal(store.getStats(evicted), null, `expected oldest entry ${evicted} evicted above 512 cap`);
  }
  assert.equal(store.getStats('node-0064')?.lastJobAt, 10_064);
  assert.equal(store.getStats('node-0575')?.lastJobAt, 10_575);
});
