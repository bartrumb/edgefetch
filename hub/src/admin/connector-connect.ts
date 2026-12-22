import { asciiUrl } from '../mcp-registry';
import { testAndListRemoteMcpTools } from '../mcp-remote';
import { type Connector, storeConnector, type VaultSecretPayload } from '../mcp-vault';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

/** `mcpfed.ConnectorServer`: all that a test of a server needs. */
export type ConnectorServer = Pick<Connector, 'remoteUrl' | 'remoteOrigin' | 'transport' | 'authType'> & { secret: VaultSecretPayload };

/** `POST /admin/api/mcp/connect`: checks, seals and stores a connector for the signed-in user. */
export async function handleConnectorConnect(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, selfHost, userId, safeFetch } = c;
  if (path !== '/admin/api/mcp/connect') return null;

  return withAdminAuditSpan('mcp_connect', async () => {
    const { vaultStore, vaultMasterKey } = deps;
    if (!vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
    const read = await readAdminJsonObject(request, 65_536);
    if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
    const form = typeof read.value.remoteUrl === 'string'
      ? { ...read.value, remoteUrl: asciiUrl(read.value.remoteUrl.trim()) }
      : read.value;
    const checked = callCoreWasm<{
      connector: Connector & ConnectorServer;
      shouldVerify: boolean;
      requireVerify: boolean;
      refusal: { status: number; body: object } | null;
    }>('mcp_connector_form', { form, selfHost, vaultMasterKey: vaultMasterKey ?? '' });
    if (checked.refusal) return adminJson(checked.refusal.body, checked.refusal.status);
    const { connector, shouldVerify, requireVerify } = checked;
    const { secret, remoteUrl, transport } = connector;

    const test = shouldVerify
      ? await testAndListRemoteMcpTools({ remoteUrl, transport, secret, fetchFn: safeFetch, selfHost })
      : undefined;
    const stored = await storeConnector({
      connector,
      secret,
      test,
      requireVerify,
      userId,
      vaultStore,
      vaultMasterKey,
      now: Date.now(),
    });
    if (!stored.ok) {
      const { status, ...body } = stored;
      return adminJson(body, status);
    }
    return adminJson({ ok: true, server: stored.server });
  });
}
