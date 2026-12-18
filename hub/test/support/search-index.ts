// Test support: not part of the Worker.

export function bm25RankToScore(rank: number): number {
  if (!Number.isFinite(rank)) return 0;
  const clamped = Math.max(-50, Math.min(50, rank));
  return Number((1 / (1 + Math.exp(clamped))).toFixed(4));
}
