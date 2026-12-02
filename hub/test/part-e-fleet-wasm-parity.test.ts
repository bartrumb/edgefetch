import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';

import { createMemorySiteStatsStore } from '../src/agent-hub';
import { callCoreWasm } from '../src/wasm-bridge';

interface GoldenVector {
  name: string;
  request: Record<string, unknown>;
  expected: Record<string, unknown>;
}

test('Part E.1a: WASM fleet_plan matches Go fleet.Plan byte-for-byte across all golden vectors', () => {
  const goldenPath = resolve('..', 'internal', 'fleet', 'testdata', 'fleet_plan_golden.json');
  const vectors = JSON.parse(readFileSync(goldenPath, 'utf8')) as GoldenVector[];
  assert.ok(vectors.length >= 5, `expected >= 5 golden vectors, got ${vectors.length}`);

  for (const vec of vectors) {
    const wasmOut = callCoreWasm<Record<string, unknown>>('fleet_plan', vec.request);
    assert.deepEqual(wasmOut, vec.expected, `WASM fleet_plan mismatch on vector "${vec.name}"`);
  }
});

test('Part E.1b: MemorySiteStatsStore folds monotonically and prunes ONLY when strictly above 512 entries', () => {
  const store = createMemorySiteStatsStore();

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

  // Adding 8 new sites (520 total > 512 cap) evicts strictly the 8 oldest entries (node-0001..node-0008).
  for (let i = 513; i <= 520; i++) {
    const siteId = `node-${String(i).padStart(4, '0')}`;
    store.setStats({ siteId, lastJobAt: 10_000 + i, jobsOk: i, jobsErr: 0 });
  }
  for (let i = 1; i <= 8; i++) {
    const evicted = `node-${String(i).padStart(4, '0')}`;
    assert.equal(store.getStats(evicted), null, `expected oldest entry ${evicted} evicted above 512 cap`);
  }
  assert.equal(store.getStats('node-0009')?.lastJobAt, 10_009);
  assert.equal(store.getStats('node-0520')?.lastJobAt, 10_520);
});
