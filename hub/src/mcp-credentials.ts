/** Signs in to a connected MCP server with the credentials its owner stored, and renews OAuth tokens that ran out. */
import { askForTokens, type IssuedSecret, type TokenRequest } from './mcp-oauth';
import { serverRefusal } from './mcp-registry';
import type { RemoteMcpExchange, RemoteMcpFailure } from './mcp-remote';
import {
  sealVaultCredentials,
  unsealVaultCredentials,
  type McpVaultStore,
  type StoredMcpServerRow,
  type VaultSecretPayload,
} from './mcp-vault';
import { withOptionalSpan } from './otel';
import { callCoreWasm } from './wasm-bridge';

const TOKEN_REQUEST_TIMEOUT_MS = 15_000;

export interface CredentialStore {
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  now: number;
}

type OAuthSecret = NonNullable<VaultSecretPayload['oauth']>;
type Renewal = { ok: true; secret: VaultSecretPayload } | { ok: false; error: string };

const renewalFailed = (error: string): Renewal => ({ ok: false, error });

/** Opens a server's credentials. Also moves them to the current encryption when they were stored with an older one. */
async function unsealServerSecret(
  server: StoredMcpServerRow,
  store: CredentialStore,
): Promise<{ ok: true; secret: VaultSecretPayload } | RemoteMcpFailure> {
  const refusal = serverRefusal(server);
  if (refusal) return { ok: false, status: 403, error: refusal.error, message: refusal.message };
  if (!server.encryptedCredentials || server.authType === 'none') {
    return { ok: true, secret: { kind: 'none', pinnedOrigin: server.remoteOrigin } };
  }
  const { id, userId, encryptedCredentials } = server;
  const unsealed = await unsealVaultCredentials({
    vaultMasterKey: store.vaultMasterKey,
    userId,
    remoteOrigin: server.remoteOrigin,
    remoteUrl: server.remoteUrl,
    id,
    slug: server.slug,
    authType: server.authType,
    secretVersion: server.secretVersion ?? 1,
    ciphertext: encryptedCredentials,
  });
  if (!unsealed.ok) {
    const status = unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500;
    return { ok: false, status, error: unsealed.error, message: unsealed.message };
  }
  if (unsealed.resealedCiphertext) {
    const next = {
      encryptedCredentials: unsealed.resealedCiphertext,
      secretVersion: unsealed.resealedSecretVersion ?? 2,
      updatedAt: store.now,
    };
    const stored = await store.vaultStore.resealServerSecret({
      id,
      userId,
      expectedEncryptedCredentials: encryptedCredentials,
      ...next,
    });
    if (stored) Object.assign(server, next);
  }
  return { ok: true, secret: unsealed.payload };
}

async function renewToken(
  server: StoredMcpServerRow,
  oauth: OAuthSecret,
  x: RemoteMcpExchange,
  store: CredentialStore,
): Promise<Renewal> {
  const { remoteUrl, remoteOrigin } = server;
  const { request, problem } = callCoreWasm<{ request: TokenRequest; problem: string }>('mcp_oauth_renewal', {
    oauth,
    remoteOrigin,
    selfHost: x.selfHost,
  });
  if (problem) return renewalFailed(problem);
  const remainingMs = x.deadlineAt - Date.now();
  if (remainingMs <= 50) return renewalFailed('Downstream OAuth refresh timed out (exchange budget exhausted)');
  let issued: IssuedSecret & { problem: string };
  try {
    const answer = await askForTokens(request, x.fetchFn, Math.min(TOKEN_REQUEST_TIMEOUT_MS, Math.max(250, remainingMs)));
    issued = callCoreWasm('mcp_oauth_renewed', { ...answer, oauth, remoteUrl, remoteOrigin, nowMs: store.now });
  } catch (err) {
    return renewalFailed(err instanceof Error ? err.message : 'OAuth token refresh network error');
  }
  if (issued.problem) return renewalFailed(issued.problem);
  const { secret, authSummary } = issued;

  const sealed = await sealVaultCredentials({
    vaultMasterKey: store.vaultMasterKey,
    userId: server.userId,
    remoteOrigin: server.remoteOrigin,
    id: server.id,
    slug: server.slug,
    authType: server.authType,
    payload: secret,
  });
  if (sealed.ok) {
    const latest = (await store.vaultStore.getServer(server.userId, server.id)) ?? server;
    await store.vaultStore.upsertServer({
      ...latest,
      encryptedCredentials: sealed.ciphertext,
      secretVersion: sealed.secretVersion,
      authSummary,
      updatedAt: store.now,
    });
  }
  return { ok: true, secret };
}

/**
 * Runs a request with the server's credentials in `x.secret`. An OAuth token is renewed before the request when it is
 * about to run out, and once more when the server refuses it.
 */
export async function withServerCredentials<T extends { ok: true }>(
  server: StoredMcpServerRow,
  x: RemoteMcpExchange,
  store: CredentialStore,
  run: (tokenRefreshed: boolean) => Promise<T | RemoteMcpFailure>,
): Promise<T | RemoteMcpFailure> {
  const unsealed = await unsealServerSecret(server, store);
  if (!unsealed.ok) return unsealed;
  x.secret = unsealed.secret;

  const renew = async (forced: boolean): Promise<Renewal> => {
    const oauth = x.secret?.oauth;
    if (!oauth?.refreshToken) return renewalFailed('No refresh token is stored');
    const renewed = await withOptionalSpan(
      x.tracer,
      'edgefetch.mcp.oauth_refresh',
      { 'mcp.server': server.slug, 'mcp.force_refresh': forced, 'url.full': server.remoteOrigin },
      () => renewToken(server, oauth, x, store),
      (result) => ({ 'mcp.oauth_refreshed': result.ok, 'mcp.error': !result.ok }),
    );
    if (renewed.ok) x.secret = renewed.secret;
    return renewed;
  };

  const oauth = x.secret.kind === 'oauth2' ? x.secret.oauth : undefined;
  let refreshed = false;
  if (oauth?.refreshToken && typeof oauth.expiresAt === 'number' && oauth.expiresAt <= store.now + 60_000) {
    const renewed = await renew(false);
    if (!renewed.ok && oauth.expiresAt <= store.now) {
      return { ok: false, status: 502, error: 'oauth_refresh_failed', message: renewed.error };
    }
    refreshed = renewed.ok;
  }
  const result = await run(refreshed);
  if (result.ok || !result.isUnauthorized || !oauth?.refreshToken) return result;
  return (await renew(true)).ok ? run(true) : result;
}
