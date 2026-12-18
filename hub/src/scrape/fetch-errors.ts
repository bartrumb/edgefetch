/** What a failed page fetch means: retry delays, transient socket errors and hints for robots refusals. */

import { isDnsNotFoundError, isSchemeDowngradeError, isSsrfBlockedError } from '../overflow';

export function buildRobotsAlternativeHint(urlStr: string): string | undefined {
  try {
    const u = new URL(urlStr);
    const host = u.hostname.toLowerCase();
    if (host === 'pypi.org') {
      const m = /^\/pypi\/([^/]+)(?:\/[^/]+)?\/json\/?$/i.exec(u.pathname);
      if (m?.[1]) {
        return `pypi.org disallows /pypi/*/json in robots.txt; scrape https://pypi.org/project/${m[1]}/ instead.`;
      }
    }
    if (host === 'github.com') {
      const m = /^\/([^/]+)\/([^/]+)\/tree\/([^/]+)(?:\/(.+))?$/i.exec(u.pathname);
      if (m?.[1] && m[2] && m[3]) {
        const sub = m[4] ? `${m[4].replace(/\/+$/, '')}/README.md` : 'README.md';
        return `github.com disallows /*/tree/ in robots.txt; use map on https://github.com/${m[1]}/${m[2]} or scrape https://github.com/${m[1]}/${m[2]}/blob/${m[3]}/${sub}.`;
      }
    }
  } catch {
    // ignore
  }
  return undefined;
}

export function parsePolite5xxRetryDelayMs(rawRetryAfter: string | undefined, nowMs: number): number | null {
  if (!rawRetryAfter || !rawRetryAfter.trim()) return 200;
  const trimmed = rawRetryAfter.trim();
  if (/^\d+(?:\.\d+)?$/.test(trimmed)) {
    const sec = Number(trimmed);
    if (!Number.isFinite(sec) || sec > 2) return null;
    return Math.min(2_000, Math.max(0, Math.round(sec * 1_000)));
  }
  const parsedDate = Date.parse(trimmed);
  if (Number.isFinite(parsedDate)) {
    const deltaMs = parsedDate - nowMs;
    if (deltaMs > 2_000) return null;
    return Math.min(2_000, Math.max(0, deltaMs));
  }
  return 200;
}

const SCRAPE_TRANSIENT_SOCKET_OR_TIMEOUT_RE =
  /fetch failed|the operation was aborted due to timeout|\btimed out\b|\btimeout\b|\beconnreset\b|\betimedout\b|\beconnrefused\b|\bepipe\b|\behostunreach\b|\benetunreach\b|socket hang up|connection reset|premature close|other side closed|\bund_err_/i;

export function isTransientSocketOrTimeoutProblem(problem: string): boolean {
  if (!problem) return false;
  if (
    isDnsNotFoundError(undefined, problem) ||
    isSsrfBlockedError(undefined, problem) ||
    isSchemeDowngradeError(undefined, problem) ||
    /maxseconds budget exhausted|robots\.txt|content-signal|disallowed|redirect loop|more than \d+ redirects|cross_origin_redirect_blocked/i.test(
      problem,
    )
  ) {
    return false;
  }
  return SCRAPE_TRANSIENT_SOCKET_OR_TIMEOUT_RE.test(problem);
}
