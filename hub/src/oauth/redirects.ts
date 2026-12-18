/** Which redirect URIs a client may register and use. */
export function isLoopbackHost(hostname: string): boolean {
  return hostname === 'localhost' || hostname === '127.0.0.1' || hostname === '[::1]' || hostname === '::1';
}

export function isLoopbackRedirectUri(raw: string): boolean {
  try {
    const u = new URL(raw);
    return u.protocol === 'http:' && isLoopbackHost(u.hostname.toLowerCase());
  } catch {
    return false;
  }
}

export function isRedirectHostAllowlisted(hostname: string, allowlist: readonly string[]): boolean {
  const host = hostname.toLowerCase().replace(/\.+$/, '');
  if (!host) return false;
  for (const raw of allowlist) {
    const rule = raw.trim().toLowerCase().replace(/^\*\./, '').replace(/^\./, '').replace(/\.+$/, '');
    if (!rule) continue;
    if (host === rule || host.endsWith(`.${rule}`)) return true;
  }
  return false;
}

/**
 * Validates OAuth 2.1 redirect URIs for Dynamic Client Registration (RFC 7591 + RFC 8252):
 *  - Loopback native CLI callbacks (`http://localhost(:port)/...`, `http://127.0.0.1(:port)/...`, `http://[::1](:port)/...`), OR
 *  - External `https://` callbacks ONLY when explicitly allowlisted in `redirectAllowlist` (off by default).
 */
export function isValidRedirectUri(raw: string, selfOrigin: string, redirectAllowlist: readonly string[] = []): boolean {
  if (typeof raw !== 'string' || raw.length > 512) return false;
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return false;
  }
  if (u.hash || u.username || u.password) return false;
  if (u.protocol === 'http:') {
    return isLoopbackHost(u.hostname.toLowerCase());
  }
  if (u.protocol === 'https:') {
    if (u.origin.toLowerCase() === selfOrigin.toLowerCase()) return false;
    return isRedirectHostAllowlisted(u.hostname, redirectAllowlist);
  }
  return false;
}

/** Matches a requested `redirect_uri` against registered URIs (exact match, plus RFC 8252 §7.3 dynamic loopback port). */
export function matchesRegisteredRedirectUri(requested: string, registeredList: string[]): boolean {
  if (registeredList.includes(requested)) return true;
  let reqUrl: URL;
  try {
    reqUrl = new URL(requested);
  } catch {
    return false;
  }
  if (reqUrl.protocol !== 'http:' || !isLoopbackHost(reqUrl.hostname.toLowerCase())) {
    return false;
  }
  for (const reg of registeredList) {
    try {
      const regUrl = new URL(reg);
      if (
        regUrl.protocol === 'http:' &&
        regUrl.hostname.toLowerCase() === reqUrl.hostname.toLowerCase() &&
        regUrl.port === '' &&
        regUrl.pathname === reqUrl.pathname &&
        regUrl.search === reqUrl.search
      ) {
        return true;
      }
    } catch {
      // ignore
    }
  }
  return false;
}
