// Superlinear-slowdown check for `adapter:test` fuzz payloads.
//
// A fixed wall-clock ceiling flakes when the machine is busy: the same linear-time payload took 67 ms idle and
// 80-127 ms under load against a 75 ms ceiling. What the check guards is growth (an O(n^2) scan or backtracking
// regex), so when a payload goes over the soft budget it is re-measured against the same payload at a quarter of the
// size, interleaved in the same run so both see the same machine load. Linear work grows about 4x for 4x the input
// (less, with fixed per-call overhead); quadratic work grows about 16x. A hard ceiling still catches hangs.

/** Input-size factor of the baseline payload relative to the full payload. */
export const SUPERLINEAR_BASE_SCALE = 0.25;
/** Max full/baseline time ratio: linear is <= ~4x for a 4x larger input, O(n^2) is ~16x. */
export const SUPERLINEAR_MAX_RATIO = 8;
/** Baseline times below this are clamped, so timer resolution cannot inflate the ratio. */
export const SUPERLINEAR_MIN_BASE_MS = 2;
/** Interleaved full/baseline trial pairs for the ratio. */
export const SUPERLINEAR_RATIO_TRIALS = 5;

/**
 * Decides whether a payload's timing is a superlinear slowdown.
 *
 * @param {object} opts
 * @param {number} opts.dt best-of measured time for the full payload (ms)
 * @param {number} opts.softBudgetMs budget under which no further check runs
 * @param {number} opts.hardCeilingMs time over which the payload fails regardless of the ratio
 * @param {((scale: number) => string) | undefined} opts.make generator for the payload at a size scale (1 = full);
 *   payloads without one keep the fixed soft budget
 * @param {(body: string) => number} opts.timeBody runs the code under test once on a body and returns elapsed ms
 * @returns {{ ok: true, ratio?: number, fullMs?: number, baseMs?: number } | { ok: false, reason: string }}
 */
export function checkSuperlinear({ dt, softBudgetMs, hardCeilingMs, make, timeBody }) {
  if (dt <= softBudgetMs) return { ok: true };
  if (dt > hardCeilingMs) {
    return { ok: false, reason: `${dt.toFixed(1)}ms > hard ceiling ${hardCeilingMs}ms` };
  }
  if (typeof make !== 'function') {
    return { ok: false, reason: `${dt.toFixed(1)}ms > ${softBudgetMs}ms (no size-scaled baseline for a ratio check)` };
  }
  const full = make(1);
  const base = make(SUPERLINEAR_BASE_SCALE);
  let fullMs = Infinity;
  let baseMs = Infinity;
  for (let i = 0; i < SUPERLINEAR_RATIO_TRIALS; i++) {
    baseMs = Math.min(baseMs, timeBody(base));
    fullMs = Math.min(fullMs, timeBody(full));
  }
  const ratio = fullMs / Math.max(baseMs, SUPERLINEAR_MIN_BASE_MS);
  if (ratio > SUPERLINEAR_MAX_RATIO) {
    return {
      ok: false,
      reason:
        `${fullMs.toFixed(1)}ms at full size vs ${baseMs.toFixed(1)}ms at ${SUPERLINEAR_BASE_SCALE}x size ` +
        `(ratio ${ratio.toFixed(1)} > ${SUPERLINEAR_MAX_RATIO}; linear is <= ${1 / SUPERLINEAR_BASE_SCALE})`,
    };
  }
  return { ok: true, ratio, fullMs, baseMs };
}
