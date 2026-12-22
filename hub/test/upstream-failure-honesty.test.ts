import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

import hubWorker from '../src/index';
import { executeCatalogCall, resetCatalogStateForTests } from '../src/catalog';
import { executeFederatedMcpQuery } from '../src/mcp-federation';
import { sendRemoteMcpRpc, startRemoteMcpExchange } from '../src/mcp-remote';
import { executeSalariesCall, storeSalaryObservations } from '../src/salaries';
import { nodeReading } from './helpers/ask-node';
import { LocalAgentHubCoordinator, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { createMemoryMcpVaultStore } from './support/stores';

const OWNER_TOKEN = 'owner-caller-secret-0123456789abcdef';
const VAULT_MASTER_KEY = 'vault-master-key-sample-test-0123456789abcdef';
const ADMIN_SESSION_SECRET = 'admin-session-secret-sample-test-0123456789abcdef';

function createWorkerEnv(dir: string, extra: Record<string, unknown> = {}) {
  const hubDo = new LocalAgentHubCoordinator(join(dir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(join(dir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const env = {
    AGENT_HUB: hubDo.asNamespace(),
    META: metaDb as unknown as D1Database,
    CALLER_TOKEN: OWNER_TOKEN,
    SESSION_SECRET: ADMIN_SESSION_SECRET,
    VAULT_MASTER_KEY,
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    ...extra,
  } as unknown as Parameters<typeof hubWorker.fetch>[1];
  return {
    env,
    close: () => {
      hubDo.close();
      metaDb.close();
    },
  };
}

test('MCP agent tool strips stream:true and returns real execution outcome instead of a fake SSE note', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'ef-mcp-agent-stream-'));
  const { env, close } = createWorkerEnv(dir);
  try {
    const res = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${OWNER_TOKEN}`,
          'content-type': 'application/json',
          accept: 'application/json',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 1,
          method: 'tools/call',
          params: {
            name: 'agent',
            arguments: { prompt: 'Summarize the page', urls: ['https://down.example.com/'], stream: true },
          },
        }),
      }),
      env,
    );
    assert.equal(res.status, 200);
    const rpc = (await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
    const text = rpc.result.content[0]?.text ?? '';
    assert.ok(!text.includes('SSE stream completed'), `must not fabricate SSE completion note: ${text}`);
    assert.equal(rpc.result.isError, true, `failed agent run must set isError=true: ${text}`);
    const payload = JSON.parse(text) as { ok?: boolean };
    assert.equal(payload.ok, false);
  } finally {
    close();
    rmSync(dir, { recursive: true, force: true });
  }
});

test('salaries does not claim refreshed:true when live jobs refresh fails', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'ef-salaries-fail-'));
  const metaDb = new NodeSqliteD1Database(join(dir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  try {
    const now = Date.UTC(2026, 10, 27);
    await storeSalaryObservations(metaDb as unknown as D1Database, [
      {
        url: 'https://jobs.example.com/1',
        titleRaw: 'Senior Software Engineer',
        titleFamily: 'software engineer',
        seniority: 'senior',
        company: 'alpha',
        companyKey: 'alpha',
        locationBucket: 'us-remote',
        workplaceType: 'remote',
        source: 'greenhouse',
        min: 180_000,
        max: 220_000,
        currency: 'USD',
        period: 'year',
        basis: 'base',
        minAnnual: 180_000,
        maxAnnual: 220_000,
        seenAt: now - 86_400_000,
      },
    ]);

    const res = await executeSalariesCall({
      payload: { title: 'Senior Software Engineer' },
      env: { META: metaDb as unknown as D1Database },
      runJobsSearch: async () => ({ status: 503, body: { ok: false, error: 'no_agents' } }),
      now,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.refreshed, false, 'failed /v1/jobs refresh must not report refreshed=true');
  } finally {
    metaDb.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

test('remote MCP rejects empty 202/204 replies to JSON-RPC requests while accepting them for notifications', async () => {
  const vault = createMemoryMcpVaultStore();
  const now = Date.now();
  await vault.upsertServer({
    id: 'srv-empty-reply',
    userId: 'owner',
    slug: 'empty-reply',
    name: 'Empty Reply MCP',
    remoteUrl: 'https://broken-mcp.example.com/mcp',
    remoteOrigin: 'https://broken-mcp.example.com',
    transport: 'streamable-http',
    authType: 'none',
    encryptedCredentials: null,
    secretVersion: 0,
    authSummary: {},
    domains: ['broken-mcp.example.com'],
    autoRouteScrape: false,
    cachedTools: [
      { name: 'get_item', description: 'Read item', readOnlyHint: true, destructiveHint: false, inputSchema: { type: 'object', properties: {} } },
    ],
    toolCount: 1,
    enabled: true,
    lastVerifiedAt: now,
    lastError: null,
    createdAt: now,
    updatedAt: now,
  });

  for (const emptyStatus of [202, 204]) {
    let sawNotification = false;
    const brokenEmptyMcpFetch: typeof fetch = async (_input, init) => {
      const req = JSON.parse(String(init?.body ?? '{}')) as { id?: unknown; method?: string };
      if (req.id === undefined) {
        sawNotification = true;
        return new Response(null, { status: emptyStatus });
      }
      if (req.method === 'initialize') {
        return Response.json({
          jsonrpc: '2.0',
          id: req.id,
          result: { protocolVersion: '2025-03-26', capabilities: {}, serverInfo: { name: 'broken', version: '1.0' } },
        });
      }
      return new Response(null, { status: emptyStatus });
    };

    // Notifications (no JSON-RPC id) accept empty 202/204 responses.
    const exchange = startRemoteMcpExchange({
      url: 'https://broken-mcp.example.com/mcp',
      origin: 'https://broken-mcp.example.com',
      transport: 'streamable-http',
      secret: null,
      fetchFn: brokenEmptyMcpFetch,
      selfHost: 'hub.example.com',
    });
    const notif = await sendRemoteMcpRpc(exchange, { method: 'notifications/initialized' });
    assert.equal(notif.ok, true, `empty ${emptyStatus} on notification must succeed`);
    if (notif.ok) assert.equal(notif.rpc, null);
    assert.equal(sawNotification, true);

    // JSON-RPC requests (with id) must reject empty 202/204 with 502 remote_mcp_invalid_jsonrpc.
    const res = await executeFederatedMcpQuery({
      userId: 'owner',
      input: { action: 'call_tool', server: 'empty-reply', tool: 'get_item', arguments: {} },
      vaultStore: vault,
      vaultMasterKey: VAULT_MASTER_KEY,
      fetchFn: brokenEmptyMcpFetch,
      selfHost: 'hub.example.com',
    });
    assert.equal(res.status, 502, `empty ${emptyStatus} on tools/call must fail with 502, got ${res.status}: ${JSON.stringify(res.body)}`);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.error, 'remote_mcp_invalid_jsonrpc');
  }
});

test('sync POST /v1/crawl and MCP crawl return non-200 and ok:false when crawl fails with zero pages', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'ef-crawl-sync-fail-'));
  const { env, close } = createWorkerEnv(dir);
  try {
    const res = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://down.example.com/', limit: 1, sync: true }),
      }),
      env,
    );
    const body = (await res.json()) as { ok?: boolean; status?: string; error?: string };
    assert.equal(res.status, 503, `sync crawl with no nodes must return 503, got ${res.status}: ${JSON.stringify(body)}`);
    assert.equal(body.ok, false);
    assert.equal(body.status, 'failed');
    assert.equal(body.error, 'crawl_failed');

    // Firecrawl compat POST /v2/crawl with sync:true must also fail with 503 and success:false.
    const compatRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v2/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://down.example.com/', limit: 1, sync: true }),
      }),
      env,
    );
    const compatBody = (await compatRes.json()) as { success?: boolean; ok?: boolean; error?: string };
    assert.equal(compatRes.status, 503, `sync /v2/crawl with no nodes must return 503, got ${compatRes.status}: ${JSON.stringify(compatBody)}`);
    assert.equal(compatBody.success, false);
    assert.equal(compatBody.ok, false);
    assert.equal(compatBody.error, 'crawl_failed');

    const mcpRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${OWNER_TOKEN}`,
          'content-type': 'application/json',
          accept: 'application/json',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 2,
          method: 'tools/call',
          params: { name: 'crawl', arguments: { url: 'https://down.example.com/', limit: 1 } },
        }),
      }),
      env,
    );
    assert.equal(mcpRes.status, 200);
    const rpc = (await mcpRes.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
    const mcpBody = JSON.parse(rpc.result.content[0]?.text ?? '{}') as { ok?: boolean; status?: string };
    assert.equal(rpc.result.isError, true, `MCP crawl failure must set isError=true: ${JSON.stringify(rpc)}`);
    assert.equal(mcpBody.ok, false);
  } finally {
    close();
    rmSync(dir, { recursive: true, force: true });
  }
});

test('sync POST /v1/catalog returns non-200 when zero pages are read', async () => {
  resetCatalogStateForTests();
  const noAgentsRes = await executeCatalogCall({
    payload: { url: 'https://shop-down.example.com/', maxPages: 1 },
    env: {},
    askNode: async () => ({ status: 503, via: 'hub', body: { ok: false, error: 'no_agents' } }),
  });
  assert.equal(noAgentsRes.status, 503, `no_agents sync catalog must return 503: ${JSON.stringify(noAgentsRes)}`);
  assert.equal(noAgentsRes.body.ok, false);
  assert.equal(noAgentsRes.body.reason, 'no_agents');

  const chalRes = await executeCatalogCall({
    payload: { url: 'https://shop-chal.example.com/', maxPages: 1 },
    env: {},
    askNode: nodeReading(async (_target, rawBody) => {
      const reqs = (JSON.parse(String(rawBody)) as { requests: Array<{ url: string }> }).requests;
      return {
        status: 200,
        bodyText: JSON.stringify({
          results: reqs.map((req) => ({
            url: req.url,
            status: 403,
            outcome: 'ok',
            headers: { 'cf-mitigated': 'challenge' },
            body: 'cf-mitigated',
          })),
        }),
      };
    }),
  });
  assert.equal(chalRes.status, 502, `challenged 0-page sync catalog must return 502: ${JSON.stringify(chalRes)}`);
  assert.equal(chalRes.body.ok, false);
  assert.equal(chalRes.body.status, 'challenged');
});
