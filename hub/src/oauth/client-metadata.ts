import { readTextCapped } from '../bytes';
import { isSafePublicHttpsUrl } from '../mcp-registry';
import { isClientDocument, type OAuthSite, readClientDocument } from './rules';
import type { OAuthClientRecord, OAuthStore } from './types';

const MAX_CLIENT_METADATA_BYTES = 32 * 1024;
export const CIMD_CACHE_TTL_MS = 60 * 60 * 1000;
export const CIMD_MAX_FETCHES_PER_WINDOW = 10;

export function isCimdClientStale(client: OAuthClientRecord, now: number): boolean {
  return !Number.isFinite(client.createdAt) || now - client.createdAt >= CIMD_CACHE_TTL_MS;
}

function prepareCimdFetchUrl(site: OAuthSite, clientId: string): string | null {
  if (!isClientDocument(site, clientId)) return null;
  let selfHost = '';
  try {
    selfHost = new URL(site.origin).hostname;
  } catch {
    selfHost = '';
  }
  const safeUrl = isSafePublicHttpsUrl(clientId, selfHost);
  return safeUrl.ok ? safeUrl.url.toString() : null;
}

export function canFetchCimdClient(site: OAuthSite, clientId: string): boolean {
  return prepareCimdFetchUrl(site, clientId) !== null;
}

/** Fetches and stores the client behind a client ID that is the address of its metadata document. */
export async function resolveCimdClient(params: {
  clientId: string;
  site: OAuthSite;
  store: OAuthStore;
  now: number;
  fetchFn?: typeof fetch;
}): Promise<OAuthClientRecord | null> {
  const { clientId, site, store, now, fetchFn = fetch } = params;
  const fetchUrl = prepareCimdFetchUrl(site, clientId);
  if (!fetchUrl) return null;
  try {
    const reply = await fetchFn(fetchUrl, {
      method: 'GET',
      headers: { accept: 'application/json', 'user-agent': 'EdgeFetch (bot@edgefetch.dev)' },
      redirect: 'manual',
      signal: AbortSignal.timeout(5_000),
    });
    if (reply.status !== 200) {
      await reply.body?.cancel().catch(() => undefined);
      return null;
    }
    const client = readClientDocument(site, clientId, reply.status, await readTextCapped(reply, MAX_CLIENT_METADATA_BYTES));
    if (!client) return null;
    const record = { clientId, clientName: client.clientName, redirectUris: client.redirectUris, createdAt: now };
    await store.putClient(record);
    return record;
  } catch {
    return null;
  }
}
