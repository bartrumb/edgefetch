import assert from 'node:assert/strict';
import http from 'node:http';
import test from 'node:test';

import {
  createMcpClient,
  findInternalKeys,
  formatMarkdownReport,
  parseDotEnv,
  redactSecrets,
  resolveOpenRouterModels,
  runContractSuite,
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

test('parseDotEnv, findInternalKeys, redactSecrets, and formatMarkdownReport escaping', () => {
  const env = parseDotEnv('# comment\nEDGEFETCH_URL="https://hub.example.com"\nOPENROUTER_API_KEY=\'sk-test\'\n');
  assert.equal(env.EDGEFETCH_URL, 'https://hub.example.com');
  assert.equal(env.OPENROUTER_API_KEY, 'sk-test');
  assert.deepEqual(findInternalKeys({ ok: true, nested: [{ _llmsProbed: true }], _originEtag: 'x' }), ['$.nested[0]._llmsProbed', '$._originEtag']);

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
  assert.ok(md.includes('a \\| b c [REDACTED]'), `markdown cell must escape pipes/newlines and redact secrets: ${md}`);
});

test('createMcpClient parses SSE replies and redacts secrets on HTTP/non-JSON errors', async () => {
  const srv = await startJsonServer((req, res) => {
    if (req.url === '/mcp' && req.headers['x-mode'] !== 'bad') {
      res.writeHead(200, { 'content-type': 'text/event-stream; charset=utf-8' });
      res.end('event: message\ndata: {"jsonrpc":"2.0","id":1,"result":{"tools":[]}}\n\n');
    }
  });
  const fakeTok = 'x'.repeat(16);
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

    const errClient = createMcpClient({ baseUrl: errSrv.url, token: fakeTok });
    await assert.rejects(() => errClient.rpc('tools/list'), (e) => {
      assert.ok(e.message.includes('HTTP 502'));
      assert.ok(!e.message.includes(fakeTok));
      return true;
    });

    const njClient = createMcpClient({ baseUrl: nonJsonSrv.url, token: fakeTok });
    await assert.rejects(() => njClient.rpc('tools/list'), (e) => {
      assert.ok(e.message.includes('non-JSON'));
      assert.ok(!e.message.includes(fakeTok));
      return true;
    });
  } finally {
    await srv.close();
    await errSrv.close();
    await nonJsonSrv.close();
  }
});

test('runContractSuite and runModelEval pass end-to-end against hermetic MCP and OpenRouter mocks', async () => {
  const openapiBody = JSON.stringify({
    openapi: '3.1.0',
    info: { title: 'EdgeFetch', version: '2.0.0', description: 'A'.repeat(700) },
    paths: { '/v1/scrape': {} },
  });
  const artifactId = 'b'.repeat(64);
  const shotId = 'c'.repeat(64);
  let companionCalls = 0;
  let searchCalls = 0;

  const mockTools = [
    { name: 'list_agents', description: 'List connected nodes', inputSchema: { type: 'object', properties: {} } },
    { name: 'find_extractors', description: 'Find adapters', inputSchema: { type: 'object', properties: { query: { type: 'string' }, limit: { type: 'integer' } } } },
    { name: 'scrape', description: 'Scrape URL', inputSchema: { type: 'object', properties: { url: { type: 'string' }, preferOriginMarkdown: { type: 'boolean' }, discoverLlmsTxt: { type: 'boolean' }, maxAgeMs: { type: 'integer' } } } },
    { name: 'fetch_url', description: 'Fetch URL', inputSchema: { type: 'object', properties: { url: { type: 'string' }, maxChars: { type: 'integer' } } } },
    { name: 'read_artifact', description: 'Read artifact', inputSchema: { type: 'object', properties: { artifactId: { type: 'string' }, offset: { type: 'integer' }, limit: { type: 'integer' }, format: { type: 'string' } } } },
    { name: 'search_artifact', description: 'Search artifact', inputSchema: { type: 'object', properties: { artifactId: { type: 'string' }, text: { type: 'string' }, limit: { type: 'integer' } } } },
    { name: 'search', description: 'Web search', inputSchema: { type: 'object', properties: { query: { type: 'string' }, maxResults: { type: 'integer' }, limit: { type: 'integer' }, detail: { type: 'string' } } } },
    { name: 'interact', description: 'Browser interact', inputSchema: { type: 'object', properties: { url: { type: 'string' }, includeScreenshots: { type: 'boolean' }, actions: { type: 'array', items: { type: 'object' } } } } },
    { name: 'map', description: 'Map site', inputSchema: { type: 'object', properties: { url: { type: 'string' }, limit: { type: 'integer' } } } },
    ...Array.from({ length: 11 }, (_, i) => ({ name: `extra_tool_${i}`, description: 'Extra', inputSchema: { type: 'object', properties: {} } })),
  ];

  const mcpSrv = await startJsonServer((req, res, body) => {
    assert.equal(req.headers.authorization, 'Bearer tok-test');
    const rpc = JSON.parse(body);
    const send = (result) => {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, result }));
    };
    if (rpc.method === 'initialize') {
      return send({ protocolVersion: '2025-11-25', serverInfo: { name: 'edgefetch', version: '2.0.0' } });
    }
    if (rpc.method === 'tools/list') {
      return send({ tools: mockTools });
    }
    if (rpc.method === 'tools/call') {
      const { name, arguments: args = {} } = rpc.params;
      const textReply = (obj, isError = false, extraContent = []) =>
        send({ isError, content: [{ type: 'text', text: JSON.stringify(obj) }, ...extraContent] });

      switch (name) {
        case 'list_agents':
          return textReply({ via: 'hub', durationMs: 5, connected: 2, agents: [{ siteId: 'n1', version: '2.0.0' }, { siteId: 'n2', version: '2.0.0' }] });
        case 'find_extractors':
          return textReply({ via: 'hub', durationMs: 1, matches: [{ id: 'pypi-project', score: 9 }] });
        case 'scrape':
          if (args.url === 'https://docs.example.com/obs/') {
            if (args.discoverLlmsTxt === false) {
              return textReply({ ok: true, via: 'agent:n1', durationMs: 25, cached: false, sourceUsed: 'origin_html', markdown: '# HTML' });
            }
            companionCalls++;
            if (companionCalls === 1) {
              return textReply({ ok: true, via: 'agent:n1', durationMs: 120, cached: false, sourceUsed: 'companion_markdown', etag: '"md-1"', metadata: { originEtag: '"html-1"' }, markdown: '# MD' });
            }
            return textReply({ ok: true, via: 'cache:r2-d1', durationMs: 18, cached: true, revalidated: true, originStatus: 304, sourceUsed: 'companion_markdown', etag: '"md-1"', metadata: { originEtag: '"html-1"' }, markdown: '# MD' });
          }
          return textReply({ ok: true, via: 'agent:n1', durationMs: 42, markdown: '# EdgeFetch Version 2.0.0' });
        case 'fetch_url':
          if (String(args.url).includes('.invalid')) {
            return textReply({ ok: false, via: 'agent:n1', durationMs: 95, stageTimingsMs: { totalHubMs: 95 }, outcome: 'dns_not_found', retryable: false }, true);
          }
          return textReply({
            ok: true,
            via: 'agent:n1',
            durationMs: 30,
            originStatus: 200,
            etag: '"oa-1"',
            results: [{ body: openapiBody.slice(0, 600), artifactId, nextOffset: 600 }],
          });
        case 'read_artifact':
          if (args.format === 'image') {
            return textReply(
              { ok: true, via: 'hub', durationMs: 4, mimeType: 'image/png', totalBytes: 8 },
              false,
              [{ type: 'image', mimeType: 'image/png', data: 'iVBORw0KGgo=' }],
            );
          }
          return textReply({
            ok: true,
            via: 'hub',
            durationMs: 3,
            text: openapiBody.slice(Number(args.offset || 0), Number(args.offset || 0) + Number(args.limit || 200)),
          });
        case 'search_artifact':
          return textReply({ ok: true, via: 'hub', durationMs: 2, totalMatches: 1, matches: [{ offset: 40, text: '2.0.0' }] });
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
          return textReply({
            ok: true,
            via: 'agent:n1',
            durationMs: 220,
            finalUrl: 'https://quotes.toscrape.com/js/page/2/',
            actions: [{ type: 'click', ok: true, urlChanged: true }],
            actionScreenshotArtifacts: [{ artifactId: shotId, mimeType: 'image/png', bytes: 1234 }],
            markdown: '“This life is what you make it.” — Marilyn Monroe',
          });
        case 'map':
          return textReply({ ok: true, via: 'agent:n1', durationMs: 60, total: 15, discoveredTotal: 26, truncated: true, hasMore: true });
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
    if (userPrompt.includes('find_extractors')) {
      if (toolMsgs.length === 0) {
        return res.end(
          JSON.stringify({
            usage: { prompt_tokens: 100, completion_tokens: 30, cost: 0.0005 },
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: null,
                  tool_calls: [
                    { id: 'tc1', type: 'function', function: { name: 'find_extractors', arguments: JSON.stringify({ query: 'pypi', limit: 3 }) } },
                    { id: 'tc2', type: 'function', function: { name: 'scrape', arguments: { url: 'https://edgefetch.dev/' } } },
                  ],
                },
              },
            ],
          }),
        );
      }
      return res.end(JSON.stringify({ usage: { prompt_tokens: 120, completion_tokens: 20, cost: 0.0004 }, choices: [{ message: { role: 'assistant', content: 'Adapter: pypi-project, Version: 2.0.0' } }] }));
    }
    if (userPrompt.includes('maxChars: 600')) {
      if (toolMsgs.length === 0) {
        return res.end(
          JSON.stringify({
            usage: { prompt_tokens: 90, completion_tokens: 25, cost: 0.0003 },
            choices: [{ message: { role: 'assistant', content: null, tool_calls: [{ id: 'tc1', type: 'function', function: { name: 'fetch_url', arguments: JSON.stringify({ url: 'https://edgefetch.dev/openapi.json', maxChars: 600 }) } }] } }],
          }),
        );
      }
      if (toolMsgs.length === 1) {
        return res.end(
          JSON.stringify({
            usage: { prompt_tokens: 110, completion_tokens: 25, cost: 0.0003 },
            choices: [{ message: { role: 'assistant', content: null, tool_calls: [{ id: 'tc2', type: 'function', function: { name: 'read_artifact', arguments: JSON.stringify({ artifactId, offset: 600, limit: 300 }) } }] } }],
          }),
        );
      }
      return res.end(JSON.stringify({ usage: { prompt_tokens: 120, completion_tokens: 15, cost: 0.0002 }, choices: [{ message: { role: 'assistant', content: 'info.version is 2.0.0' } }] }));
    }
    if (toolMsgs.length === 0) {
      return res.end(
        JSON.stringify({
          usage: { prompt_tokens: 100, completion_tokens: 30, cost: 0.0004 },
          choices: [
            {
              message: {
                role: 'assistant',
                content: null,
                tool_calls: [{ id: 'tc1', type: 'function', function: { name: 'interact', arguments: JSON.stringify({ url: 'https://quotes.toscrape.com/js/', actions: [{ type: 'click', text: 'Next' }] }) } }],
              },
            },
          ],
        }),
      );
    }
    return res.end(JSON.stringify({ usage: { prompt_tokens: 120, completion_tokens: 15, cost: 0.0002 }, choices: [{ message: { role: 'assistant', content: 'Marilyn Monroe' } }] }));
  });

  try {
    const contracts = await runContractSuite({
      baseUrl: mcpSrv.url,
      token: 'tok-test',
      expectVersion: '2.0.0',
      companionUrl: 'https://docs.example.com/obs/',
      politenessDelayMs: 0,
    });
    assert.equal(contracts.failed, 0, JSON.stringify(contracts.probes, null, 2));
    assert.equal(contracts.skipped, 0);
    assert.equal(contracts.passed, 14);

    const models = await resolveOpenRouterModels({ modelsArg: 'auto', openRouterBase: orSrv.url });
    assert.deepEqual(models, ['anthropic/claude-sonnet-5.6', 'openai/gpt-6.2-sol-pro', 'google/gemini-4-neon', 'x-ai/grok-4.7']);

    const evalRes = await runModelEval({
      baseUrl: mcpSrv.url,
      token: 'tok-test',
      openRouterKey: 'or-test',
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

test('runContractSuite detects artifact error/seam break, companion cache poisoning, and duplicate screenshots', async () => {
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
        return textReply({ via: 'hub', durationMs: 1, matches: [{ id: 'pypi-project' }] });
      case 'scrape':
        if (args.url === 'https://docs.example.com/obs/') {
          if (args.discoverLlmsTxt === false) return textReply({ ok: true, via: 'agent:n1', durationMs: 10, sourceUsed: 'origin_html' });
          companionCalls++;
          if (companionCalls === 1) return textReply({ ok: true, via: 'agent:n1', durationMs: 10, sourceUsed: 'companion_markdown', etag: '"m1"', metadata: { originEtag: '"h1"' } });
          if (companionCalls === 2) return textReply({ ok: true, via: 'cache:r2-d1', durationMs: 10, cached: true, revalidated: true, originStatus: 304, sourceUsed: 'companion_markdown' });
          // 1d poisoned: fell back to origin_html
          return textReply({ ok: true, via: 'cache:r2-d1', durationMs: 10, cached: true, revalidated: true, originStatus: 304, sourceUsed: 'origin_html' });
        }
        return textReply({ ok: true, via: 'agent:n1', durationMs: 10, markdown: 'Version 2.0.0' });
      case 'fetch_url':
        if (String(args.url).includes('.invalid')) return textReply({ ok: false, via: 'agent:n1', durationMs: 50, outcome: 'dns_not_found', retryable: false }, true);
        return textReply({ ok: true, via: 'agent:n1', durationMs: 10, originStatus: 200, results: [{ body: '0123456789'.repeat(60), artifactId, nextOffset: 600 }] });
      case 'read_artifact':
        // Error reply with valid envelope and empty text must FAIL 0.3 (never silently pass)
        return textReply({ ok: false, via: 'hub', durationMs: 2, error: 'not_found' }, true);
      case 'search_artifact':
        return textReply({ ok: true, via: 'hub', durationMs: 2, totalMatches: 1 });
      case 'search':
        return textReply({ ok: true, via: 'cache:d1(edge-map+serper)', cached: true, costUsd: 0, durationMs: 5, results: [{ url: 'a' }, { url: 'b' }] });
      case 'interact':
        // Duplicate screenshots (2 instead of 1) must FAIL 3a
        return textReply({
          ok: true,
          via: 'agent:n1',
          durationMs: 50,
          finalUrl: 'https://quotes.toscrape.com/js/page/2/',
          actions: [{ type: 'click', ok: true, urlChanged: true }],
          actionScreenshotArtifacts: [
            { artifactId: shotId, mimeType: 'image/png', bytes: 1234 },
            { artifactId: shotId, mimeType: 'image/png', bytes: 1234 },
          ],
        });
      case 'map':
        return textReply({ ok: true, via: 'agent:n1', durationMs: 10, total: 15, discoveredTotal: 25, truncated: true, hasMore: true });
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
    assert.equal(byId.get('0.3 artifact seam & search')?.status, 'FAIL');
    assert.equal(byId.get('1d companion intact after 1c')?.status, 'FAIL');
    assert.equal(byId.get('3a interact click-by-text')?.status, 'FAIL');
    assert.match(byId.get('3a interact click-by-text')?.evidence || '', /got 2/);
  } finally {
    await badMcpSrv.close();
  }
});

test('runModelEval retries 429, handles 200 OpenRouter errors, rejects non-object tool args, and isolates model failures', async () => {
  let retryModelAttempts = 0;
  let badArgObserved = false;

  const mcpSrv = await startJsonServer((_req, res, body) => {
    const rpc = JSON.parse(body);
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(
      JSON.stringify({
        jsonrpc: '2.0',
        id: rpc.id,
        result: { isError: false, content: [{ type: 'text', text: JSON.stringify({ via: 'hub', durationMs: 1, ok: true, matches: [{ id: 'pypi-project' }], markdown: '2.0.0' }) }] },
      }),
    );
  });

  const orSrv = await startJsonServer((_req, res, body) => {
    const payload = JSON.parse(body);
    const { model, messages } = payload;
    const toolMsgs = messages.filter((m) => m.role === 'tool');

    const fakeOrKey = 'r'.repeat(16);
    if (model === 'model/http200-error') {
      res.writeHead(200, { 'content-type': 'application/json' });
      return res.end(JSON.stringify({ error: { message: `provider overloaded ${fakeOrKey}` } }));
    }
    if (model === 'model/bad-args') {
      res.writeHead(200, { 'content-type': 'application/json' });
      if (toolMsgs.length === 0) {
        return res.end(
          JSON.stringify({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: null,
                  tool_calls: [{ id: 'tc1', type: 'function', function: { name: 'scrape', arguments: 'null' } }],
                },
              },
            ],
          }),
        );
      }
      if (toolMsgs[0].content.includes('invalid_json_arguments')) badArgObserved = true;
      return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: 'done' } }] }));
    }
    if (model === 'model/retry-429') {
      retryModelAttempts++;
      if (retryModelAttempts === 1) {
        res.writeHead(429, { 'content-type': 'application/json', 'retry-after': '0' });
        return res.end(JSON.stringify({ error: { message: 'rate limited' } }));
      }
      res.writeHead(200, { 'content-type': 'application/json' });
      const userPrompt = messages.find((m) => m.role === 'user')?.content || '';
      if (userPrompt.includes('find_extractors')) {
        if (toolMsgs.length === 0) {
          return res.end(
            JSON.stringify({
              choices: [
                {
                  message: {
                    role: 'assistant',
                    content: null,
                    tool_calls: [
                      { id: 't1', type: 'function', function: { name: 'find_extractors', arguments: '{"query":"pypi"}' } },
                      { id: 't2', type: 'function', function: { name: 'scrape', arguments: '{"url":"https://edgefetch.dev/"}' } },
                    ],
                  },
                },
              ],
            }),
          );
        }
        return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: 'pypi-project 2.0.0' } }] }));
      }
      if (userPrompt.includes('maxChars: 600')) {
        if (toolMsgs.length === 0) {
          return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: null, tool_calls: [{ id: 't1', type: 'function', function: { name: 'fetch_url', arguments: '{"url":"https://edgefetch.dev/openapi.json","maxChars":600}' } }] } }] }));
        }
        if (toolMsgs.length === 1) {
          return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: null, tool_calls: [{ id: 't2', type: 'function', function: { name: 'read_artifact', arguments: '{"artifactId":"a","offset":600,"limit":300}' } }] } }] }));
        }
        return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: '2.0.0' } }] }));
      }
      if (toolMsgs.length === 0) {
        return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: null, tool_calls: [{ id: 't1', type: 'function', function: { name: 'interact', arguments: '{"url":"https://quotes.toscrape.com/js/","actions":[{"type":"click","text":"Next"}]}' } }] } }] }));
      }
      return res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: 'Marilyn Monroe' } }] }));
    }
  });

  try {
    const evalRes = await runModelEval({
      baseUrl: mcpSrv.url,
      token: 'tok-test',
      openRouterKey: 'r'.repeat(16),
      openRouterBase: orSrv.url,
      models: ['model/retry-429', 'model/http200-error', 'model/bad-args'],
      toolsList: [{ name: 'scrape', inputSchema: { type: 'object', properties: {} } }],
      expectVersion: '2.0.0',
      retryDelayMs: 1,
      maxRetries: 2,
    });
    const byModel = new Map(evalRes.models.map((m) => [m.model, m]));
    assert.equal(byModel.get('model/retry-429')?.passed, 3, JSON.stringify(byModel.get('model/retry-429')));
    assert.equal(byModel.get('model/http200-error')?.passed, 0);
    assert.match(byModel.get('model/http200-error')?.tasks[0]?.detail || '', /OpenRouter error: provider overloaded \[REDACTED\]/);
    assert.equal(badArgObserved, true, 'non-object JSON tool argument ("null") must be rejected before calling MCP');
  } finally {
    await mcpSrv.close();
    await orSrv.close();
  }
});
