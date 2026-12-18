// What the hub adds to a scrape that a node answered: collections, changes and the language model.
import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import search0001Sql from '../migrations/search/0001_fts.sql';
import { createAskNode, type NodeCall, type NodeDeps, type NodeRelayStub } from '../src/node-processing.ts';
import { addHubPart, splitPayload } from '../src/node-page.ts';
import type { NodePage, RelayOptions, RelayRequestBody } from '../src/node-relay.ts';
import { D1FtsSearchIndex } from '../src/search-index.ts';
import type { OptionalStorageBindings } from '../src/storage.ts';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';

const URL_ = 'https://example.com/guide';
const PAGE = { url: URL_, title: 'Guide', markdown: '# Guide\n\nThe blue pump moves forty litres.' };

/** A hub that has one node. */
const hubWith = (node: NodeRelayStub, env: OptionalStorageBindings = {} as OptionalStorageBindings): NodeDeps => ({
  env,
  shardsFor: () => [node],
  robotsBypassHosts: async () => [],
});

async function withHub(run: (h: {
  env: OptionalStorageBindings;
  asked: RelayRequestBody[];
  sentPayload: () => Record<string, unknown>;
  ask: (payload: Record<string, unknown>, userId?: string) => Promise<Record<string, unknown>>;
  setPage: (page: NodePage | undefined, body?: Record<string, unknown>) => void;
}) => Promise<void>): Promise<void> {
  const dir = await mkdtemp(join(tmpdir(), 'edgefetch-node-page-'));
  const search = new NodeSqliteD1Database(':memory:', [{ name: '0001_fts.sql', sql: search0001Sql }]);
  const env = { ARTIFACTS: new NodeFsR2Bucket(dir), SEARCH: search } as unknown as OptionalStorageBindings;
  const asked: RelayRequestBody[] = [];
  let page: NodePage | undefined = PAGE;
  let extra: Record<string, unknown> = {};
  const node: NodeRelayStub = {
    relayToNode: async (envelope) => {
      asked.push(envelope);
      const body = { ok: true, url: URL_, markdown: '# Guide', text: 'Guide', contentState: 'ok', ...extra };
      return { siteId: 'site-a', reply: { status: 200, bodyB64: btoa(JSON.stringify(body)), ...(envelope.wantPages && page ? { pages: [page] } : {}) } };
    },
  };
  const askNode = createAskNode(hubWith(node, env));
  try {
    await run({
      env,
      asked,
      sentPayload: () => JSON.parse(atob(asked.at(-1)!.bodyB64!)) as Record<string, unknown>,
      ask: async (payload, userId = 'owner') => {
        const out = await askNode({ path: '/v1/scrape', payload: { url: URL_, ...payload }, userId });
        assert.ok(out, 'a node must answer');
        return { httpStatus: out.status, ...out.body };
      },
      setPage: (p, body = {}) => {
        page = p;
        extra = body;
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
    const hits = async (collectionId: string) =>
      (await idx.searchCollection({ collectionId, query: 'pump', limit: 5 })).map((x) => x.url);

    await h.ask({ collectionId: 'docs', maxChars: 10 });
    assert.equal(h.asked[0]!.wantPages, true);
    assert.equal('collectionId' in h.sentPayload(), false, 'the collection is the hub\'s business');
    const publicId = splitPayload({ collectionId: 'docs' }, { env: h.env, userId: 'owner', isPrivate: false });
    assert.ok(publicId.ok);
    assert.deepEqual(await hits(publicId.part!.collectionId!), [URL_], 'words after maxChars are found too');

    await h.ask({ collectionId: 'mine' }, 'gh_7');
    assert.deepEqual(await hits('private:gh_7:mine'), [URL_]);
    assert.deepEqual(await hits('mine'), [], 'a member\'s page is not in a public collection');

    const other = await h.ask({ collectionId: 'private:gh_8:mine' }, 'gh_7');
    assert.deepEqual([other.httpStatus, other.error], [403, 'forbidden_collection']);
    assert.equal(h.asked.length, 2, 'no node is asked');

    h.setPage({ ...PAGE, contentState: 'login_wall' });
    await h.ask({ collectionId: 'walls' });
    await h.ask({ collectionId: 'temp', ephemeral: true });
    assert.deepEqual([...(await hits('walls')), ...(await hits('temp'))], []);

    h.setPage(undefined);
    assert.match(String((await h.ask({ collectionId: 'docs' })).warnings), /too large to index/);
  });
});

test('node page: a request that names a node goes to that node only', async () => {
  const seen: unknown[] = [];
  const node: NodeRelayStub = {
    relayToNode: async (envelope, opts) => {
      seen.push(opts, JSON.parse(atob(envelope.bodyB64!)));
      return null;
    },
  };
  const ask = createAskNode(hubWith(node));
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

    h.setPage({ url: URL_, markdown: PAGE.markdown.replace('forty', 'fifty') });
    const other = (await h.ask({ formats }, 'gh_7')) as { changes: { status: string } };
    assert.equal(other.changes.status, 'new', 'a member has seen no version yet');
    const changed = (await h.ask({ formats: ['changes'] })) as { changes: { status: string; diffPreview: string }; text?: string };
    assert.equal(changed.changes.status, 'changed');
    assert.match(changed.changes.diffPreview, /- The blue pump moves forty litres\.\n\+ The blue pump moves fifty litres\./);
    assert.equal('text' in changed, false, 'a format nobody asked for is not returned');
    assert.equal('changeTracking' in changed, false);

    // A page read with the caller's own headers may differ for each caller, so it is neither compared nor kept.
    const withHeaders = (await h.ask({ formats, headers: { 'X-Region': 'eu' } })) as { changes: { status: string } };
    assert.equal(withHeaders.changes.status, 'new');
  });
});

test('node page: the language model runs on the hub, and no node sees the caller\'s model key', async () => {
  const llm = { provider: 'openrouter', baseUrl: 'https://openrouter.ai/api/v1', model: 'some/model', apiKey: 'made-up-model-key' }; // gitleaks:allow
  let reply = JSON.stringify({ litres: 40 });
  const sent: string[] = [];
  const env = {
    SAFE_FETCH: async (_u: unknown, init?: RequestInit) => {
      sent.push(String(init?.body));
      return Response.json({ choices: [{ message: { role: 'assistant', content: reply } }] });
    },
  } as unknown as OptionalStorageBindings;
  const payload = { url: URL_, llm, formats: ['markdown', { type: 'json', schema: { type: 'object', properties: { litres: { type: 'number' } } } }] };
  const split = splitPayload(payload, { env, userId: 'owner', isPrivate: false });
  assert.ok(split.ok && split.part);
  assert.equal(JSON.stringify(split.forNode).includes('made-up-model-key'), false);

  const note = 'Keyless heuristic schema extraction could not match [litres] from page structure';
  const body: Record<string, unknown> = { ok: true, url: URL_, json: { name: 'Guide' }, jsonExtractionMode: 'heuristic', warnings: [note] };
  const add = (p: typeof payload, part: typeof split.part, out: Record<string, unknown>) =>
    addHubPart({ part: part!, payload: p, body: out, pages: [PAGE], env, userId: 'owner', isPrivate: false });
  await add(payload, split.part, body);
  assert.deepEqual(body, { ok: true, url: URL_, json: { name: 'Guide', litres: 40 }, jsonExtractionMode: 'llm' });
  assert.equal(sent.length, 1);

  // When the model fails, the node's own extraction stays, with its note.
  reply = 'sorry, no';
  const kept: Record<string, unknown> = { ok: true, url: URL_, json: { name: 'Guide' }, jsonExtractionMode: 'heuristic', warnings: [note] };
  await add(payload, split.part, kept);
  assert.equal(kept.jsonExtractionMode, 'heuristic');
  assert.deepEqual(kept.warnings, [note]);

  // Without a model the node's answer is complete.
  const keyless = splitPayload({ url: URL_, formats: ['summary'] }, { env: {}, userId: 'owner', isPrivate: false });
  assert.ok(keyless.ok);
  assert.equal(keyless.part, null);
});

/** A hub whose node answers every request with `answer`, and records what it was sent. */
function nodeThatAnswers(answer: Record<string, unknown>, opts: { pages?: NodePage[]; siteId?: string } = {}) {
  const sent: Array<{ envelope: RelayRequestBody; options: RelayOptions | undefined; payload: Record<string, unknown> }> = [];
  const node: NodeRelayStub = {
    relayToNode: async (envelope, options) => {
      sent.push({ envelope, options, payload: JSON.parse(atob(envelope.bodyB64!)) as Record<string, unknown> });
      return { siteId: opts.siteId ?? 'site-a', reply: { status: 200, bodyB64: btoa(JSON.stringify(answer)), ...(opts.pages ? { pages: opts.pages } : {}) } };
    },
  };
  return {
    sent,
    ask: ({ env, ...call }: NodeCall & { env?: OptionalStorageBindings }) => createAskNode(hubWith(node, env))(call),
  };
}

const APOD = 'https://api.nasa.gov/planetary/apod?date=2024-07-04';

function officialApi(status: number, asked: string[]) {
  return {
    SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n');
      asked.push(u);
      return Response.json({ title: 'NGC 6188', explanation: 'Cosmic sculpture in Ara.', url: 'https://apod.nasa.gov/a.jpg' }, { status });
    },
  } as unknown as OptionalStorageBindings;
}

test('node page: the hub asks an official API with the key, and the node gets the answer without it', async () => {
  const key = 'made-up-nasa-key-123'; // gitleaks:allow
  const asked: string[] = [];
  const h = nodeThatAnswers({ ok: true, results: [], failedResults: [] });
  const call = (path: '/v1/scrape' | '/v1/extract', payload: Record<string, unknown>, status = 200) =>
    h.ask({ path, payload, userId: 'owner', env: officialApi(status, asked) });

  for (const [path, page] of [['/v1/scrape', { url: APOD }], ['/v1/extract', { urls: [APOD, URL_] }]] as const) {
    for (const keys of [{ apiKeys: { 'nasa-apis': key } }, { headers: { 'x-edgefetch-api-keys': JSON.stringify({ 'nasa-apis': key }) } }]) {
      h.sent.length = asked.length = 0;
      await call(path, { ...page, ...keys });
      assert.equal(new URL(asked[0]!).searchParams.get('api_key'), key);
      const { envelope, payload } = h.sent[0]!;
      assert.equal(envelope.officialApis?.length, 1);
      assert.equal(envelope.officialApis[0]!.url, APOD);
      assert.match(envelope.officialApis[0]!.body, /NGC 6188/);
      assert.equal(`${JSON.stringify(envelope)}${JSON.stringify(payload)}`.includes(key), false, 'the key stays on the hub');
      assert.equal(payload.visibility, 'private', 'what a caller reads with their own key is theirs');
    }
  }

  // The API's own address has no page to fall back on, so its refusal is the answer. The other pages are still read.
  h.sent.length = 0;
  const refused = await call('/v1/scrape', { url: APOD, apiKeys: { 'nasa-apis': key } }, 404);
  assert.deepEqual([refused?.status, refused?.body.adapter, h.sent.length], [404, 'nasa-apis', 0]);
  const mixed = await call('/v1/extract', { urls: [APOD, URL_], apiKeys: { 'nasa-apis': key } }, 404);
  assert.deepEqual(h.sent[0]!.payload.urls, [URL_]);
  assert.deepEqual((mixed!.body.failedResults as Array<{ url: string; status: number }>).map((f) => [f.url, f.status]), [[APOD, 404]]);

  const noKey = await call('/v1/scrape', { url: 'https://apps.bea.gov/api/data?method=GetDataSetList&ResultFormat=JSON' });
  assert.deepEqual([noKey?.status, noKey?.body.error], [422, 'key_required']);
});

test('node page: a node hears nothing about connected servers or caller credentials', async () => {
  const h = nodeThatAnswers({ ok: true, url: URL_ });
  await h.ask({ path: '/v1/scrape', payload: { url: URL_, preferMcp: true, allowedMcpTools: ['a.b'], auth: { type: 'bearer' } }, userId: 'owner' });
  assert.deepEqual(h.sent[0]!.payload, { url: URL_, visibility: 'private' });

  const refused = await h.ask({ path: '/v1/scrape', payload: { url: URL_, cookies: 'a=b' }, userId: 'owner' });
  assert.deepEqual([refused?.status, refused?.body.error, h.sent.length], [400, 'session_cookies_not_supported', 1]);
});

test('node page: an extract into a collection indexes each page that was read', async () => {
  await withHub(async ({ env }) => {
    const second = { url: 'https://example.com/wall', title: 'Sign in', markdown: 'Sign in to see the pump.', contentState: 'login_wall' };
    const h = nodeThatAnswers({ ok: true, results: [{ url: URL_ }, { url: second.url }, { url: 'https://example.com/huge' }], failedResults: [] }, { pages: [PAGE, second] });
    const out = await h.ask({ path: '/v1/extract', payload: { urls: [URL_, second.url], collectionId: 'docs' }, userId: 'gh_7', env });
    assert.equal(h.sent[0]!.envelope.wantPages, true);
    const hits = await new D1FtsSearchIndex(env.SEARCH!).searchCollection({ collectionId: String(out!.body.collectionId), query: 'pump', limit: 5 });
    assert.deepEqual(hits.map((x) => x.url), [URL_]);
    assert.match(String(out!.body.warnings), /too large to index/);
  });
});

test('node page: a kept browser session goes back to the node that holds it', async () => {
  const id = 'efi_0123456789abcdef01234567.0123456789abcdef0123456789abcdef'; // gitleaks:allow
  const h = nodeThatAnswers({ ok: true, sessionId: id }, { siteId: 'home-2' });
  const interact = (payload: Record<string, unknown>) =>
    h.ask({ path: '/v1/interact', payload, principal: 'client-a', userId: 'owner' });

  const opened = await interact({ url: URL_, keepSession: true });
  assert.equal(opened?.body.sessionId, `home-2.${id}`);
  await interact({ sessionId: opened?.body.sessionId, closeSession: true });
  const { envelope, options, payload } = h.sent[1]!;
  assert.deepEqual([options, payload.sessionId, envelope.principal], [{ needsBrowser: true, site: 'home-2' }, id, 'client-a']);

  assert.equal('sessionId' in (await interact({ url: URL_ }))!.body, false, 'the node closed it');
  assert.equal((await interact({ sessionId: id }))?.status, 400);
  const gone = createAskNode(hubWith({ relayToNode: async () => null }));
  const lost = await gone({ path: '/v1/interact', payload: { sessionId: `home-2.${id}` }, userId: 'owner' });
  assert.deepEqual([lost?.status, lost?.body.error], [503, 'session_node_unavailable']);
});

test('node page: the hub keeps the screenshots a node took, unless the scrape keeps nothing', async () => {
  await withHub(async (h) => {
    const shot = btoa('\x89PNG page');
    h.setPage(undefined, { screenshotBase64: shot, actionScreenshots: [btoa('\xff\xd8\xff step')] });
    const kept = await h.ask({ formats: ['screenshot'] });
    assert.deepEqual([kept.screenshotMimeType, kept.screenshotBytes, kept.screenshotBase64], ['image/png', 9, shot]);
    assert.match(String(kept.screenshotArtifactId), /^[0-9a-f]{64}$/);
    assert.deepEqual((kept.actionScreenshotArtifacts as Array<{ mimeType: string; bytes: number }>).map((a) => [a.mimeType, a.bytes]), [['image/jpeg', 8]]);

    const dropped = await h.ask({ formats: ['screenshot'], ephemeral: true });
    assert.deepEqual([dropped.screenshotArtifactId, dropped.actionScreenshotArtifacts], [undefined, undefined]);
  });
});
