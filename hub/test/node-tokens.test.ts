import assert from 'node:assert/strict';
import test from 'node:test';
import { sha256Base64Url } from '../src/bytes.ts';
import { type HubSocketLike } from '../src/agent-hub.ts';
import { authorizeAgent } from './support/auth.ts';
import {
  authorizeNodeRoute,
  clearNodeTokenCache,
  generateNodeToken,
  lookupNodeTokenCached,
  NODE_TOKEN_MISS_TTL_MS,
  type NodeTokenStore,
} from '../src/node-tokens.ts';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth.ts';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks.ts';
import { createMemoryCooldownStore, createMemoryNodeTokenStore, createTestHubEngine } from './support/stores.ts';

const OWNER_SECRET = 'node-token-owner-secret-0123456789abcdef';
const ORIGIN = 'https://hub.example.com';
const MAP_TOKEN = 'map-token-for-site-x86-0123456789abcdef';

function agentReq(token: string, site?: string): Request {
  return new Request(`${ORIGIN}/agent/reply`, {
    method: 'POST',
    headers: { authorization: `Bearer ${token}`, ...(site ? { 'x-agent-site': site } : {}) },
  });
}

async function authorizeSummary(
  request: Request,
  env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string },
  store?: NodeTokenStore,
): Promise<{ ok: true; siteId: string } | { ok: false; reason?: string }> {
  const r = await authorizeNodeRoute(request, env, store);
  return r.ok ? { ok: true, siteId: r.siteId } : { ok: false, reason: r.reason };
}

test('node tokens: generated tokens are long, random and stored only as a hash', async () => {
  const a = await generateNodeToken();
  const b = await generateNodeToken();
  assert.match(a.token, /^efn_[A-Za-z0-9_-]{43}$/);
  assert.notEqual(a.token, b.token);
  assert.equal(a.tokenHash, await sha256Base64Url(a.token));
  assert.ok(!a.tokenHash.includes(a.token.slice(4)));
  assert.ok(a.token.startsWith(a.prefix) && a.prefix.length === 10);
});

test('node tokens: a dashboard token lets its own site in, and only that site', async () => {
  clearNodeTokenCache();
  const store = createMemoryNodeTokenStore();
  const t = await generateNodeToken();
  store.putNodeTokenRow({ siteId: 'home', tokenHash: t.tokenHash, prefix: t.prefix, createdAt: 1, createdBy: 'owner' });
  const env = { AGENT_TOKENS: JSON.stringify({ 'site-x86': MAP_TOKEN }) };

  assert.deepEqual(await authorizeSummary(agentReq(t.token), env, store), { ok: true, siteId: 'home' });
  assert.deepEqual(await authorizeSummary(agentReq(t.token, 'home'), env, store), { ok: true, siteId: 'home' });
  assert.deepEqual(await authorizeSummary(agentReq(t.token, 'site-x86'), env, store), { ok: false, reason: 'site_mismatch' }, 'cannot claim another site');
  assert.deepEqual(await authorizeSummary(agentReq('efn_' + 'x'.repeat(43)), env, store), { ok: false, reason: 'unknown_token' }, 'unknown token');
  // The AGENT_TOKENS secret keeps working, with or without the store.
  assert.deepEqual(await authorizeSummary(agentReq(MAP_TOKEN), env, store), { ok: true, siteId: 'site-x86' });
  assert.deepEqual(await authorizeSummary(agentReq(MAP_TOKEN), env), { ok: true, siteId: 'site-x86' });
  // Without a store, a dashboard token is just unknown.
  assert.deepEqual(await authorizeSummary(agentReq(t.token), env), { ok: false, reason: 'unknown_token' });
});

test('node tokens: the shared AGENT_TOKEN cannot claim a site that has a dashboard token', async () => {
  clearNodeTokenCache();
  const store = createMemoryNodeTokenStore();
  const t = await generateNodeToken();
  store.putNodeTokenRow({ siteId: 'home', tokenHash: t.tokenHash, prefix: t.prefix, createdAt: 1, createdBy: 'owner' });
  const shared = 'shared-agent-token-0123456789abcdef';
  const env = { AGENT_TOKEN: shared };
  assert.deepEqual(await authorizeSummary(agentReq(shared, 'home'), env, store), { ok: false, reason: 'shared_token_site_reserved' });
  assert.deepEqual(await authorizeSummary(agentReq(shared, 'garage'), env, store), { ok: true, siteId: 'garage' });
  assert.deepEqual(await authorizeSummary(agentReq(t.token, 'home'), env, store), { ok: true, siteId: 'home' });
  // The sync gate keeps its old behaviour when no dashboard lookup is given.
  assert.deepEqual(authorizeAgent(agentReq(shared, 'home'), env), { ok: true, siteId: 'home' });
});

test('node tokens: lookups are cached, misses only briefly, and a store failure denies', async () => {
  clearNodeTokenCache();
  const store = createMemoryNodeTokenStore();
  let calls = 0;
  const counting = { ...store, lookupNodeToken: (h: string, s: string) => (calls++, store.lookupNodeToken(h, s)) };
  const t = await generateNodeToken();
  assert.equal((await lookupNodeTokenCached(counting, t.token, '', 1_000)).matchedSite, null);
  store.putNodeTokenRow({ siteId: 'home', tokenHash: t.tokenHash, prefix: t.prefix, createdAt: 1, createdBy: 'owner' });
  assert.equal((await lookupNodeTokenCached(counting, t.token, '', 1_000 + NODE_TOKEN_MISS_TTL_MS - 1)).matchedSite, null);
  assert.equal((await lookupNodeTokenCached(counting, t.token, '', 1_000 + NODE_TOKEN_MISS_TTL_MS + 1)).matchedSite, 'home');
  assert.equal(calls, 2);
  const failing = { ...store, lookupNodeToken: () => Promise.reject(new Error('down')) };
  clearNodeTokenCache();
  assert.deepEqual(await lookupNodeTokenCached(failing, t.token, ''), { matchedSite: null, hintHasToken: false });
});

test('node tokens: retireSite closes only that site\'s sockets', () => {
  const closed: string[] = [];
  const mk = (site: string) =>
    ({
      readyState: 1,
      site,
      attachment: { siteId: site } as Record<string, unknown>,
      deserializeAttachment() {
        return this.attachment;
      },
      serializeAttachment(v: Record<string, unknown>) {
        this.attachment = v;
      },
      send() {},
      close(_code: number, reason: string) {
        closed.push(`${site}:${reason}`);
      },
    }) as unknown as HubSocketLike;
  const sockets = [mk('home'), mk('site-x86')];
  const engine = createTestHubEngine({
    getSockets: (tag?: string) =>
      tag ? sockets.filter((s) => `site:${(s as unknown as { site: string }).site}` === tag) : sockets,
    cooldowns: createMemoryCooldownStore(),
  });
  assert.equal(engine.retireSite('HOME', 'node token revoked'), 1);
  assert.deepEqual(closed, ['home:node token revoked']);
});

test('node tokens: owner issues, rotates and revokes from the admin API; nodes connect with them', async () => {
  clearNodeTokenCache();
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  try {
    const env = {
      AGENT_HUB: coordinator.asNamespace() as never,
      CALLER_TOKEN: OWNER_SECRET,
      AGENT_TOKENS: JSON.stringify({ 'site-x86': MAP_TOKEN }),
      EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    };
    const ctx = { waitUntil() {}, passThroughOnException() {} } as unknown as ExecutionContext;
    const call = (path: string, init: RequestInit = {}) => hubWorker.fetch(new Request(`${ORIGIN}${path}`, init), env as never, ctx);
    const ownerSession = await createAdminSessionValue(OWNER_SECRET);
    const admin = (path: string, method: 'GET' | 'POST' | 'DELETE' = 'GET', body?: unknown, csrf = true) =>
      call(path, {
        method,
        headers: {
          cookie: `${ADMIN_COOKIE_NAME}=${ownerSession.value}`,
          origin: ORIGIN,
          accept: 'application/json',
          ...(csrf ? { 'x-csrf-token': ownerSession.csrf } : {}),
          ...(body !== undefined ? { 'content-type': 'application/json' } : {}),
        },
        ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
      });
    const nodeStatus = async (token: string, site?: string) => (await call('/agent/reply', { method: 'POST', headers: agentReq(token, site).headers, body: '{}' })).status;

    assert.equal((await nodeStatus('efn_' + 'x'.repeat(43), 'home')), 401);
    assert.equal((await admin('/admin/api/node-tokens', 'POST', { siteId: 'home' }, false)).status, 403, 'CSRF required');
    assert.equal((await admin('/admin/api/node-tokens', 'POST', { siteId: 'Bad Site!' })).status, 400);

    const created = (await (await admin('/admin/api/node-tokens', 'POST', { siteId: ' Home ' })).json()) as {
      ok: boolean;
      siteId: string;
      token: string;
      prefix: string;
      rotated: boolean;
    };
    assert.equal(created.ok, true);
    assert.equal(created.siteId, 'home');
    assert.equal(created.rotated, false);
    assert.notEqual(await nodeStatus(created.token, 'home'), 401, 'the new token lets the node in');

    const listed = await (await admin('/admin/api/node-tokens')).text();
    assert.ok(listed.includes('"siteId":"home"') && listed.includes(created.prefix));
    assert.ok(!listed.includes(created.token), 'the token is never listed');
    assert.ok(!listed.includes(await sha256Base64Url(created.token)), 'nor its hash');

    const rotated = (await (await admin('/admin/api/node-tokens', 'POST', { siteId: 'home' })).json()) as { token: string; rotated: boolean };
    assert.equal(rotated.rotated, true);
    assert.equal(await nodeStatus(created.token, 'home'), 401, 'the old token stops working at once');
    assert.notEqual(await nodeStatus(rotated.token, 'home'), 401);

    assert.equal((await admin('/admin/api/node-tokens/home', 'DELETE')).status, 200);
    assert.equal(await nodeStatus(rotated.token, 'home'), 401, 'a revoked token stops working at once');
    assert.equal((await admin('/admin/api/node-tokens/home', 'DELETE')).status, 404);
    assert.notEqual(await nodeStatus(MAP_TOKEN, 'site-x86'), 401, 'AGENT_TOKENS still works');

    const page = await (await call('/admin', { headers: { cookie: `${ADMIN_COOKIE_NAME}=${ownerSession.value}` } })).text();
    assert.ok(page.includes('id="node-tokens-card"'));
    const scripts = [...page.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/g)].map((m) => m[1] ?? '');
    const main = scripts.find((s) => s.includes('loadNodeTokensCard'));
    assert.ok(main, 'dashboard script includes the node-token loader');
    assert.doesNotThrow(() => new Function(main!), 'dashboard script must parse');
  } finally {
    coordinator.close();
  }
});

test('node tokens: a hub that answers nothing for the lookup lets only the secrets in', async () => {
  clearNodeTokenCache();
  const silent = { ...createMemoryNodeTokenStore(), lookupNodeToken: () => undefined as never };
  const shared = 'shared-agent-token-0123456789abcdef';
  assert.deepEqual(await authorizeSummary(agentReq(shared, 'garage'), { AGENT_TOKEN: shared }, silent), { ok: true, siteId: 'garage' });
  assert.deepEqual(await authorizeSummary(agentReq('efn_' + 'y'.repeat(43)), { AGENT_TOKEN: shared }, silent), { ok: false, reason: 'unknown_token' });
});

test('node tokens: a refusal says why, and the log hint never carries the token', async () => {
  clearNodeTokenCache();
  const store = createMemoryNodeTokenStore();
  const issued = await generateNodeToken();
  store.putNodeTokenRow({ siteId: 'home', tokenHash: issued.tokenHash, prefix: issued.prefix, createdAt: 1, createdBy: 'owner' });
  const env = { AGENT_TOKEN: 'shared-agent-token-0123456789abcdef' };
  const check = (req: Request) => authorizeNodeRoute(req, env, store);
  const okRes = await check(agentReq(issued.token, 'home'));
  assert.equal(okRes.ok, true);
  const mismatch = await check(agentReq(issued.token, 'garage'));
  assert.equal(mismatch.ok, false);
  if (!mismatch.ok) {
    assert.equal(mismatch.reason, 'site_mismatch');
    assert.equal(mismatch.tokenHint, issued.prefix);
    assert.equal(mismatch.tokenHint, issued.token.slice(0, 10));
  }
  const unknown = await check(agentReq('efn_not-the-issued-token-0123456789abcdef', 'home'));
  assert.equal(unknown.ok ? 'ok' : unknown.reason, 'unknown_token');
  const reserved = await check(agentReq(env.AGENT_TOKEN, 'home'));
  assert.equal(reserved.ok, false);
  if (!reserved.ok) {
    assert.equal(reserved.reason, 'shared_token_site_reserved');
    assert.equal(reserved.tokenHint, `len:${env.AGENT_TOKEN.length}`);
  }
  const missing = await check(new Request(`${ORIGIN}/agent/reply`, { method: 'POST' }));
  assert.equal(missing.ok, false);
  if (!missing.ok) {
    assert.equal(missing.reason, 'no_token');
    assert.equal(missing.tokenHint, 'none');
  }
  const bad = authorizeAgent(agentReq('x'.repeat(30)), { AGENT_TOKENS: '[1]' });
  assert.equal(bad.ok ? 'ok' : bad.reason, 'secrets_malformed');
});
