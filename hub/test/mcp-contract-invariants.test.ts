import assert from 'node:assert/strict';
import test from 'node:test';

import { handleMcpRequest } from '../src/mcp';
import { type McpServerDeps } from '../src/mcp-call';
import { createMemoryOAuthStore } from './support/stores.ts';

const OWNER_TOKEN = 'test-owner-secret-token-1234567890';
const MCP_URL = 'https://hub.example.com/mcp';

function makeFullDeps(): McpServerDeps {
  return {
    serverName: 'edgefetch-test',
    serverVersion: '1.0.0',
    ownerSecret: OWNER_TOKEN,
    oauthStore: createMemoryOAuthStore(),
    // Deliberately omit via/durationMs on listFleet, findExtractors, searchArtifact, searchCollection
    // so the test proves hub/src/mcp-tools.ts injects them automatically.
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    findExtractors: () => [{ id: 'pypi-project', name: 'PyPI' }],
    readArtifact: async (params) => {
      if (params.format === 'image') {
        return {
          ok: true,
          page: {
            via: 'hub',
            durationMs: 3,
            artifactId: params.blobSha256,
            format: 'image',
            mimeType: 'image/png',
            totalBytes: 8,
            _mcpImageData: 'iVBORw0KGgo=',
            _mcpImageMimeType: 'image/png',
          },
        };
      }
      return {
        ok: true,
        page: {
          via: 'hub',
          durationMs: 2,
          artifactId: params.blobSha256,
          content: 'hello world',
          offset: 0,
          limit: 100,
          totalChars: 11,
          hasMore: false,
        },
      };
    },
    searchArtifact: async () => ({
      ok: true,
      result: {
        artifactId: 'a'.repeat(64),
        totalMatches: 1,
        matches: [{ offset: 0, length: 5, text: 'hello' }],
      },
    }),
    searchCollection: async () => ({
      ok: true,
      hits: [{ url: 'https://edgefetch.dev/', title: 'EdgeFetch', snippet: 'snippet' }],
    }),
    executeFetch: async ({ body }) => {
      const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
      const reqs = parsed.requests ?? [{ id: 'mcp-1', url: 'https://example.com/' }];
      if (reqs.length === 1 && (reqs[0]?.url ?? '').includes('.invalid')) {
        const url = reqs[0]!.url!;
        return {
          status: 200,
          via: 'agent:node-1',
          stageTimingsMs: { dispatchMs: 120, hydrateR2Ms: 0, totalHubMs: 120 },
          bodyText: JSON.stringify({
            durationMs: 0,
            results: [{ id: reqs[0]?.id ?? 'mcp-1', url, outcome: 'dns_not_found', problem: 'domain does not exist (DNS NXDOMAIN)', durationMs: 0 }],
            summary: { total: 1, byOutcome: { dns_not_found: 1 } },
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:node-1',
        stageTimingsMs: { dispatchMs: 35, hydrateR2Ms: 2, totalHubMs: 37 },
        bodyText: JSON.stringify({
          durationMs: 12,
          results: reqs.map((r, i) => ({
            id: r.id ?? `mcp-${i + 1}`,
            url: r.url ?? 'https://example.com/',
            status: 200,
            outcome: 'ok',
            contentType: 'text/plain',
            etag: `"v${i + 1}"`,
            body: `ok body ${i + 1}`,
            durationMs: 12,
          })),
          summary: { total: reqs.length, byOutcome: { ok: reqs.length }, byStatus: { '200': reqs.length } },
        }),
      };
    },
    executeScrape: async ({ args }) => {
      if (String(args.url ?? '').includes('169.254.169.254')) {
        // Deliberately omit via/durationMs on SSRF refusal to prove hub/src/mcp.ts injects them on errors too.
        return {
          status: 403,
          body: { ok: false, outcome: 'blocked', blockedReason: 'ssrf', error: 'ssrf', retryable: false },
        };
      }
      return {
        status: 200,
        body: { ok: true, via: 'cache:r2-d1', cached: true, durationMs: 4, url: 'https://example.com/', markdown: '# Example' },
      };
    },
    executeExtract: async () => ({
      status: 200,
      body: { ok: true, via: 'agent:node-1', durationMs: 19, results: [{ url: 'https://example.com/', passages: [] }], failedResults: [] },
    }),
    executeInteract: async () => ({
      status: 200,
      body: { ok: true, via: 'agent:node-1', durationMs: 44, url: 'https://example.com/', finalUrl: 'https://example.com/', actions: [] },
    }),
    executeMap: async () => ({
      status: 200,
      body: { ok: true, via: 'agent:node-1', durationMs: 21, url: 'https://example.com/', urls: ['https://example.com/'], total: 1 },
    }),
    // Deliberately omit via/durationMs on crawl, company, catalog, agent, discoverMcps, and queryMcp
    // so the test proves hub/src/mcp.ts callTool normalizes the MCP envelope for every tool.
    executeCrawl: async () => ({
      status: 200,
      body: { ok: true, status: 'completed', limit: 2, pages: [] },
    }),
    executeSearch: async () => ({
      status: 200,
      body: { ok: true, via: 'cache:d1(edge-map+serper+brave)', cached: true, durationMs: 11, results: [] },
    }),
    executeJobs: async () => ({
      status: 200,
      body: { ok: true, via: 'agent:node-1', durationMs: 33, coverage: 'full', jobs: [] },
    }),
    executeCompany: async () => ({
      status: 200,
      body: { ok: true, domain: 'example.com' },
    }),
    executeSalaries: async () => ({
      status: 200,
      body: { ok: true, via: 'hub', durationMs: 8, matched: 0, midpoint: null },
    }),
    executeCatalog: async ({ args }) => {
      if (String(args.url ?? '').includes('non-storefront.example')) {
        return {
          status: 502,
          body: {
            ok: false,
            status: 'partial',
            platform: 'unknown',
            reason: 'unsupported_storefront',
            emptyReason: 'unsupported_storefront',
            products: 0,
            via: 'hub',
            durationMs: 18,
          },
        };
      }
      return {
        status: 200,
        body: { ok: true, durationMs: 52, products: [] },
      };
    },
    executeAgent: async () => ({
      status: 200,
      body: { ok: true, answer: 'done', sources: [] },
    }),
    discoverMcps: async () => ({
      status: 200,
      body: { ok: true, servers: [] },
    }),
    executeQueryMcp: async () => ({
      status: 200,
      body: { ok: true, servers: [] },
    }),
  };
}

async function rpcCall(deps: McpServerDeps, method: string, params?: Record<string, unknown>) {
  const res = await handleMcpRequest(
    new Request(MCP_URL, {
      method: 'POST',
      headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method, ...(params ? { params } : {}) }),
    }),
    new URL(MCP_URL),
    deps,
  );
  assert.equal(res.status, 200, `MCP ${method} must return HTTP 200`);
  return (await res.json()) as { result?: Record<string, unknown>; error?: unknown };
}

function assertPortableSchema(node: unknown, path: string): void {
  if (!node || typeof node !== 'object' || Array.isArray(node)) return;
  const obj = node as Record<string, unknown>;
  assert.ok(!Array.isArray(obj.type), `${path}: JSON Schema type arrays are rejected by strict LLM providers`);
  for (const forbidden of ['$ref', '$defs', 'oneOf', 'not']) {
    assert.equal(obj[forbidden], undefined, `${path}: ${forbidden} is unsupported by strict provider validators`);
  }
  if (obj.type === 'array') {
    assert.ok(obj.items && typeof obj.items === 'object', `${path}: array schema must declare items`);
  }
  if (Array.isArray(obj.required)) {
    const props = (obj.properties && typeof obj.properties === 'object' ? obj.properties : {}) as Record<string, unknown>;
    for (const reqKey of obj.required) {
      assert.ok(typeof reqKey === 'string' && reqKey in props, `${path}: required field "${String(reqKey)}" missing from properties`);
    }
  }
  if (obj.properties && typeof obj.properties === 'object') {
    for (const [k, v] of Object.entries(obj.properties as Record<string, unknown>)) {
      assertPortableSchema(v, `${path}.properties.${k}`);
    }
  }
  if (obj.items) assertPortableSchema(obj.items, `${path}.items`);
  if (Array.isArray(obj.anyOf)) {
    obj.anyOf.forEach((branch, i) => assertPortableSchema(branch, `${path}.anyOf[${i}]`));
  }
}

function findInternalKeys(val: unknown, path = '$', found: string[] = []): string[] {
  if (!val || typeof val !== 'object') return found;
  if (Array.isArray(val)) {
    val.forEach((item, i) => findInternalKeys(item, `${path}[${i}]`, found));
    return found;
  }
  for (const [k, v] of Object.entries(val as Record<string, unknown>)) {
    const next = `${path}.${k}`;
    if (k.startsWith('_')) found.push(next);
    findInternalKeys(v, next, found);
  }
  return found;
}

test('MCP tools/list exposes all 20 tools with strict cross-provider JSON Schemas', async () => {
  const deps = makeFullDeps();
  const rpc = await rpcCall(deps, 'tools/list');
  assert.equal(rpc.error, undefined);
  const tools = (rpc.result?.tools ?? []) as Array<{ name: string; description?: string; inputSchema?: Record<string, unknown> }>;
  assert.equal(tools.length, 20, `expected 20 canonical MCP tools, got ${tools.length}`);
  for (const tool of tools) {
    assert.ok(typeof tool.name === 'string' && tool.name.length > 0);
    assert.ok(typeof tool.description === 'string' && tool.description.length > 10, `${tool.name} needs a clear description`);
    assert.ok(tool.inputSchema && tool.inputSchema.type === 'object', `${tool.name} inputSchema must be type: object`);
    assert.ok(tool.inputSchema.properties && typeof tool.inputSchema.properties === 'object', `${tool.name} must declare properties`);
    assertPortableSchema(tool.inputSchema, tool.name);
  }
});

test('MCP tools/call covers all 20 canonical tools with via, durationMs floors, native image strip, and zero _* leaks', async () => {
  const deps = makeFullDeps();
  const listRpc = await rpcCall(deps, 'tools/list');
  const listedNames = new Set(((listRpc.result?.tools ?? []) as Array<{ name: string }>).map((t) => t.name));

  const cases: Array<{
    name: string;
    args: Record<string, unknown>;
    expectError?: boolean;
    expectErrorCode?: string;
    expectRetryable?: boolean;
    expectNoErrorField?: boolean;
    expectSingleBlock?: boolean;
    minDurationMs?: number;
    expectImageBlock?: boolean;
  }> = [
    { name: 'list_agents', args: {} },
    { name: 'find_extractors', args: { query: 'pypi', limit: 3 } },
    { name: 'read_artifact', args: { artifactId: 'a'.repeat(64) } },
    { name: 'read_artifact', args: { artifactId: 'a'.repeat(64), format: 'image' }, expectImageBlock: true },
    { name: 'search_artifact', args: { artifactId: 'a'.repeat(64), text: 'hello' } },
    { name: 'search_collection', args: { collectionId: 'docs', query: 'edgefetch' } },
    { name: 'fetch_url', args: { url: 'https://example.com/' }, minDurationMs: 37 },
    { name: 'fetch_url', args: { url: 'https://definitely-does-not-exist.invalid/' }, expectError: true, minDurationMs: 120 },
    { name: 'fetch_url', args: { url: 'https://example.com/', respectRobots: false }, expectError: true, expectErrorCode: 'robots_required', expectRetryable: false, expectSingleBlock: true },
    { name: 'fetch_batch', args: { urls: ['https://example.com/1', 'https://example.com/2'] }, minDurationMs: 37 },
    { name: 'scrape', args: { url: 'https://example.com/' } },
    { name: 'scrape', args: { url: 'http://169.254.169.254/latest/meta-data/' }, expectError: true },
    { name: 'scrape', args: { url: 'https://example.com/', respectRobots: false }, expectError: true, expectErrorCode: 'robots_required', expectRetryable: false, expectSingleBlock: true },
    { name: 'scrape', args: { url: 'https://example.com/', respectRobots: 'false' }, expectError: true, expectErrorCode: 'robots_required', expectRetryable: false, expectSingleBlock: true },
    { name: 'extract', args: { urls: ['https://example.com/'] } },
    { name: 'interact', args: { url: 'https://example.com/', actions: [{ type: 'click', text: 'Next' }] } },
    { name: 'map', args: { url: 'https://example.com/' } },
    { name: 'crawl', args: { url: 'https://example.com/', limit: 2 } },
    { name: 'search', args: { query: 'site:edgefetch.dev adapters', maxResults: 5 } },
    { name: 'jobs', args: { query: 'engineer', company: 'Example' } },
    { name: 'company', args: { domain: 'example.com' } },
    { name: 'salaries', args: { title: 'Software Engineer' } },
    { name: 'catalog', args: { url: 'https://example.com/' } },
    { name: 'catalog', args: { url: 'https://non-storefront.example/' }, expectError: false, expectRetryable: false, expectNoErrorField: true },
    { name: 'agent', args: { prompt: 'Summarize', urls: ['https://example.com/'] } },
    { name: 'discover_mcps', args: { query: 'docs' } },
    { name: 'query_mcp', args: { action: 'list_connected' } },
  ];

  // Guarantee exact 1:1 coverage of all 20 canonical tools advertised by tools/list.
  const testedNames = new Set(cases.map((c) => c.name));
  assert.deepEqual([...testedNames].sort(), [...listedNames].sort(), 'cases must cover every tool advertised by tools/list');

  for (const tc of cases) {
    const rpc = await rpcCall(deps, 'tools/call', { name: tc.name, arguments: tc.args });
    assert.equal(rpc.error, undefined, `${tc.name} returned JSON-RPC error: ${JSON.stringify(rpc.error)}`);
    const result = rpc.result as { isError?: boolean; content?: Array<{ type: string; text?: string; data?: string; mimeType?: string }> };
    if (tc.expectError) {
      assert.equal(result.isError, true, `${tc.name} expected isError=true`);
    } else {
      assert.notEqual(result.isError, true, `${tc.name} unexpected isError=true: ${JSON.stringify(result)}`);
    }
    const textBlock = result.content?.find((b) => b.type === 'text' && typeof b.text === 'string');
    assert.ok(textBlock?.text, `${tc.name} missing text content block`);
    let rawJson = textBlock.text.trim();
    if (tc.name === 'discover_mcps' || tc.name === 'query_mcp') {
      const m = /^<untrusted[^>]*>\s*([\s\S]*?)\s*<\/untrusted[^>]*>$/.exec(rawJson);
      assert.ok(m, `${tc.name} must wrap external MCP output in <untrusted...> tags`);
      rawJson = m[1]!.trim();
      const fence = /^```[a-z]*\r?\n([\s\S]*?)\r?\n```$/.exec(rawJson);
      if (fence) rawJson = fence[1]!.trim();
    }
    const payload = JSON.parse(rawJson) as Record<string, unknown>;
    assert.ok(typeof payload.via === 'string' && payload.via.length > 0, `${tc.name} missing top-level via: ${textBlock.text}`);
    const minDur = tc.minDurationMs ?? 0;
    assert.ok(
      typeof payload.durationMs === 'number' && Number.isFinite(payload.durationMs) && payload.durationMs >= minDur,
      `${tc.name} durationMs=${String(payload.durationMs)} must be >= ${minDur}: ${textBlock.text}`,
    );
    if (tc.expectImageBlock) {
      const imgBlock = result.content?.find((b) => b.type === 'image');
      assert.equal(imgBlock?.mimeType, 'image/png', `${tc.name} missing native image/png MCP content block`);
      assert.equal(imgBlock?.data, 'iVBORw0KGgo=', `${tc.name} image block data mismatch`);
    }
    if (tc.expectSingleBlock) {
      assert.equal(result.content?.length, 1, `${tc.name} expected single content block (no unknown-arg warning), got ${JSON.stringify(result.content)}`);
    }
    if (tc.expectErrorCode !== undefined) {
      assert.equal(payload.error, tc.expectErrorCode, `${tc.name} expected error=${tc.expectErrorCode}, got ${textBlock.text}`);
    }
    if (tc.expectRetryable !== undefined) {
      assert.equal(payload.retryable, tc.expectRetryable, `${tc.name} expected retryable=${String(tc.expectRetryable)}, got ${textBlock.text}`);
    }
    if (tc.expectNoErrorField) {
      assert.equal(payload.error, undefined, `${tc.name} must not emit error field, got ${textBlock.text}`);
      assert.equal(payload.ok, true, `${tc.name} expected ok=true, got ${textBlock.text}`);
    }
    const leaked = findInternalKeys(payload);
    assert.deepEqual(leaked, [], `${tc.name} leaked internal _* keys: ${leaked.join(', ')}`);
  }
});
