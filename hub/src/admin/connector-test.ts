/** `POST /admin/api/mcp/test`: `initialize` + `tools/list` against a stored or an unsaved connector. */
import { unsealServerSecret } from '../mcp-credentials';
import { testAndListRemoteMcpTools } from '../mcp-remote';
import { type StoredMcpServerRow, storeConnectorTest } from '../mcp-vault';
import { readConnectorForm } from './connector-connect';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, refuseConnector, withAdminAuditSpan } from './http';

type ToolTest = Awaited<ReturnType<typeof testAndListRemoteMcpTools>>;

export async function handleConnectorTest(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, selfHost, safeFetch } = c;
  if (path !== '/admin/api/mcp/test') return null;

  return withAdminAuditSpan('mcp_test', async () => {
    const read = await readAdminJsonObject(request, 65_536);
    if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
    const body = read.value;
    const stored = [body.slug, body.id].find((ref): ref is string => typeof ref === 'string' && ref.trim() !== '');
    if (stored && !body.remoteUrl) return retest(c, body, stored.trim());

    const { connector, refused } = readConnectorForm(body, selfHost, true);
    if (refused) return refused;
    const { remoteUrl, remoteOrigin, transport, secret } = connector;
    return testReply({ remoteOrigin }, await testAndListRemoteMcpTools({ remoteUrl, transport, secret, fetchFn: safeFetch, selfHost }));
  });
}

async function retest(c: AdminSessionContext, body: Record<string, unknown>, ref: string): Promise<Response> {
  const { vaultStore } = c.deps;
  if (!vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
  const server = await vaultStore.getServer(c.userId, ref);
  if (!server) return adminJson({ ok: false, error: 'mcp_server_not_found' }, 404);
  const { trustTier, untrusted, source } = body;
  const refused = refuseConnector(server) ?? refuseConnector({ ...server, trustTier, untrusted, source });
  return refused ?? testReply({ slug: server.slug }, (await testStoredConnector(c, server)).test);
}

/** Lists the tools of a stored connector with its own credentials, and notes how that went. */
export async function testStoredConnector({ deps, safeFetch, selfHost }: AdminSessionContext, server: StoredMcpServerRow) {
  const vaultStore = deps.vaultStore!;
  const opened = await unsealServerSecret(server, { vaultStore, vaultMasterKey: deps.vaultMasterKey, now: Date.now() });
  if (!opened.ok) return { test: opened };
  const { remoteUrl, transport } = server;
  const test = await testAndListRemoteMcpTools({ remoteUrl, transport, secret: opened.secret, fetchFn: safeFetch, selfHost });
  return { test, server: await storeConnectorTest(server, test, vaultStore) };
}

function testReply(tested: { slug: string } | { remoteOrigin: string }, test: ToolTest): Response {
  if (!test.ok) return adminJson({ ok: false, error: test.error, message: test.message }, test.status);
  const { tools, serverInfo } = test;
  return adminJson({ ok: true, ...tested, toolCount: tools.length, tools, ...(serverInfo ? { serverInfo } : {}) });
}
