/** `POST /admin/api/mcp/test`: `initialize` + `tools/list` against a stored or an unsaved connector. */
import { unsealServerSecret } from '../mcp-credentials';
import { asciiUrl } from '../mcp-registry';
import { testAndListRemoteMcpTools } from '../mcp-remote';
import { type StoredMcpServerRow, storeConnectorTest } from '../mcp-vault';
import { callCoreWasm } from '../wasm-bridge';
import type { ConnectorServer } from './connector-connect';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

type ToolTest = Awaited<ReturnType<typeof testAndListRemoteMcpTools>>;

export async function handleConnectorTest(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, selfHost, safeFetch } = c;
  if (path !== '/admin/api/mcp/test') return null;

  return withAdminAuditSpan('mcp_test', async () => {
    const read = await readAdminJsonObject(request, 65_536);
    if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
    const body = read.value;
    const form = typeof body.remoteUrl === 'string' ? { ...body, remoteUrl: asciiUrl(body.remoteUrl.trim()) } : body;
    const opened = callCoreWasm<{
      savedRef: string;
      sent: Record<string, unknown>;
      server: ConnectorServer;
      refusal: { status: number; body: object } | null;
    }>('mcp_connector_test', { mode: 'open', form, selfHost });
    if (opened.refusal) return adminJson(opened.refusal.body, opened.refusal.status);
    if (opened.savedRef) return retest(c, opened.sent, opened.savedRef);

    const { remoteUrl, remoteOrigin, transport, secret } = opened.server;
    return testReply({ remoteOrigin }, await testAndListRemoteMcpTools({ remoteUrl, transport, secret, fetchFn: safeFetch, selfHost }));
  });
}

async function retest(c: AdminSessionContext, sent: Record<string, unknown>, ref: string): Promise<Response> {
  const { vaultStore } = c.deps;
  if (!vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
  const server = await vaultStore.getServer(c.userId, ref);
  const checked = callCoreWasm<{ refusal: { status: number; body: object } | null }>('mcp_connector_test', {
    mode: 'retest',
    server: server ? { ...server, encryptedCredentials: null } : null,
    sent,
  });
  if (checked.refusal) return adminJson(checked.refusal.body, checked.refusal.status);
  return testReply({ slug: server!.slug }, (await testStoredConnector(c, server!)).test);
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

function testReply(tested: { slug?: string; remoteOrigin?: string }, test: ToolTest): Response {
  const reply = callCoreWasm<{ status: number; body: object }>('mcp_connector_test', {
    mode: 'reply',
    slug: tested.slug ?? '',
    remoteOrigin: tested.remoteOrigin ?? '',
    test,
  });
  return adminJson(reply.body, reply.status);
}
