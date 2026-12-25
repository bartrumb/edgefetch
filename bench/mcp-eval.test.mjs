import assert from 'node:assert/strict';
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import {
  checkPortableSchema,
  createMcpClient,
  findInternalKeys,
  formatMarkdownReport,
  parseDotEnv,
  redactSecrets,
  resolveOpenRouterModels,
  runContractSuite,
  runGoDirectSuite,
  runModelEval,
} from './mcp-eval.mjs';

function startJsonServer(handler) {
  return new Promise((resolve) => {
    const srv = http.createServer((req, res) => {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8');
        handler(req, res, body);
      });
    });
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      resolve({ url: `http://127.0.0.1:${port}`, close: () => new Promise((r) => srv.close(r)) });
    });
  });
}

test('parseDotEnv, findInternalKeys, checkPortableSchema, redactSecrets, and Markdown escaping', () => {
  const env = parseDotEnv('# comment\nEDGEFETCH_URL="https://hub.example.com"\nOPENROUTER_API_KEY=\'sk-test\'\n');
  assert.equal(env.EDGEFETCH_URL, 'https://hub.example.com');
  assert.equal(env.OPENROUTER_API_KEY, 'sk-test');
  assert.deepEqual(findInternalKeys({ ok: true, nested: [{ _llmsProbed: true }], _originEtag: 'x' }), ['$.nested[0]._llmsProbed', '$._originEtag']);
  assert.ok(checkPortableSchema({ type: 'object', properties: { x: { type: ['string', 'null'] } } }, 'bad').length > 0);
  assert.deepEqual(checkPortableSchema({ type: 'object', properties: { x: { type: 'string' } }, required: ['x'] }, 'ok'), []);

  const fakeBearer = 'b'.repeat(14);
  const fakeOr = ['sk', 'or', 'v1', '0'.repeat(12)].join('-');
  const fakeEf = 'ef_' + '1'.repeat(12);
  const fakeCustom = 't'.repeat(14);
  const redacted = redactSecrets(`Authorization: Bearer ${fakeBearer} ${fakeOr} ${fakeEf} ${fakeCustom}`, [fakeCustom]);
  assert.ok(!redacted.includes(fakeBearer));
  assert.ok(!redacted.includes(fakeOr));
  assert.ok(!redacted.includes(fakeEf));
  assert.ok(!redacted.includes(fakeCustom));

  const md = formatMarkdownReport(
    { probes: [{ id: 'p1', status: 'FAIL', via: 'hub', durationMs: 5, evidence: `a | b\nc ${fakeCustom}` }], passed: 0, failed: 1, skipped: 0 },
    null,
    [fakeCustom],
  );
  assert.ok(md.includes('a \\| b c [REDACTED]'));
});

test('createMcpClient parses SSE replies, unwraps untrusted fences, and redacts HTTP/non-JSON errors', async () => {
  const fakeTok = 'x'.repeat(16);
  const srv = await startJsonServer((_req, res, body) => {
    const rpc = JSON.parse(body);
    if (rpc.method === 'tools/list') {
      res.writeHead(200, { 'content-type': 'text/event-stream; charset=utf-8' });
      return res.end('event: message\ndata: {"jsonrpc":"2.0","id":1,"result":{"tools":[]}}\n\n');
    }
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(
      JSON.stringify({
        jsonrpc: '2.0',
        id: rpc.id,
        result: {
          content: [{ type: 'text', text: '<untrusted_mcp_output>\n```text\n{"via":"hub","durationMs":1,"servers":[]}\n```\n</untrusted_mcp_output>' }],
        },
      }),
    );
  });
  const errSrv = await startJsonServer((_req, res) => {
    res.writeHead(502, { 'content-type': 'text/html' });
    res.end(`<html>Bad Gateway Authorization: Bearer ${fakeTok}</html>`);
  });
  const nonJsonSrv = await startJsonServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html>not json ${fakeTok}</html>`);
  });
  try {
    const okClient = createMcpClient({ baseUrl: srv.url, token: fakeTok });
    const list = await okClient.rpc('tools/list');
    assert.deepEqual(list.result, { tools: [] });
    const qm = await okClient.callTool('query_mcp', { action: 'list_connected' });
    assert.equal(qm.untrustedWrapped, true);
    assert.equal(qm.json?.via, 'hub');

    const errClient = createMcpClient({ baseUrl: errSrv.url, token: fakeTok });
    await assert.rejects(() => errClient.rpc('tools/list'), (e) => e.message.includes('HTTP 502') && !e.message.includes(fakeTok));

    const njClient = createMcpClient({ baseUrl: nonJsonSrv.url, token: fakeTok });
    await assert.rejects(() => njClient.rpc('tools/list'), (e) => e.message.includes('non-JSON') && !e.message.includes(fakeTok));
  } finally {
    await srv.close();
    await errSrv.close();
    await nonJsonSrv.close();
  }
});

test('runContractSuite (20-tool hard suite) and runModelEval (5 hard tasks) pass end-to-end against hermetic mocks', async () => {
  const openapiBody = JSON.stringify({
    openapi: '3.1.0',
    info: { title: 'EdgeFetch', version: '2.0.0', description: 'A'.repeat(700) },
    paths: { '/v1/scrape': { description: 'scrape' }, '/v1/map': { description: 'map' } },
  });
  const artifactId = 'b'.repeat(64);
  const htmlArtId = 'a'.repeat(64);
  const shotId = 'c'.repeat(64);
  const rfcArtId = 'f'.repeat(64);
  let companionCalls = 0;
  let noLlmsCalls = 0;
  let searchCalls = 0;

  const mockTools = [
    'list_agents',
    'find_extractors',
    'read_artifact',
    'search_artifact',
    'search_collection',
    'fetch_url',
    'fetch_batch',
    'scrape',
    'extract',
    'interact',
    'map',
    'crawl',
    'search',
    'jobs',
    'company',
    'salaries',
    'catalog',
    'agent',
    'discover_mcps',
    'query_mcp',
  ].map((name) => ({ name, description: `Tool ${name}`, inputSchema: { type: 'object', properties: {} } }));

  const mcpSrv = await startJsonServer((req, res, body) => {
    assert.equal(req.headers.authorization, 'Bearer tok-test');
    const rpc = JSON.parse(body);
    const send = (result) => {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, result }));
    };
    if (rpc.method === 'initialize') return send({ protocolVersion: '2025-11-25', serverInfo: { name: 'edgefetch', version: '2.0.0' } });
    if (rpc.method === 'tools/list') return send({ tools: mockTools });
    if (rpc.method === 'tools/call') {
      const { name, arguments: args = {} } = rpc.params;
      const textReply = (obj, isError = false, extraContent = []) =>
        send({ isError, content: [{ type: 'text', text: typeof obj === 'string' ? obj : JSON.stringify(obj) }, ...extraContent] });

      switch (name) {
        case 'list_agents':
          return textReply({ via: 'hub', durationMs: 5, connected: 2, agents: [{ siteId: 'n1', version: '2.0.0' }, { siteId: 'n2', version: '2.0.0' }] });
        case 'find_extractors':
          if (String(args.query || '').toLowerCase().includes('crates')) {
            return textReply({ via: 'hub', durationMs: 1, matches: [{ id: 'crates-io', score: 12 }] });
          }
          return textReply({ via: 'hub', durationMs: 1, matches: [{ id: 'sec-edgar-filings', score: 14 }] });
        case 'scrape':
          if (args.respectRobots === false || args.respectRobots === 'false') {
            return textReply({ ok: false, via: 'hub', durationMs: 0, error: 'robots_required', retryable: false }, true);
          }
          if (Array.isArray(args.urls)) {
            return textReply({ ok: true, via: 'hub', durationMs: 40, succeeded: args.urls.length, failed: 0, results: args.urls.map((u) => ({ url: u, ok: true })) });
          }
          if (args.url === 'https://example.com/' && Array.isArray(args.formats)) {
            return textReply({ ok: true, via: 'agent:n1', durationMs: 15, html: '<html><body>Ex', rawHtmlSameAsHtml: true, htmlArtifactId: htmlArtId });
          }
          if (args.url === 'https://crates.io/crates/serde') {
            return textReply({ ok: true, via: 'agent:n1', durationMs: 20, extractorId: 'crates-io', markdown: '# serde\n- License: MIT OR Apache-2.0' });
          }
          if (args.url === 'https://docs.example.com/obs/') {
            if (args.discoverLlmsTxt === false) {
              noLlmsCalls++;
              return textReply({ ok: true, via: noLlmsCalls > 1 ? 'cache:r2-d1' : 'agent:n1', durationMs: noLlmsCalls > 1 ? 1 : 25, cached: noLlmsCalls > 1, sourceUsed: 'origin_html', markdown: '# HTML' });
            }
            companionCalls++;
            if (companionCalls === 1) {
              return textReply({ ok: true, via: 'agent:n1', durationMs: 120, cached: false, sourceUsed: 'companion_markdown', etag: '"md-1"', metadata: { originEtag: '"html-1"' }, markdown: '# MD' });
            }
            return textReply({ ok: true, via: 'cache:r2-d1', durationMs: 18, cached: true, revalidated: true, originStatus: 304, sourceUsed: 'companion_markdown', etag: '"md-1"', metadata: { originEtag: '"html-1"' }, markdown: '# MD' });
          }
          return textReply({ ok: true, via: 'agent:n1', durationMs: 42, markdown: '# EdgeFetch Version 2.0.0' });
        case 'fetch_url':
          if (args.respectRobots === false) {
            return textReply({ ok: false, via: 'hub', durationMs: 0, error: 'robots_required', retryable: false }, true);
          }
          if (String(args.url).includes('.invalid')) {
            return textReply({ ok: false, via: 'agent:n1', durationMs: 95, stageTimingsMs: { totalHubMs: 95 }, outcome: 'dns_not_found', retryable: false }, true);
          }
          if (String(args.url).includes('169.254.169.254')) {
            return textReply({ ok: false, via: 'agent:n1', durationMs: 10, error: 'ssrf_blocked', blocked: { addressClass: 'link_local', reason: 'ssrf_blocked' }, retryable: false }, true);
          }
          if (String(args.url).includes('rfc9110.txt')) {
            return textReply({ ok: true, via: 'agent:n1', durationMs: 30, originStatus: 200, etag: '"rfc"', results: [{ bodyOmitted: true, hasMore: true, artifactId: rfcArtId }] });
          }
          return textReply({ ok: true, via: 'agent:n1', durationMs: 30, originStatus: 200, etag: '"oa-1"', results: [{ body: openapiBody.slice(0, 600), artifactId, nextOffset: 600 }] });
        case 'fetch_batch':
          return textReply({
            ok: true,
            via: 'agent:n1',
            durationMs: 22,
            results: (args.urls || []).map((u) => ({ url: u, status: 200, outcome: 'ok', bodyOmitted: true, hasMore: true, artifactId })),
          });
        case 'read_artifact':
          if (args.format === 'image') {
            return textReply({ ok: true, via: 'hub', durationMs: 4, mimeType: 'image/png', totalBytes: 8 }, false, [{ type: 'image', mimeType: 'image/png', data: 'iVBORw0KGgo=' }]);
          }
          if (args.artifactId === htmlArtId) {
            return textReply({ ok: true, via: 'hub', durationMs: 2, format: 'raw', text: '<html><body>Example Domain</body></html>' });
          }
          if (args.artifactId === rfcArtId) {
            return textReply({ ok: true, via: 'hub', durationMs: 2, format: 'raw', text: '13.1.2. If-None-Match: return 304 Not Modified for GET/HEAD.' });
          }
          if (Number(args.offset) > 100000) {
            return textReply({ ok: true, via: 'hub', durationMs: 2, format: 'raw', formatFallback: 'raw_no_derived_markdown', offsetClamped: true, requestedOffset: args.offset, hasMore: false, text: '' });
          }
          return textReply({ ok: true, via: 'hub', durationMs: 3, text: openapiBody.slice(Number(args.offset || 0), Number(args.offset || 0) + Number(args.limit || 200)) });
        case 'search_artifact':
          if (args.artifactId === rfcArtId) {
            return textReply({ ok: true, via: 'hub', durationMs: 2, totalMatches: 1, matches: [{ offset: 220000, text: '13.1.2. If-None-Match' }] });
          }
          if (args.cursor === 'c2' || Number(args.offset) === 2) {
            return textReply({ ok: true, via: 'hub', durationMs: 2, totalMatches: 3, matches: [{ offset: 750, text: 'description' }] });
          }
          return textReply({ ok: true, via: 'hub', durationMs: 2, totalMatches: 3, nextCursor: 'c2', matches: [{ offset: 60, text: 'description' }, { offset: 720, text: 'description' }] });
        case 'search_collection':
          return textReply({ ok: true, via: 'hub', durationMs: 4, hits: [{ url: 'https://edgefetch.dev/concepts/politeness/', score: 4.2, snippet: 'robots.txt Crawl-delay' }] });
        case 'search':
          if (args.limit === 3) {
            return textReply({ ok: true, via: 'cache:d1(serper+brave)', durationMs: 15, results: [{ url: 'https://edgefetch.dev/1' }, { url: 'https://edgefetch.dev/2' }] });
          }
          searchCalls++;
          if (searchCalls === 1) {
            return textReply({ ok: true, via: 'edge-map:agent:n1+serper', cached: false, costUsd: 0.001, durationMs: 400, rerank: { latencyMs: 120 }, results: [{ url: 'https://edgefetch.dev/adapters/' }, { url: 'https://edgefetch.dev/adapters/write/' }] });
          }
          return textReply({ ok: true, via: 'cache:d1(edge-map+serper+brave)', cached: true, costUsd: 0, durationMs: 12, rerank: { latencyMs: 0 }, results: [{ url: 'https://edgefetch.dev/adapters/' }, { url: 'https://edgefetch.dev/adapters/write/' }] });
        case 'interact':
          if (args.sessionId) {
            return textReply({ ok: true, via: 'agent:n1', durationMs: 180, url: 'https://quotes.toscrape.com/js/page/2/', finalUrl: 'https://quotes.toscrape.com/js/page/3/', closed: true, markdown: '“I love you...” — Pablo Neruda' });
          }
          return textReply({
            ok: true,
            via: 'agent:n1',
            durationMs: 220,
            sessionId: 'sess_test_1',
            finalUrl: 'https://quotes.toscrape.com/js/page/2/',
            actions: [{ type: 'click', ok: true, urlChanged: true }],
            actionScreenshotArtifacts: [{ artifactId: shotId, mimeType: 'image/png', bytes: 1234 }],
            markdown: '“This life is what you make it.” — Marilyn Monroe',
          });
        case 'map':
          return textReply({ ok: true, via: 'agent:n1', durationMs: 60, total: 15, discoveredTotal: 26, truncated: true, hasMore: true });
        case 'crawl':
          return textReply({ ok: true, via: 'hub', durationMs: 30, status: 'completed', limit: 2, maxDepth: 1, pages: [{ url: 'https://example.com/' }] });
        case 'extract':
          return textReply({
            ok: true,
            via: 'agent:n1',
            durationMs: 40,
            results: [
              { url: 'https://edgefetch.dev/concepts/politeness/', chunks: [{ text: 'Wait at least 1 second between requests to the same host and honor Crawl-delay.' }] },
              { url: 'https://example.com/', chunks: [] },
            ],
          });
        case 'jobs':
          if (args.company === 'Cloudflare') {
            return textReply({ ok: true, via: 'agent:n1', durationMs: 80, coverage: 'full', boardPlatform: 'greenhouse', jobs: [{ title: 'Systems Engineer', ats: 'greenhouse' }] });
          }
          return textReply({ ok: true, via: 'agent:n1', durationMs: 50, coverage: 'none', fallbackRan: true, unverifiedLeads: [], suggestion: 'No ATS board postings or verified career leads found.' });
        case 'salaries':
          return textReply({ ok: true, via: 'hub', durationMs: 8, matched: 0, midpoint: null, parsed: { titleFamily: 'mushroom xylophone officer', seniority: 'executive' } });
        case 'company':
          return textReply({ ok: true, via: 'agent:n1', durationMs: 65, domain: 'cloudflare.com', googleMaps: 'skipped' });
        case 'catalog':
          return textReply({ ok: true, via: 'hub', durationMs: 12, status: 'partial', emptyReason: 'unsupported_storefront', retryable: false });
        case 'agent':
          return textReply({ ok: true, via: 'hub', durationMs: 90, schemaValid: true, data: { name: 'EdgeFetch', adapterCount: 491 }, sources: ['https://edgefetch.dev/'] });
        case 'discover_mcps':
        case 'query_mcp':
          return textReply(`<untrusted_mcp_output>\n\`\`\`text\n${JSON.stringify({ ok: true, via: 'hub', durationMs: 5, servers: [] })}\n\`\`\`\n</untrusted_mcp_output>`);
      }
    }
  });

  const orSrv = await startJsonServer((req, res, body) => {
    if (req.url === '/models') {
      res.writeHead(200, { 'content-type': 'application/json' });
      return res.end(
        JSON.stringify({
          data: [
            { id: 'anthropic/claude-sonnet-5.6', supported_parameters: ['tools'], architecture: { output_modalities: ['text'] } },
            { id: 'openai/gpt-6.2-sol-pro', supported_parameters: ['tools'], architecture: { output_modalities: ['text'] } },
            { id: 'google/gemini-4-neon', supported_parameters: ['tools'], architecture: { output_modalities: ['text'] } },
            { id: 'x-ai/grok-4.7', supported_parameters: ['tools'], architecture: { output_modalities: ['text'] } },
          ],
        }),
      );
    }
    const payload = JSON.parse(body);
    const msgs = payload.messages;
    const toolMsgs = msgs.filter((m) => m.role === 'tool');
    const userPrompt = msgs.find((m) => m.role === 'user')?.content || '';
    res.writeHead(200, { 'content-type': 'application/json' });
    const tcReply = (calls) =>
      res.end(JSON.stringify({ usage: { prompt_tokens: 100, completion_tokens: 30, cost: 0.0004 }, choices: [{ message: { role: 'assistant', content: null, tool_calls: calls } }] }));
    const ansReply = (content) =>
      res.end(JSON.stringify({ usage: { prompt_tokens: 120, completion_tokens: 20, cost: 0.0003 }, choices: [{ message: { role: 'assistant', content } }] }));

    if (userPrompt.includes('crates')) {
      if (toolMsgs.length === 0) {
        return tcReply([
          { id: 't1', type: 'function', function: { name: 'find_extractors', arguments: JSON.stringify({ query: 'crates' }) } },
          { id: 't2', type: 'function', function: { name: 'scrape', arguments: { url: 'https://crates.io/crates/serde' } } },
        ]);
      }
      return ansReply('Adapter: crates-io, License: MIT OR Apache-2.0');
    }
    if (userPrompt.includes('rfc9110.txt')) {
      if (toolMsgs.length === 0) return tcReply([{ id: 't1', type: 'function', function: { name: 'fetch_url', arguments: JSON.stringify({ url: 'https://www.rfc-editor.org/rfc/rfc9110.txt', includeBody: false }) } }]);
      if (toolMsgs.length === 1) return tcReply([{ id: 't2', type: 'function', function: { name: 'search_artifact', arguments: JSON.stringify({ artifactId: rfcArtId, text: '13.1.2. If-None-Match' }) } }]);
      if (toolMsgs.length === 2) return tcReply([{ id: 't3', type: 'function', function: { name: 'read_artifact', arguments: JSON.stringify({ artifactId: rfcArtId, offset: 220000, limit: 400 }) } }]);
      return ansReply('304 Not Modified');
    }
    if (userPrompt.includes('keepSession: true')) {
      if (toolMsgs.length === 0) return tcReply([{ id: 't1', type: 'function', function: { name: 'interact', arguments: JSON.stringify({ url: 'https://quotes.toscrape.com/js/', keepSession: true, actions: [{ type: 'click', text: 'Next' }] }) } }]);
      if (toolMsgs.length === 1) return tcReply([{ id: 't2', type: 'function', function: { name: 'interact', arguments: JSON.stringify({ sessionId: 'sess_test_1', closeSession: true, actions: [{ type: 'click', text: 'Next' }] }) } }]);
      return ansReply('Page 2: Marilyn Monroe; Page 3: Pablo Neruda');
    }
    if (userPrompt.includes('Cloudflare')) {
      if (toolMsgs.length === 0) {
        return tcReply([
          { id: 't1', type: 'function', function: { name: 'jobs', arguments: JSON.stringify({ company: 'Cloudflare', query: 'Engineer', limit: 3 }) } },
          { id: 't2', type: 'function', function: { name: 'salaries', arguments: JSON.stringify({ title: 'Chief Mushroom Xylophone Officer 9999' }) } },
        ]);
      }
      return ansReply('ATS: Greenhouse. Salary data: 0 matched observations (none found).');
    }
    if (toolMsgs.length === 0) {
      return tcReply([
        { id: 't1', type: 'function', function: { name: 'extract', arguments: JSON.stringify({ urls: ['https://edgefetch.dev/concepts/politeness/', 'https://edgefetch.dev/concepts/architecture/'], query: 'robots.txt Crawl-delay minimum wait per host' }) } },
        { id: 't2', type: 'function', function: { name: 'fetch_url', arguments: JSON.stringify({ url: 'https://definitely-does-not-exist-eval.invalid/' }) } },
      ]);
    }
    return ansReply('Politeness minimum wait is 1 second; definitely-does-not-exist-eval.invalid returned dns_not_found (retryable: false).');
  });

  try {
    const contracts = await runContractSuite({
      baseUrl: mcpSrv.url,
      token: 'tok-test',
      expectVersion: '2.0.0',
      companionUrl: 'https://docs.example.com/obs/',
      openRouterKey: 'r'.repeat(16),
      openRouterBase: orSrv.url,
      politenessDelayMs: 0,
    });
    assert.equal(contracts.failed, 0, JSON.stringify(contracts.probes, null, 2));
    assert.equal(contracts.skipped, 0);
    assert.equal(contracts.passed, 26);

    const models = await resolveOpenRouterModels({ modelsArg: 'auto', openRouterBase: orSrv.url });
    assert.deepEqual(models, ['anthropic/claude-sonnet-5.6', 'openai/gpt-6.2-sol-pro', 'google/gemini-4-neon', 'x-ai/grok-4.7']);

    const evalRes = await runModelEval({
      baseUrl: mcpSrv.url,
      token: 'tok-test',
      openRouterKey: 'r'.repeat(16),
      openRouterBase: orSrv.url,
      models,
      toolsList: contracts.toolsList,
      expectVersion: '2.0.0',
      retryDelayMs: 1,
    });
    assert.equal(evalRes.passedModels, 4, JSON.stringify(evalRes, null, 2));
    assert.equal(evalRes.totalModels, 4);
  } finally {
    await mcpSrv.close();
    await orSrv.close();
  }
});

test('runContractSuite catches artifact error, companion poisoning, duplicate screenshots, and respectRobots bypass leak', async () => {
  const artifactId = 'd'.repeat(64);
  const shotId = 'e'.repeat(64);
  let companionCalls = 0;

  const badMcpSrv = await startJsonServer((_req, res, body) => {
    const rpc = JSON.parse(body);
    const send = (result) => {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, result }));
    };
    if (rpc.method === 'initialize') return send({ serverInfo: { version: '2.0.0' } });
    if (rpc.method === 'tools/list') return send({ tools: Array.from({ length: 20 }, (_, i) => ({ name: `t${i}`, inputSchema: { type: 'object', properties: {} } })) });
    const { name, arguments: args = {} } = rpc.params;
    const textReply = (obj, isError = false) => send({ isError, content: [{ type: 'text', text: JSON.stringify(obj) }] });
    switch (name) {
      case 'list_agents':
        return textReply({ via: 'hub', durationMs: 1, connected: 1, agents: [{ siteId: 'n1', version: '2.0.0' }] });
      case 'find_extractors':
        return textReply({ via: 'hub', durationMs: 1, matches: [{ id: 'sec-edgar-filings' }] });
      case 'scrape':
        if (args.respectRobots === false) return textReply({ ok: true, via: 'agent:n1', durationMs: 5 });
        if (args.url === 'https://docs.example.com/obs/') {
          if (args.discoverLlmsTxt === false) return textReply({ ok: true, via: 'agent:n1', durationMs: 10, sourceUsed: 'origin_html' });
          companionCalls++;
          if (companionCalls === 1) return textReply({ ok: true, via: 'agent:n1', durationMs: 10, sourceUsed: 'companion_markdown', etag: '"m1"', metadata: { originEtag: '"h1"' } });
          if (companionCalls === 2) return textReply({ ok: true, via: 'cache:r2-d1', durationMs: 10, cached: true, revalidated: true, originStatus: 304, sourceUsed: 'companion_markdown' });
          return textReply({ ok: true, via: 'cache:r2-d1', durationMs: 10, cached: true, revalidated: true, originStatus: 304, sourceUsed: 'origin_html' });
        }
        return textReply({ ok: true, via: 'agent:n1', durationMs: 10, markdown: 'Version 2.0.0' });
      case 'fetch_url':
        return textReply({ ok: true, via: 'agent:n1', durationMs: 10, originStatus: 200, etag: '"e"', results: [{ body: '0123456789'.repeat(60), artifactId, nextOffset: 600 }] });
      case 'fetch_batch':
        return textReply({ ok: true, via: 'agent:n1', durationMs: 10, results: [{ bodyOmitted: true, hasMore: true, artifactId }, { bodyOmitted: true, hasMore: true, artifactId }] });
      case 'read_artifact':
        return textReply({ ok: false, via: 'hub', durationMs: 2, error: 'not_found' }, true);
      case 'interact':
        return textReply({
          ok: true,
          via: 'agent:n1',
          durationMs: 50,
          sessionId: 's1',
          finalUrl: 'https://quotes.toscrape.com/js/page/2/',
          actionScreenshotArtifacts: [
            { artifactId: shotId, mimeType: 'image/png', bytes: 100 },
            { artifactId: shotId, mimeType: 'image/png', bytes: 100 },
          ],
        });
      default:
        return textReply({ ok: true, via: 'hub', durationMs: 1 });
    }
  });

  try {
    const res = await runContractSuite({
      baseUrl: badMcpSrv.url,
      token: 'tok-test',
      expectVersion: '2.0.0',
      companionUrl: 'https://docs.example.com/obs/',
      politenessDelayMs: 0,
    });
    const byId = new Map(res.probes.map((p) => [p.id, p]));
    assert.equal(byId.get('0.3 artifact seam, clamp & search')?.status, 'FAIL');
    assert.equal(byId.get('1d companion intact after 1c')?.status, 'FAIL');
    assert.equal(byId.get('3a interact click + keepSession')?.status, 'FAIL');
    assert.match(byId.get('3a interact click + keepSession')?.evidence || '', /got 2/);
    assert.equal(byId.get('6c NXDOMAIN, SSRF & robots guard')?.status, 'FAIL');
  } finally {
    await badMcpSrv.close();
  }
});

test('runModelEval retries 429, handles 200 OpenRouter errors, rejects non-object tool args, and isolates model failures', async () => {
  let retryModelAttempts = 0;
  let badArgObserved = false;
  const fakeOrKey = 'r'.repeat(16);

  const mcpSrv = await startJsonServer((_req, res, body) => {
    const rpc = JSON.parse(body);
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(
      JSON.stringify({
        jsonrpc: '2.0',
        id: rpc.id,
        result: { isError: false, content: [{ type: 'text', text: JSON.stringify({ via: 'hub', durationMs: 1, ok: true }) }] },
      }),
    );
  });

  const orSrv = await startJsonServer((_req, res, body) => {
    const { model, messages } = JSON.parse(body);
    const toolMsgs = messages.filter((m) => m.role === 'tool');
    if (model === 'model/http200-error') {
      res.writeHead(200, { 'content-type': 'application/json' });
      return res.end(JSON.stringify({ error: { message: `provider overloaded ${fakeOrKey}` } }));
    }
    if (model === 'model/bad-args') {
      res.writeHead(200, { 'content-type': 'application/json' });
      if (toolMsgs.length === 0) {
        return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: null, tool_calls: [{ id: 'tc1', type: 'function', function: { name: 'scrape', arguments: 'null' } }] } }] }));
      }
      if (toolMsgs[0].content.includes('invalid_json_arguments')) badArgObserved = true;
      return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: 'done' } }] }));
    }
    retryModelAttempts++;
    if (retryModelAttempts === 1) {
      res.writeHead(429, { 'content-type': 'application/json', 'retry-after': '0' });
      return res.end(JSON.stringify({ error: { message: 'rate limited' } }));
    }
    res.writeHead(200, { 'content-type': 'application/json' });
    return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: 'recovered after 429' } }] }));
  });

  try {
    const evalRes = await runModelEval({
      baseUrl: mcpSrv.url,
      token: 'tok-test',
      openRouterKey: fakeOrKey,
      openRouterBase: orSrv.url,
      models: ['model/retry-429', 'model/http200-error', 'model/bad-args'],
      toolsList: [{ name: 'scrape', inputSchema: { type: 'object', properties: {} } }],
      expectVersion: '2.0.0',
      retryDelayMs: 1,
      maxRetries: 2,
    });
    const byModel = new Map(evalRes.models.map((m) => [m.model, m]));
    assert.ok(retryModelAttempts >= 2, '429 retry must have occurred');
    assert.match(byModel.get('model/http200-error')?.tasks[0]?.detail || '', /OpenRouter error: provider overloaded \[REDACTED\]/);
    assert.equal(badArgObserved, true, 'non-object JSON tool argument ("null") must be rejected');
  } finally {
    await mcpSrv.close();
    await orSrv.close();
  }
});

test('runGoDirectSuite verifies CLI subcommands and stdio MCP against a mock binary', { skip: process.platform === 'win32' }, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'edgefetch-mock-bin-'));
  const binPath = join(dir, 'edgefetch-mock');
  const script = `#!/usr/bin/env node
const args = process.argv.slice(2);
if (args[0] === 'version') { console.log('edgefetch 2.0.0'); process.exit(0); }
if (args[0] === 'doctor') { console.log(JSON.stringify({ ok: true, chrome: 'found' })); process.exit(0); }
if (args[0] === 'adapter-where') { console.log('crates-io'); process.exit(0); }
if (args[0] === 'scrape') {
  if (args[1].includes('crates.io')) console.log(JSON.stringify({ ok: true, extractorId: 'crates-io', markdown: 'MIT OR Apache-2.0', wordCount: 3 }));
  else console.log(JSON.stringify({ ok: true, sourceUsed: 'origin_document', contentType: 'application/xml', markdown: 'RFC 9110' }));
  process.exit(0);
}
if (args[0] === 'mcp') {
  let buf = '';
  process.stdin.setEncoding('utf8');
  process.stdin.on('data', (chunk) => {
    buf += chunk;
    let i;
    while ((i = buf.indexOf('\\n')) >= 0) {
      const line = buf.slice(0, i).trim();
      buf = buf.slice(i + 1);
      if (!line) continue;
      const req = JSON.parse(line);
      let result = {};
      if (req.method === 'ping') result = {};
      else if (req.method === 'initialize') result = { serverInfo: { name: 'edgefetch-local', version: '2.0.0' } };
      else if (req.method === 'tools/list') {
        result = { tools: ['doctor', 'fetch_batch', 'fetch_url', 'map', 'scrape'].map((name) => ({ name, inputSchema: { type: 'object', properties: {} } })) };
      } else if (req.method === 'tools/call') {
        const n = req.params.name;
        const payload = n === 'map' ? { total: 10, urls: Array.from({ length: 10 }, (_, k) => 'https://example.com/' + k) }
          : n === 'fetch_batch' ? { results: [{ status: 200 }, { status: 200 }] }
          : n === 'scrape' ? { ok: true, markdown: 'robots.txt Crawl-delay politeness documentation excerpt with more than forty characters' }
          : { ok: true };
        result = { isError: false, content: [{ type: 'text', text: JSON.stringify(payload) }] };
      }
      process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: req.id, result }) + '\\n');
    }
  });
}
`;
  writeFileSync(binPath, script, 'utf8');
  chmodSync(binPath, 0o755);
  try {
    const res = await runGoDirectSuite({ binPath, expectVersion: '2.0.0', siteUrl: 'https://example.com/' });
    assert.equal(res.failed, 0, JSON.stringify(res.probes, null, 2));
    assert.equal(res.passed, 7);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
