import { asciiUrl } from '../mcp-registry';
import { testAndListRemoteMcpTools } from '../mcp-remote';
import { type Connector, storeConnector, validateVaultMasterKey, type VaultSecretPayload } from '../mcp-vault';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

/** `mcpfed.ConnectorServer`: all that a test of a server needs. */
export type ConnectorServer = Pick<Connector, 'remoteUrl' | 'remoteOrigin' | 'transport' | 'authType'> & { secret: VaultSecretPayload };

/** Checks the connector form. With `toTest`, only the server in it. */
export function readConnectorForm<T extends ConnectorServer>(
  body: Record<string, unknown>,
  selfHost: string | undefined,
  toTest = false,
): { connector: T; refused: undefined } | { connector: undefined; refused: Response } {
  const form = typeof body.remoteUrl === 'string' ? { ...body, remoteUrl: asciiUrl(body.remoteUrl.trim()) } : body;
  const { connector, refusal } = callCoreWasm<{ connector: T; refusal: { status: number; body: object } | null }>(
    'mcp_connector_form',
    { form, selfHost, toTest },
  );
  return refusal ? { connector: undefined, refused: adminJson(refusal.body, refusal.status) } : { connector, refused: undefined };
}

/** `POST /admin/api/mcp/connect`: checks, seals and stores a connector for the signed-in user. */
export async function handleConnectorConnect(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, selfHost, userId, safeFetch } = c;
  if (path !== '/admin/api/mcp/connect') return null;

  return withAdminAuditSpan('mcp_connect', async () => {
    const { vaultStore, vaultMasterKey } = deps;
    if (!vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
    const read = await readAdminJsonObject(request, 65_536);
    if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
    const { connector, refused } = readConnectorForm<Connector & ConnectorServer>(read.value, selfHost);
    if (refused) return refused;
    const { secret, authType, remoteUrl, transport } = connector;
    // Without a key the credentials cannot be stored, so they are not tried out either.
    const key = validateVaultMasterKey(vaultMasterKey);
    if (authType !== 'none' && !key.ok) return adminJson(key, key.status);

    const { skipVerify, requireVerify } = read.value;
    const test =
      skipVerify === true ? undefined : await testAndListRemoteMcpTools({ remoteUrl, transport, secret, fetchFn: safeFetch, selfHost });
    if (test && !test.ok && requireVerify === true) {
      return adminJson({ ok: false, error: test.error, message: test.message }, test.status);
    }
    const stored = await storeConnector({ connector, secret, test, userId, vaultStore, vaultMasterKey, now: Date.now() });
    return stored.ok ? adminJson({ ok: true, server: stored.server }) : adminJson(stored, stored.status);
  });
}
