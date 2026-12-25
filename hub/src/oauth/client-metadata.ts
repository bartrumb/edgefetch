import { readTextCapped } from '../bytes';
import { isClientDocument, type OAuthSite, readClientDocument } from './rules';
import type { OAuthClientRecord, OAuthStore } from './types';

const MAX_CLIENT_METADATA_BYTES = 32 * 1024;

/** Fetches and stores the client behind a client ID that is the address of its metadata document. */
export async function resolveCimdClient(params: {
  clientId: string;
  site: OAuthSite;
  store: OAuthStore;
  now: number;
}): Promise<OAuthClientRecord | null> {
  const { clientId, site, store, now } = params;
  if (!isClientDocument(site, clientId)) return null;
  try {
    const reply = await fetch(clientId, {
      method: 'GET',
      headers: { accept: 'application/json', 'user-agent': 'EdgeFetch-OAuth-CIMD' },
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
