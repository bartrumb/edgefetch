import { isSafePublicHostname } from './overflow';

/** Checks an address a caller gave: https, port 443, a public host and no credentials. */
export function validatePublicHttpsUrl(raw: unknown, selfHost?: string): { ok: true; url: URL } | { ok: false; message: string } {
  if (typeof raw !== 'string' || !raw.trim()) {
    return { ok: false, message: 'url must be a non-empty https:// string' };
  }
  let u: URL;
  try {
    u = new URL(raw.trim());
  } catch {
    return { ok: false, message: `invalid URL: ${raw}` };
  }
  if (u.protocol !== 'https:' || (u.port && u.port !== '443') || u.username || u.password) {
    return { ok: false, message: 'only public https:// URLs on port 443 without credentials are permitted' };
  }
  if (!isSafePublicHostname(u.hostname, selfHost)) {
    return { ok: false, message: `disallowed hostname: ${u.hostname}` };
  }
  u.hash = '';
  return { ok: true, url: u };
}
