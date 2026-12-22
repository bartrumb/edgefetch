// MCP sessions across a hub redeploy.
//
// A client initializes, caches tools/list, and keeps calling tools for days. A deploy replaces the Worker isolate and
// the Durable Object's in-memory state, so nothing the hub remembered about that client survives. The hub must still
// run every tool it lists for such a client (it is stateless), and a tool name it does not have (renamed or removed
// by the deploy) must get a JSON-RPC error that says to re-initialize, never a bare "Unknown tool: <name>" result.
import assert from 'node:assert/strict';
import test from 'node:test';
import { capturedFixtureResponse } from './helpers/captured-fixtures.ts';
import hubWorker from './helpers/worker-with-node.ts';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks.ts';

const OWNER = 'redeploy-owner-secret-0123456789abcdef';

/** One "deployment": fresh DO storage and a fresh env, as after `wrangler deploy`. */
function deployment() {
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const safeFetch: typeof fetch = async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input));
    if (url.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
    }
    return capturedFixtureResponse('planetscale-careers-html');
  };
  const env = {
    AGENT_HUB: coordinator.asNamespace(),
    CALLER_TOKEN: OWNER,
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    SAFE_FETCH: safeFetch,
    SAFE_PUBLIC_FETCH: safeFetch,
  };
  const pending: Promise<unknown>[] = [];
  const ctx = { waitUntil: (p: Promise<unknown>) => pending.push(Promise.resolve(p).catch(() => undefined)), passThroughOnException() {} };
  return {
    async rpc(body: Record<string, unknown>, extraHeaders: Record<string, string> = {}) {
      const res = await hubWorker.fetch(
        new Request('https://hub.example.com/mcp', {
          method: 'POST',
          headers: {
            authorization: `Bearer ${OWNER}`,
            accept: 'application/json, text/event-stream',
            'content-type': 'application/json',
            ...extraHeaders,
          },
          body: JSON.stringify(body),
        }),
        env as never,
        ctx as never,
      );
      const text = await res.text();
      while (pending.length > 0) await Promise.all(pending.splice(0, pending.length));
      const data = text.trim().startsWith('event:') || text.trim().startsWith('data:')
        ? text.split('\n').find((l) => l.startsWith('data:'))!.slice(5)
        : text;
      return { status: res.status, headers: res.headers, json: JSON.parse(data) as Record<string, any> };
    },
    close: () => coordinator.close(),
  };
}

test('a session from before a redeploy still runs every listed tool', async () => {
  const before = deployment();
  let toolNames: string[];
  let sessionHeaders: Record<string, string>;
  try {
    const init = await before.rpc({
      jsonrpc: '2.0',
      id: 1,
      method: 'initialize',
      params: { protocolVersion: '2025-03-26', capabilities: {}, clientInfo: { name: 'long-lived-client', version: '1.0' } },
    });
    assert.equal(init.status, 200);
    sessionHeaders = { 'mcp-protocol-version': String(init.json.result.protocolVersion) };
    const sid = init.headers.get('mcp-session-id');
    if (sid) sessionHeaders['mcp-session-id'] = sid;
    const list = await before.rpc({ jsonrpc: '2.0', id: 2, method: 'tools/list' }, sessionHeaders);
    toolNames = (list.json.result.tools as Array<{ name: string }>).map((t) => t.name);
    assert.ok(toolNames.includes('jobs'), 'jobs is listed before the deploy');
  } finally {
    before.close();
  }

  // Redeploy: new isolate state and new DO storage. The client does not re-initialize and replays its old session
  // headers, including a session id the new deployment never issued.
  const after = deployment();
  try {
    const call = await after.rpc(
      { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'jobs', arguments: { company: 'Example Co' } } },
      { ...sessionHeaders, 'mcp-session-id': sessionHeaders['mcp-session-id'] ?? 'pre-deploy-session-0001' },
    );
    assert.equal(call.status, 200);
    assert.equal(call.json.error, undefined, `jobs must run after a redeploy, got ${JSON.stringify(call.json.error)}`);
    const text = String(call.json.result?.content?.[0]?.text ?? '');
    assert.doesNotMatch(text, /Unknown tool/i, 'a listed tool must never come back as "Unknown tool" after a redeploy');

    const relisted = await after.rpc({ jsonrpc: '2.0', id: 4, method: 'tools/list' }, sessionHeaders);
    assert.deepEqual(
      (relisted.json.result.tools as Array<{ name: string }>).map((t) => t.name),
      toolNames,
      'the redeployed hub lists the same tools to the same caller',
    );
  } finally {
    after.close();
  }
});

test('a tool the new version lacks gets an error that asks to initialize again', async () => {
  const after = deployment();
  try {
    // e.g. a tool the client cached from an older build that this build renamed or removed.
    const call = await after.rpc(
      { jsonrpc: '2.0', id: 5, method: 'tools/call', params: { name: 'call_connected_mcp', arguments: {} } },
      { 'mcp-protocol-version': '2025-03-26', 'mcp-session-id': 'pre-deploy-session-0002' },
    );
    assert.equal(call.status, 200);
    assert.equal(call.json.result, undefined, 'an unknown tool is a protocol error, not a tool result');
    assert.equal(call.json.error?.code, -32602);
    assert.match(String(call.json.error?.message), /re-?initialize/i);
    assert.equal(call.json.error?.data?.error, 'unknown_tool');
    assert.equal(call.json.error?.data?.tool, 'call_connected_mcp');
    assert.equal(call.json.error?.data?.reinitialize, true);
    assert.ok((call.json.error?.data?.tools as string[]).includes('jobs'), 'the error lists the tools this build has');
  } finally {
    after.close();
  }
});
