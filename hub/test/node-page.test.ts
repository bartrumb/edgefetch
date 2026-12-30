// What the hub adds to a scrape that a node answered: collections, changes and the language model.
import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import search0001Sql from '../migrations/search/0001_fts.sql';
import type { HubSocketLike } from '../src/agent-hub.ts';
import { createAskNode, type NodeCall, type NodeDeps, type NodeRelayStub } from '../src/node-processing.ts';
import { addHubPart, splitPayload } from '../src/node-page.ts';
import {
  relayReplyToResponse,
  type NodePage,
  type RelayOptions,
  type RelayReplyBody,
  type RelayRequestBody,
} from '../src/node-relay.ts';
import { RequestTracer } from '../src/otel.ts';
import { D1FtsSearchIndex } from '../src/search-index.ts';
import type { OptionalStorageBindings } from '../src/storage.ts';
import { capturedFixtureResponse, loadCapturedFixture } from './helpers/captured-fixtures.ts';
import { connectTestNode } from './helpers/test-node.mjs';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { createTestHubEngine } from './support/stores.ts';

const URL_ = 'https://docs.astral.sh/uv/';
const DOCS_INDEX = loadCapturedFixture('docs-uv-index-html');
const DOCS_INSTALL = loadCapturedFixture('docs-uv-install-html');
const DOCS_PROJECTS = loadCapturedFixture('docs-uv-projects-html');
const CONGRESS_BILL_FIXTURE = loadCapturedFixture('congress-bill-118-hr815-api');
const HOSTILE_LOGIN_WALL_HTML =
  '<!doctype html><html><head><title>Sign in</title></head><body><main><h1>Sign in to view Rust documentation</h1><form action="/login" method="post"><label>Email <input type="email" name="email"></label><label>Password <input type="password" name="password"></label><button type="submit">Log in</button></form></main></body></html>';

/** A hub that has one node. */
const hubWith = (node: NodeRelayStub, env: OptionalStorageBindings = {} as OptionalStorageBindings): NodeDeps => ({
  env,
  shardsFor: () => [node],
  robotsBypassHosts: async () => [],
});

/** Connects the real Go test node while recording every relay envelope sent to it. */
function createRecordingGoNode(
  fetchSite: (url: string) => Response | Promise<Response>,
  opts: {
    siteId?: string;
    transformReply?: (envelope: RelayRequestBody, reply: RelayReplyBody) => RelayReplyBody;
  } = {},
) {
  const sent: Array<{ envelope: RelayRequestBody; options: RelayOptions | undefined; payload: Record<string, unknown> }> = [];
  const sites = {
    fetchSite: async (url: string) => {
      if (new URL(url).pathname === '/robots.txt') {
        return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
      }
      return fetchSite(url);
    },
    search: async () => ({ status: 503, results: [], failedProviders: 0 }),
  };
  const runOnGoNode = connectTestNode(sites);
  const node: NodeRelayStub = {
    relayToNode: async (envelope, options) => {
      sent.push({ envelope, options, payload: JSON.parse(atob(envelope.bodyB64!)) as Record<string, unknown> });
      const rawReply = JSON.parse(await runOnGoNode({ relay: envelope })) as RelayReplyBody;
      const reply = opts.transformReply ? opts.transformReply(envelope, rawReply) : rawReply;
      return { siteId: opts.siteId ?? 'site-a', reply };
    },
  };
  return {
    sites,
    node,
    sent,
    ask: ({ env, ...call }: NodeCall & { env?: OptionalStorageBindings }) => createAskNode(hubWith(node, env))(call),
  };
}

async function withHub(run: (h: {
  env: OptionalStorageBindings;
  asked: RelayRequestBody[];
  sentPayload: () => Record<string, unknown>;
  ask: (payload: Record<string, unknown>, userId?: string) => Promise<Record<string, unknown>>;
  setFixture: (fixture: 'index' | 'install' | 'hostile-login-wall') => void;
  setOmitRelayPages: (omit: boolean) => void;
}) => Promise<void>): Promise<void> {
  const dir = await mkdtemp(join(tmpdir(), 'edgefetch-node-page-'));
  const search = new NodeSqliteD1Database(':memory:', [{ name: '0001_fts.sql', sql: search0001Sql }]);
  const env = { ARTIFACTS: new NodeFsR2Bucket(dir), SEARCH: search } as unknown as OptionalStorageBindings;
  let mode: 'index' | 'install' | 'hostile-login-wall' = 'index';
  let omitRelayPages = false;
  const recording = createRecordingGoNode(
    () => {
      if (mode === 'hostile-login-wall') {
        return new Response(HOSTILE_LOGIN_WALL_HTML, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } });
      }
      return capturedFixtureResponse(mode === 'install' ? DOCS_INSTALL : DOCS_INDEX);
    },
    {
      transformReply: (_envelope, reply) => (omitRelayPages ? { ...reply, pages: undefined } : reply),
    },
  );
  const askNode = createAskNode(hubWith(recording.node, env));
  try {
    await run({
      env,
      get asked() {
        return recording.sent.map((s) => s.envelope);
      },
      sentPayload: () => recording.sent.at(-1)!.payload,
      ask: async (payload, userId = 'owner') => {
        const out = await askNode({ path: '/v1/scrape', payload: { url: URL_, ...payload }, userId, source: 'test' });
        assert.ok(out, 'a node must answer');
        return { httpStatus: out.status, ...out.body };
      },
      setFixture: (next) => {
        mode = next;
      },
      setOmitRelayPages: (omit) => {
        omitRelayPages = omit;
      },
    });
  } finally {
    search.close();
    await rm(dir, { recursive: true, force: true });
  }
}

test('node page: a scrape into a collection is indexed from the whole page, under its owner', async () => {
  await withHub(async (h) => {
    const idx = new D1FtsSearchIndex(h.env.SEARCH!);
    const hits = async (collectionId: string) => [
      ...new Set((await idx.searchCollection({ collectionId, query: 'Rust', limit: 5 })).map((x) => x.url)),
    ];

    await h.ask({ collectionId: 'docs', maxChars: 10 });
    assert.equal(h.asked[0]!.wantPages, true);
    assert.equal('collectionId' in h.sentPayload(), false, 'the collection is the hub\'s business');
    assert.deepEqual(await hits('docs'), [URL_], 'words after maxChars are found too');

    await h.ask({ collectionId: 'mine' }, 'gh_7');
    assert.deepEqual(await hits('private:gh_7:mine'), [URL_]);
    assert.deepEqual(await hits('mine'), [], 'a member\'s page is not in a public collection');

    const other = await h.ask({ collectionId: 'private:gh_8:mine' }, 'gh_7');
    assert.deepEqual([other.httpStatus, other.error], [403, 'forbidden_collection']);
    assert.equal(h.asked.length, 2, 'no node is asked');

    h.setFixture('hostile-login-wall');
    const wallOut = await h.ask({ collectionId: 'walls' });
    assert.equal(wallOut.contentState, 'login_wall', 'hostile login wall must be classified as login_wall');
    h.setFixture('index');
    await h.ask({ collectionId: 'temp', ephemeral: true });
    assert.deepEqual([...(await hits('walls')), ...(await hits('temp'))], []);
    assert.deepEqual(await idx.searchCollection({ collectionId: 'walls', query: 'Sign', limit: 5 }), []);

    h.setOmitRelayPages(true);
    assert.match(String((await h.ask({ collectionId: 'docs' })).warnings), /too large to index/);
  });
});

test('node page: a request that names a node goes to that node only', async () => {
  const seen: unknown[] = [];
  const unavailableNamedNodeProtocol: NodeRelayStub = {
    relayToNode: async (envelope, opts) => {
      seen.push(opts, JSON.parse(atob(envelope.bodyB64!)));
      return null;
    },
  };
  const ask = createAskNode(hubWith(unavailableNamedNodeProtocol));
  const out = await ask({ path: '/v1/map', payload: { url: URL_, site: ' Home ' }, userId: 'owner', source: 'test' });
  assert.deepEqual([out.status, out.body.error, out.body.message], [503, 'no_agents', 'The node "home" is busy or not connected.']);
  assert.deepEqual(seen, [{ needsBrowser: false, site: 'home' }, { url: URL_ }]);
});

test('node page: changes compares with the version this caller saw last', async () => {
  await withHub(async (h) => {
    const formats = ['markdown', { type: 'changeTracking', tag: 'nightly' }];
    const first = await h.ask({ formats });
    assert.deepEqual(h.sentPayload().formats, ['markdown']);
    assert.deepEqual(first.changeTracking, { changeStatus: 'new', tag: 'nightly' });

    assert.equal(((await h.ask({ formats: ['changes'] })) as { changes: { status: string } }).changes.status, 'same');

    h.setFixture('install');
    const other = (await h.ask({ formats }, 'gh_7')) as { changes: { status: string } };
    assert.equal(other.changes.status, 'new', 'a member has seen no version yet');
    const changed = (await h.ask({ formats: ['changes'] })) as { changes: { status: string; diffPreview: string }; text?: string };
    assert.equal(changed.changes.status, 'changed');
    assert.match(changed.changes.diffPreview, /^-/m);
    assert.match(changed.changes.diffPreview, /^\+/m);
    assert.equal('text' in changed, false, 'a format nobody asked for is not returned');
    assert.equal('changeTracking' in changed, false);

    // A page read with the caller's own headers may differ for each caller, so it is neither compared nor kept.
    const withHeaders = (await h.ask({ formats, headers: { 'X-Region': 'eu' } })) as { changes: { status: string } };
    assert.equal(withHeaders.changes.status, 'new');
  });
});

test('node page: the language model runs on the hub, and no node sees the caller\'s model key', async () => {
  const llm = { provider: 'openrouter', baseUrl: 'https://openrouter.ai/api/v1', model: 'some/model', apiKey: 'made-up-model-key' }; // gitleaks:allow
  let reply = JSON.stringify({ language: 'Rust' });
  const sent: string[] = [];
  const openRouterJsonSchemaProtocolFetch: typeof fetch = async (_u, init) => {
    sent.push(String(init?.body));
    return Response.json({ choices: [{ message: { role: 'assistant', content: reply } }] });
  };
  const env = { SAFE_FETCH: openRouterJsonSchemaProtocolFetch } as unknown as OptionalStorageBindings;
  const payload = { url: URL_, llm, formats: ['markdown', { type: 'json', schema: { type: 'object', properties: { language: { type: 'string' } } } }] };
  const split = splitPayload(payload, { env, path: '/v1/scrape', userId: 'owner' });
  assert.ok(split.part);
  assert.equal(JSON.stringify(split.plan.forNode).includes('made-up-model-key'), false);

  const capturedNode = createRecordingGoNode(() => capturedFixtureResponse(DOCS_INDEX));
  const capturedOut = await capturedNode.ask({ path: '/v1/scrape', payload: { url: URL_ }, userId: 'owner', source: 'test' });
  const capturedPage: NodePage = { url: URL_, title: String(capturedOut.body.title ?? 'uv'), markdown: String(capturedOut.body.markdown ?? '') };

  const note = 'Keyless heuristic schema extraction could not match [language] from page structure';
  const body: Record<string, unknown> = { ok: true, url: URL_, json: { name: 'uv' }, jsonExtractionMode: 'heuristic', warnings: [note] };
  const add = (p: typeof payload, part: typeof split.part, out: Record<string, unknown>) =>
    addHubPart({ part: part!, payload: p, body: out, pages: [capturedPage], env, userId: 'owner', isPrivate: false });
  await add(payload, split.part, body);
  assert.deepEqual(body, { ok: true, url: URL_, json: { name: 'uv', language: 'Rust' }, jsonExtractionMode: 'llm' });
  assert.equal(sent.length, 1);

  // When the model fails, the node's own extraction stays, with its note.
  reply = 'sorry, no';
  const kept: Record<string, unknown> = { ok: true, url: URL_, json: { name: 'uv' }, jsonExtractionMode: 'heuristic', warnings: [note] };
  await add(payload, split.part, kept);
  assert.equal(kept.jsonExtractionMode, 'heuristic');
  assert.deepEqual(kept.warnings, [note]);

  // Without a model the node's answer is complete.
  const keyless = splitPayload({ url: URL_, formats: ['summary'] }, { env: {}, path: '/v1/scrape', userId: 'owner' });
  assert.equal(keyless.part, null);
});

const CONGRESS_BILL_URL = CONGRESS_BILL_FIXTURE.url;

function capturedOfficialApiEnv(status: number, asked: Array<{ url: string; apiKeyHeader: string | null }>) {
  return {
    SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : null;
      const u = req ? req.url : String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n');
      const hdrs = new Headers(init?.headers ?? req?.headers);
      asked.push({ url: u, apiKeyHeader: hdrs.get('x-api-key') });
      return capturedFixtureResponse(CONGRESS_BILL_FIXTURE, { status });
    },
  } as unknown as OptionalStorageBindings;
}

test('node page: the hub asks an official API with the key, and the node gets the answer without it', async () => {
  const key = 'made-up-datagov-key-123'; // gitleaks:allow
  const asked: Array<{ url: string; apiKeyHeader: string | null }> = [];
  const h = createRecordingGoNode(() => capturedFixtureResponse(DOCS_INDEX));
  const call = (path: '/v1/scrape' | '/v1/extract', payload: Record<string, unknown>, status = 200) =>
    h.ask({ path, payload, userId: 'owner', source: 'test', env: capturedOfficialApiEnv(status, asked) });

  for (const [path, page] of [['/v1/scrape', { url: CONGRESS_BILL_URL }], ['/v1/extract', { urls: [CONGRESS_BILL_URL, URL_] }]] as const) {
    for (const keys of [{ apiKeys: { 'api-data-gov': key } }, { headers: { 'x-edgefetch-api-keys': JSON.stringify({ 'api-data-gov': key }) } }]) {
      h.sent.length = asked.length = 0;
      const out = await call(path, { ...page, ...keys });
      assert.equal(out.status, 200);
      assert.equal(asked[0]!.apiKeyHeader, key);
      assert.equal(new URL(asked[0]!.url).searchParams.get('api_key'), null);
      const { envelope, payload } = h.sent[0]!;
      assert.equal(envelope.officialApis?.length, 1);
      assert.equal(envelope.officialApis[0]!.url, CONGRESS_BILL_URL);
      assert.match(envelope.officialApis[0]!.body, /"number":\s*"815"/);
      assert.equal(`${JSON.stringify(envelope)}${JSON.stringify(payload)}`.includes(key), false, 'the key stays on the hub');
      assert.equal(payload.visibility, 'private', 'what a caller reads with their own key is theirs');
    }
  }

  // The API's own address has no page to fall back on, so its refusal is the answer. The other pages are still read.
  h.sent.length = 0;
  const refused = await call('/v1/scrape', { url: CONGRESS_BILL_URL, apiKeys: { 'api-data-gov': key } }, 404);
  assert.deepEqual([refused?.status, refused?.body.adapter, h.sent.length], [404, 'congress-gov', 0]);
  const mixed = await call('/v1/extract', { urls: [CONGRESS_BILL_URL, URL_], apiKeys: { 'api-data-gov': key } }, 404);
  assert.deepEqual(h.sent[0]!.payload.urls, [URL_]);
  assert.deepEqual((mixed!.body.failedResults as Array<{ url: string; status: number }>).map((f) => [f.url, f.status]), [[CONGRESS_BILL_URL, 404]]);

  const noKey = await call('/v1/scrape', { url: 'https://apps.bea.gov/api/data?method=GetDataSetList&ResultFormat=JSON' });
  assert.deepEqual([noKey?.status, noKey?.body.error], [422, 'key_required']);
});

test('node page: a node hears nothing about connected servers or caller credentials', async () => {
  const h = createRecordingGoNode(() => capturedFixtureResponse(DOCS_INDEX));
  await h.ask({ path: '/v1/scrape', payload: { url: URL_, preferMcp: true, allowedMcpTools: ['a.b'], auth: { type: 'bearer' } }, userId: 'owner', source: 'test' });
  assert.deepEqual(h.sent[0]!.payload, { url: URL_, visibility: 'private' });

  const refused = await h.ask({ path: '/v1/scrape', payload: { url: URL_, cookies: 'a=b' }, userId: 'owner', source: 'test' });
  assert.deepEqual([refused?.status, refused?.body.error, h.sent.length], [400, 'session_cookies_not_supported', 1]);
});

test('node page: an extract into a collection indexes each page that was read', async () => {
  await withHub(async ({ env }) => {
    const wallUrl = 'https://example.com/wall';
    const hugeUrl = 'https://example.com/huge';
    const h = createRecordingGoNode(
      (url) => {
        if (url === wallUrl) {
          return new Response(HOSTILE_LOGIN_WALL_HTML, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } });
        }
        return capturedFixtureResponse(url === hugeUrl ? DOCS_PROJECTS : DOCS_INDEX);
      },
      {
        // Omit the third page from relay `pages` to simulate the node dropping an oversized page from indexing.
        transformReply: (_envelope, reply) => ({
          ...reply,
          pages: reply.pages?.filter((p) => p.url !== hugeUrl),
        }),
      },
    );
    const out = await h.ask({ path: '/v1/extract', payload: { urls: [URL_, wallUrl, hugeUrl], collectionId: 'docs' }, userId: 'gh_7', source: 'test', env });
    assert.equal(h.sent[0]!.envelope.wantPages, true);
    const wallItem = ((out!.body.results ?? []) as Array<{ url?: string; contentState?: string }>).find((r) => r.url === wallUrl);
    assert.equal(wallItem?.contentState, 'login_wall', 'extract must classify wallUrl as login_wall');
    const idx = new D1FtsSearchIndex(env.SEARCH!);
    const hits = await idx.searchCollection({ collectionId: String(out!.body.collectionId), query: 'Rust', limit: 5 });
    assert.deepEqual([...new Set(hits.map((x) => x.url))], [URL_]);
    assert.deepEqual(await idx.searchCollection({ collectionId: String(out!.body.collectionId), query: 'Sign', limit: 5 }), []);
    assert.match(String(out!.body.warnings), /too large to index/);
  });
});

/** Offline `/v1/interact` wire-protocol harness verifying session-ID pinning and `closeSession` routing without headless Chrome. */
function createBrowserSessionPinningProtocolHarness(sessionId: string, siteId: string) {
  const sent: Array<{ envelope: RelayRequestBody; options: RelayOptions | undefined; payload: Record<string, unknown> }> = [];
  const node: NodeRelayStub = {
    relayToNode: async (envelope, options) => {
      if (envelope.path !== '/v1/interact') {
        throw new Error(`BrowserSessionPinningProtocolHarness only handles /v1/interact, got ${envelope.path}`);
      }
      const payload = JSON.parse(atob(envelope.bodyB64!)) as Record<string, unknown>;
      sent.push({ envelope, options, payload });
      const body = payload.keepSession ? { ok: true, sessionId } : { ok: true };
      return { siteId, reply: { status: 200, bodyB64: btoa(JSON.stringify(body)) } };
    },
  };
  return {
    sent,
    ask: (payload: Record<string, unknown>) =>
      createAskNode(hubWith(node))({ path: '/v1/interact', payload, principal: 'client-a', userId: 'owner', source: 'test' }),
  };
}

test('node page: a kept browser session goes back to the node that holds it', async () => {
  const id = 'efi_0123456789abcdef01234567.0123456789abcdef0123456789abcdef'; // gitleaks:allow
  const h = createBrowserSessionPinningProtocolHarness(id, 'home-2');

  const opened = await h.ask({ url: URL_, keepSession: true });
  assert.equal(opened?.body.sessionId, `home-2.${id}`);
  await h.ask({ sessionId: opened?.body.sessionId, closeSession: true });
  const { envelope, options, payload } = h.sent[1]!;
  assert.deepEqual([options, payload.sessionId, envelope.principal], [{ needsBrowser: true, site: 'home-2' }, id, 'client-a']);

  assert.equal('sessionId' in (await h.ask({ url: URL_ }))!.body, false, 'the node closed it');
  assert.equal((await h.ask({ sessionId: id }))?.status, 400);
  const gone = createAskNode(hubWith({ relayToNode: async () => null }));
  const lost = await gone({ path: '/v1/interact', payload: { sessionId: `home-2.${id}` }, userId: 'owner', source: 'test' });
  assert.deepEqual([lost?.status, lost?.body.error], [503, 'session_node_unavailable']);
});

/** Wire-protocol harness exercising Hub R2 artifact persistence for node screenshot relay envelopes. */
function createScreenshotRelayEnvelopeProtocolHarness(
  env: OptionalStorageBindings,
  shotB64: string,
  actionShotB64: string,
) {
  const node: NodeRelayStub = {
    relayToNode: async () => ({
      siteId: 'site-a',
      reply: {
        status: 200,
        bodyB64: btoa(JSON.stringify({ ok: true, url: URL_, screenshotBase64: shotB64, actionScreenshots: [actionShotB64] })),
      },
    }),
  };
  return createAskNode(hubWith(node, env));
}

test('node page: the hub keeps the screenshots a node took, unless the scrape keeps nothing', async () => {
  await withHub(async (h) => {
    const shot = btoa('\x89PNG page');
    const actionShot = btoa('\xff\xd8\xff step');
    const askScreenshot = createScreenshotRelayEnvelopeProtocolHarness(h.env, shot, actionShot);

    const kept = (await askScreenshot({ path: '/v1/scrape', payload: { url: URL_, formats: ['screenshot'] }, userId: 'owner', source: 'test' })).body;
    assert.deepEqual([kept.screenshotMimeType, kept.screenshotBytes, kept.screenshotBase64], ['image/png', 9, shot]);
    assert.match(String(kept.screenshotArtifactId), /^[0-9a-f]{64}$/);
    assert.deepEqual((kept.actionScreenshotArtifacts as Array<{ mimeType: string; bytes: number }>).map((a) => [a.mimeType, a.bytes]), [['image/jpeg', 8]]);

    const dropped = (await askScreenshot({ path: '/v1/scrape', payload: { url: URL_, formats: ['screenshot'], ephemeral: true }, userId: 'owner', source: 'test' })).body;
    assert.deepEqual([dropped.screenshotArtifactId, dropped.actionScreenshotArtifacts], [undefined, undefined]);
  });
});

test('node page: a page that needs a browser goes on to a node that has one', async () => {
  const APP = 'https://app.example.com/guide';
  const thin = '<!doctype html><html><head><title>App</title><script src="/app.js"></script></head><body><div id="root"></div></body></html>';
  const site = () => new Response(thin, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } });
  // Both run the real Go node. The test node never has a browser, so what counts here is which one is asked, and for what.
  const lite = createRecordingGoNode(site, { siteId: 'lite' });
  const full = createRecordingGoNode(site, { siteId: 'full' });
  let fullIsConnected = true;
  const logged: string[] = [];
  const ask = createAskNode({
    ...hubWith({
      relayToNode: async (envelope, options) => {
        if (options?.needsBrowser) return fullIsConnected ? full.node.relayToNode(envelope, options) : null;
        return lite.node.relayToNode(envelope, options);
      },
    }),
    recordEvents: async (events) => void logged.push(JSON.stringify(events)),
  });
  let dispatches: unknown[] = [];
  const scrape = async (payload: Record<string, unknown>) => {
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    const answer = await tracer.run(() => ask({ path: '/v1/scrape', payload, userId: 'owner', source: 'test' }));
    dispatches = tracer.getRecordedSpans().filter((s) => s.name === 'edgefetch.dispatch').map((s) => s.attributes?.['crawler.via']);
    return answer!;
  };

  assert.equal((await scrape({ url: APP })).via, 'agent:full');
  assert.deepEqual([lite.sent.length, full.sent.length], [1, 1], 'each node is asked once');
  assert.deepEqual(dispatches, ['agent:lite', 'agent:full']);
  assert.ok(logged.some((l) => l.includes('agent:lite')) && logged.some((l) => l.includes('agent:full')), 'the log has the requests of both');

  assert.equal((await scrape({ url: APP, renderMode: 'off' })).via, 'agent:lite');
  assert.equal((await scrape({ url: APP, site: 'lite' })).via, 'agent:lite', 'a named node is the only one that may answer');
  assert.equal(full.sent.length, 1);

  fullIsConnected = false;
  const alone = await scrape({ url: APP });
  assert.deepEqual([alone.status, alone.via], [200, 'agent:lite'], 'without such a node, the first answer stands');
  assert.match(JSON.stringify(alone.body.warnings), /the node that read it has no browser/);
  assert.deepEqual(dispatches, ['agent:lite'], 'the trace has no request that no node took');
});

test('AgentHubEngine.relayToNode pins stickyHost for 30 minutes', async () => {
  const start = 1_796_200_000_000;
  let now = start;
  let seq = 0;

  let att: unknown = {
    siteId: 'site-pin',
    arch: 'arm64',
    version: '2.9.12',
    capabilities: ['artifacts-v1'],
    maxJobs: 2,
    connectedAt: start - 1000,
    lastJobAt: 0,
    jobsOk: 0,
    jobsErr: 0,
  };
  const sock: HubSocketLike = {
    readyState: 1,
    send(raw: string) {
      const msg = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
      if (msg.type !== 'relay' || !msg.jobId || !msg.jobNonce) return;
      queueMicrotask(() => {
        engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, 'site-pin', {
          status: 200,
          headers: { 'content-type': 'application/json' },
          bodyB64: btoa('{"ok":true}'),
        });
      });
    },
    close() {},
    deserializeAttachment: () => att,
    serializeAttachment: (v) => {
      att = v;
    },
  };

  const engine = createTestHubEngine({
    getSockets: () => [sock],
    now: () => now,
    uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
  });

  const res = await engine.relayToNode(
    {
      method: 'POST',
      path: '/v1/scrape',
      headers: { 'content-type': 'application/json' },
      bodyB64: btoa(JSON.stringify({ url: 'https://sticky-ttl.example/' })),
    },
    { stickyHost: 'sticky-ttl.example' },
  );
  assert.equal(res?.siteId, 'site-pin');

  assert.equal(
    engine.affinities.getStickySite('sticky-ttl.example', start + 29 * 60_000 + 59_000),
    'site-pin',
    'stickyHost pin must remain active through 30 minutes',
  );
  assert.equal(
    engine.affinities.getStickySite('sticky-ttl.example', start + 30 * 60_000 + 1_000),
    null,
    'stickyHost pin must expire after 30 minutes',
  );
});

test('relayReplyToResponse returns 502 JSON error for malformed or non-string bodyB64', async () => {
  const badBase64 = relayReplyToResponse({
    status: 200,
    headers: { 'content-type': 'application/json' },
    bodyB64: '!!!not-valid-base64!!!',
  });
  assert.equal(badBase64.status, 502);
  assert.equal(badBase64.headers.get('x-edgefetch-relay'), '1');
  assert.deepEqual(await badBase64.json(), { ok: false, error: 'invalid_node_body' });

  const nonString = relayReplyToResponse({
    status: 200,
    bodyB64: 12345 as unknown as string,
  });
  assert.equal(nonString.status, 502);
  assert.deepEqual(await nonString.json(), { ok: false, error: 'invalid_node_body' });
});
