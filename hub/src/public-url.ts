/** Which addresses the hub accepts and fetches. Go decides (internal/publichost). */
import { callCoreWasm } from './wasm-bridge';

type PublicUrlCheck =
  | { ok: true; url: URL; normalized: string }
  | { ok: false; error: 'invalid_url'; reason: string; message: string };

function refused(reason: string, message: string): PublicUrlCheck {
  return { ok: false, error: 'invalid_url', reason, message };
}

/** Checks an address a caller gave: https on port 443, no credentials, a public host and not the hub itself. */
export function validatePublicHttpsTargetUrl(raw: unknown, selfHost?: string): PublicUrlCheck {
  if (typeof raw !== 'string' || !raw.trim()) return refused('invalid_url', 'url must be a non-empty https:// string');
  let url: URL;
  try {
    url = new URL(raw.trim());
  } catch {
    return refused('invalid_url', `invalid URL: ${raw}`);
  }
  // Go gets everything but the path, the query and the credentials themselves.
  const origin = `${url.protocol}//${url.username || url.password ? 'user@' : ''}${url.host}/`;
  const answer = callCoreWasm<{ reason: string; message: string }>('check_public_url', { url: origin, selfHost });
  return answer.reason ? refused(answer.reason, answer.message) : { ok: true, url, normalized: url.toString() };
}

/** An address in the form `new URL` gives it, which also writes a name in other letters as DNS has it. What is not one stays. */
export function normalizeAddress(raw: unknown): unknown {
  return typeof raw === 'string' ? (URL.parse(raw.trim())?.href ?? raw) : raw;
}
