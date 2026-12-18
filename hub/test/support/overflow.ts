// Test support: not part of the Worker.
import { matchRobotsPatternWithWork, validatePublicHttpsTargetUrl } from '../../src/overflow.ts';

/** Iterative O(P*T) wildcard matcher (`*` and trailing `$`) with zero ReDoS surface. */
export function matchRobotsPattern(rawPattern: string, target: string): boolean {
  return matchRobotsPatternWithWork(rawPattern, target).matched;
}

/** Validates all target URLs inside a serialized Hub fetch call payload before dispatching to any node. */
export function validateCallTargetUrls(
  rawBody: string,
  selfHost?: string,
): { ok: true } | { ok: false; error: 'invalid_url'; message: string } {
  let parsed: {
    requests?: Array<{
      url?: unknown;
      sessionId?: unknown;
      actions?: Array<{ type?: unknown; url?: unknown }>;
      interact?: {
        sessionId?: unknown;
        actions?: Array<{ type?: unknown; url?: unknown }>;
      };
    }>;
  };
  try {
    parsed = JSON.parse(rawBody) as typeof parsed;
  } catch {
    return { ok: true }; // downstream handles malformed JSON
  }
  const reqs = Array.isArray(parsed.requests) ? parsed.requests : [];
  for (let i = 0; i < reqs.length; i++) {
    const req = reqs[i];
    if (!req || typeof req !== 'object') continue;
    const rawUrl = req.url;
    const resumeSessionId =
      (typeof req.sessionId === 'string' && req.sessionId.trim()) ||
      (req.interact && typeof req.interact === 'object' && typeof req.interact.sessionId === 'string' && req.interact.sessionId.trim()) ||
      '';
    const hasSessionResume = resumeSessionId.length > 0;
    if ((rawUrl === undefined || (typeof rawUrl === 'string' && rawUrl.trim() === '')) && hasSessionResume) {
      // Allowed for `interact` session resume / close turns where `url` is omitted.
    } else if (rawUrl !== undefined) {
      const check = validatePublicHttpsTargetUrl(rawUrl, selfHost);
      if (!check.ok) {
        return { ok: false, error: 'invalid_url', message: `request ${i}: ${check.message}` };
      }
    }
    const allActions = [
      ...(Array.isArray(req.actions) ? req.actions : []),
      ...(req.interact && typeof req.interact === 'object' && Array.isArray(req.interact.actions) ? req.interact.actions : []),
    ];
    for (let j = 0; j < allActions.length; j++) {
      const act = allActions[j];
      if (act && typeof act === 'object' && String(act.type ?? '').toLowerCase() === 'navigate') {
        const navCheck = validatePublicHttpsTargetUrl(act.url, selfHost);
        if (!navCheck.ok) {
          return { ok: false, error: 'invalid_url', message: `request ${i} action ${j}: ${navCheck.message}` };
        }
      }
    }
  }
  return { ok: true };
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
