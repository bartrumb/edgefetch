import { isRedirectHostAllowlisted, isValidRedirectUri } from './redirects';
import type { OAuthClientRecord, OAuthStore } from './types';

/**
 * Resolves an OAuth Client ID Metadata Document (CIMD, `draft-ietf-oauth-client-id-metadata-document-00` / MCP SEP-991)
 * when `client_id` is an `https://` URL hosted on an allowlisted domain (e.g. Claude's published identity).
 */
export async function resolveCimdClient(params: {
  clientId: string;
  selfOrigin: string;
  redirectAllowlist: readonly string[];
  store: OAuthStore;
  now: number;
}): Promise<OAuthClientRecord | null> {
  const { clientId, selfOrigin, redirectAllowlist, store, now } = params;
  if (!clientId.startsWith('https://') || clientId.length > 512) return null;
  let u: URL;
  try {
    u = new URL(clientId);
  } catch {
    return null;
  }
  if (u.protocol !== 'https:' || !u.pathname || u.pathname === '/' || u.hash || u.username || u.password) {
    return null;
  }
  const segments = u.pathname.split('/');
  if (segments.some((s) => s === '.' || s === '..')) return null;
  if (u.origin.toLowerCase() === selfOrigin.toLowerCase()) return null;
  if (!isRedirectHostAllowlisted(u.hostname, redirectAllowlist)) return null;

  const abortController = new AbortController();
  const timeoutId = setTimeout(() => abortController.abort(), 5_000);
  try {
    // Note: Cloudflare Workers `workerd` only supports `redirect: 'follow' | 'manual'` (`'error'` throws TypeError).
    const res = await fetch(clientId, {
      method: 'GET',
      headers: { accept: 'application/json', 'user-agent': 'EdgeFetch-OAuth-CIMD/2.0' },
      redirect: 'manual',
      signal: abortController.signal,
    });
    if (res.status !== 200) return null;
    const text = await res.text();
    if (text.length > 32_768) return null;
    const doc = JSON.parse(text) as {
      client_id?: unknown;
      client_name?: unknown;
      redirect_uris?: unknown;
    };
    if (doc.client_id !== clientId) return null;
    if (!Array.isArray(doc.redirect_uris) || doc.redirect_uris.length === 0 || doc.redirect_uris.length > 10) {
      return null;
    }
    const redirectUris: string[] = [];
    for (const r of doc.redirect_uris) {
      if (typeof r !== 'string' || !isValidRedirectUri(r, selfOrigin, redirectAllowlist)) {
        return null;
      }
      redirectUris.push(r);
    }
    const clientName =
      typeof doc.client_name === 'string' && doc.client_name.trim()
        ? doc.client_name.trim().slice(0, 80)
        : u.hostname;
    const record: OAuthClientRecord = { clientId, clientName, redirectUris, createdAt: now };
    await store.putClient(record);
    return record;
  } catch {
    return null;
  } finally {
    clearTimeout(timeoutId);
  }
}
