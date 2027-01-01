import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import { sha256Base64Url } from '../src/bytes.ts';
import { resetIngestTabRateWindowsForTests, takeIngestTabRateSlot } from '../src/caller-limits.ts';
import { handleConnectorOAuthStartLink } from '../src/admin/connector-oauth.ts';
import worker from '../src/index.ts';
import { createSqliteOAuthStore, OAUTH_SQLITE_SCHEMA } from '../src/oauth.ts';
import { authorizeMcpRequest } from '../src/oauth/authorize-caller.ts';
import { handleRegister } from '../src/oauth/register.ts';
import { oauthLimits } from '../src/oauth/rules.ts';
import type { SqlStorageLike } from '../src/oauth/types.ts';
import { handleInteract } from '../src/routes/pages.ts';
import { D1FtsSearchIndex } from '../src/search-index.ts';
import { callCoreWasm } from '../src/wasm-bridge.ts';
import { deliverSignedWebhook } from '../src/webhook.ts';

function makeSql(db: DatabaseSync): SqlStorageLike {
  return {
    exec<T = Record<string, unknown>>(q: string, ...b: unknown[]) {
      const s = db.prepare(q);
      const isSel = /^\s*select/i.test(q);
      const rows = isSel ? s.all(...(b as never[])) : (s.run(...(b as never[])), []);
      return { toArray: () => rows as T[] };
    },
  };
}

test('named caller key scopes map onto OAuth scopes and /v1/mcp requires mcp scope', async () => {
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA);
  const store = createSqliteOAuthStore(makeSql(db), {});
  const ownerTok = 't'.repeat(32);
  const prefix = 'fetchonly123';
  const fetchKey = `ef_${prefix}_${'k'.repeat(43)}`;
  await store.createCallerKey({
    id: 'ck-fetch',
    name: 'fetch-only',
    prefix,
    keyHash: await sha256Base64Url(fetchKey),
    scopes: ['fetch'],
    createdAt: 1000,
    createdBy: 'owner',
  });

  const onScrape = await authorizeMcpRequest({
    request: new Request('https://hub.example.com/v1/scrape', {
      method: 'POST',
      headers: { authorization: `Bearer ${fetchKey}` },
    }),
    origin: 'https://hub.example.com',
    ownerSecret: ownerTok,
    store,
    now: 2000,
  });
  assert.equal(onScrape.ok, true);
  if (onScrape.ok) {
    assert.deepEqual(onScrape.scopes, ['crawl:read', 'crawl:fetch']);
    assert.equal(onScrape.scopes.includes('mcp:call'), false);
  }

  const onV1Mcp = await authorizeMcpRequest({
    request: new Request('https://hub.example.com/v1/mcp/servers', {
      method: 'GET',
      headers: { authorization: `Bearer ${fetchKey}` },
    }),
    origin: 'https://hub.example.com',
    ownerSecret: ownerTok,
    store,
    now: 2000,
  });
  assert.equal(onV1Mcp.ok, false);
  if (!onV1Mcp.ok) assert.equal(onV1Mcp.status, 403);

  const legacy = await authorizeMcpRequest({
    request: new Request('https://hub.example.com/v1/scrape', {
      method: 'POST',
      headers: { authorization: `Bearer ${ownerTok}` },
    }),
    origin: 'https://hub.example.com',
    ownerSecret: ownerTok,
    store,
    now: 2000,
  });
  assert.equal(legacy.ok, true);
  if (legacy.ok) assert.deepEqual(legacy.scopes, oauthLimits().supportedScopes);
});

test('oauth registration global cap and recent client eviction protection', async () => {
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA);
  const store = createSqliteOAuthStore(makeSql(db), {});
  const { maxGlobalRegistrationsPerMinute, pendingClientProtectMs } = oauthLimits();

  let saw429 = false;
  for (let i = 0; i < maxGlobalRegistrationsPerMinute + 5; i++) {
    const res = await handleRegister({
      request: new Request('https://hub.example.com/oauth/register', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          'cf-connecting-ip': `10.88.${Math.floor(i / 250)}.${(i % 250) + 1}`,
        },
        body: JSON.stringify({ redirect_uris: ['http://127.0.0.1:8787/cb'] }),
      }),
      cors: {},
      deps: { store },
      now: 1_700_000_000_000,
      site: { origin: 'https://hub.example.com', allowed: [] },
    });
    if (res.status === 429) {
      saw429 = true;
      break;
    }
    assert.equal(res.status, 201);
  }
  assert.equal(saw429, true);

  // Recent ungranted client survives past 500 newer clients within pendingClientProtectMs.
  const base = 1_700_000_000_000;
  await store.putClient({
    clientId: 'mcp_recent_protected',
    clientName: 'Recent',
    redirectUris: ['http://127.0.0.1:8787/cb'],
    createdAt: base,
  });
  for (let i = 0; i < 520; i++) {
    await store.putClient({
      clientId: `mcp_new_${i}`,
      clientName: `New ${i}`,
      redirectUris: ['http://127.0.0.1:8787/cb'],
      createdAt: base + 1_000 + i,
    });
  }
  assert.ok(await store.getClient('mcp_recent_protected'));

  // Older ungranted client beyond pendingClientProtectMs is evicted at OFFSET 499.
  await store.putClient({
    clientId: 'mcp_old_evictable',
    clientName: 'Old',
    redirectUris: ['http://127.0.0.1:8787/cb'],
    createdAt: base - pendingClientProtectMs - 10_000,
  });
  await store.putClient({
    clientId: 'mcp_trigger',
    clientName: 'Trigger',
    redirectUris: ['http://127.0.0.1:8787/cb'],
    createdAt: base + 2_000,
  });
  assert.equal(await store.getClient('mcp_old_evictable'), null);

  // Hard ceiling at OFFSET 4095 evicts oldest ungranted client even within pendingClientProtectMs.
  const ceilingDb = new DatabaseSync(':memory:');
  ceilingDb.exec(OAUTH_SQLITE_SCHEMA);
  const ceilingStore = createSqliteOAuthStore(makeSql(ceilingDb), {});
  const insertStmt = ceilingDb.prepare(
    'INSERT INTO oauth_clients (client_id, client_name, redirect_uris_json, token_endpoint_auth_method, client_secret_hash, created_at) VALUES (?, ?, ?, ?, NULL, ?)',
  );
  ceilingDb.exec('BEGIN');
  for (let i = 0; i < 4096; i++) {
    insertStmt.run(`mcp_ceil_${i}`, `C${i}`, '["http://127.0.0.1:8787/cb"]', 'none', base + i);
  }
  ceilingDb.exec('COMMIT');
  await ceilingStore.putClient({
    clientId: 'mcp_ceil_new',
    clientName: 'Newest',
    redirectUris: ['http://127.0.0.1:8787/cb'],
    createdAt: base + 5_000,
  });
  assert.equal(await ceilingStore.getClient('mcp_ceil_0'), null);
  assert.ok(await ceilingStore.getClient('mcp_ceil_new'));
});

test('v1 interact propagates authenticated principal and userId to askNode', async () => {
  let captured: { principal?: string; userId?: string; path?: string } | null = null;
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA);
  const store = createSqliteOAuthStore(makeSql(db), {});
  const ownerTok = 't'.repeat(32);
  const res = await handleInteract({
    request: new Request('https://hub.example.com/v1/interact', {
      method: 'POST',
      headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://example.com', actions: [] }),
    }),
    url: new URL('https://hub.example.com/v1/interact'),
    env: { CALLER_TOKEN: ownerTok },
    oauthStore: store,
    authorizeMcpRequest,
    withRouteSpan: async (_n, _a, fn) => fn(),
    askNode: async (call: { principal?: string; userId?: string; path?: string }) => {
      captured = call;
      return { status: 200, body: { ok: true } };
    },
  } as never);
  assert.equal(res?.status, 200);
  assert.equal(captured?.path, '/v1/interact');
  assert.equal(captured?.userId, 'owner');
  assert.ok(captured?.principal && captured.principal.length > 0);
});

test('a page for any collection of a member at the search quota is not stored', async () => {
  const { maxMemberSearchChunks } = oauthLimits().callerLimits;
  const statements: string[] = [];
  const counted: string[] = [];
  // The member holds the whole quota in one collection; the page goes to another one.
  const memberAtQuota = {
    prepare(q: string) {
      statements.push(q);
      const run = async () => ({ meta: { size_after: 1 }, results: [] });
      return {
        run,
        bind(...args: unknown[]) {
          if (q.includes('LIKE ? ESCAPE')) counted.push(String(args[0]));
          return { run, first: async () => ({ cnt: maxMemberSearchChunks, bytes: 0 }) };
        },
      };
    },
    batch: async (batch: unknown[]) => batch.map(() => ({ meta: { size_after: 1 }, results: [] })),
  } as unknown as D1Database;
  const page = { documentId: 'd1', pageId: 'p1', url: 'https://example.com/a', title: 'A', markdown: '# A\n\nSome text.', fetchedAt: 1 };

  const refused = await new D1FtsSearchIndex(memberAtQuota).replacePageChunks({ ...page, collectionId: 'private:gh_alice:second' });
  assert.equal(refused.status, 'capacity_reached');
  assert.deepEqual(counted, ['private:gh\\_alice:%'], 'the count is over all collections of the member');
  assert.equal(statements.some((q) => /INSERT INTO chunks|DELETE FROM chunks/.test(q)), false, 'nothing is written or removed');

  statements.length = 0;
  const ownerPage = await new D1FtsSearchIndex(memberAtQuota).replacePageChunks({ ...page, collectionId: 'notes' });
  assert.notEqual(ownerPage.status, 'capacity_reached', 'the quota is a member quota');
  assert.equal(statements.some((q) => q.includes('INSERT INTO chunks')), true);
});

test('ingest-tab rate window, member search quota, webhook signing, connector start, and error masking', async () => {
  resetIngestTabRateWindowsForTests();
  const { maxIngestTabsPerMinute, maxMemberSearchChunks } = oauthLimits().callerLimits;
  for (let i = 0; i < maxIngestTabsPerMinute; i++) {
    assert.equal(takeIngestTabRateSlot('gh_member1', 50_000), true);
  }
  assert.equal(takeIngestTabRateSlot('gh_member1', 50_000), false);
  assert.equal(takeIngestTabRateSlot('gh_member1', 50_000 + 60_001), true);

  let seenLike = '';
  const fakeD1 = {
    prepare(q: string) {
      return {
        bind(...args: unknown[]) {
          if (q.includes('LIKE ? ESCAPE')) seenLike = String(args[0]);
          return {
            async first() {
              return { cnt: maxMemberSearchChunks, bytes: 0 };
            },
          };
        },
      };
    },
  } as unknown as D1Database;
  const idx = new D1FtsSearchIndex(fakeD1);
  assert.equal(await idx.checkMemberQuota('private:gh_alice:notes', 1, 10), false);
  assert.equal(seenLike, 'private:gh\\_alice:%');
  assert.equal(await idx.checkMemberQuota('public:notes', 1, 10), true);

  let seenSigHeader: string | null = null;
  await deliverSignedWebhook({
    webhook: { url: 'https://hooks.example.com/cb' },
    event: 'crawl.completed',
    crawlId: 'c1',
    data: {},
    fetchFn: async (_u, init) => {
      seenSigHeader = new Headers(init?.headers).get('x-edgefetch-signature');
      return new Response('ok', { status: 200 });
    },
  });
  assert.equal(seenSigHeader, null);

  const crossSite = await handleConnectorOAuthStartLink({
    path: '/admin/mcp/oauth/start',
    request: new Request('https://hub.example.com/admin/mcp/oauth/start?csrf=abc', {
      headers: { 'sec-fetch-site': 'cross-site' },
    }),
    url: new URL('https://hub.example.com/admin/mcp/oauth/start?csrf=abc'),
    session: { csrf: 'abc' },
  } as never);
  assert.equal(crossSite?.status, 403);

  const res = await worker.fetch(
    new Request('https://hub.example.com/health'),
    {
      get HUB() {
        throw new Error('sensitive-internal-detail');
      },
    } as never,
  );
  if (res.status === 503) {
    const body = (await res.json()) as { error?: string; message?: string };
    assert.equal(body.error, 'hub_unavailable');
    assert.equal(body.message, 'Internal hub error');
  }

  const salaryOut = callCoreWasm<{ observations: Array<{ url: string }> | null }>('salary_validate', {
    observations: [
      { url: 'https://jobs.example.com/1', currency: 'USD', minAnnual: 100000, maxAnnual: 150000 },
      { url: 'https://jobs.example.com/2', currency: 'USD', minAnnual: 200000, maxAnnual: 100000 },
    ],
  });
  assert.equal(salaryOut.observations?.length, 1);

  const stepOut = callCoreWasm<{ maxPagesToStore: number; maxErrorsToStore: number }>('crawl_step', {
    progress: { discovered: 5, fetched: 8, failed: 0, done: false, trace: [] },
    answer: { status: 200, pages: 5, reply: { ok: true, done: false, total: 10, errors: [], trace: [] } },
    limit: 10,
  });
  assert.equal(stepOut.maxPagesToStore, 2);
  assert.equal(stepOut.maxErrorsToStore, 50);
});

test('global registration failure bucket survives bucket spray and ingest-tab CORS restricts web origins', async () => {
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA);
  const store = createSqliteOAuthStore(makeSql(db), {});
  const now = 1_700_000_000_000;
  await store.recordAuthFailure('reg:__global__', now, 60_000, 1000);
  for (let i = 0; i < 1200; i++) {
    await store.recordAuthFailure(`ip:10.0.${Math.floor(i / 250)}.${i % 250}`, now, 600_000, 5);
  }
  const row = db.prepare("SELECT count FROM auth_failures WHERE bucket = 'reg:__global__'").get() as { count: number } | undefined;
  assert.equal(row?.count, 1, 'reg:__global__ must survive auth_failures pruning');

  const resWeb = await worker.fetch(
    new Request('https://hub.example.com/v1/ingest-tab', {
      method: 'OPTIONS',
      headers: { origin: 'https://untrusted.example.org' },
    }),
    { CALLER_TOKEN: 't'.repeat(32) } as never,
  );
  assert.equal(resWeb.status, 204);
  assert.equal(resWeb.headers.get('access-control-allow-origin'), null);
  assert.equal(resWeb.headers.get('vary'), 'Origin');

  const resExt = await worker.fetch(
    new Request('https://hub.example.com/v1/ingest-tab', {
      method: 'OPTIONS',
      headers: { origin: 'chrome-extension://abcdefghijklmnopabcdefghijklmnop' },
    }),
    { CALLER_TOKEN: 't'.repeat(32), EDGEFETCH_CLIPPER_EXTENSION_IDS: 'abcdefghijklmnopabcdefghijklmnop' } as never,
  );
  assert.equal(resExt.status, 204);
  assert.equal(resExt.headers.get('access-control-allow-origin'), 'chrome-extension://abcdefghijklmnopabcdefghijklmnop');
});
