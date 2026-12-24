import assert from 'node:assert/strict';
import test from 'node:test';

import { startOrExecuteAgentCall } from '../src/agent-runner.ts';
import { readArtifactPage, searchArtifact } from '../src/artifact-read.ts';
import { handleMcpRequest } from '../src/mcp.ts';
import type { McpServerDeps } from '../src/mcp-call.ts';
import { r2DerivedKey, SCRAPE_PIPELINE_VERSION, writeArtifactToR2 } from '../src/storage.ts';
import { HUB_VERSION } from '../src/update-check.ts';
import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job.ts';
import { executeSalariesCall } from '../src/salaries.ts';
import { executeSearchCall } from '../src/web-search.ts';
import { callCoreWasm } from '../src/wasm-bridge.ts';
import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { nodeReading } from './helpers/ask-node.ts';
import { buildCanonicalMcpToolSchemas } from './support/mcp-tools.ts';
import { createMemoryOAuthStore } from './support/stores.ts';

/**
 * Simulates the ChatGPT MCP connector result unwrapper: when result.content[0].text
 * parses as a JSON object carrying a top-level "content" key (colliding with
 * MCP CallToolResult.content: ContentBlock[]), the unwrapper treats that object as
 * a nested CallToolResult and collapses non-array "content" payloads to {}.
 */
function simulateChatGptMcpBridge(rpcResult: {
  content?: Array<{ type: string; text?: string }>;
  structuredContent?: Record<string, unknown>;
  isError?: boolean;
}): Record<string, unknown> {
  const firstText = rpcResult.content?.[0]?.text ?? '';
  if (!firstText) return {};
  let parsed: unknown;
  try {
    parsed = JSON.parse(firstText);
  } catch {
    if (rpcResult.structuredContent && typeof rpcResult.structuredContent === 'object') {
      return rpcResult.structuredContent;
    }
    return { _rawText: firstText };
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
  const obj = parsed as Record<string, unknown>;
  if ('content' in obj) {
    if (obj.structuredContent && typeof obj.structuredContent === 'object' && !Array.isArray(obj.structuredContent)) {
      return obj.structuredContent as Record<string, unknown>;
    }
    if (Array.isArray(obj.content)) {
      const textBlock = obj.content.find(
        (b): b is { type: string; text: string } => Boolean(b && typeof b === 'object' && (b as { type?: unknown }).type === 'text'),
      );
      if (textBlock) return { _rawText: textBlock.text };
    }
    return {};
  }
  return obj;
}

function createMemoryR2Bucket(): R2Bucket {
  const store = new Map<string, { bytes: Uint8Array; customMetadata?: Record<string, string>; uploaded: Date }>();
  return {
    async put(key: string, value: unknown, options?: { customMetadata?: Record<string, string> }) {
      const bytes =
        typeof value === 'string'
          ? new TextEncoder().encode(value)
          : value instanceof Uint8Array
            ? new Uint8Array(value)
            : value instanceof ArrayBuffer
              ? new Uint8Array(value)
              : value instanceof ReadableStream
                ? new Uint8Array(await new Response(value).arrayBuffer())
                : new Uint8Array(0);
      store.set(key, { bytes, ...(options?.customMetadata ? { customMetadata: options.customMetadata } : {}), uploaded: new Date() });
      return { key, size: bytes.byteLength } as unknown as R2Object;
    },
    async get(key: string) {
      const hit = store.get(key);
      if (!hit) return null;
      return {
        key,
        size: hit.bytes.byteLength,
        uploaded: hit.uploaded,
        customMetadata: hit.customMetadata ?? {},
        get body() {
          return new Response(hit.bytes).body;
        },
        async arrayBuffer() {
          return hit.bytes.buffer.slice(hit.bytes.byteOffset, hit.bytes.byteOffset + hit.bytes.byteLength);
        },
      } as unknown as R2ObjectBody;
    },
    async head(key: string) {
      const hit = store.get(key);
      return hit ? ({ key, size: hit.bytes.byteLength, uploaded: hit.uploaded, customMetadata: hit.customMetadata ?? {} } as unknown as R2Object) : null;
    },
  } as unknown as R2Bucket;
}

const OWNER_SECRET = 'mcp-conformance-owner-secret-token-298';

async function callMcp(
  deps: McpServerDeps,
  name: string,
  args: Record<string, unknown>,
  version = '2025-11-25',
): Promise<{
  rpc: { result?: { isError?: boolean; content: Array<{ type: string; text: string }>; structuredContent?: Record<string, unknown> }; error?: unknown };
  unwrapped: Record<string, unknown>;
}> {
  const headers: Record<string, string> = {
    authorization: `Bearer ${OWNER_SECRET}`,
    'content-type': 'application/json',
    'mcp-protocol-version': version,
  };
  if (version === '2026-07-28') {
    headers['mcp-method'] = 'tools/call';
    headers['mcp-name'] = name;
  }
  const res = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers,
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
    }),
    new URL('https://hub.example.com/mcp'),
    deps,
  );
  assert.equal(res.status, 200, `tool=${name} version=${version} returned HTTP ${res.status}`);
  const rpc = (await res.json()) as {
    result?: { isError?: boolean; content: Array<{ type: string; text: string }>; structuredContent?: Record<string, unknown> };
    error?: unknown;
  };
  assert.equal(rpc.error, undefined, `tool=${name} returned JSON-RPC error: ${JSON.stringify(rpc.error)}`);
  assert.ok(rpc.result, `tool=${name} missing result`);
  assert.notEqual(rpc.result.isError, true, `tool=${name} returned isError=true: ${rpc.result.content?.[0]?.text}`);
  return { rpc, unwrapped: simulateChatGptMcpBridge(rpc.result) };
}

test('MCP provider conformance: all 20 tools serialize cleanly and survive ChatGPT bridge unwrapping', async () => {
  const bucket = createMemoryR2Bucket();
  const rawJson = JSON.stringify({ slideshow: { author: 'Yours Truly', title: 'Sample Slide Show' } }, null, 2);
  const storedRaw = await writeArtifactToR2({ bucket, rawBytes: new TextEncoder().encode(rawJson) });

  const ok = (body: Record<string, unknown>) => async () => ({ status: 200, body });
  const deps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: HUB_VERSION,
    ownerSecret: OWNER_SECRET,
    oauthStore: createMemoryOAuthStore(),
    listFleet: async () => ({
      connected: 1,
      agents: [{ siteId: 'node-x86', browserSandbox: 'off', capabilities: ['browser-v1'] }],
      affinities: [],
    }),
    executeFetch: async () => ({
      status: 200,
      via: 'agent:node-x86',
      bodyText: JSON.stringify({
        ok: true,
        results: [{ id: 'mcp-1', url: 'https://httpbin.org/json', kind: 'json', outcome: 'ok', status: 200, artifactId: storedRaw.blobSha256 }],
      }),
    }),
    executeScrape: ok({ ok: true, url: 'https://example.com/', status: 200, markdown: '# Example Domain', sourceUsed: 'origin_html' }),
    executeExtract: ok({ ok: true, query: 'install', results: [{ url: 'https://edgefetch.dev/', chunks: ['Install via brew'] }] }),
    executeMap: ok({ ok: true, baseUrl: 'https://edgefetch.dev/', links: ['https://edgefetch.dev/start/quickstart/'] }),
    executeCrawl: ok({ ok: true, crawlId: 'crw_1', status: 'completed', pages: [] }),
    executeInteract: ok({ ok: true, url: 'https://quotes.toscrape.com/js/', finalUrl: 'https://quotes.toscrape.com/js/page/2/', markdown: 'Page 2', actions: [] }),
    executeSearch: ok({ ok: true, query: 'edgefetch', results: [{ url: 'https://edgefetch.dev/', content: 'nested snippet ok' }] }),
    executeJobs: ok({ ok: true, jobs: [], total: 0 }),
    executeCatalog: ok({ ok: true, products: [], total: 0 }),
    executeAgent: ok({ ok: true, id: 'agt_1', status: 'completed', routedAdapters: [], candidateAdapters: [], usedAdapters: [], sources: [] }),
    executeCompany: ok({ ok: true, domain: 'example.com', name: 'Example Inc' }),
    executeSalaries: ok({ ok: true, role: 'Engineer', observations: [] }),
    executeQueryMcp: ok({ ok: true, server: 'docs', sanitized: true, data: { answer: 'ok' } }),
    discoverMcps: ok({ ok: true, servers: [{ name: 'docs', description: 'Docs MCP' }] }),
    findExtractors: () => [{ id: 'github', name: 'GitHub', category: 'developer' }],
    searchCollection: async () => ({ ok: true, hits: [{ url: 'https://edgefetch.dev/', snippet: 'hello' }] }),
    readArtifact: async (p) => readArtifactPage({ bucket, ...p }),
    searchArtifact: async (p) => searchArtifact({ bucket, ...p }),
  };

  const sampleArgs: Record<string, Record<string, unknown>> = {
    scrape: { url: 'https://example.com/' },
    extract: { urls: ['https://edgefetch.dev/'], query: 'install' },
    map: { url: 'https://edgefetch.dev/' },
    crawl: { url: 'https://edgefetch.dev/' },
    interact: { url: 'https://quotes.toscrape.com/js/', actions: [{ type: 'observe' }] },
    fetch_url: { url: 'https://httpbin.org/json' },
    fetch_batch: { urls: ['https://httpbin.org/json'] },
    search: { query: 'edgefetch' },
    jobs: { company: 'example' },
    catalog: { url: 'https://shop.example.com/' },
    agent: { prompt: 'Summarize the page', urls: ['https://edgefetch.dev/'] },
    company: { domain: 'example.com' },
    salaries: { role: 'Engineer' },
    list_agents: {},
    read_artifact: { artifactId: storedRaw.blobSha256 },
    search_artifact: { artifactId: storedRaw.blobSha256, text: 'Sample' },
    search_collection: { query: 'hello' },
    find_extractors: { query: 'github' },
    discover_mcps: { query: 'docs' },
    query_mcp: { action: 'list_connected' },
  };

  const canonical = buildCanonicalMcpToolSchemas();
  assert.equal(canonical.length, 20, 'expected all 20 canonical MCP tools');
  for (const version of ['2025-03-26', '2025-06-18', '2025-11-25', '2026-07-28']) {
    for (const tool of canonical) {
      const args = sampleArgs[tool.name];
      assert.ok(args, `missing conformance args for ${tool.name}`);
      const { rpc, unwrapped } = await callMcp(deps, tool.name, args, version);
      assert.ok(Object.keys(unwrapped).length > 0, `tool=${tool.name} version=${version} collapsed to {} under ChatGPT MCP bridge`);
      if (tool.name !== 'discover_mcps' && tool.name !== 'query_mcp') {
        const parsed = JSON.parse(rpc.result!.content[0]!.text) as Record<string, unknown>;
        for (const reserved of ['content', 'structuredContent', 'isError', '_meta']) {
          assert.equal(reserved in parsed, false, `tool=${tool.name} version=${version} emitted reserved top-level key ${reserved}`);
        }
      }
    }
  }
});

test('MCP provider conformance: large markdown scrape -> read_artifact paging and fetch_batch -> read_artifact + search_artifact handoff', async () => {
  const bucket = createMemoryR2Bucket();
  const fullMarkdown = [
    '# MCP tools',
    '',
    'The Cloudflare hub and Go hub expose 20 tools.',
    '',
    '## Read pages',
    '',
    ...Array.from({ length: 40 }, (_, i) => `- Tool row ${i + 1}: reads and verifies artifact slice ${i + 1}.`),
  ].join('\n');
  const mdSha = 'fb34aa0b133b302b5fc57acafab9bb5d0cbc630e76c71d38e38c8baa427581de';
  const mdArtifactId = `md:${mdSha}`;
  await bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', mdSha), fullMarkdown, {
    customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION) },
  });

  const jsonBody = JSON.stringify({ slideshow: { author: 'Yours Truly', slides: [{ title: 'Wake up to WonderWidgets!' }] } }, null, 2);
  const rawStored = await writeArtifactToR2({ bucket, rawBytes: new TextEncoder().encode(jsonBody) });

  const deps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: HUB_VERSION,
    ownerSecret: OWNER_SECRET,
    oauthStore: createMemoryOAuthStore(),
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    executeScrape: async () => ({
      status: 200,
      body: {
        ok: true,
        url: 'https://edgefetch.dev/reference/tools/',
        status: 200,
        markdown: fullMarkdown.slice(0, 500),
        truncated: true,
        markdownArtifactId: mdArtifactId,
        nextOffset: 500,
        totalChars: fullMarkdown.length,
        remainingChars: fullMarkdown.length - 500,
      },
    }),
    executeFetch: async () => ({
      status: 200,
      via: 'agent:node-x86',
      bodyText: JSON.stringify({
        ok: true,
        results: [
          { id: 'mcp-1', url: 'https://httpbin.org/json', kind: 'json', outcome: 'ok', status: 200, artifactId: rawStored.blobSha256 },
          { id: 'mcp-2', url: 'https://httpbin.org/status/404', kind: 'page', outcome: 'not_found', status: 404 },
        ],
      }),
    }),
    readArtifact: async (p) => readArtifactPage({ bucket, ...p }),
    searchArtifact: async (p) => searchArtifact({ bucket, ...p }),
  };

  // Workflow A: scrape(maxChars:500) -> read_artifact paging to EOF via ChatGPT bridge.
  const scraped = await callMcp(deps, 'scrape', { url: 'https://edgefetch.dev/reference/tools/', maxChars: 500 });
  assert.equal(scraped.unwrapped.truncated, true);
  assert.equal(scraped.unwrapped.markdownArtifactId, mdArtifactId);
  assert.deepEqual(scraped.unwrapped.nextCall, {
    tool: 'read_artifact',
    arguments: { artifactId: mdArtifactId, offset: 500 },
  });

  let joined = '';
  let offset: number | null = 0;
  let pages = 0;
  while (offset !== null) {
    const page = await callMcp(deps, 'read_artifact', { artifactId: mdArtifactId, offset, limit: 600 });
    assert.equal(page.unwrapped.ok, true);
    assert.equal(page.unwrapped.artifactId, mdArtifactId);
    assert.equal('content' in page.unwrapped, false);
    assert.equal(typeof page.unwrapped.text, 'string');
    joined += page.unwrapped.text as string;
    offset = page.unwrapped.nextOffset as number | null;
    pages++;
    assert.ok(pages < 20, 'paging loop must terminate cleanly');
  }
  assert.equal(joined, fullMarkdown);

  // Workflow B: search_artifact offset handoff -> read_artifact returns exact match.
  const searched = await callMcp(deps, 'search_artifact', { artifactId: mdArtifactId, text: 'Tool row 25' });
  const matches = searched.unwrapped.matches as Array<{ offset: number; length: number; text: string }>;
  assert.equal(matches.length, 1);
  const atMatch = await callMcp(deps, 'read_artifact', { artifactId: mdArtifactId, offset: matches[0]!.offset, limit: matches[0]!.length });
  assert.equal(atMatch.unwrapped.text, 'Tool row 25');

  // Workflow C: fetch_batch(200 + 404) -> read_artifact on raw JSON artifact returns parseable JSON in text.
  const batch = await callMcp(deps, 'fetch_batch', { urls: ['https://httpbin.org/json', 'https://httpbin.org/status/404'] });
  const results = batch.unwrapped.results as Array<Record<string, unknown>>;
  assert.equal(results[0]!.outcome, 'ok');
  assert.equal(results[1]!.outcome, 'not_found');
  const rawPage = await callMcp(deps, 'read_artifact', { artifactId: String(results[0]!.artifactId) });
  assert.equal(rawPage.unwrapped.ok, true);
  assert.equal('content' in rawPage.unwrapped, false);
  assert.deepEqual(JSON.parse(String(rawPage.unwrapped.text)), JSON.parse(jsonBody));
});

test('MCP provider conformance: agent on edgefetch.dev docs reports zero spurious routedAdapters and separates usedAdapters/candidateAdapters', async () => {
  const out = await startOrExecuteAgentCall({
    payload: {
      prompt:
        'Read only these two official EdgeFetch documentation pages without guessing, extract the supported MCP client names and JSON schema metadata, and distinguish local stdio transport forms from remote HTTP hub connections.',
      urls: ['https://edgefetch.dev/start/quickstart/', 'https://edgefetch.dev/start/mcp-clients/'],
      schema: {
        type: 'object',
        properties: {
          clients: { type: 'array', items: { type: 'string' } },
        },
        required: ['clients'],
      },
      maxSteps: 3,
      maxPages: 2,
    },
    env: { EDGEFETCH_LLM_PROVIDER: 'ollama', EDGEFETCH_LLM_BASE_URL: 'http://127.0.0.1:11434/v1', EDGEFETCH_LLM_MODEL: 'qwen2.5:7b' },
    askNode: nodeReading(async (url) => ({
      status: 200,
      via: 'agent:node-x86',
      bodyText: JSON.stringify({
        ok: true,
        url,
        status: 200,
        title: 'MCP clients',
        markdown: '# MCP clients\n\nSupported clients: Claude, ChatGPT, Gemini, Grok. Local stdio uses edgefetch mcp; remote uses HTTPS /mcp.',
      }),
    })),
    selfHost: '127.0.0.1',
    llmFetchFn: (() => {
      let turn = 0;
      return (async () => {
        turn++;
        if (turn === 1) {
          return Response.json({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: '',
                  tool_calls: [
                    {
                      id: 'tc_1',
                      type: 'function',
                      function: { name: 'scrape_url', arguments: JSON.stringify({ url: 'https://edgefetch.dev/start/mcp-clients/' }) },
                    },
                  ],
                },
              },
            ],
          });
        }
        return Response.json({
          choices: [{ message: { role: 'assistant', content: JSON.stringify({ clients: ['Claude', 'ChatGPT', 'Gemini', 'Grok'] }) } }],
        });
      }) as unknown as typeof fetch;
    })(),
  });

  assert.equal(out.kind, 'json');
  if (out.kind === 'json') {
    assert.equal(out.status, 200);
    assert.equal(out.body.schemaValid, true);
    assert.deepEqual(out.body.routedAdapters, [], 'zero unrelated routedAdapters (no klaviyo-attentive-forms)');
    assert.deepEqual(out.body.candidateAdapters, [], 'zero unrelated candidateAdapters');
    assert.deepEqual(out.body.usedAdapters, [], 'generic HTML/Markdown scrape uses zero site adapters');
  }
});

test('MCP provider conformance (pass 2): crawl echoes limit/maxDepth, salaries nulls empty stats + parsed, interact omits duplicate actionResults, compact search keeps provider, jobs cleans goto leads', async () => {
  // 1. crawl stores and echoes configured limit=2 and maxDepth=1 (not pagination default 25).
  const db = new NodeSqliteD1Database(':memory:');
  await db.exec(meta0001Sql);
  const META = db as unknown as D1Database;
  const created = await createCrawlJob({
    payload: { url: 'https://example.com/', limit: 2, maxDepth: 1, sitemap: 'skip' },
    metaDb: META,
    userId: 'owner',
  });
  assert.equal(created.ok, true);
  if (created.ok) {
    await executeCrawlJob({
      crawlId: created.crawlId,
      rootUrl: created.rootUrl,
      options: created.options,
      userId: 'owner',
      env: { META },
      askNode: nodeReading(async () => ({
        status: 200,
        bodyText: JSON.stringify({ results: [{ status: 200, contentType: 'text/html', body: '<html><body><h1>Example Domain</h1></body></html>' }] }),
      })),
    });
    const st = await getCrawlJobStatus({ crawlId: created.crawlId, metaDb: META, userId: 'owner' });
    assert.equal(st.ok, true);
    if (st.ok) {
      assert.equal(st.crawl.limit, 2, 'crawl status must echo configured crawl limit (2), not pagination default (25)');
      assert.equal(st.crawl.maxDepth, 1, 'crawl status must echo configured maxDepth (1)');
      assert.equal('pageLimit' in st.crawl, false, 'crawl status must not expose a misleading second cap field pageLimit');
      assert.equal('resultPageSize' in st.crawl, false, 'resultPageSize is omitted when hasMore is false');
    }
  }

  // 2. salaries with matched=0 returns null percentile objects (no zero-filled median) and explicit parsed metadata.
  const sal = await executeSalariesCall({
    payload: { title: 'Chief Mushroom Officer' },
    env: { META },
    runJobsSearch: async () => ({ status: 200, body: { ok: true, count: 0, jobs: [] } }),
  });
  assert.equal(sal.status, 200);
  assert.equal(sal.body.ok, true);
  assert.equal(sal.body.matched, 0);
  assert.equal(sal.body.midpoint, null);
  assert.equal(sal.body.min, null);
  assert.equal(sal.body.max, null);
  assert.equal(sal.body.basis, undefined);
  assert.deepEqual(sal.body.parsed, {
    rawTitle: 'Chief Mushroom Officer',
    titleFamily: 'mushroom officer',
    seniority: 'executive',
    senioritySource: 'title',
    refreshedBecause: 'thin',
  });

  // 3. MCP interact strips duplicate actionResults even if an older node returns both actions and actionResults.
  const deps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: HUB_VERSION,
    ownerSecret: OWNER_SECRET,
    oauthStore: createMemoryOAuthStore(),
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    executeInteract: async () => ({
      status: 200,
      body: {
        ok: true,
        url: 'https://example.com/',
        actions: [{ index: 0, type: 'observe', elementCount: 1 }],
        actionResults: [{ index: 0, type: 'observe', elementCount: 1 }],
      },
    }),
  };
  const intOut = await callMcp(deps, 'interact', { url: 'https://example.com/', actions: [{ type: 'observe' }] });
  assert.equal(Array.isArray(intOut.unwrapped.actions), true);
  assert.equal('actionResults' in intOut.unwrapped, false, 'MCP interact must not duplicate actionResults alongside actions');

  // 4. Compact search (detail: "compact") preserves provider, omits null providers, echoes mode, and serializes hits:0 for zero-hit trace steps.
  const searchOut = await executeSearchCall({
    payload: { query: 'edgefetch', mode: 'rrf', detail: 'compact', trace: true },
    env: { SERPER_API_KEY: 'test-serper', BRAVE_API_KEY: 'test-brave' },
    providerFetchFn: (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.includes('brave.com')) {
        return Response.json({ web: { results: [] } });
      }
      return Response.json({
        organic: [{ title: 'EdgeFetch', link: 'https://edgefetch.dev/', snippet: 'Clean web extraction.' }],
      });
    }) as unknown as typeof fetch,
  });
  assert.equal(searchOut.status, 200);
  assert.equal(searchOut.body.mode, 'rrf');
  const compactResults = searchOut.body.results as Array<Record<string, unknown>>;
  assert.equal(compactResults.length, 1);
  assert.equal(compactResults[0]!.provider, 'serper');
  assert.equal('providers' in compactResults[0]!, false);
  const traceSteps = searchOut.body.trace as Array<Record<string, unknown>>;
  const braveStep = traceSteps.find((s) => s.step === 'brave');
  assert.equal(braveStep?.hits, 0, 'zero-hit provider step must serialize hits: 0');

  // 5. node_shape_reply cleans google.com/goto wrappers and off-company leads on /v1/jobs.
  const shapedJobs = callCoreWasm<{ replaceUnverifiedLeads?: boolean; unverifiedLeads?: Array<{ url: string }> }>('node_shape_reply', {
    path: '/v1/jobs',
    siteId: 'node-1',
    headerVia: '',
    bodyVia: '',
    sessionId: '',
    keepSession: false,
    hasFailedResults: false,
    company: 'NotARealCompanyXYZ123',
    unverifiedLeads: [
      { title: 'Google Goto', url: 'https://www.google.com/goto?id=xyz', snippet: 'NotARealCompanyXYZ123' },
      { title: 'Engineering Careers', url: 'https://www.indeed.com/q-engineering-jobs.html', snippet: 'Columbus jobs' },
      { title: 'Real Careers', url: 'https://www.google.com/goto?url=https%3A%2F%2Fnotarealcompanyxyz123.example%2Fjobs', snippet: 'Careers' },
    ],
    refused: [],
  });
  assert.equal(shapedJobs.replaceUnverifiedLeads, true);
  assert.deepEqual(
    shapedJobs.unverifiedLeads?.map((l) => l.url),
    ['https://notarealcompanyxyz123.example/jobs'],
  );

  // 6. MCP company and salaries omit duplicate markdown by default and include it when includeMarkdown: true.
  const leanDeps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: HUB_VERSION,
    ownerSecret: OWNER_SECRET,
    oauthStore: createMemoryOAuthStore(),
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    executeCompany: async () => ({
      status: 200,
      body: { ok: true, domain: 'example.com', name: 'Example', markdown: '# Example' },
    }),
    executeSalaries: async () => ({
      status: 200,
      body: { ok: true, matched: 1, currency: 'USD', markdown: '## Engineer' },
    }),
  };
  const compDefault = await callMcp(leanDeps, 'company', { domain: 'example.com' });
  assert.equal('markdown' in compDefault.unwrapped, false, 'MCP company omits markdown by default');
  const compWithMd = await callMcp(leanDeps, 'company', { domain: 'example.com', includeMarkdown: true });
  assert.equal(compWithMd.unwrapped.markdown, '# Example');
  const salDefault = await callMcp(leanDeps, 'salaries', { title: 'Engineer' });
  assert.equal('markdown' in salDefault.unwrapped, false, 'MCP salaries omits markdown by default');
  const salWithMd = await callMcp(leanDeps, 'salaries', { title: 'Engineer', includeMarkdown: true });
  assert.equal(salWithMd.unwrapped.markdown, '## Engineer');

  // 7. Rename content -> text stays deterministic even when body also has text: null.
  const renameDeps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: HUB_VERSION,
    ownerSecret: OWNER_SECRET,
    oauthStore: createMemoryOAuthStore(),
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    readArtifact: async () => ({
      ok: true,
      page: {
        blobSha256: 'a'.repeat(64),
        format: 'raw',
        offset: 0,
        limit: 100,
        nextOffset: null,
        hasMore: false,
        totalChars: 5,
        content: 'slice',
        text: null,
      },
    }),
  };
  const renamed = await callMcp(renameDeps, 'read_artifact', { artifactId: 'a'.repeat(64) });
  assert.equal(renamed.unwrapped.text, 'slice');

  db.close();
});
