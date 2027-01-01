/**
 * Pins every route of the Worker with the gate it requires, by calling it as different callers. A new route needs a row
 * here, and moving a route or loosening its gate fails. The gates are checked from outside, through the Worker.
 */
import { sha256Base64Url } from '../src/bytes.ts';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { invalidateAccessPolicyCache } from '../src/access-policy.ts';
import { generateCallerKey, type CallerKeyScope } from '../src/caller-keys.ts';
import { handleCompatRoutes } from '../src/compat.ts';
import { mintSessionJwt } from '../src/github-auth.ts';
import worker from '../src/index.ts';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth.ts';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks.ts';

const ORIGIN = 'https://hub.example.com';
const OWNER = 'route-gates-owner-secret-0123456789abcdef';
const NODE = 'route-gates-node-token-0123456789abcdef';

/**
 * - `public`: no credentials.
 * - `node`: a node token; a caller's credentials do not work.
 * - `oauth`: a public endpoint of the OAuth protocol, which validates its own input.
 * - `caller`: any signed-in caller.
 * - `read`: scope `crawl:read` or `crawl:fetch`. `connector`: those or `mcp:call`. `fetch`: scope `crawl:fetch`.
 * - `raw-fetch`, `raw-admin`: the owner secret or a caller key with scope `fetch` or `admin-read`; no OAuth tokens.
 * - `fallback`: a path nobody handles: 401 for strangers, 404 for the owner.
 */
type Gate = 'public' | 'node' | 'oauth' | 'caller' | 'read' | 'connector' | 'fetch' | 'raw-fetch' | 'raw-admin' | 'fallback';

/** Handler in `src/index.ts`, in the order they are tried, with the routes each one answers. */
const ROUTES: Array<[handler: string, routes: Array<[method: string, path: string, gate: Gate, body?: string]>]> = [
  ['handlePublicRoutes', [
    ['GET', '/health', 'public'],
    ['GET', '/openapi.json', 'public'],
    ['GET', '/favicon.ico', 'public'],
    ['GET', '/.well-known/http-message-signatures-directory', 'public'],
    ['GET', '/.well-known/edgefetch-bot.json', 'public'],
  ]],
  ['handleNodeSocket', [['GET', '/agent/ws', 'node']]],
  ['handleNodeArtifactUpload', [['PUT', '/agent/artifacts/raw/x', 'node']]],
  ['handleNodeRelayReply', [['POST', '/agent/relay-reply', 'node']]],
  ['handleNodeRelaySearch', [['POST', '/agent/relay-search', 'node']]],
  ['handleNodeReply', [['POST', '/agent/reply', 'node']]],
  ['handleOAuth', [
    ['GET', '/.well-known/oauth-protected-resource', 'oauth'],
    ['GET', '/.well-known/oauth-authorization-server', 'oauth'],
    ['POST', '/oauth/register', 'oauth'],
    ['GET', '/oauth/authorize', 'oauth'],
    ['POST', '/oauth/token', 'oauth'],
    ['POST', '/oauth/revoke', 'oauth'],
  ]],
  ['handleMcp', [['POST', '/mcp', 'caller']]],
  ['handleAdmin', []], // ADMIN_ROUTES
  ['handleCapabilities', [['GET', '/v1/capabilities', 'read']]],
  ['handleExtractors', [['GET', '/v1/extractors', 'read']]],
  ['handleHosts', [['GET', '/v1/hosts', 'read']]],
  ['handleSearchSpend', []], // Owners only: checked on its own below.
  ['handleHostGaps', [['GET', '/v1/hosts/gaps', 'read']]],
  ['handleCompat', [
    ['POST', '/v2/scrape', 'fetch'],
    ['POST', '/compat/firecrawl/v2/scrape', 'fetch'],
    ['POST', '/v2/batch/scrape', 'fetch'],
    ['POST', '/v2/search', 'read'],
    // Tavily clients may send their key in the body, so this one is parsed before the caller is known.
    ['POST', '/compat/tavily/search', 'read', '{"query":"q"}'],
    ['POST', '/compat/tavily/extract', 'fetch', '{"urls":["https://example.com/"]}'],
  ]],
  ['handleArtifactRead', [['GET', `/v1/artifacts/${'a'.repeat(64)}`, 'read']]],
  ['handleMcpCatalog', [['GET', '/v1/mcp/catalog', 'read']]],
  ['handleMcpRegistry', [['GET', '/v1/mcp/registry', 'read']]],
  ['handleMcpShared', [['GET', '/v1/mcp/shared', 'connector']]],
  ['handleMcpQuery', [['POST', '/v1/mcp/query', 'connector']]],
  ['handleScrape', [['POST', '/v1/scrape', 'fetch']]],
  ['handleIngestTab', [
    ['OPTIONS', '/v1/ingest-tab', 'public'],
    ['POST', '/v1/ingest-tab', 'fetch'],
  ]],
  ['handleExtract', [['POST', '/v1/extract', 'fetch']]],
  ['handleInteract', [['POST', '/v1/interact', 'fetch']]],
  ['handleMap', [['POST', '/v1/map', 'fetch']]],
  ['handleSearch', [['POST', '/v1/search', 'read']]],
  ['handleCrawlPreview', [['POST', '/v1/crawl/params-preview', 'read']]],
  ['handleBatchScrapeStart', [['POST', '/v1/batch/scrape', 'fetch']]],
  ['handleBatchScrapeJob', [
    ['GET', '/v1/batch/scrape/nope', 'read'],
    ['DELETE', '/v1/batch/scrape/nope', 'fetch'],
  ]],
  ['handleAgentStart', [['POST', '/v1/agent', 'fetch']]],
  ['handleAgentTrace', [['GET', '/v1/agent/nope/trace', 'read']]],
  ['handleAgentRun', [
    ['GET', '/v1/agent/nope', 'read'],
    ['DELETE', '/v1/agent/nope', 'fetch'],
  ]],
  ['handleCrawlStart', [['POST', '/v1/crawl', 'fetch']]],
  ['handleCrawlJob', [
    ['GET', '/v1/crawl/nope', 'read'],
    ['DELETE', '/v1/crawl/nope', 'fetch'],
  ]],
  ['handleCollectionSearch', [
    ['GET', '/v1/collections/nope/search', 'read'],
    ['POST', '/v1/collections/nope/search', 'read'],
  ]],
  ['handleJobs', [['POST', '/v1/jobs', 'fetch']]],
  ['handleCompany', [['POST', '/v1/company', 'fetch']]],
  ['handleSalaries', [['POST', '/v1/salaries', 'fetch']]],
  ['handleCatalogStart', [['POST', '/v1/catalog', 'fetch']]],
  ['handleCatalogRecords', [['GET', '/v1/catalog/nope/records', 'read']]],
  ['handleCatalogStatus', [['GET', '/v1/catalog/nope', 'read']]],
  ['handleRawFetch', [
    ['POST', '/fetch', 'raw-fetch'],
    ['POST', '/fetch/batch', 'raw-fetch'],
  ]],
  ['handleAgentList', [['GET', '/agents', 'raw-admin']]],
];

/**
 * Routes behind the dashboard session. Every mutation also needs a same-origin request and the CSRF token. `member`:
 * open to members for their own data; `owner`: owners only.
 */
const ADMIN_ROUTES: Array<[method: string, path: string, role: 'member' | 'owner']> = [
  ['GET', '/admin/api/state', 'member'],
  ['GET', '/admin/api/users', 'owner'],
  ['GET', '/admin/api/mcp/registry', 'member'],
  ['GET', '/admin/api/mcp/servers', 'member'],
  ['GET', '/admin/api/api-keys', 'member'],
  ['GET', '/admin/api/caller-keys', 'owner'],
  ['GET', '/admin/api/caller-keys/events', 'owner'],
  ['GET', '/admin/api/node-tokens', 'owner'],
  ['GET', '/admin/api/secrets', 'owner'],
  ['GET', '/admin/api/settings/robots-bypass', 'owner'],
  ['GET', '/admin/api/policies', 'owner'],
  ['GET', '/admin/api/mcp/shares', 'member'],
  ['POST', '/admin/api/grants/revoke', 'member'],
  ['POST', '/admin/api/mcp/probe', 'owner'],
  ['POST', '/admin/mcp/oauth/start', 'member'],
  ['POST', '/admin/api/mcp/test', 'member'],
  ['POST', '/admin/api/mcp/connect', 'member'],
  ['POST', '/admin/api/mcp/disconnect', 'member'],
  ['POST', '/admin/api/api-keys', 'member'],
  ['DELETE', '/admin/api/api-keys', 'member'],
  ['POST', '/admin/api/mcp/shares', 'member'],
  ['DELETE', '/admin/api/mcp/shares', 'member'],
  ['POST', '/admin/api/node-tokens', 'owner'],
  ['DELETE', '/admin/api/node-tokens/nope', 'owner'],
  ['POST', '/admin/api/caller-keys', 'owner'],
  ['DELETE', '/admin/api/caller-keys/nope', 'owner'],
  ['POST', '/admin/api/secrets', 'owner'],
  ['DELETE', '/admin/api/secrets/NOPE', 'owner'],
  ['POST', '/admin/api/settings/robots-bypass', 'owner'],
  ['POST', '/admin/api/policies', 'owner'],
  ['DELETE', '/admin/api/policies', 'owner'],
  ['POST', '/admin/api/users/role', 'owner'],
  ['PATCH', '/admin/api/users/nope', 'owner'],
  ['POST', '/admin/api/users/delete', 'owner'],
  ['DELETE', '/admin/api/users/nope', 'owner'],
  ['POST', '/admin/api/events/clear', 'owner'],
  ['POST', '/admin/api/affinity/clear', 'owner'],
  ['POST', '/admin/api/telemetry', 'owner'],
  ['POST', '/admin/api/tracker-list/refresh', 'owner'],
  ['POST', '/admin/api/fetch', 'owner'],
];

const SCOPE_SETS = { read: ['crawl:read'], fetch: ['crawl:fetch'], connector: ['mcp:call'] } as const;
type Scoped = keyof typeof SCOPE_SETS;
const ALLOWED: Record<'read' | 'connector' | 'fetch', readonly Scoped[]> = {
  read: ['read', 'fetch'],
  connector: ['read', 'fetch', 'connector'],
  fetch: ['fetch'],
};

async function setup() {
  invalidateAccessPolicyCache();
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const now = Date.now();

  const addToken = async (label: string, userId: string, role: 'member' | 'owner', scopes: readonly string[]) => {
    const bearer = `efa_route_gates_${label}_bearer_token_0123456789`;
    await coordinator.oauth.putTokenPair({
      grantId: `g_${label}`,
      accessHash: await sha256Base64Url(bearer),
      refreshHash: await sha256Base64Url(`efr_${label}`),
      clientId: 'c_gates',
      clientName: 'Route gates',
      scopes: [...scopes] as never,
      resource: `${ORIGIN}/mcp`,
      userId,
      userRole: role,
      createdAt: now,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
    return bearer;
  };
  for (const [userId, login] of [['gh_1', 'member'], ['gh_2', 'denied']] as const) {
    await coordinator.oauth.upsertUser!({
      userId,
      githubId: userId.slice(3),
      githubLogin: login,
      role: 'member',
      sessionEpoch: 1,
      disabled: false,
      admittedVia: 'allowlist_login',
      createdAt: now,
      lastLoginAt: now,
    });
  }
  const tokens = {
    read: await addToken('read', 'gh_1', 'member', SCOPE_SETS.read),
    fetch: await addToken('fetch', 'gh_1', 'member', SCOPE_SETS.fetch),
    connector: await addToken('connector', 'gh_1', 'member', SCOPE_SETS.connector),
    denied: await addToken('denied', 'gh_2', 'member', ['crawl:read', 'crawl:fetch', 'mcp:call']),
  };
  await coordinator.accessPolicy.putAccessPolicyRule({
    subject: 'gh_2',
    resource: 'route:/v1/*',
    effect: 'deny',
    updatedAt: now,
    updatedBy: 'owner',
  });
  const addKey = async (scope: CallerKeyScope) => {
    const k = await generateCallerKey();
    await coordinator.oauth.createCallerKey!({
      id: k.id, name: scope, prefix: k.prefix, keyHash: k.keyHash, scopes: [scope], createdAt: now, createdBy: 'owner',
    });
    return k.key;
  };
  const keys = { fetch: await addKey('fetch'), 'admin-read': await addKey('admin-read'), mcp: await addKey('mcp') };

  const offline: typeof fetch = async () => new Response('not found', { status: 404 });
  const env = {
    AGENT_HUB: coordinator.asNamespace(),
    CALLER_TOKEN: OWNER,
    SESSION_SECRET: OWNER,
    GITHUB_CLIENT_ID: 'github-client-id',
    GITHUB_CLIENT_SECRET: 'github-client-secret-0123456789',
    GITHUB_ALLOWED_USERS: 'member, denied',
    AGENT_TOKEN: NODE,
    VAULT_MASTER_KEY: 'route-gates-vault-master-key-0123456789abcdef',
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    SAFE_FETCH: offline,
    SAFE_PUBLIC_FETCH: offline,
  };
  const pending: Promise<unknown>[] = [];
  const ctx = {
    waitUntil: (p: Promise<unknown>) => void pending.push(Promise.resolve(p).catch(() => undefined)),
    passThroughOnException() {},
  } as unknown as ExecutionContext;

  /** Calls a route with a body that no route accepts, so that an admitted caller gets no further than validation. */
  const call = async (method: string, path: string, headers: Record<string, string> = {}, body = '[') => {
    const hasBody = method !== 'GET' && method !== 'OPTIONS';
    const request = new Request(`${ORIGIN}${path}`, { method, headers, ...(hasBody ? { body } : {}) });
    const res = await worker.fetch(request, env as never, ctx);
    const text = await res.text();
    while (pending.length > 0) await Promise.all(pending.splice(0));
    return { status: res.status, text };
  };
  const bearer = (token: string) => ({ authorization: `Bearer ${token}` });
  return { coordinator, tokens, keys, call, bearer };
}

const refused = (status: number) => status === 401 || status === 403;

test('route list: handlers in src/index.ts are the pinned ones, in the pinned order', () => {
  const src = readFileSync(resolve(process.env.EDGEFETCH_HUB_ROOT ?? process.cwd(), 'src', 'index.ts'), 'utf8');
  const names = [...src.matchAll(/^const (?:NODE_)?ROUTES\b[^\n]*= \[\n([^\]]*)\];/gm)].flatMap((m) => m[1]!.match(/\w+/g) ?? []);
  assert.deepEqual(names, ROUTES.map(([handler]) => handler));
});

test('route gates: every route admits and refuses the callers it should', async () => {
  const { tokens, keys, call, bearer } = await setup();

  const check = async (method: string, path: string, gate: Gate, body?: string) => {
    const admits = async (who: string, headers: Record<string, string>) => {
      const r = await call(method, path, headers, body);
      assert.ok(!refused(r.status), `${method} ${path} (${gate}) should admit ${who}: ${r.status} ${r.text.slice(0, 200)}`);
    };
    const refuses = async (who: string, headers: Record<string, string>, status: number, marker = '') => {
      const r = await call(method, path, headers, body);
      assert.equal(r.status, status, `${method} ${path} (${gate}) should refuse ${who}: ${r.text.slice(0, 200)}`);
      assert.ok(r.text.includes(marker), `${method} ${path} (${gate}) refuses ${who} with ${marker}: ${r.text.slice(0, 200)}`);
    };

    if (gate === 'public' || gate === 'oauth') return admits('a stranger', {});
    await refuses('a stranger', {}, 401);
    if (gate === 'node') return refuses('the owner', bearer(OWNER), 401);
    await admits('the owner', bearer(OWNER));
    if (gate === 'fallback') return;
    if (gate === 'raw-fetch' || gate === 'raw-admin') {
      const scope = gate === 'raw-fetch' ? 'fetch' : 'admin-read';
      await refuses('an OAuth token', bearer(tokens.fetch), 401);
      for (const [name, key] of Object.entries(keys)) {
        if (name === scope) await admits(`a ${name} key`, bearer(key));
        else await refuses(`a ${name} key`, bearer(key), 403, 'insufficient_scope');
      }
      return;
    }
    if (gate === 'caller') return admits('a member', bearer(tokens.read));
    for (const name of Object.keys(SCOPE_SETS) as Scoped[]) {
      if (ALLOWED[gate].includes(name)) await admits(`a ${name} token`, bearer(tokens[name]));
      else await refuses(`a ${name} token`, bearer(tokens[name]), 403);
    }
    await refuses('a member whom access policy denies', bearer(tokens.denied), 403, 'forbidden_by_policy');
  };

  for (const [, routes] of ROUTES) {
    for (const [method, path, gate, body] of routes) await check(method, path, gate, body);
  }
  await check('GET', '/nope', 'fallback');

  // The spend report needs the owner, whatever scopes a member has.
  assert.equal((await call('GET', '/v1/search/spend')).status, 401);
  const member = await call('GET', '/v1/search/spend', bearer(tokens.read));
  assert.equal(member.status, 403);
  assert.match(member.text, /owner_only/);
  assert.ok(!refused((await call('GET', '/v1/search/spend', bearer(OWNER))).status));

  // An authenticated caller lacking crawl scopes cannot fall back to a Tavily body api_key, nor get past scope refusal with bad JSON.
  const mcpWithBodyKey = await call('POST', '/compat/tavily/search', bearer(tokens.connector), JSON.stringify({ api_key: OWNER, query: 'q' }));
  assert.equal(mcpWithBodyKey.status, 403, `mcp-only token with body api_key: ${mcpWithBodyKey.status} ${mcpWithBodyKey.text}`);
  assert.match(mcpWithBodyKey.text, /insufficient_scope/);
  const mcpBadJson = await call('POST', '/compat/tavily/extract', bearer(tokens.connector), '[');
  assert.equal(mcpBadJson.status, 403, `mcp-only token with bad JSON: ${mcpBadJson.status} ${mcpBadJson.text}`);
  assert.match(mcpBadJson.text, /insufficient_scope/);
  const bodyKeyOnly = await call('POST', '/compat/tavily/search', {}, JSON.stringify({ api_key: OWNER, query: 'q' }));
  assert.ok(!refused(bodyKeyOnly.status), `unauthenticated Tavily body api_key should be admitted: ${bodyKeyOnly.status} ${bodyKeyOnly.text}`);
});

test('admin gates: session, then origin, then CSRF token, then role', async () => {
  const { call } = await setup();
  const ownerSession = await createAdminSessionValue(OWNER);
  const minted = await mintSessionJwt({ secret: OWNER, userId: 'gh_1', role: 'member', githubLogin: 'member', epoch: 1 });
  const cookies = { owner: `${ADMIN_COOKIE_NAME}=${ownerSession.value}`, member: `${ADMIN_COOKIE_NAME}=${minted.token}` };
  const csrf = { owner: ownerSession.csrf, member: minted.csrf };
  const sameOrigin = { origin: ORIGIN };

  for (const [method, path, role] of ADMIN_ROUTES) {
    const name = `${method} ${path}`;
    const mutation = method !== 'GET';
    const as = (who: 'owner' | 'member') => ({
      ...sameOrigin, cookie: cookies[who], ...(mutation ? { 'x-csrf-token': csrf[who] } : {}),
    });

    assert.equal((await call(method, path, sameOrigin)).status, 401, `${name} without a session`);
    if (mutation) {
      const foreign = await call(method, path, { ...as('owner'), origin: 'https://evil.example' });
      assert.deepEqual([foreign.status, foreign.text.includes('invalid_origin')], [403, true], `${name} from another origin`);
      const noCsrf = await call(method, path, { ...sameOrigin, cookie: cookies.member });
      assert.deepEqual([noCsrf.status, noCsrf.text.includes('invalid_csrf')], [403, true], `${name} without the CSRF token`);
    }
    const member = await call(method, path, as('member'));
    assert.equal(member.text.includes('forbidden_role'), role === 'owner', `${name} as a member: ${member.status} ${member.text.slice(0, 200)}`);
    if (role === 'owner') assert.equal(member.status, 403, `${name} as a member`);
    else assert.ok(!refused(member.status), `${name} as a member: ${member.status} ${member.text.slice(0, 200)}`);
    const owner = await call(method, path, as('owner'));
    assert.ok(!refused(owner.status), `${name} as the owner: ${owner.status} ${owner.text.slice(0, 200)}`);
  }

  // Members may retest saved connectors, but probing an arbitrary unsaved MCP URL requires the owner role.
  const memberUnsaved = await call('POST', '/admin/api/mcp/test', {
    ...sameOrigin,
    cookie: cookies.member,
    'x-csrf-token': csrf.member,
    'content-type': 'application/json',
  }, JSON.stringify({ remoteUrl: 'https://remote.example.org/mcp' }));
  assert.equal(memberUnsaved.status, 403, `unsaved mcp/test as member: ${memberUnsaved.status} ${memberUnsaved.text}`);
  assert.ok(memberUnsaved.text.includes('forbidden_role'), `expected forbidden_role, got ${memberUnsaved.text}`);
});

test('handleCompatRoutes /v2/scrape enforces mcp:call scope even without ambient ALS context', async () => {
  let asked = 0;
  const req = new Request(`${ORIGIN}/v2/scrape`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ url: 'https://example.com/', preferMcp: true }),
  });
  const res = await handleCompatRoutes({
    request: req,
    url: new URL(req.url),
    env: { CALLER_TOKEN: OWNER } as never,
    oauthStore: {} as never,
    authorize: async () => ({ ok: true, principal: 'oauth:gh_1', userId: 'gh_1', role: 'member', scopes: ['crawl:fetch'] }),
    askNode: async () => {
      asked++;
      return { status: 200, via: 'node', body: { ok: true, markdown: 'should not run' } };
    },
  });
  assert.ok(res);
  const body = (await res.json()) as { error?: string };
  assert.equal(res.status, 403, `expected 403 insufficient_scope without ALS, got ${res.status} ${JSON.stringify(body)}`);
  assert.equal(body.error, 'insufficient_scope');
  assert.equal(asked, 0);
});
