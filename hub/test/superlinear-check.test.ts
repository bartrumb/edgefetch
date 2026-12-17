import assert from 'node:assert/strict';
import test from 'node:test';

import {
  SUPERLINEAR_BASE_SCALE,
  SUPERLINEAR_MAX_RATIO,
  checkSuperlinear,
} from '../scripts/superlinear-check.mjs';

// Deterministic time models (ms as a function of body length) so the check itself cannot flake.
const make = (scale: number) => 'x'.repeat(Math.round(100_000 * scale));
const linear = (overheadMs: number, msPer100k: number) => (body: string) => overheadMs + (body.length / 100_000) * msPer100k;
const quadratic = (msAt100k: number) => (body: string) => msAt100k * (body.length / 100_000) ** 2;
const softBudgetMs = 75;
const hardCeilingMs = 750;

test('superlinear check: under the soft budget nothing is re-measured', () => {
  let calls = 0;
  const res = checkSuperlinear({ dt: 60, softBudgetMs, hardCeilingMs, make, timeBody: () => (calls++, 1) });
  assert.deepEqual(res, { ok: true });
  assert.equal(calls, 0);
});

test('superlinear check: a linear payload slowed by a busy machine passes on the ratio', () => {
  // 67 ms idle; a busy machine slows every call ~1.9x to ~127 ms, over the 75 ms soft budget.
  const busy = 1.9;
  const timeBody = (body: string) => busy * linear(2, 65)(body);
  const res = checkSuperlinear({ dt: timeBody(make(1)), softBudgetMs, hardCeilingMs, make, timeBody });
  assert.equal(res.ok, true, JSON.stringify(res));
  assert.ok('ratio' in res && res.ratio !== undefined && res.ratio <= 1 / SUPERLINEAR_BASE_SCALE, JSON.stringify(res));
});

test('superlinear check: an O(n^2) regression fails even when the machine is idle', () => {
  const timeBody = quadratic(120);
  const res = checkSuperlinear({ dt: timeBody(make(1)), softBudgetMs, hardCeilingMs, make, timeBody });
  assert.equal(res.ok, false);
  assert.match((res as { reason: string }).reason, new RegExp(`ratio 16\\.0 > ${SUPERLINEAR_MAX_RATIO}`));
});

test('superlinear check: an O(n^2) regression mixed with linear work still fails', () => {
  const timeBody = (body: string) => linear(1, 20)(body) + quadratic(200)(body);
  const res = checkSuperlinear({ dt: timeBody(make(1)), softBudgetMs, hardCeilingMs, make, timeBody });
  assert.equal(res.ok, false, JSON.stringify(res));
});

test('superlinear check: a hang fails on the hard ceiling, and payloads without a generator keep the fixed budget', () => {
  const hang = checkSuperlinear({ dt: 5_000, softBudgetMs, hardCeilingMs, make, timeBody: linear(0, 1) });
  assert.equal(hang.ok, false);
  assert.match((hang as { reason: string }).reason, /hard ceiling/);

  const noMake = checkSuperlinear({ dt: 80, softBudgetMs, hardCeilingMs, make: undefined, timeBody: linear(0, 1) });
  assert.equal(noMake.ok, false);
  assert.match((noMake as { reason: string }).reason, /no size-scaled baseline/);
});

test('superlinear check: timer-resolution baselines are clamped so tiny inputs cannot inflate the ratio', () => {
  // 0.1 ms baseline vs 80 ms full would be 800x; clamped to the 2 ms floor it is 40x and still fails as superlinear,
  // while a 10 ms full time over a 0.1 ms baseline is only judged once it exceeds the soft budget at all.
  const timeBody = (body: string) => (body.length < 50_000 ? 0.1 : 80);
  const res = checkSuperlinear({ dt: 80, softBudgetMs, hardCeilingMs, make, timeBody });
  assert.equal(res.ok, false);
});
