/** `POST /admin/api/mcp/test`: `initialize` + `tools/list` against a stored or an unsaved connector. */
import { testAndListRemoteMcpTools } from '../mcp-remote';
import { isSafePublicHttpsUrl } from '../mcp-registry';
import {
  sanitizeSecretHeadersInput,
  type StoredMcpServerRow,
  unsealVaultCredentials,
  type VaultSecretPayload,
} from '../mcp-vault';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, refuseConnector, withAdminAuditSpan } from './http';

export async function handleConnectorTest(c: AdminSessionContext): Promise<Response | null> {
  const { path, request } = c;

  if (path === '/admin/api/mcp/test') {
    return withAdminAuditSpan('mcp_test', async () => {
      const read = await readAdminJsonObject(request, 65_536);
      if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
      const body = read.value;

      const existingRef =
        typeof body.slug === 'string' && body.slug.trim()
          ? body.slug.trim()
          : typeof body.id === 'string' && body.id.trim()
            ? body.id.trim()
            : '';
      if (existingRef && !body.remoteUrl) return retestStoredConnector(c, body, existingRef);
      return testUnsavedConnector(c, body);
    });
  }

  return null;
}

/** Re-tests a stored connector, named by `slug` or `id`, with the credentials decrypted on the server. */
async function retestStoredConnector(
  c: AdminSessionContext,
  body: Record<string, unknown>,
  existingRef: string,
): Promise<Response> {
  const { deps, userId, safeFetch, selfHost } = c;

  if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
  const existing = await deps.vaultStore.getServer(userId, existingRef);
  if (!existing) return adminJson({ ok: false, error: 'mcp_server_not_found' }, 404);
  const { trustTier, untrusted, source } = body;
  const refused = refuseConnector(existing) ?? refuseConnector({ ...existing, trustTier, untrusted, source });
  if (refused) return refused;
  let secret: VaultSecretPayload | null = { kind: 'none', pinnedOrigin: existing.remoteOrigin };
  let resealedCiphertext: string | undefined;
  let resealedSecretVersion: number | undefined;
  if (existing.encryptedCredentials && existing.authType !== 'none') {
    const unsealed = await unsealVaultCredentials({
      vaultMasterKey: deps.vaultMasterKey,
      userId,
      id: existing.id,
      slug: existing.slug,
      authType: existing.authType,
      secretVersion: existing.secretVersion,
      remoteOrigin: existing.remoteOrigin,
      remoteUrl: existing.remoteUrl,
      ciphertext: existing.encryptedCredentials,
    });
    if (!unsealed.ok) return adminJson({ ok: false, error: unsealed.error, message: unsealed.message }, 500);
    secret = unsealed.payload;
    resealedCiphertext = unsealed.resealedCiphertext;
    resealedSecretVersion = unsealed.resealedSecretVersion;
  }
  const tested = await testAndListRemoteMcpTools({
    remoteUrl: existing.remoteUrl,
    transport: existing.transport,
    secret,
    fetchFn: safeFetch,
    selfHost,
  });
  const now = Date.now();
  if (!tested.ok) {
    await deps.vaultStore.upsertServer({
      ...existing,
      ...(resealedCiphertext
        ? { encryptedCredentials: resealedCiphertext, secretVersion: resealedSecretVersion ?? 2 }
        : {}),
      lastError: tested.message.slice(0, 240),
      updatedAt: now,
    });
    return adminJson({ ok: false, error: tested.error, message: tested.message }, tested.status);
  }
  const updated: StoredMcpServerRow = {
    ...existing,
    ...(resealedCiphertext
      ? { encryptedCredentials: resealedCiphertext, secretVersion: resealedSecretVersion ?? 2 }
      : {}),
    cachedTools: tested.tools,
    toolCount: tested.tools.length,
    lastVerifiedAt: now,
    lastError: null,
    updatedAt: now,
  };
  await deps.vaultStore.upsertServer(updated);
  return adminJson(
    {
      ok: true,
      slug: updated.slug,
      toolCount: tested.tools.length,
      tools: tested.tools,
      ...(tested.serverInfo ? { serverInfo: tested.serverInfo } : {}),
    },
    200,
  );
}

/** Tests the credentials typed into the form before they are saved. */
async function testUnsavedConnector(c: AdminSessionContext, body: Record<string, unknown>): Promise<Response> {
  const { selfHost, safeFetch } = c;

  const urlCheck = isSafePublicHttpsUrl(body.remoteUrl, selfHost);
  if (!urlCheck.ok) {
    return adminJson({ ok: false, error: 'invalid_remote_url', message: urlCheck.reason }, 400);
  }
  const refused = refuseConnector({ ...body, remoteUrl: urlCheck.normalized, remoteOrigin: urlCheck.origin });
  if (refused) return refused;
  const hdrCheck = sanitizeSecretHeadersInput({ bearerToken: body.bearerToken, headers: body.headers });
  if (!hdrCheck.ok) {
    return adminJson({ ok: false, error: 'invalid_headers', message: hdrCheck.error }, 400);
  }
  const secret: VaultSecretPayload =
    Object.keys(hdrCheck.headers).length > 0
      ? { kind: 'headers', pinnedOrigin: urlCheck.origin, headers: hdrCheck.headers }
      : { kind: 'none', pinnedOrigin: urlCheck.origin };

  const tested = await testAndListRemoteMcpTools({
    remoteUrl: urlCheck.normalized,
    transport: body.transport === 'sse' ? 'sse' : 'streamable-http',
    secret,
    fetchFn: safeFetch,
    selfHost,
  });
  if (!tested.ok) {
    return adminJson({ ok: false, error: tested.error, message: tested.message }, tested.status);
  }
  return adminJson(
    {
      ok: true,
      remoteOrigin: urlCheck.origin,
      toolCount: tested.tools.length,
      tools: tested.tools,
      ...(tested.serverInfo ? { serverInfo: tested.serverInfo } : {}),
    },
    200,
  );
}
