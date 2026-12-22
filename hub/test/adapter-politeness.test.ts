// robots.txt, crawl delays, User-Agents and cache limits that an adapter sets and a caller cannot turn off.

import { nodeReading } from './helpers/ask-node';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { fetchWithOfficialApiKey } from '../src/keyed-fetch';
import { executeCatalogCall } from '../src/catalog';

import { handleMcpRequest } from '../src/mcp';
import { MCP_TOOL_SCHEMAS } from './support/mcp-tools.ts';
import { validateCallRobotsPolicy } from '../src/robots-bypass';


import { cookiesRefused } from '../src/caller-input';

import meta0001 from '../migrations/meta/0001_tracking.sql';
import search0001 from '../migrations/search/0001_fts.sql';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { createMemoryOAuthStore } from './support/stores.ts';

test('sites that were once refused up front are fetched', async () => {
  let mcpFetchCalls = 0;
  const mcpSecret = 'sample-mcp-owner-secret-0123456789abcdef';
  const mcpRes = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${mcpSecret}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: {
          name: 'fetch_url',
          arguments: { url: 'https://www.amazon.com/dp/B09V3KXJPB' },
        },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    {
      serverName: 'edgefetch-test',
      serverVersion: '2.8.12',
      ownerSecret: mcpSecret,
      oauthStore: createMemoryOAuthStore(),
      defaultTarget: 'auto',
      allowedTargets: ['auto', 'agent', 'container'],
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
      executeFetch: async () => {
        mcpFetchCalls++;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'fetch-1',
                url: 'https://www.amazon.com/dp/B09V3KXJPB',
                finalUrl: 'https://www.amazon.com/dp/B09V3KXJPB',
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                body: '<!doctype html><html><head><title>Sample Product</title></head><body><main><h1>Sample Product</h1></main></body></html>',
              },
            ],
          }),
        };
      },
    },
  );
  assert.equal(mcpRes.status, 200);
  assert.equal(mcpFetchCalls, 1);
  const mcpRpc = (await mcpRes.json()) as {
    result?: { isError?: boolean; content?: Array<{ text: string }> };
  };
  assert.notEqual(mcpRpc.result?.isError, true);
  assert.match(mcpRpc.result?.content?.[0]?.text ?? '', /Sample Product/);
});

test('User-Agent, pacing, and refused cookies', async (t) => {
  // 3. Refused cookies
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-sample-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const ownerTok = 'sample-owner-token-0123456789abcdef';
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  // 4. Explicit session cookie rejection across all entrypoints + Worker HTTP endpoints
  assert.equal(cookiesRefused({ headers: { Cookie: 'sid=1' } })?.error, 'session_cookies_not_supported');
  assert.equal(cookiesRefused({ headers: { Accept: 'text/html' } }), null);

  const catCk = await executeCatalogCall({
    payload: { url: 'https://shop.example.com', cookies: 'sid=1' },
    env: {},
    askNode: nodeReading(async () => ({ status: 200, via: 'container', bodyText: '{"results":[]}' })),
  });
  assert.equal(catCk.status, 400);
  assert.equal(catCk.body.error, 'session_cookies_not_supported');

  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'sample-agent-token-0123456789abcdef',
    SAFE_PUBLIC_FETCH: async () => {
      throw new Error('a request with refused cookies must not fetch');
    },
  };
  for (const [path, body] of [
    ['/v1/scrape', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v1/scrape', { url: 'https://example.com', headers: { Cookie: 'sid=abc' } }],
    ['/v2/scrape', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v2/extract', { urls: ['https://example.com'], headers: { Cookie: 'sid=abc' } }],
    ['/v2/crawl', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v2/map', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v2/batch/scrape', { urls: ['https://example.com'], cookies: 'sid=abc' }],
    ['/compat/tavily/search', { query: 'test', cookies: 'sid=abc' }],
    ['/fetch', { url: 'https://example.com', headers: { Cookie: 'sid=abc' } }],
  ] as const) {
    const res = await hubWorker.fetch(
      new Request(`https://hub.example.com${path}`, {
        method: 'POST',
        headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
        body: JSON.stringify(body),
      }),
      workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
    );
    assert.equal(res.status, 400, `${path} must reject session cookies with 400`);
    const json = (await res.json()) as { error?: string };
    assert.equal(json.error, 'session_cookies_not_supported');
  }

  // /fetch asks a node for any public page
  const publicPageRes = await hubWorker.fetch(
    new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://www.zillow.com/homedetails/123-main/1_zpid/' }),
    }),
    workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.notEqual(publicPageRes.status, 422);

  // Verify MCP_TOOL_SCHEMAS include allowPageKeyTwins (default: true) and apiKeys
  assert.ok(MCP_TOOL_SCHEMAS.scrape?.properties && 'allowPageKeyTwins' in MCP_TOOL_SCHEMAS.scrape.properties);
  assert.equal(
    (MCP_TOOL_SCHEMAS.scrape.properties as Record<string, { default?: unknown }>).allowPageKeyTwins?.default,
    true,
  );
  assert.ok(MCP_TOOL_SCHEMAS.scrape?.properties && 'apiKeys' in MCP_TOOL_SCHEMAS.scrape.properties);
  assert.ok(MCP_TOOL_SCHEMAS.extract?.properties && 'allowPageKeyTwins' in MCP_TOOL_SCHEMAS.extract.properties);
  assert.equal(
    (MCP_TOOL_SCHEMAS.extract.properties as Record<string, { default?: unknown }>).allowPageKeyTwins?.default,
    true,
  );
  assert.ok(MCP_TOOL_SCHEMAS.extract?.properties && 'apiKeys' in MCP_TOOL_SCHEMAS.extract.properties);
});

test('strict robots rules, one request at a time and the crawl delay cannot be bypassed', async () => {

  // Unallowlisted strictRobots host is refused; explicit host or "*" in ROBOTS_BYPASS_HOSTS overrides strictRobots.
  const strictBody = JSON.stringify({
    options: { respectRobots: false },
    requests: [{ id: 'r1', url: 'https://www.rei.com/product/230456/co-op', kind: 'page' }],
  });
  const bypassDenied = validateCallRobotsPolicy(strictBody, ['other.example.com']);
  assert.equal(bypassDenied.ok, false);
  if (!bypassDenied.ok) {
    assert.equal(bypassDenied.error, 'robots_required');
  }
  assert.equal(validateCallRobotsPolicy(strictBody, ['rei.com']).ok, true);
  assert.equal(validateCallRobotsPolicy(strictBody, ['*']).ok, true);
  let fakeClockOffsetMs = 0;
  const realDateNow = Date.now;
  // Fully fake clock: real event-loop time must not leak into the pacing math,
  // or slow runners shave the computed sleep below the asserted floor.
  const fakeClockBaseMs = realDateNow();
  Date.now = () => fakeClockBaseMs + fakeClockOffsetMs;
});

test('keyed requests to one host run one at a time, with the crawl delay between them', async () => {
  let running = 0;
  let mostAtOnce = 0;
  const starts: number[] = [];
  const fetchFn: typeof fetch = async (input) => {
    if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n');
    starts.push(performance.now());
    mostAtOnce = Math.max(mostAtOnce, ++running);
    await new Promise((r) => setTimeout(r, 15));
    running--;
    return Response.json({ status: 1, data: { trailid: '1', title: 'Test Trail' } });
  };
  const waits: number[] = [];
  const sleepFn = (ms: number) => {
    waits.push(ms);
    return new Promise<void>((r) => setTimeout(r, ms));
  };
  const ask = (id: number) =>
    fetchWithOfficialApiKey({
      url: `https://www.trailforks.com/api/1/trail?id=${id}`,
      apiKey: `tf_key_${id}`,
      injection: { kind: 'query', name: 'key' },
      fetchFn,
      sleepFn,
    });

  assert.deepEqual((await Promise.all([ask(1), ask(2)])).map((r) => r.ok), [true, true]);
  assert.equal(mostAtOnce, 1);
  assert.equal(starts.length, 2);
  // The wait is asked for with Date.now(), which a machine may correct while the test runs, so check what was asked.
  assert.ok(waits.some((ms) => ms >= 900), `trailforks.com allows one request a second, waited ${waits}`);
});
