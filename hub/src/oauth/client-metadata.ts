import { readTextCapped } from '../bytes';
import { isSafePublicHttpsUrl } from '../mcp-registry';
import { isClientDocument, type OAuthSite, readClientDocument } from './rules';
import type { OAuthClientRecord, OAuthStore } from './types';

const MAX_CLIENT_METADATA_BYTES = 32 * 1024;

/** Fetches and stores the client behind a client ID that is the address of its metadata document. */
export async function resolveCimdClient(params: {
  clientId: string;
  site: OAuthSite;
  store: OAuthStore;
  now: number;
  fetchFn?: typeof fetch;
}): Promise<OAuthClientRecord | null> {
  const { clientId, site, store, now, fetchFn = fetch } = params;
  if (!isClientDocument(site, clientId)) return null;
  let selfHost = '';
  try {
    selfHost = new URL(site.origin).hostname;
  } catch {
    selfHost = '';
  }
  const safeUrl = isSafePublicHttpsUrl(clientId, selfHost);
  if (!safeUrl.ok) return null;
  try {
    const reply = await fetchFn(safeUrl.url.toString(), {
      method: 'GET',
      headers: { accept: 'application/json', 'user-agent': 'EdgeFetch (bot@edgefetch.dev)' },
      redirect: 'manual',
      signal: AbortSignal.timeout(5_000),
    });
    const client = readClientDocument(site, clientId, reply.status, await readTextCapped(reply, MAX_CLIENT_METADATA_BYTES));
    if (!client) return null;
    const record = { clientId, clientName: client.clientName, redirectUris: client.redirectUris, createdAt: now };
    await store.putClient(record);
    return record;
  } catch {
    return null;
  }
}
