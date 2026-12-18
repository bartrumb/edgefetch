// What the hub adds to a scrape that a node answered: collections, changes and the language model.
import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import search0001Sql from '../migrations/search/0001_fts.sql';
import { createAskNode, type NodeRelayStub } from '../src/node-processing.ts';
import { addHubPart, splitScrapePayload } from '../src/node-page.ts';
import type { RelayReplyBody, RelayRequestBody } from '../src/node-relay.ts';
import { D1FtsSearchIndex } from '../src/search-index.ts';
import type { OptionalStorageBindings } from '../src/storage.ts';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';

const URL_ = 'https://example.com/guide';
const PAGE = { title: 'Guide', markdown: '# Guide\n\nThe blue pump moves forty litres.' };

async function withHub(run: (h: {
  env: OptionalStorageBindings;
  asked: RelayRequestBody[];
  sentPayload: () => Record<string, unknown>;
  ask: (payload: Record<string, unknown>, userId?: string) => Promise<Record<string, unknown>>;
  setPage: (page: RelayReplyBody['page'], body?: Record<string, unknown>) => void;
}) => Promise<void>): Promise<void> {
  const dir = await mkdtemp(join(tmpdir(), 'edgefetch-node-page-'));
  const search = new NodeSqliteD1Database(':memory:', [{ name: '0001_fts.sql', sql: search0001Sql }]);
  const env = { ARTIFACTS: new NodeFsR2Bucket(dir), SEARCH: search } as unknown as OptionalStorageBindings;
  const asked: RelayRequestBody[] = [];
  let page: RelayReplyBody['page'] = PAGE;
  let extra: Record<string, unknown> = {};
  const node: NodeRelayStub = {
    relayToNode: async (envelope) => {
      asked.push(envelope);
      const body = { ok: true, url: URL_, markdown: '# Guide', text: 'Guide', contentState: 'ok', ...extra };
      return { siteId: 'site-a', reply: { status: 200, bodyB64: btoa(JSON.stringify(body)), ...(envelope.wantPage && page ? { page } : {}) } };
    },
  };
  const askNode = createAskNode({ NODE_PROCESSING: 'on' }, () => [node], async () => []);
  try {
    await run({
      env,
      asked,
      sentPayload: () => JSON.parse(atob(asked.at(-1)!.bodyB64!)) as Record<string, unknown>,
      ask: async (payload, userId = 'owner') => {
        const out = await askNode({ path: '/v1/scrape', payload: { url: URL_, ...payload }, userId, selfHost: undefined, env });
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
    assert.equal(h.asked[0]!.wantPage, true);
    assert.equal('collectionId' in h.sentPayload(), false, 'the collection is the hub\'s business');
    const publicId = splitScrapePayload({ collectionId: 'docs' }, { env: h.env, userId: 'owner', isPrivate: false, selfHost: undefined });
    assert.ok(publicId.ok);
    assert.deepEqual(await hits(publicId.part!.collectionId!), [URL_], 'words after maxChars are found too');

    await h.ask({ collectionId: 'mine' }, 'gh_7');
    assert.deepEqual(await hits('private:gh_7:mine'), [URL_]);
    assert.deepEqual(await hits('mine'), [], 'a member\'s page is not in a public collection');

    const other = await h.ask({ collectionId: 'private:gh_8:mine' }, 'gh_7');
    assert.deepEqual([other.httpStatus, other.error], [403, 'forbidden_collection']);
    assert.equal(h.asked.length, 2, 'no node is asked');

    h.setPage(PAGE, { contentState: 'login_wall' });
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
  const ask = createAskNode({ NODE_PROCESSING: 'on' }, () => [node], async () => []);
  assert.equal(await ask({ path: '/v1/map', payload: { url: URL_, site: ' Home ' }, userId: 'owner', selfHost: undefined, env: {} }), null);
  assert.deepEqual(seen, [{ needsBrowser: false, site: 'home' }, { url: URL_ }]);
});

test('node page: changes compares with the version this caller saw last', async () => {
  await withHub(async (h) => {
    const formats = ['markdown', { type: 'changeTracking', tag: 'nightly' }];
    const first = await h.ask({ formats });
    assert.deepEqual(h.sentPayload().formats, ['markdown']);
    assert.deepEqual(first.changeTracking, { changeStatus: 'new', tag: 'nightly' });

    assert.equal(((await h.ask({ formats: ['changes'] })) as { changes: { status: string } }).changes.status, 'same');

    h.setPage({ markdown: PAGE.markdown.replace('forty', 'fifty') });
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
  const split = splitScrapePayload(payload, { env, userId: 'owner', isPrivate: false, selfHost: undefined });
  assert.ok(split.ok && split.part);
  assert.equal(JSON.stringify(split.forNode).includes('made-up-model-key'), false);

  const note = 'Keyless heuristic schema extraction could not match [litres] from page structure';
  const body: Record<string, unknown> = { ok: true, url: URL_, json: { name: 'Guide' }, jsonExtractionMode: 'heuristic', warnings: [note] };
  const add = (p: typeof payload, part: typeof split.part, out: Record<string, unknown>) =>
    addHubPart({ part: part!, payload: p, body: out, page: PAGE, env, userId: 'owner', isPrivate: false });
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
  const keyless = splitScrapePayload({ url: URL_, formats: ['summary'] }, { env: {}, userId: 'owner', isPrivate: false, selfHost: undefined });
  assert.ok(keyless.ok);
  assert.equal(keyless.part, null);
});
