import assert from 'node:assert/strict';
import test from 'node:test';
import { DEFAULT_LEASE_TTL_MS, takePlaces, type UserLimit } from '../src/caller-limits.ts';

function makeLimit(max: number): UserLimit {
  return { max, message: `limit ${max}`, running: new Map() };
}

test('caller-limits: acquires up to max, rejects over max, and double-release is idempotent', () => {
  const limit = makeLimit(2);
  const r1 = takePlaces(limit, 'u1', 1, 1000, DEFAULT_LEASE_TTL_MS);
  const r2 = takePlaces(limit, 'u1', 1, 1000, DEFAULT_LEASE_TTL_MS);
  assert.ok(r1 && r2);
  assert.equal(takePlaces(limit, 'u1', 1, 1000, DEFAULT_LEASE_TTL_MS), null);

  r1();
  r1(); // idempotent double release must not free r2's slot
  assert.equal(limit.running.get('u1')?.size, 1);

  const r3 = takePlaces(limit, 'u1', 1, 1001, DEFAULT_LEASE_TTL_MS);
  assert.ok(r3);
  assert.equal(takePlaces(limit, 'u1', 1, 1001, DEFAULT_LEASE_TTL_MS), null);

  r2();
  r3();
  assert.equal(limit.running.has('u1'), false);
});

test('caller-limits: leaked leases expire automatically after ttlMs', () => {
  const limit = makeLimit(2);
  // Simulate two aborted Worker requests whose finally blocks never executed.
  const leaked1 = takePlaces(limit, 'owner', 1, 10_000, 5_000);
  const leaked2 = takePlaces(limit, 'owner', 1, 12_000, 5_000);
  assert.ok(leaked1 && leaked2);
  assert.equal(takePlaces(limit, 'owner', 1, 14_999, 5_000), null);

  // At t=15_000 leaked1 has expired, freeing one slot while leaked2 remains active.
  const r3 = takePlaces(limit, 'owner', 1, 15_000, 5_000);
  assert.ok(r3);
  assert.equal(takePlaces(limit, 'owner', 1, 16_999, 5_000), null);

  // At t=17_000 leaked2 expires too.
  const r4 = takePlaces(limit, 'owner', 1, 17_000, 5_000);
  assert.ok(r4);
  r3();
  r4();
  assert.equal(limit.running.has('owner'), false);
});

test('caller-limits: multi-slot cost acquires, releases, and expires together', () => {
  const limit = makeLimit(4);
  const r = takePlaces(limit, 'u2', 3, 1_000, 2_000);
  assert.ok(r);
  assert.equal(takePlaces(limit, 'u2', 2, 1_500, 2_000), null);
  const r1 = takePlaces(limit, 'u2', 1, 1_500, 2_000);
  assert.ok(r1);

  r();
  assert.equal(limit.running.get('u2')?.size, 1);

  // Let r1 expire and reclaim all 4 slots.
  const rAll = takePlaces(limit, 'u2', 4, 3_500, 2_000);
  assert.ok(rAll);
  rAll();
  assert.equal(limit.running.has('u2'), false);
});
