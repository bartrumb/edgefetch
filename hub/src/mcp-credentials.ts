/** Signs in to a connected MCP server with the credentials its owner stored, and renews OAuth tokens that ran out. */
import { isJsonDepthWithinLimit, serverRefusal } from './mcp-registry';
import { readBoundedText, type RemoteMcpExchange, type RemoteMcpFailure } from './mcp-remote';
import {
  buildMaskedAuthSummary,
  sealVaultCredentials,
  unsealVaultCredentials,
  type McpVaultStore,
  type StoredMcpServerRow,
  type VaultSecretPayload,
} from './mcp-vault';
import { withOptionalSpan } from './otel';
import { sanitizeUrlForSpan } from './span-redaction';
import { callCoreWasm } from './wasm-bridge';

const MAX_TOKEN_RESPONSE_BYTES = 256 * 1024;
const TOKEN_REQUEST_TIMEOUT_MS = 15_000;
const CONTROL_CHARS = /[\x00-\x08\x0a-\x1f\x7f]/;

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

async function requestToken(
  server: StoredMcpServerRow,
  oauth: OAuthSecret,
  x: RemoteMcpExchange,
): Promise<{ ok: true; token: Record<string, unknown> } | { ok: false; error: string }> {
  const endpoint = callCoreWasm<{ ok: boolean; normalizedUrl?: string; message?: string }>('mcp_vault_oauth_validate_token_ep', {
    tokenEndpoint: oauth.tokenEndpoint,
    expectedIssuer: oauth.issuer ?? '',
    confirmedAuthOrigin: oauth.confirmedAuthOrigin ?? '',
    remoteOrigin: server.remoteOrigin,
    selfHost: x.selfHost ?? '',
  });
  if (!endpoint.ok || !endpoint.normalizedUrl) {
    return { ok: false, error: `Unsafe OAuth token_endpoint: ${endpoint.message ?? 'origin mismatch'}` };
  }
  const remainingMs = x.deadlineAt - Date.now();
  if (remainingMs <= 50) return { ok: false, error: 'Downstream OAuth refresh timed out (exchange budget exhausted)' };

  const form = new URLSearchParams({
    grant_type: 'refresh_token',
    refresh_token: oauth.refreshToken ?? '',
    client_id: oauth.clientId,
  });
  if (oauth.clientSecret) form.set('client_secret', oauth.clientSecret);
  if (oauth.resource) form.set('resource', oauth.resource);

  const { fetchFn } = x;
  let response: Response;
  try {
    response = await fetchFn(endpoint.normalizedUrl, {
      method: 'POST',
      headers: { 'content-type': 'application/x-www-form-urlencoded', accept: 'application/json' },
      body: form.toString(),
      redirect: 'manual',
      signal: AbortSignal.timeout(Math.min(TOKEN_REQUEST_TIMEOUT_MS, Math.max(250, remainingMs))),
    });
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : 'OAuth token refresh network error' };
  }
  const body = await readBoundedText(response, MAX_TOKEN_RESPONSE_BYTES);
  if (response.status !== 200 || !body.ok) {
    return { ok: false, error: `Downstream OAuth refresh failed (HTTP ${response.status})` };
  }
  const malformed = { ok: false as const, error: 'Malformed JSON from downstream OAuth token refresh' };
  if (!isJsonDepthWithinLimit(body.text, 32)) return malformed;
  try {
    const token: unknown = JSON.parse(body.text);
    return token && typeof token === 'object' && !Array.isArray(token)
      ? { ok: true, token: token as Record<string, unknown> }
      : malformed;
  } catch {
    return malformed;
  }
}

async function renewToken(
  server: StoredMcpServerRow,
  oauth: OAuthSecret,
  x: RemoteMcpExchange,
  store: CredentialStore,
): Promise<Renewal> {
  const answer = await requestToken(server, oauth, x);
  if (!answer.ok) return answer;
  const usable = (v: unknown) => (typeof v === 'string' && !CONTROL_CHARS.test(v.trim()) ? v.trim() : '');
  const accessToken = usable(answer.token.access_token);
  if (!accessToken) return renewalFailed('Downstream OAuth refresh response missing valid access_token');
  const refreshToken = usable(answer.token.refresh_token) || oauth.refreshToken;
  const expiresIn = Number(answer.token.expires_in);
  const expiresAt = Number.isFinite(expiresIn) && expiresIn > 0 ? store.now + Math.floor(expiresIn * 1_000) : oauth.expiresAt;
  const secret: VaultSecretPayload = {
    kind: 'oauth2',
    pinnedOrigin: server.remoteOrigin,
    pinnedUrl: server.remoteUrl,
    oauth: { ...oauth, accessToken, ...(refreshToken ? { refreshToken } : {}), ...(expiresAt ? { expiresAt } : {}) },
  };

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
      authSummary: buildMaskedAuthSummary(secret),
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
      { 'mcp.server': server.slug, 'mcp.force_refresh': forced, 'url.full': sanitizeUrlForSpan(server.remoteOrigin) },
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
