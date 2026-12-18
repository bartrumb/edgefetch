import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { handleMcpRequest } from '../src/mcp';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import search0001 from '../migrations/search/0001_fts.sql';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { createMemoryOAuthStore } from './support/stores.ts';

test('session cookies are refused on every REST, compatibility and MCP entry point', async (t) => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-cookies-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const ownerTok = 'wave2a-cookie-owner-token-0123456789abcd';
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'wave2a-cookie-agent-token-0123456789abcd',
    SAFE_PUBLIC_FETCH: async () => {
      throw new Error('Cookie-rejected HTTP endpoints must not perform any fetch');
    },
  };

  const routesToVerify: Array<[string, Record<string, unknown>]> = [
    ['/compat/tavily/map', { url: 'https://example.com/' }],
    ['/v2/search', { query: 'edgefetch' }],
    ['/v1/map', { url: 'https://example.com/' }],
    ['/v1/search', { query: 'edgefetch' }],
    ['/v1/crawl', { url: 'https://example.com/' }],
    ['/v1/interact', { url: 'https://example.com/', actions: [{ type: 'click', selector: '#go' }] }],
    ['/v1/batch/scrape', { urls: ['https://example.com/'] }],
    ['/v1/agent', { prompt: 'Summarize example.com', urls: ['https://example.com/'] }],
    ['/v1/jobs', { query: 'rust', urls: ['https://jobs.ashbyhq.com/linear'] }],
  ];

  for (const [path, basePayload] of routesToVerify) {
    for (const cookieVariant of [
      { headers: { cOoKiE: 'sid=abc' } },
      { cookies: 'sid=abc' },
    ]) {
      const res = await hubWorker.fetch(
        new Request(`https://hub.example.com${path}`, {
          method: 'POST',
          headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
          body: JSON.stringify({ ...basePayload, ...cookieVariant }),
        }),
        workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
      );
      assert.equal(res.status, 400, `${path} must return 400 for ${JSON.stringify(cookieVariant)}`);
      const json = (await res.json()) as { error?: string };
      assert.equal(json.error, 'session_cookies_not_supported', `${path} must return session_cookies_not_supported`);
    }
  }

  // MCP tools: interact, map, crawl, search, jobs, agent
  const mcpSecret = 'wave2a-mcp-cookie-secret-0123456789abcdef';
  for (const [toolName, baseArgs] of [
    ['interact', { url: 'https://example.com/', actions: [{ type: 'click', selector: '#go' }] }],
    ['map', { url: 'https://example.com/' }],
    ['crawl', { url: 'https://example.com/' }],
    ['search', { query: 'edgefetch' }],
    ['jobs', { query: 'rust' }],
    ['agent', { prompt: 'Find docs', urls: ['https://example.com/'] }],
  ] as const) {
    for (const cookieVariant of [
      { headers: { cOoKiE: 'sid=abc' } },
      { cookies: 'sid=abc' },
    ]) {
      const mcpRes = await handleMcpRequest(
        new Request('https://hub.example.com/mcp', {
          method: 'POST',
          headers: { authorization: `Bearer ${mcpSecret}`, 'content-type': 'application/json' },
          body: JSON.stringify({
            jsonrpc: '2.0',
            id: 1,
            method: 'tools/call',
            params: {
              name: toolName,
              arguments: { ...baseArgs, ...cookieVariant },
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
            throw new Error(`MCP ${toolName} cookie block must not fetch`);
          },
          executeInteract: async () => {
            throw new Error(`MCP interact cookie block must not run executeInteract`);
          },
          executeMap: async () => {
            throw new Error(`MCP map cookie block must not run executeMap`);
          },
          executeCrawl: async () => {
            throw new Error(`MCP crawl cookie block must not run executeCrawl`);
          },
          executeSearch: async () => {
            throw new Error(`MCP search cookie block must not run executeSearch`);
          },
          executeJobs: async () => {
            throw new Error(`MCP jobs cookie block must not run executeJobs`);
          },
          executeAgent: async () => {
            throw new Error(`MCP agent cookie block must not run executeAgent`);
          },
        },
      );
      assert.equal(mcpRes.status, 200);
      const rpc = (await mcpRes.json()) as {
        result?: { isError?: boolean; content?: Array<{ text: string }> };
      };
      assert.equal(rpc.result?.isError, true, `MCP ${toolName} must reject cookies with isError: true`);
      assert.match(
        rpc.result?.content?.[0]?.text ?? '',
        /"error": "session_cookies_not_supported"/,
        `MCP ${toolName} must return session_cookies_not_supported`,
      );
    }
  }
});
