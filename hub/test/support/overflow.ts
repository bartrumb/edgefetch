// Test support: not part of the Worker.
import { matchRobotsPatternWithWork } from '../../src/overflow.ts';

/** Iterative O(P*T) wildcard matcher (`*` and trailing `$`) with zero ReDoS surface. */
export function matchRobotsPattern(rawPattern: string, target: string): boolean {
  return matchRobotsPatternWithWork(rawPattern, target).matched;
}

export function isPrintableAsciiHeaderValue(value: unknown): value is string {
  if (typeof value !== 'string') return false;
  if (!value.trim()) return false;
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code > 0x7e) return false;
  }
  return true;
}
