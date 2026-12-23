import { sha256Base64Url } from '../src/bytes.ts';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { resetLegacyCallerTokenUsageBufferForTests } from '../src/caller-keys.ts';
import { invalidateAccessPolicyCache } from '../src/access-policy.ts';
import { mintSessionJwt } from '../src/github-auth.ts';
import { applyHubSecretOverlayFromBinding, invalidateHubSecretsCache, resetValidatedKeyMemoForTests } from '../src/hub-secrets.ts';
import { capturedFixtureResponse } from './helpers/captured-fixtures.ts';
import { connectTestNode } from './helpers/test-node.mjs';
import hubWorker from './helpers/worker-with-node';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth.ts';
import { LocalAgentHubCoordinator, NodeFsR2Bucket } from './stubs/cf-storage-mocks.ts';
import prodWorker from '../src/index.ts';

import { countWasmCallsForTests } from '../src/wasm-bridge.ts';
import { resetPagesCacheForTests } from '../src/pages.ts';
import { resetCapabilitiesCacheForTests } from '../src/routes/reads.ts';
import { resetUpdateCheckCacheForTests } from '../src/update-check.ts';
import { resetSearchProviderPacingForTests } from '../src/web-search';

const OWNER_SECRET = 'policy-int-owner-secret-0123456789abcdef';
const VAULT_KEY = 'policy-int-vault-master-key-0123456789abcdef';
const ORIGIN = 'https://hub.example.com';
const MAPS_URL = 'https://mapstools.example.com/mcp';
const ALICE_MAPS_KEY = 'AIzaALICE_PRIVATE_MAPS_KEY_123';
const RELAY_NODE_BUSY_503_ERROR_REPLY = {
  status: 503,
  headers: { 'content-type': 'application/json' },
  bodyB64: btoa(JSON.stringify({ ok: false, error: 'relay_node_busy' })),
};
const RELAY_RESPONSE_TOO_LARGE_502_ERROR_REPLY = {
  status: 502,
  headers: { 'content-type': 'application/json' },
  bodyB64: btoa(JSON.stringify({ ok: false, error: 'relay_response_too_large' })),
};

function upstreamCatalogOutage503ErrorResponse(): Response {
  return new Response('Service Unavailable', { status: 503, headers: { 'content-type': 'text/plain' } });
}

// The hub's own keyed Serper web searches go out with global fetch; intercept only google.serper.dev.
const emptySerperSearchWireProtocolReply = async (_req: Request): Promise<Response> => Response.json({ organic: [] });
let serperSearchWireProtocolHandler = emptySerperSearchWireProtocolReply;
const realFetch = globalThis.fetch;
globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
  const req = new Request(input, init);
  return req.url.startsWith('https://google.serper.dev/') ? serperSearchWireProtocolHandler(req) : realFetch(req);
}) as typeof fetch;
test.after(() => {
  globalThis.fetch = realFetch;
});

const SERPER_OVERRIDE = 'serper-override-value-XYZ-987';

interface OtlpSpan {
  name: string;
  attributes?: Array<{ key: string; value?: { stringValue?: string; intValue?: string; boolValue?: boolean } }>;
}

function traceparent(): string {
  const hex = (n: number) => [...crypto.getRandomValues(new Uint8Array(n))].map((b) => b.toString(16).padStart(2, '0')).join('');
  return `00-${hex(16)}-${hex(8)}-01`;
}

async function setup() {
  invalidateAccessPolicyCache();
  invalidateHubSecretsCache();
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const otlpSpans: OtlpSpan[] = [];
  const otlpBodies: string[] = [];
  const mapsCalls: Array<{ method: string; key: string | null; args?: unknown }> = [];

  const googleMapsMcpWireProtocolServer = async (req: Request): Promise<Response> => {
    const rpc = JSON.parse(await req.text()) as { id?: number | string; method?: string; params?: Record<string, unknown> };
    mapsCalls.push({ method: String(rpc.method), key: req.headers.get('x-goog-api-key'), args: rpc.params?.arguments });
    if (req.headers.get('x-goog-api-key') !== ALICE_MAPS_KEY) return new Response('Unauthorized', { status: 401 });
    if (rpc.method === 'initialize') {
      return Response.json({
        jsonrpc: '2.0',
        id: rpc.id,
        result: { protocolVersion: '2025-03-26', capabilities: { tools: {} }, serverInfo: { name: 'maps', version: '1.0.0' } },
      });
    }
    if (rpc.method === 'notifications/initialized') return new Response(null, { status: 202 });
    if (rpc.method === 'tools/list') {
      return Response.json({
        jsonrpc: '2.0',
        id: rpc.id,
        result: {
          tools: [
            {
              name: 'search_places',
              description: 'Search Google Maps places.',
              annotations: { readOnlyHint: true },
              inputSchema: { type: 'object', properties: { textQuery: { type: 'string' } }, required: ['textQuery'] },
            },
          ],
        },
      });
    }
    if (rpc.method === 'tools/call') {
      const places = {
        places: [
          {
            displayName: { text: 'Acme Widgets HQ' },
            formattedAddress: '1 Widget Way, Springfield, IL',
            websiteUri: 'https://www.acmewidgets.com/',
            googleMapsUri: 'https://maps.google.com/?cid=1',
            rating: 4.4,
            userRatingCount: 120,
          },
        ],
      };
      return Response.json({ jsonrpc: '2.0', id: rpc.id, result: { content: [{ type: 'text', text: JSON.stringify(places) }] } });
    }
    return Response.json({ jsonrpc: '2.0', id: rpc.id, error: { code: -32601, message: 'nope' } });
  };

  const safeFetch: typeof fetch = async (input, init) => {
    const req = input instanceof Request ? input : new Request(String(input), init);
    const u = new URL(req.url);
    if (u.href === 'http://127.0.0.1:4318/v1/traces') {
      const bodyText = await req.text();
      otlpBodies.push(bodyText);
      const parsed = JSON.parse(bodyText) as { resourceSpans?: Array<{ scopeSpans?: Array<{ spans?: OtlpSpan[] }> }> };
      for (const rs of parsed.resourceSpans ?? []) for (const ss of rs.scopeSpans ?? []) otlpSpans.push(...(ss.spans ?? []));
      return new Response('{}', { status: 200 });
    }
    if (`${u.origin}${u.pathname}` === MAPS_URL && req.method === 'POST') return googleMapsMcpWireProtocolServer(req);
    if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
    if (u.hostname === 'example.com' || u.hostname === 'acmewidgets.com' || u.hostname.endsWith('.acmewidgets.com')) {
      return capturedFixtureResponse('example-com-index-html');
    }
    return new Response('not found', { status: 404 });
  };

  const now = Date.now();
  const users = [
    ['gh_101', '101', 'alice'],
    ['gh_202', '202', 'bob'],
  ] as const;
  const tokens: Record<string, string> = {};
  for (const [uid, gid, login] of users) {
    await coordinator.oauth.upsertUser!({
      userId: uid,
      githubId: gid,
      githubLogin: login,
      role: 'member',
      sessionEpoch: 1,
      disabled: false,
      admittedVia: 'allowlist_login',
      createdAt: now,
      lastLoginAt: now,
    });
    const bearer = `efa_policy_int_${login}_member_bearer_token_0123456789`;
    tokens[uid] = bearer;
    await coordinator.oauth.putTokenPair({
      grantId: `g_${login}`,
      accessHash: await sha256Base64Url(bearer),
      refreshHash: await sha256Base64Url(`efr_${login}_refresh`),
      clientId: 'c_policy',
      clientName: 'Policy Test',
      scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      resource: `${ORIGIN}/mcp`,
      userId: uid,
      userRole: 'member',
      createdAt: now,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
  }

  const env = {
    AGENT_HUB: coordinator.asNamespace() as never,
    CALLER_TOKEN: OWNER_SECRET,
    SESSION_SECRET: OWNER_SECRET,
    GITHUB_CLIENT_ID: 'github-client-id',
    GITHUB_CLIENT_SECRET: 'github-client-secret-0123456789',
    GITHUB_ALLOWED_USERS: 'alice,bob',
    VAULT_MASTER_KEY: VAULT_KEY,
    SERPER_API_KEY: 'env-serper-value-111',
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-policy-test',
    SAFE_FETCH: safeFetch,
    SAFE_PUBLIC_FETCH: safeFetch,
  };
  const pending: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pending.push(Promise.resolve(p).catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const drain = async () => {
    while (pending.length > 0) await Promise.all(pending.splice(0, pending.length));
  };
  /** Ops of the Go engine that the last call ran, before its response and in the background after it. */
  const engineCalls = { beforeResponse: new Map<string, number>(), afterResponse: new Map<string, number>() };
  const call = async (path: string, init: RequestInit = {}) => {
    countWasmCallsForTests(true);
    const res = await hubWorker.fetch(new Request(`${ORIGIN}${path}`, init), env as never, ctx);
    engineCalls.beforeResponse = countWasmCallsForTests(true);
    await drain();
    engineCalls.afterResponse = countWasmCallsForTests(false);
    return res;
  };

  const ownerSession = await createAdminSessionValue(OWNER_SECRET);
  const ownerCookie = `${ADMIN_COOKIE_NAME}=${ownerSession.value}`;
  const memberSessions: Record<string, { cookie: string; csrf: string }> = {};
  for (const [uid, , login] of users) {
    const minted = await mintSessionJwt({ secret: OWNER_SECRET, userId: uid, role: 'member', githubLogin: login, epoch: 1 });
    memberSessions[uid] = { cookie: `${ADMIN_COOKIE_NAME}=${minted.token}`, csrf: minted.csrf };
  }
  const admin = (
    path: string,
    who: { cookie: string; csrf?: string },
    method: 'GET' | 'POST' | 'DELETE' = 'GET',
    body?: unknown,
    traced = false,
  ) =>
    call(path, {
      method,
      headers: {
        cookie: who.cookie,
        origin: ORIGIN,
        accept: 'application/json',
        ...(who.csrf ? { 'x-csrf-token': who.csrf } : {}),
        ...(body !== undefined ? { 'content-type': 'application/json' } : {}),
        ...(traced ? { traceparent: traceparent() } : {}),
      },
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    });
  const owner = { cookie: ownerCookie, csrf: ownerSession.csrf };
  const bearer = (uid: string) => ({ authorization: `Bearer ${tokens[uid]}` });
  const mcp = (uid: string, payload: unknown) =>
    call('/mcp', {
      method: 'POST',
      headers: { ...bearer(uid), 'content-type': 'application/json', accept: 'application/json, text/event-stream' },
      body: JSON.stringify(payload),
    });
  const query = (uid: string, payload: unknown) =>
    call('/v1/mcp/query', {
      method: 'POST',
      headers: { ...bearer(uid), 'content-type': 'application/json' },
      body: JSON.stringify(payload),
    });
  return { coordinator, env, call, engineCalls, admin, owner, memberSessions, bearer, mcp, query, otlpSpans, otlpBodies, mapsCalls };
}

const spanAttr = (span: OtlpSpan, key: string) => {
  const v = span.attributes?.find((a) => a.key === key)?.value;
  return v?.stringValue ?? (v?.intValue !== undefined ? Number(v.intValue) : v?.boolValue);
};

test('policy integration: admin secrets API is owner-only, CSRF-gated, audited, and never returns values', async () => {
  const h = await setup();
  try {
    const alice = h.memberSessions.gh_101!;

    const noCsrf = await h.admin('/admin/api/secrets', { cookie: h.owner.cookie }, 'POST', { name: 'SERPER_API_KEY', value: SERPER_OVERRIDE });
    assert.equal(noCsrf.status, 403);
    assert.equal(((await noCsrf.json()) as { error: string }).error, 'invalid_csrf');

    assert.equal((await h.admin('/admin/api/secrets', alice)).status, 403, 'members cannot read secret status');
    const memberSet = await h.admin('/admin/api/secrets', alice, 'POST', { name: 'SERPER_API_KEY', value: SERPER_OVERRIDE }, true);
    assert.equal(memberSet.status, 403);
    assert.equal(((await memberSet.json()) as { error: string }).error, 'forbidden_role');

    const setRes = await h.admin('/admin/api/secrets', h.owner, 'POST', { name: 'SERPER_API_KEY', value: SERPER_OVERRIDE }, true);
    const setText = await setRes.text();
    assert.equal(setRes.status, 200, setText);
    assert.ok(!setText.includes(SERPER_OVERRIDE), 'set response must not echo the value');
    assert.match(setText, /"fingerprint":"[0-9a-f]{8}"/);

    const boot = await h.admin('/admin/api/secrets', h.owner, 'POST', { name: 'CALLER_TOKEN', value: 'x'.repeat(40) }, true);
    assert.equal(boot.status, 403);
    assert.equal(((await boot.json()) as { error: string }).error, 'bootstrap_secret_readonly');

    const statusRes = await h.admin('/admin/api/secrets', h.owner);
    const statusText = await statusRes.text();
    assert.equal(statusRes.status, 200);
    for (const leaked of [SERPER_OVERRIDE, 'env-serper-value-111', OWNER_SECRET, VAULT_KEY]) {
      assert.ok(!statusText.includes(leaked), `status leaked ${leaked.slice(0, 6)}…`);
    }
    const status = JSON.parse(statusText) as { vaultConfigured: boolean; secrets: Array<Record<string, unknown>> };
    assert.equal(status.vaultConfigured, true);
    const serper = status.secrets.find((s) => s.name === 'SERPER_API_KEY')!;
    assert.equal(serper.source, 'override');
    assert.equal(serper.envSet, true);
    assert.equal(serper.updatedBy, 'owner');
    const callerTok = status.secrets.find((s) => s.name === 'CALLER_TOKEN')!;
    assert.equal(callerTok.managed, false);
    assert.equal(callerTok.source, 'env');

    // The request-entry overlay now resolves the override over the deployment env.
    const overlaid = (await applyHubSecretOverlayFromBinding(h.env)) as Record<string, unknown>;
    assert.equal(overlaid.SERPER_API_KEY, SERPER_OVERRIDE);
    assert.equal(overlaid.CALLER_TOKEN, OWNER_SECRET, 'bootstrap names are never overlaid');

    const del = await h.admin('/admin/api/secrets/SERPER_API_KEY', h.owner, 'DELETE', undefined, true);
    assert.equal(del.status, 200);
    assert.equal(((await del.json()) as { deleted: boolean }).deleted, true);

    const events = await h.coordinator.activity.listEvents(100);
    const adminEvents = events.filter((e) => e.category === 'admin');
    assert.ok(adminEvents.some((e) => e.event === 'hub_secret_set' && e.details.name === 'SERPER_API_KEY'));
    assert.ok(adminEvents.some((e) => e.event === 'hub_secret_delete'));
    assert.ok(adminEvents.some((e) => e.event === 'hub_secret_rejected' && e.details.error === 'bootstrap_secret_readonly'));
    assert.ok(!JSON.stringify(events).includes(SERPER_OVERRIDE), 'activity log must never carry secret values');

    const spanNames = h.otlpSpans.map((s) => s.name);
    assert.ok(spanNames.includes('edgefetch.admin.secret_set'), spanNames.join(','));
    assert.ok(spanNames.includes('edgefetch.admin.secret_delete'), spanNames.join(','));
    const okSet = h.otlpSpans.find((s) => s.name === 'edgefetch.admin.secret_set' && spanAttr(s, 'admin.outcome') === 'ok');
    assert.equal(okSet && spanAttr(okSet, 'admin.setting_name'), 'SERPER_API_KEY');
    assert.ok(h.otlpSpans.some((s) => s.name === 'edgefetch.admin.secret_set' && spanAttr(s, 'admin.outcome') === 'forbidden_role'));
    assert.ok(!h.otlpBodies.join('\n').includes(SERPER_OVERRIDE), 'OTLP spans must never carry secret values');
  } finally {
    h.coordinator.close();
  }
});

test('policy integration: tool + /v1 route rules filter tools/list, 403 tools/call and routes, owners bypass, compat aliases gated', async () => {
  const h = await setup();
  try {
    const alice = h.memberSessions.gh_101!;
    assert.equal((await h.admin('/admin/api/policies', alice)).status, 403);
    const memberRule = await h.admin('/admin/api/policies', alice, 'POST', { subject: '*', resource: 'tool:*', effect: 'deny' }, true);
    assert.equal(memberRule.status, 403);

    for (const rule of [
      { subject: 'gh_202', resource: 'tool:fetch_url', effect: 'deny' },
      { subject: '*', resource: 'route:/v1/capabilities', effect: 'deny' },
      { subject: 'gh_202', resource: 'route:/v1/scrape', effect: 'deny' },
    ]) {
      const res = await h.admin('/admin/api/policies', h.owner, 'POST', rule, true);
      assert.equal(res.status, 200, await res.clone().text());
    }
    const bad = await h.admin('/admin/api/policies', h.owner, 'POST', { subject: '*', resource: 'route:/admin', effect: 'deny' });
    assert.equal(bad.status, 400);
    const listed = (await (await h.admin('/admin/api/policies', h.owner)).json()) as { rules: unknown[]; toolNames: string[] };
    assert.equal(listed.rules.length, 3);
    assert.ok(listed.toolNames.includes('fetch_url'));

    const bobTools = (await (await h.mcp('gh_202', { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json()) as {
      result: { tools: Array<{ name: string }> };
    };
    assert.ok(!bobTools.result.tools.some((t) => t.name === 'fetch_url'), 'denied tool hidden from tools/list');
    assert.ok(bobTools.result.tools.some((t) => t.name === 'scrape'));
    const aliceTools = (await (await h.mcp('gh_101', { jsonrpc: '2.0', id: 2, method: 'tools/list' })).json()) as {
      result: { tools: Array<{ name: string }> };
    };
    assert.ok(aliceTools.result.tools.some((t) => t.name === 'fetch_url'), 'user-specific rule does not affect others');

    const bobCall = await h.mcp('gh_202', {
      jsonrpc: '2.0',
      id: 3,
      method: 'tools/call',
      params: { name: 'fetch_url', arguments: { url: 'https://example.com/' } },
    });
    assert.equal(bobCall.status, 403);
    const bobCallJson = (await bobCall.json()) as { error: { code: number; data: { error: string; tool: string } } };
    assert.equal(bobCallJson.error.data.error, 'forbidden_by_policy');
    assert.equal(bobCallJson.error.data.tool, 'fetch_url');
    const unknownTool = await h.mcp('gh_202', { jsonrpc: '2.0', id: 4, method: 'tools/call', params: { name: 'no_such_tool', arguments: {} } });
    assert.notEqual(unknownTool.status, 403, 'unknown tools keep the normal unknown-tool result');

    for (const uid of ['gh_202', 'gh_101']) {
      const capRes = await h.call('/v1/capabilities', { headers: h.bearer(uid) });
      assert.equal(capRes.status, 403, uid);
      assert.equal(((await capRes.json()) as { error: string }).error, 'forbidden_by_policy');
    }
    const ownerCap = await h.call('/v1/capabilities', { headers: { authorization: `Bearer ${OWNER_SECRET}` } });
    assert.equal(ownerCap.status, 200, 'owners bypass route policy');
    const unauth = await h.call('/v1/capabilities');
    assert.equal(unauth.status, 401, 'policy runs only after successful auth');

    const bobScrape = await h.call('/v1/scrape', {
      method: 'POST',
      headers: { ...h.bearer('gh_202'), 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://example.com/' }),
    });
    assert.equal(bobScrape.status, 403);
    const bobV2Scrape = await h.call('/v2/scrape', {
      method: 'POST',
      headers: { ...h.bearer('gh_202'), 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://example.com/' }),
    });
    assert.equal(bobV2Scrape.status, 403, 'Firecrawl /v2 alias cannot bypass a /v1 rule');
    assert.equal(((await bobV2Scrape.json()) as { error: string }).error, 'forbidden_by_policy');

    const events = await h.coordinator.activity.listEvents(200);
    assert.ok(events.some((e) => e.event === 'access_denied_tool' && e.details.tool === 'fetch_url'));
    assert.ok(events.some((e) => e.event === 'access_denied_route' && e.details.path === '/v1/capabilities'));
    assert.ok(events.some((e) => e.event === 'access_rule_set' && e.details.resource === 'tool:fetch_url'));
    assert.ok(h.otlpSpans.some((s) => s.name === 'edgefetch.admin.policy_set' && spanAttr(s, 'admin.outcome') === 'ok'));

    const delRes = await h.admin('/admin/api/policies', h.owner, 'DELETE', { subject: '*', resource: 'route:/v1/capabilities' }, true);
    assert.equal(delRes.status, 200);
    assert.equal((await h.call('/v1/capabilities', { headers: h.bearer('gh_202') })).status, 200, 'cache invalidated on write');
    assert.ok(h.otlpSpans.some((s) => s.name === 'edgefetch.admin.policy_delete'));
  } finally {
    h.coordinator.close();
  }
});

test('policy integration: members share their own MCP server; shared calls unseal the owner credential and never expose URL/headers', async () => {
  const h = await setup();
  try {
    const alice = h.memberSessions.gh_101!;
    const bob = h.memberSessions.gh_202!;

    const connect = await h.admin('/admin/api/mcp/connect', alice, 'POST', {
      name: 'Google Maps',
      slug: 'google-maps',
      remoteUrl: MAPS_URL,
      headers: { 'X-Goog-Api-Key': ALICE_MAPS_KEY },
    });
    assert.equal(connect.status, 200, await connect.clone().text());
    assert.ok(h.mapsCalls.some((c) => c.method === 'tools/list' && c.key === ALICE_MAPS_KEY));

    // Not shared yet: bob can't see or call it.
    const before = await h.query('gh_202', { action: 'list_tools', server: 'google-maps' });
    assert.equal(before.status, 404);
    const beforeExplicit = await h.query('gh_202', { action: 'list_tools', server: 'gh_101/google-maps' });
    assert.equal(beforeExplicit.status, 404);

    // Members may only share their OWN servers.
    const foreign = await h.admin('/admin/api/mcp/shares', bob, 'POST', { ownerUserId: 'gh_101', slug: 'google-maps', subject: 'gh_202' }, true);
    assert.equal(foreign.status, 403);
    const notMine = await h.admin('/admin/api/mcp/shares', bob, 'POST', { slug: 'google-maps', subject: '*' });
    assert.equal(notMine.status, 404, 'bob has no google-maps server of his own');
    const noCsrf = await h.admin('/admin/api/mcp/shares', { cookie: alice.cookie }, 'POST', { slug: 'google-maps', subject: 'gh_202' });
    assert.equal(noCsrf.status, 403);
    const share = await h.admin('/admin/api/mcp/shares', alice, 'POST', { slug: 'google-maps', subject: 'gh_202' }, true);
    assert.equal(share.status, 200, await share.clone().text());

    const aliceShares = (await (await h.admin('/admin/api/mcp/shares', alice)).json()) as Record<string, unknown>;
    assert.equal((aliceShares.shares as unknown[]).length, 1);
    assert.equal(aliceShares.allShares, undefined, 'members never see other users shares');
    const ownerShares = (await (await h.admin('/admin/api/mcp/shares', h.owner)).json()) as Record<string, unknown>;
    assert.equal((ownerShares.allShares as unknown[]).length, 1);

    const sharedList = await h.call('/v1/mcp/shared', { headers: h.bearer('gh_202') });
    const sharedText = await sharedList.text();
    assert.equal(sharedList.status, 200);
    assert.match(sharedText, /gh_101\/google-maps/);
    assert.match(sharedText, /search_places/);
    for (const leaked of ['mapstools.example.com', ALICE_MAPS_KEY, 'X-Goog-Api-Key', 'authSummary']) {
      assert.ok(!sharedText.includes(leaked), `shared listing leaked ${leaked}`);
    }

    const connected = await (await h.query('gh_202', { action: 'list_connected' })).text();
    assert.match(connected, /"shared":\[/);
    assert.ok(!connected.includes('mapstools.example.com'));

    h.mapsCalls.length = 0;
    const callRes = await h.query('gh_202', {
      action: 'call_tool',
      server: 'google-maps',
      tool: 'search_places',
      arguments: { textQuery: 'acme widgets' },
    });
    const callText = await callRes.text();
    assert.equal(callRes.status, 200, callText);
    assert.match(callText, /Acme Widgets HQ/);
    assert.ok(
      h.mapsCalls.some((c) => c.method === 'tools/call' && c.key === ALICE_MAPS_KEY),
      'owner credential unsealed (bound to the owner user id) and sent upstream',
    );
    for (const leaked of ['mapstools.example.com', ALICE_MAPS_KEY]) {
      assert.ok(!callText.includes(leaked), `shared call_tool response leaked ${leaked}`);
    }

    // Company profile for a member uses the Google Maps server shared with them.
    h.mapsCalls.length = 0;
    const company = await h.call('/v1/company', {
      method: 'POST',
      headers: { ...h.bearer('gh_202'), 'content-type': 'application/json' },
      body: JSON.stringify({ name: 'Acme Widgets', domain: 'acmewidgets.com' }),
    });
    const companyJson = (await company.json()) as Record<string, unknown>;
    assert.equal(company.status, 200, JSON.stringify(companyJson).slice(0, 400));
    assert.notEqual(companyJson.googleMaps, 'not_connected');
    assert.equal(companyJson.googleMaps, 'used', JSON.stringify(companyJson).slice(0, 400));
    assert.ok(h.mapsCalls.some((c) => c.method === 'tools/call' && c.key === ALICE_MAPS_KEY));
    assert.ok(!JSON.stringify(companyJson).includes(ALICE_MAPS_KEY));

    // A real connected Go node that builds the profile gets the Maps answer, never the key or the server.
    Object.assign(h.env, { AGENT_TOKEN: 'agent-token-for-node-processing-0123456789', SEC_CONTACT: 'ops@example.com' });
    const relayed: string[] = [];
    const companyGoSite = {
      fetchSite: async (url: string) => {
        const u = new URL(url);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        if (u.hostname === 'acmewidgets.com' || u.hostname.endsWith('.acmewidgets.com')) {
          return capturedFixtureResponse('docs-uv-index-html');
        }
        return new Response('not found', { status: 404 });
      },
      search: async () => ({ status: 200, results: [], failedProviders: 0 }),
    };
    const runCompanyGoNode = connectTestNode(companyGoSite);
    const node = h.coordinator.connectNode({
      siteId: 'site-node',
      version: '2.9.4',
      onServerMessage: (raw) => {
        const m = JSON.parse(raw) as { type: string; jobId: string; jobNonce: string; relay?: Record<string, unknown> };
        if (m.type !== 'relay') return;
        relayed.push(raw);
        void runCompanyGoNode({ relay: m.relay }).then((replyJson) =>
          h.call('/agent/relay-reply', {
            method: 'POST',
            headers: { authorization: `Bearer ${h.env.AGENT_TOKEN}`, 'x-agent-site': 'site-node', 'x-job-id': m.jobId, 'x-job-nonce': m.jobNonce, 'content-type': 'application/json' },
            body: replyJson,
          }),
        );
      },
    });
    const profile = async (extra: object = {}) => {
      const res = await h.call('/v1/company', {
        method: 'POST',
        headers: { ...h.bearer('gh_202'), 'content-type': 'application/json' },
        body: JSON.stringify({ name: 'Acme Widgets', domain: 'acmewidgets.com', ...extra }),
      });
      assert.equal(res.status, 200);
      assert.equal(res.headers.get('x-crawler-via'), 'agent:site-node');
      assert.equal(((await res.json()) as { ok?: boolean }).ok, true);
      return (JSON.parse(relayed.at(-1)!) as { relay: { path: string; search?: string; company?: { places?: string; secContact?: string } } }).relay;
    };
    const asked = await profile();
    assert.deepEqual([asked.path, asked.search, asked.company?.secContact], ['/v1/company', 'serper', 'ops@example.com']);
    assert.match(asked.company?.places ?? '', /Acme Widgets HQ/);
    for (const leaked of ['mapstools.example.com', ALICE_MAPS_KEY, h.env.SERPER_API_KEY]) assert.ok(!relayed[0]!.includes(leaked));
    h.mapsCalls.length = 0;
    assert.equal((await profile({ includePlaces: false })).company?.places, undefined);
    assert.deepEqual(h.mapsCalls, [], 'includePlaces: false asks no map');
    node.close();

    // Unshare revokes access.
    const unshare = await h.admin('/admin/api/mcp/shares', alice, 'DELETE', { slug: 'google-maps', subject: 'gh_202' }, true);
    assert.equal(unshare.status, 200);
    const after = await h.query('gh_202', { action: 'call_tool', server: 'google-maps', tool: 'search_places', arguments: { textQuery: 'x' } });
    assert.equal(after.status, 404);

    const events = await h.coordinator.activity.listEvents(200);
    assert.ok(events.some((e) => e.event === 'access_share_set' && e.details.slug === 'google-maps' && e.details.subject === 'gh_202'));
    assert.ok(events.some((e) => e.event === 'access_share_delete'));
    assert.ok(!JSON.stringify(events).includes(ALICE_MAPS_KEY));
    const shareSpanNames = h.otlpSpans.map((s) => s.name);
    assert.ok(shareSpanNames.includes('edgefetch.admin.share_set'));
    assert.ok(shareSpanNames.includes('edgefetch.admin.share_delete'));
    assert.ok(h.otlpSpans.some((s) => s.name === 'edgefetch.admin.share_set' && spanAttr(s, 'admin.outcome') === 'forbidden_role'));
  } finally {
    h.coordinator.close();
  }
});

test('admin dashboard is split into section tabs that each hold their related cards', async () => {
  const h = await setup();
  try {
    const res = await h.call('/admin', { headers: { cookie: h.owner.cookie } });
    assert.equal(res.status, 200);
    const html = await res.text();
    const panes = ['overview', 'fleet', 'connectors', 'access', 'settings'];
    assert.match(html, /role="tablist"/);
    for (const p of panes) {
      assert.match(html, new RegExp(`id="tab-${p}"[^>]*aria-controls="pane-${p}"`), `tab ${p} controls its pane`);
      assert.match(html, new RegExp(`id="pane-${p}" role="tabpanel" aria-labelledby="tab-${p}"`), `pane ${p}`);
    }
    // Each card lives inside the pane for its topic (sections are matched by the pane div that precedes them).
    const paneOf = (cardId: string) => {
      const at = html.indexOf(`id="${cardId}"`);
      assert.ok(at > 0, `${cardId} rendered`);
      const opened = [...html.slice(0, at).matchAll(/id="pane-([a-z]+)" role="tabpanel"/g)];
      return opened.at(-1)?.[1];
    };
    assert.equal(paneOf('event-count'), 'overview');
    assert.equal(paneOf('site-count'), 'fleet');
    assert.equal(paneOf('affinity-tbody'), 'fleet');
    assert.equal(paneOf('gap-radar-card'), 'fleet');
    assert.equal(paneOf('mcp-connectors'), 'connectors');
    assert.equal(paneOf('sharing-card'), 'connectors');
    assert.equal(paneOf('users-card'), 'access');
    assert.equal(paneOf('policy-card'), 'access');
    assert.equal(paneOf('secrets-card'), 'settings');
    assert.equal(paneOf('telemetry-toggle-btn'), 'settings');
    // Only the first pane is shown before the script restores the remembered tab.
    assert.equal((html.match(/role="tabpanel" aria-labelledby="tab-[a-z]+" tabindex="-1" hidden>/g) ?? []).length, 4);
  } finally {
    h.coordinator.close();
  }
});

test('policy integration: dashboard renders the three new cards and its script parses', async () => {
  const h = await setup();
  try {
    const res = await h.call('/admin', { headers: { cookie: h.owner.cookie } });
    assert.equal(res.status, 200);
    const html = await res.text();
    for (const id of ['secrets-card', 'policy-card', 'sharing-card', 'mcp-gmaps-hint', 'secrets-vault-banner', 'pol-resource-list']) {
      assert.ok(html.includes(`id="${id}"`), id);
    }
    const scripts = [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/g)].map((m) => m[1] ?? '');
    const main = scripts.find((s) => s.includes('loadPolicyCards'));
    assert.ok(main, 'dashboard script includes the new loaders');
    assert.doesNotThrow(() => new Function(main!), 'dashboard script must parse');
  } finally {
    h.coordinator.close();
  }
});

test('caller keys: owner-only and CSRF-gated; scoped keys work on /fetch, /v1, /mcp and /agents until revoked; legacy CALLER_TOKEN use is tracked; no key is ever echoed', async () => {
  resetLegacyCallerTokenUsageBufferForTests();
  const logged: string[] = [];
  const origConsole = { log: console.log, info: console.info, warn: console.warn, error: console.error };
  for (const level of ['log', 'info', 'warn', 'error'] as const) {
    console[level] = (...args: unknown[]) => {
      logged.push(args.map((a) => (typeof a === 'string' ? a : JSON.stringify(a))).join(' '));
    };
  }
  const h = await setup();
  try {
    const alice = h.memberSessions.gh_101!;
    const responses: string[] = [];
    const keep = async (res: Response) => {
      responses.push(await res.clone().text());
      return res;
    };
    const mcpWith = (token: string) =>
      h
        .call('/mcp', {
          method: 'POST',
          headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json', accept: 'application/json, text/event-stream' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }),
        })
        .then(keep);
    const fetchWith = (token: string, path = '/fetch') =>
      h
        .call(path, {
          method: 'POST',
          headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
          body: JSON.stringify(path === '/fetch' ? { url: 'https://example.com/' } : { requests: [{ url: 'https://example.com/' }] }),
        })
        .then(keep);
    const agentsWith = (token: string) => h.call('/agents', { headers: { authorization: `Bearer ${token}` } }).then(keep);
    const capsWith = (token: string) => h.call('/v1/capabilities', { headers: { authorization: `Bearer ${token}` } }).then(keep);
    type Listed = {
      keys: Array<{ id: string; name: string; prefix: string; scopes: string[]; lastUsedAt: number | null; lastUsedRoute: string | null; useCount: number; revokedAt: number | null; revokedBy: string | null }>;
      legacy: Array<{ kind: string; lastUsedAt: number | null; lastUsedRoute: string | null; useCount: number }>;
    };
    const list = async () => {
      const res = await keep(await h.admin('/admin/api/caller-keys', h.owner));
      assert.equal(res.status, 200);
      return (await res.json()) as Listed;
    };
    const create = async (body: Record<string, unknown>) => {
      const res = await keep(await h.admin('/admin/api/caller-keys', h.owner, 'POST', body, true));
      return { status: res.status, out: (await res.json()) as { ok: boolean; id: string; name: string; prefix: string; scopes: string[]; key: string } };
    };

    // Owner-only, CSRF-gated, validated input.
    assert.equal((await h.admin('/admin/api/caller-keys', alice)).status, 403, 'members cannot list caller keys');
    assert.equal((await h.admin('/admin/api/caller-keys/events', alice)).status, 403, 'members cannot read key events');
    assert.equal((await h.admin('/admin/api/caller-keys', alice, 'POST', { name: 'x' }, true)).status, 403, 'members cannot create keys');
    assert.equal((await h.admin('/admin/api/caller-keys', { cookie: h.owner.cookie }, 'POST', { name: 'bench' })).status, 403, 'CSRF required');
    assert.equal((await create({ name: '   ' })).status, 400, 'a name is required');
    assert.equal((await create({ name: 'x', scopes: [] })).status, 400, 'an empty scope list is refused');
    assert.equal((await create({ name: 'x', scopes: ['fetch', 'root'] })).status, 400, 'unknown scopes are refused');

    // Create: default scope is fetch only; the key has the ef_<prefix>_<secret> shape and is shown once.
    const fetchKey = (await create({ name: 'crawler app' })).out;
    assert.ok(fetchKey.ok);
    assert.match(fetchKey.key, /^ef_[A-Za-z0-9]{12}_[A-Za-z0-9_-]{43}$/);
    assert.equal(fetchKey.key.split('_')[1], fetchKey.prefix);
    assert.deepEqual(fetchKey.scopes, ['fetch']);
    const mcpKey = (await create({ name: 'kb assistant', scopes: ['mcp'] })).out;
    const opsKey = (await create({ name: 'ops dashboard', scopes: ['admin-read'] })).out;
    assert.deepEqual(mcpKey.scopes, ['mcp']);

    const listed0 = await list();
    const listedText = JSON.stringify(listed0);
    for (const k of [fetchKey, mcpKey, opsKey]) assert.ok(!listedText.includes(k.key), 'a key is never listed again');
    assert.ok(!/keyHash|key_hash/.test(listedText), 'the stored hash is never returned');
    const fresh = listed0.keys.find((k) => k.id === fetchKey.id)!;
    assert.equal(fresh.lastUsedAt, null);
    assert.equal(fresh.useCount, 0);
    assert.equal(fresh.prefix, fetchKey.prefix);

    // Auth: the fetch key works on raw /fetch, /fetch/batch and /v1/*; it is refused (403) on /mcp and /agents.
    for (const path of ['/fetch', '/fetch/batch']) {
      const res = await fetchWith(fetchKey.key, path);
      assert.ok(res.status !== 401 && res.status !== 403, `${path} with a fetch key -> ${res.status}`);
    }
    assert.equal((await capsWith(fetchKey.key)).status, 200, '/v1/* accepts a fetch key');
    const deniedMcp = await mcpWith(fetchKey.key);
    assert.equal(deniedMcp.status, 403, 'a fetch-only key cannot call /mcp');
    assert.equal(((await deniedMcp.json()) as { error: string }).error, 'insufficient_scope');
    assert.equal((await agentsWith(fetchKey.key)).status, 403, 'a fetch-only key cannot list agents');

    // MCP is served at `/mcp` and `/`; both need the mcp scope.
    for (const [label, key, want] of [['fetch', fetchKey.key, 403], ['mcp', mcpKey.key, 200]] as const) {
      for (const path of ['/mcp', '/']) {
        const r = await h.call(path, {
          method: 'POST',
          headers: { authorization: `Bearer ${key}`, 'content-type': 'application/json', accept: 'application/json, text/event-stream' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'list_agents', arguments: {} } }),
        });
        assert.equal(r.status, want, `${label} key on POST ${path}`);
        await r.text();
      }
    }
    // The mcp key works on /mcp only; the admin-read key works on /agents only.
    assert.equal((await mcpWith(mcpKey.key)).status, 200);
    assert.equal((await fetchWith(mcpKey.key)).status, 403, 'an mcp-only key cannot use raw /fetch');
    assert.equal((await capsWith(mcpKey.key)).status, 403, 'an mcp-only key cannot use /v1/*');
    assert.equal((await agentsWith(opsKey.key)).status, 200, 'admin-read covers GET /agents');
    assert.equal((await fetchWith(opsKey.key)).status, 403);

    // A forged key with a real prefix but a wrong secret is a plain 401.
    const forged = `ef_${fetchKey.prefix}_${'A'.repeat(43)}`;
    assert.equal((await fetchWith(forged)).status, 401);
    assert.equal((await capsWith(forged)).status, 401);

    // Usage: last used, route and count (each request counted once even when a route authorizes twice).
    const used = (await list()).keys.find((k) => k.id === fetchKey.id)!;
    assert.equal(typeof used.lastUsedAt, 'number');
    assert.equal(used.useCount, 3, 'fetch + fetch/batch + capabilities');
    assert.equal(used.lastUsedRoute, 'GET /v1/capabilities');
    assert.equal((await list()).keys.find((k) => k.id === mcpKey.id)!.useCount, 3, '/mcp twice and / once; scope denials are not counted as uses');

    // Rename keeps the key working; the events log records created, first_use, renamed and revoked.
    const renamed = await h.admin(`/admin/api/caller-keys/${fetchKey.id}`, h.owner, 'PATCH', { name: 'crawler app (prod)' }, true);
    assert.equal(renamed.status, 200);
    assert.equal((await h.admin(`/admin/api/caller-keys/${fetchKey.id}`, { cookie: h.owner.cookie }, 'PATCH', { name: 'x' })).status, 403, 'rename is CSRF-gated');
    assert.equal((await h.admin('/admin/api/caller-keys/nosuchkey', h.owner, 'PATCH', { name: 'x' }, true)).status, 404);
    assert.equal((await capsWith(fetchKey.key)).status, 200, 'renaming does not change the key');

    const revoked = await h.admin(`/admin/api/caller-keys/${fetchKey.id}`, h.owner, 'DELETE', undefined, true);
    assert.equal(revoked.status, 200);
    assert.equal((await fetchWith(fetchKey.key)).status, 401, 'a revoked key is rejected on /fetch at once');
    assert.equal((await capsWith(fetchKey.key)).status, 401, 'and on /v1/*');
    assert.equal((await h.admin(`/admin/api/caller-keys/${fetchKey.id}`, h.owner, 'DELETE', undefined, true)).status, 404, 'revoking twice is a 404');
    assert.equal((await mcpWith(mcpKey.key)).status, 200, 'revoking one key leaves the others working');
    const afterRevoke = (await list()).keys.find((k) => k.id === fetchKey.id)!;
    assert.equal(afterRevoke.name, 'crawler app (prod)');
    assert.equal(typeof afterRevoke.revokedAt, 'number');
    assert.ok(afterRevoke.revokedBy, 'who revoked it is recorded');

    const eventsRes = await keep(await h.admin('/admin/api/caller-keys/events', h.owner));
    const events = ((await eventsRes.json()) as { events: Array<{ keyId: string; event: string; prefix: string }> }).events;
    const mine = events.filter((e) => e.keyId === fetchKey.id).map((e) => e.event);
    assert.deepEqual(mine.sort(), ['created', 'first_use', 'renamed', 'revoked']);
    assert.ok(events.every((e) => /^[A-Za-z0-9]{12}$/.test(e.prefix)));

    // Legacy fallback: CALLER_TOKEN keeps working everywhere, and its use is tracked by route.
    assert.ok(![401, 403].includes((await fetchWith(OWNER_SECRET)).status), 'CALLER_TOKEN still works on /fetch');
    assert.equal((await mcpWith(OWNER_SECRET)).status, 200, 'CALLER_TOKEN still works on /mcp');
    assert.equal((await agentsWith(OWNER_SECRET)).status, 200, 'CALLER_TOKEN still works on /agents');
    const legacy = (await list()).legacy.find((u) => u.kind === 'caller_token')!;
    assert.ok(legacy.useCount >= 1 && typeof legacy.lastUsedAt === 'number', JSON.stringify(legacy));
    assert.equal(legacy.lastUsedRoute, 'POST /fetch', 'the first use flushes at once; later ones within a minute are buffered');

    const spanNames = h.otlpSpans.map((s) => s.name);
    for (const op of ['caller_key_create', 'caller_key_rename', 'caller_key_revoke']) {
      assert.ok(spanNames.includes(`edgefetch.admin.${op}`), spanNames.join(','));
    }

    // No full key in any response body (other than the one-time create response), log line or OTLP span.
    const createBodies = responses.filter((r) => r.includes('"key":"ef_'));
    assert.equal(createBodies.length, 3, 'only the three create responses carry a key');
    const elsewhere = [...responses.filter((r) => !createBodies.includes(r)), ...logged, ...h.otlpBodies].join('\n');
    for (const k of [fetchKey, mcpKey, opsKey]) {
      assert.ok(!elsewhere.includes(k.key), `key ${k.prefix} leaked`);
      assert.ok(!elsewhere.includes(k.key.split('_').slice(2).join('_')), `secret part of ${k.prefix} leaked`);
    }
  } finally {
    Object.assign(console, origConsole);
    h.coordinator.close();
  }
});

test('node processing: scrapes, extracts and maps are answered by a 2.9.4+ node through /agent/relay-reply', async () => {
  const h = await setup();
  try {
    const AGENT_TOKEN = 'agent-token-for-node-processing-0123456789';
    Object.assign(h.env, { AGENT_TOKEN });
    const relayed: Array<{ jobId: string; jobNonce: string; relay: { method: string; path: string; headers: Record<string, string>; bodyB64?: string } }> = [];
    const exampleGoSite = {
      fetchSite: async (url: string) => {
        if (new URL(url).pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        return capturedFixtureResponse('example-com-index-html');
      },
      search: async () => ({ status: 503, results: [], failedProviders: 0 }),
    };
    const runExampleGoNode = connectTestNode(exampleGoSite);
    const postReply = (m: { jobId: string; jobNonce: string }, site: string, nonce: string, body: string) =>
      h.call('/agent/relay-reply', {
        method: 'POST',
        headers: { authorization: `Bearer ${AGENT_TOKEN}`, 'x-agent-site': site, 'x-job-id': m.jobId, 'x-job-nonce': nonce, 'content-type': 'application/json' },
        body,
      });
    const replies: Promise<Response>[] = [];
    const wrongReplies: Response[] = [];
    h.coordinator.connectNode({
      siteId: 'site-node',
      version: '2.9.4',
      onServerMessage: (raw) => {
        const m = JSON.parse(raw) as { type: string; jobId: string; jobNonce: string; relay: (typeof relayed)[number]['relay'] };
        if (m.type !== 'relay') return;
        relayed.push(m);
        replies.push(
          (async () => {
            // Wrong node, then wrong nonce: both refused while the job is still open. Then the real Go node answer.
            const forgedBody = JSON.stringify({ status: 200, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":false}') });
            wrongReplies.push(await postReply(m, 'site-other', m.jobNonce, forgedBody));
            wrongReplies.push(await postReply(m, 'site-node', 'x'.repeat(32), forgedBody));
            const replyJson = await runExampleGoNode({ relay: m.relay });
            return await postReply(m, 'site-node', m.jobNonce, replyJson);
          })(),
        );
      },
    });

    const res = await h.call('/v1/scrape', {
      method: 'POST',
      headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://example.com/', formats: ['markdown'], interact: { smuggled: true } }),
    });
    assert.equal(res.status, 200);
    assert.equal(res.headers.get('x-crawler-via'), 'agent:site-node');
    // As for every scrape, the hub names the node that answered.
    const scrapeJson = (await res.json()) as { ok?: boolean; via?: string; url?: string; markdown?: string };
    assert.equal(scrapeJson.ok, true);
    assert.equal(scrapeJson.via, 'agent:site-node');
    assert.equal(scrapeJson.url, 'https://example.com/');
    assert.match(String(scrapeJson.markdown ?? ''), /documentation examples without needing permission/);

    assert.equal(relayed.length, 1);
    const env = relayed[0]!.relay;
    assert.equal(env.method, 'POST');
    assert.equal(env.path, '/v1/scrape');
    assert.ok(!('authorization' in env.headers) && !('cookie' in env.headers), 'caller credentials never reach the node');
    const sentBody = JSON.parse(atob(env.bodyB64!)) as Record<string, unknown>;
    assert.equal(sentBody.url, 'https://example.com/');
    assert.ok(!('interact' in sentBody), 'smuggled fields are stripped before forwarding');

    for (const [path, payload] of [
      ['/v1/extract', { urls: ['https://example.com/'], query: 'permission' }],
      ['/v1/map', { url: 'https://example.com/' }],
    ] as const) {
      const send = (body: Record<string, unknown>) =>
        h.call(path, {
          method: 'POST',
          headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
          body: JSON.stringify(body),
        });
      const answered = await send(payload);
      assert.equal(answered.status, 200, path);
      assert.equal(answered.headers.get('x-crawler-via'), 'agent:site-node', path);
      const answeredBody = (await answered.json()) as { ok?: boolean; results?: unknown[]; links?: unknown[] };
      assert.equal(answeredBody.ok, true, path);
      if (path === '/v1/extract') assert.ok(Array.isArray(answeredBody.results) && answeredBody.results.length >= 1, path);
      if (path === '/v1/map') assert.ok(Array.isArray(answeredBody.links), path);
      assert.equal(relayed.at(-1)!.relay.path, path);
      const before = relayed.length;
      const withCookies = await send({ ...payload, cookies: 'session=1' });
      assert.equal(withCookies.status, 400, `${path} refuses caller cookies`);
      assert.equal(relayed.length, before, `${path} with caller cookies never reaches a node`);
    }

    assert.equal((await Promise.all(replies))[0]!.status, 200);
    assert.ok(wrongReplies.length >= 2);
    for (const w of wrongReplies) assert.equal(w.status, 404, 'only the right node with the right nonce can answer');
    const unauth = await h.call('/agent/relay-reply', { method: 'POST', headers: { 'x-job-id': 'abcdefgh', 'x-job-nonce': 'abcdefgh' }, body: '{}' });
    assert.equal(unauth.status, 401, 'nodes must authenticate to reply');
  } finally {
    h.coordinator.close();
  }
});

test('node processing: a node acts for a member, and the page it sends back is stored for that member alone', async () => {
  const h = await setup();
  const dir = await mkdtemp(join(tmpdir(), 'edgefetch-node-pages-'));
  try {
    const AGENT_TOKEN = 'agent-token-for-node-processing-0123456789';
    Object.assign(h.env, { AGENT_TOKEN, ARTIFACTS: new NodeFsR2Bucket(dir) });
    const docsGoSite = {
      fetchSite: async (url: string) => {
        if (new URL(url).pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        return capturedFixtureResponse('docs-uv-index-html');
      },
      search: async () => ({ status: 503, results: [], failedProviders: 0 }),
    };
    const runDocsGoNode = connectTestNode(docsGoSite);
    const callers: unknown[] = [];
    h.coordinator.connectNode({
      siteId: 'site-node',
      version: '2.9.4',
      onServerMessage: (raw) => {
        const m = JSON.parse(raw) as { type: string; jobId: string; jobNonce: string; relay: { userId?: string } };
        if (m.type !== 'relay') return;
        callers.push(m.relay.userId);
        void runDocsGoNode({ relay: m.relay }).then((replyJson) => {
          // Strip `private` from node artifacts to prove the hub decides visibility from the authenticated caller.
          const parsedReply = JSON.parse(replyJson) as { artifacts?: Array<{ markdown: string; private?: boolean }> };
          if (Array.isArray(parsedReply.artifacts)) {
            parsedReply.artifacts = parsedReply.artifacts.map(({ markdown }) => ({ markdown }));
          }
          return h.call('/agent/relay-reply', {
            method: 'POST',
            headers: { authorization: `Bearer ${AGENT_TOKEN}`, 'x-agent-site': 'site-node', 'x-job-id': m.jobId, 'x-job-nonce': m.jobNonce, 'content-type': 'application/json' },
            body: JSON.stringify(parsedReply),
          });
        });
      },
    });
    const scrape = (headers: Record<string, string>, body: Record<string, unknown> = {}) =>
      h.call('/v1/scrape', {
        method: 'POST',
        headers: { ...headers, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://docs.astral.sh/uv/', maxChars: 50, noCache: true, ...body }),
      });
    const owner = { authorization: `Bearer ${OWNER_SECRET}` };

    const res = await scrape(h.bearer('gh_101'));
    assert.equal(res.status, 200);
    assert.equal(res.headers.get('x-crawler-via'), 'agent:site-node');
    assert.equal(res.headers.get('cache-control'), 'private, no-store');
    const { markdownArtifactId: id } = (await res.json()) as { markdownArtifactId: string };
    assert.match(id, /^md:[0-9a-f]{64}$/);
    const read = (headers: Record<string, string>) => h.call(`/v1/artifacts/${id}`, { headers });

    const own = await read(h.bearer('gh_101'));
    assert.equal(own.status, 200, 'the member reads the page a node processed');
    assert.match(await own.text(), /extremely fast Python package and project manager/i);
    assert.notEqual((await read(h.bearer('gh_202'))).status, 200, 'another member does not');

    // The owner's public page is stored once for the owner, and still not under another member's name.
    assert.equal((await scrape(owner)).headers.get('cache-control'), 'no-store');
    assert.equal((await read(owner)).status, 200);
    assert.equal((await scrape(owner, { visibility: 'private' })).headers.get('cache-control'), 'private, no-store');
    assert.deepEqual(callers, ['gh_101', 'owner', 'owner']);

    const refused = await scrape(h.bearer('gh_101'), { cookies: 'session=1' });
    assert.equal(refused.status, 400);
    assert.equal(callers.length, 3, 'a request with caller cookies never reaches a node');
  } finally {
    h.coordinator.close();
    await rm(dir, { recursive: true, force: true });
  }
});

test('node processing: MCP tools, compatibility routes and batches hand their pages to a node too', async () => {
  const h = await setup();
  try {
    const AGENT_TOKEN = 'agent-token-for-node-processing-0123456789';
    Object.assign(h.env, { AGENT_TOKEN });
    const relayed: Array<{ path: string; userId?: string; keepNothing?: boolean; robotsBypassHosts?: string[] }> = [];
    const exampleGoSite = {
      fetchSite: async (url: string) => {
        if (new URL(url).pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        return capturedFixtureResponse('example-com-index-html');
      },
      search: async () => ({ status: 503, results: [], failedProviders: 0 }),
    };
    const runExampleGoNode = connectTestNode(exampleGoSite);
    let busy = false;
    h.coordinator.connectNode({
      siteId: 'site-node',
      version: '2.9.4',
      onServerMessage: (raw) => {
        const m = JSON.parse(raw) as { type: string; jobId: string; jobNonce: string; relay: (typeof relayed)[number] };
        if (m.type !== 'relay') return;
        relayed.push({ path: m.relay.path, userId: m.relay.userId, keepNothing: m.relay.keepNothing, ...(m.relay.robotsBypassHosts ? { robotsBypassHosts: m.relay.robotsBypassHosts } : {}) });
        const headers = { authorization: `Bearer ${AGENT_TOKEN}`, 'x-agent-site': 'site-node', 'x-job-id': m.jobId, 'x-job-nonce': m.jobNonce, 'content-type': 'application/json' };
        if (busy) {
          void h.call('/agent/relay-reply', { method: 'POST', headers, body: JSON.stringify(RELAY_NODE_BUSY_503_ERROR_REPLY) });
          return;
        }
        void runExampleGoNode({ relay: m.relay }).then((replyJson) =>
          h.call('/agent/relay-reply', { method: 'POST', headers, body: replyJson }),
        );
      },
    });
    const member = { ...h.bearer('gh_101'), 'content-type': 'application/json' };
    const url = 'https://example.com/';
    const tool = (name: string, args: Record<string, unknown>) =>
      h.mcp('gh_101', { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } });
    const post = (path: string, body: Record<string, unknown>) => h.call(path, { method: 'POST', headers: member, body: JSON.stringify(body) });
    for (const [label, path, send] of [
      ['MCP scrape', '/v1/scrape', () => tool('scrape', { url })],
      ['MCP extract', '/v1/extract', () => tool('extract', { urls: [url], query: 'permission' })],
      ['MCP map', '/v1/map', () => tool('map', { url })],
      ['Firecrawl scrape', '/v1/scrape', () => post('/v2/scrape', { url })],
      ['Firecrawl map', '/v1/map', () => post('/v2/map', { url })],
      ['Tavily extract', '/v1/extract', () => post('/compat/tavily/extract', { urls: [url], query: 'permission' })],
      ['batch scrape', '/v1/scrape', () => post('/v1/batch/scrape', { urls: [url], sync: true })],
    ] as Array<[string, string, () => Promise<unknown>]>) {
      relayed.length = 0;
      await send();
      // This hub has no bucket, so the node must not name a page that nobody could read later.
      assert.deepEqual(relayed, [{ path, userId: 'gh_101', keepNothing: true }], label);
    }

    relayed.length = 0;
    const own = await post('/v1/scrape', { url: 'https://hub.example.com/admin' });
    assert.equal(own.status, 400, 'the hub refuses its own address');
    assert.deepEqual(relayed, [], 'and no node is asked to read it');

    // Only a request that asks to ignore robots.txt carries the sites whose owner allows that. The node enforces it.
    h.env.ROBOTS_BYPASS_HOSTS = 'listed-shop.com';
    await post('/v1/scrape', { url, respectRobots: false });
    await post('/v1/scrape', { url });
    assert.deepEqual(relayed.map((r) => r.robotsBypassHosts), [['listed-shop.com'], undefined]);
    relayed.length = 0;

    busy = true;
    const out = await post('/v1/scrape', { url });
    assert.equal(relayed.length, 1);
    assert.equal(out.status, 503, 'a busy node is not the answer');
    assert.equal(out.headers.get('x-crawler-via'), 'hub');
    assert.ok(!(await out.text()).includes('relay_node_busy'));
  } finally {
    h.coordinator.close();
  }
});

test('node processing: a node answers jobs, and this hub runs its web searches without handing over a key', async () => {
  const h = await setup();
  const searched: Array<{ url: string; key: string | null; q: string }> = [];
  const resendJobUrl = 'https://jobs.ashbyhq.com/resend/404cec1c-35bb-4a66-8778-a47f93521724';
  resetSearchProviderPacingForTests(); // searches without results make the hub skip a provider
  serperSearchWireProtocolHandler = async (req) => {
    const { q } = (await req.json()) as { q: string };
    searched.push({ url: req.url, key: req.headers.get('x-api-key'), q });
    return Response.json({ organic: [{ title: 'Recruiter at Resend', link: resendJobUrl, snippet: 'Resend open role.' }] });
  };
  try {
    const AGENT_TOKEN = 'agent-token-for-node-processing-0123456789';
    Object.assign(h.env, { AGENT_TOKEN });
    const raw: string[] = [];
    const replies: Array<{ status: number; body: Record<string, unknown> }> = [];
    let cachedHubSearchReply: Record<string, unknown> = { status: 200, results: [], failedProviders: 0 };
    const jobsGoSite = {
      fetchSite: async (url: string) => {
        const u = new URL(url);
        if (u.pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        if (u.hostname === 'api.ashbyhq.com') return capturedFixtureResponse('ashby-board-jobs');
        if (u.hostname === 'jobs.ashbyhq.com') return capturedFixtureResponse('ashby-job-posting-html');
        return new Response('not found', { status: 404 });
      },
      search: async () => cachedHubSearchReply,
    };
    const runJobsGoNode = connectTestNode(jobsGoSite);
    let done: Promise<unknown> = Promise.resolve();
    h.coordinator.connectNode({
      siteId: 'site-node',
      version: '2.9.4',
      onServerMessage: (text) => {
        const m = JSON.parse(text) as { type: string; jobId: string; jobNonce: string; relay?: Record<string, unknown> };
        if (m.type !== 'relay') return;
        raw.push(text);
        const headers = { authorization: `Bearer ${AGENT_TOKEN}`, 'x-agent-site': 'site-node', 'x-job-id': m.jobId, 'x-job-nonce': m.jobNonce, 'content-type': 'application/json' };
        const search = async (body: unknown, extra: Record<string, string> = {}) => {
          const res = await h.call('/agent/relay-search', { method: 'POST', headers: { ...headers, ...extra }, body: JSON.stringify(body) });
          replies.push({ status: res.status, body: (await res.json()) as Record<string, unknown> });
        };
        done = (async () => {
          await search({ query: 'resend recruiter jobs', maxResults: 5, mode: 'serper', include_raw_content: true });
          cachedHubSearchReply = replies[0]!.body;
          await search({ query: 'x' }, { 'x-job-nonce': 'not-the-nonce' });
          await search({ query: 'x' }, { 'x-agent-site': 'site-other' });
          await search({ query: 'x' }, { authorization: 'Bearer wrong' });
          await search({ query: '' });
          const replyJson = await runJobsGoNode({ relay: m.relay });
          await h.call('/agent/relay-reply', { method: 'POST', headers, body: replyJson });
          await search({ query: 'after the answer' });
        })();
      },
    });
    const out = await h.call('/v1/jobs', {
      method: 'POST',
      headers: { ...h.bearer('gh_101'), 'content-type': 'application/json' },
      body: JSON.stringify({ query: 'Recruiter', company: 'Resend' }),
    });
    await done;
    assert.equal(out.status, 200);
    const outJson = (await out.json()) as { jobs?: unknown[] };
    assert.ok(Array.isArray(outJson.jobs) && outJson.jobs.length >= 1, `expected real Ashby Resend jobs, got ${JSON.stringify(outJson)}`);
    assert.equal(raw.length, 1);
    const { relay } = JSON.parse(raw[0]!) as { relay: { path: string; search: string; userId: string } };
    assert.deepEqual([relay.path, relay.search, relay.userId], ['/v1/jobs', 'serper', 'gh_101']);
    assert.ok(!raw[0]!.includes(h.env.SERPER_API_KEY), 'the key stays on the hub');

    assert.equal(replies[0]!.status, 200, JSON.stringify(replies[0]));
    assert.equal(replies[0]!.body.status, 200);
    assert.deepEqual((replies[0]!.body.results as Array<{ url: string }>).map((r) => r.url), [resendJobUrl]);
    assert.deepEqual(
      replies.slice(1).map((r) => r.status),
      [404, 404, 401, 400, 404],
      'wrong nonce, another node, wrong token, empty query, and a request that is already answered',
    );
    assert.deepEqual(searched.map((s) => [s.key, s.q]), [[h.env.SERPER_API_KEY, 'resend recruiter jobs']], 'only the valid search is paid for');
    assert.ok(!JSON.stringify(replies).includes(h.env.SERPER_API_KEY));
  } finally {
    serperSearchWireProtocolHandler = emptySerperSearchWireProtocolReply;
    h.coordinator.close();
  }
});

test('node processing: a node reads a catalog, and this hub keeps it and compares it with the last run', async () => {
  const h = await setup();
  const dir = await mkdtemp(join(tmpdir(), 'edgefetch-node-catalog-'));
  try {
    const AGENT_TOKEN = 'agent-token-for-node-processing-0123456789';
    Object.assign(h.env, { AGENT_TOKEN });
    const relayed: Array<Record<string, unknown>> = [];
    type CatalogStep = 'snap1-stamp' | 'snap2' | 'snap1' | 'partial-503' | 'too-large-502';
    const steps: CatalogStep[] = [];
    let currentStep: CatalogStep = 'snap1-stamp';
    const catalogGoSite = {
      fetchSite: async (url: string) => {
        const u = new URL(url);
        if (u.pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        if (u.pathname === '/meta.json') {
          return capturedFixtureResponse('allbirds-meta-api');
        }
        if (u.pathname.includes('/products.json')) {
          const page = Number(u.searchParams.get('page') ?? '1');
          if (currentStep === 'partial-503') {
            return page === 1 ? capturedFixtureResponse('shopify-products-snapshot-1') : upstreamCatalogOutage503ErrorResponse();
          }
          if (page > 1) return capturedFixtureResponse('shopify-products-empty-page');
          return capturedFixtureResponse(currentStep === 'snap2' ? 'shopify-products-snapshot-2' : 'shopify-products-snapshot-1');
        }
        return capturedFixtureResponse('example-com-index-html');
      },
      search: async () => ({ status: 503, results: [], failedProviders: 0 }),
    };
    const runCatalogGoNode = connectTestNode(catalogGoSite);
    h.coordinator.connectNode({
      siteId: 'site-node',
      version: '2.9.4',
      onServerMessage: (raw) => {
        const m = JSON.parse(raw) as { type: string; jobId: string; jobNonce: string; relay: { path: string; bodyB64: string } };
        if (m.type !== 'relay') return;
        relayed.push({ path: m.relay.path, ...(JSON.parse(atob(m.relay.bodyB64)) as object) });
        const step = steps.shift()!;
        currentStep = step;
        const headers = { authorization: `Bearer ${AGENT_TOKEN}`, 'x-agent-site': 'site-node', 'x-job-id': m.jobId, 'x-job-nonce': m.jobNonce, 'content-type': 'application/json' };
        if (step === 'too-large-502') {
          void h.call('/agent/relay-reply', { method: 'POST', headers, body: JSON.stringify(RELAY_RESPONSE_TOO_LARGE_502_ERROR_REPLY) });
          return;
        }
        void runCatalogGoNode({ relay: m.relay }).then((replyJson) => {
          let bodyToSend = replyJson;
          if (step === 'snap1-stamp') {
            const parsed = JSON.parse(replyJson) as { bodyB64: string };
            const inner = JSON.parse(atob(parsed.bodyB64)) as Record<string, unknown>;
            inner.catalogId = 'cat_nodes_own_id';
            parsed.bodyB64 = btoa(JSON.stringify(inner));
            bodyToSend = JSON.stringify(parsed);
          }
          return h.call('/agent/relay-reply', { method: 'POST', headers, body: bodyToSend });
        });
      },
    });
    const origin = 'https://shop.example.com';
    const post = async (body: object, who = 'gh_101') => {
      const res = await h.call('/v1/catalog', { method: 'POST', headers: { ...h.bearer(who), 'content-type': 'application/json' }, body: JSON.stringify(body) });
      return { status: res.status, body: (await res.json()) as Record<string, any> };
    };
    const read = async (path: string, who = 'gh_101') => {
      const res = await h.call(`/v1/catalog/${path}`, { headers: h.bearer(who) });
      return { status: res.status, body: (await res.json()) as Record<string, any> };
    };

    for (const kept of ['in memory', 'in the bucket']) {
      if (kept === 'in the bucket') Object.assign(h.env, { ARTIFACTS: new NodeFsR2Bucket(dir) });
      const shop = kept === 'in memory' ? origin : `${origin}/collections/mugs`;
      steps.push('snap1-stamp', 'snap2', 'snap1', 'partial-503');
      const first = (await post({ url: shop, pauseMs: 1000, sync: true })).body;
      assert.notEqual(first.catalogId, 'cat_nodes_own_id', 'this hub names the run');
      assert.deepEqual([first.status, first.products, first.diff, first.visibility], ['complete', 5, null, 'private'], kept);
      assert.deepEqual(relayed.at(-1), { path: '/v1/catalog', url: shop, pauseMs: 1000 });
      const records = await read(`${first.catalogId}/records?limit=2`);
      assert.deepEqual([records.body.totalProducts, records.body.records.map((r: { title: string }) => r.title)], [5, ['Sudo', 'Self Reference']], kept);
      assert.equal((await read(`${first.catalogId}/records`, 'gh_202')).status, 404, 'another member cannot read it');

      assert.equal((await post({ url: shop })).body.diff.added, 16, kept);
      const shrunk = (await post({ url: shop })).body;
      assert.deepEqual([shrunk.warning, shrunk.previousProducts, shrunk.diff.removed], ['shrink', 21, 16], kept);
      assert.equal((await post({ url: shop, maxPages: 2 })).body.diff, null, 'an unfinished run is not compared');
    }

    steps.push('too-large-502');
    const failed = (await post({ url: origin })).body;
    assert.deepEqual([failed.ok, failed.status, failed.reason], [false, 'partial', 'relay_response_too_large']);
  } finally {
    h.coordinator.close();
    await rm(dir, { recursive: true, force: true });
  }
});

// Workers Free allows 10 ms CPU per request, and starting the Go engine in a fresh isolate alone costs tens of ms.
// So public routes (health, discovery, assets, preflights) must not call the engine on a warm isolate, and a route that
// needs a sign-in may call it only to check that sign-in: once to read the cookie or the token, and once more to check
// that a member may still use the hub. An MCP message takes one more call, which reads it. On a fresh isolate, the answers that the isolate keeps are asked for as well.
const EXPECTED_ENGINE_CALLS: Record<string, Record<string, number>> = {
  'cold GET /.well-known/oauth-protected-resource': { oauth_metadata: 1 },
  'cold OPTIONS /oauth/token (preflight)': { trusted_browser_origin: 1 },
  'cold GET /v1/capabilities (CALLER_TOKEN)': { caller_token: 1, hub_capabilities: 1 },
  'cold GET /agents (CALLER_TOKEN)': { caller_token: 1 },
  'cold POST /mcp tools/list (CALLER_TOKEN)': { caller_token: 1, mcp_vault_resolve_user_id: 1, mcp_open: 1 },
  'cold POST /mcp tools/list (OAuth member)': { caller_token: 1, check_user: 1, mcp_vault_resolve_user_id: 1, mcp_open: 1 },
  'cold GET /admin': { read_cookie: 1, page_dashboard: 1 },
  'cold GET /admin/api/state': { admin_operation: 1, read_cookie: 1, mcp_vault_resolve_user_id: 1, mcp_vault_validate_master_key: 1, release_check: 1 },
  'cold GET /admin/api/caller-keys': { read_cookie: 1 },
  'warm GET /v1/capabilities (CALLER_TOKEN)': { caller_token: 1 },
  'warm GET /agents (CALLER_TOKEN)': { caller_token: 1 },
  'warm POST /mcp tools/list (CALLER_TOKEN)': { caller_token: 1, mcp_open: 1 },
  'warm POST /mcp tools/list (OAuth member)': { caller_token: 1, check_user: 1, mcp_open: 1 },
  'warm GET /admin': { read_cookie: 1 },
  'warm GET /admin/api/state': { read_cookie: 1 },
  'warm GET /admin/api/caller-keys': { read_cookie: 1 },
};

test('engine calls: on a warm isolate, public routes never call the Go engine, and routes with a sign-in call it only to check the sign-in', async () => {
  const h = await setup();
  try {
    const ownerBearer = { authorization: `Bearer ${OWNER_SECRET}` };
    const routes: Array<[string, () => Promise<Response>]> = [
      ['GET /health', () => h.call('/health')],
      ['GET /.well-known/oauth-protected-resource', () => h.call('/.well-known/oauth-protected-resource')],
      ['GET /v1/capabilities (CALLER_TOKEN)', () => h.call('/v1/capabilities', { headers: ownerBearer })],
      ['GET /agents (CALLER_TOKEN)', () => h.call('/agents', { headers: ownerBearer })],
      [
        'POST /mcp tools/list (CALLER_TOKEN)',
        () =>
          h.call('/mcp', {
            method: 'POST',
            headers: { ...ownerBearer, 'content-type': 'application/json', accept: 'application/json, text/event-stream' },
            body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }),
          }),
      ],
      ['POST /mcp tools/list (OAuth member)', () => h.mcp('gh_101', { jsonrpc: '2.0', id: 1, method: 'tools/list' })],
      ['GET /admin', () => h.call('/admin', { headers: { cookie: h.owner.cookie } })],
      ['GET /admin/api/state', () => h.admin('/admin/api/state', h.owner)],
      ['GET /admin/api/caller-keys', () => h.admin('/admin/api/caller-keys', h.owner)],
      ['GET /openapi.json', () => h.call('/openapi.json')],
      // Static assets, OAuth discovery and CORS preflights never need the engine, cold or warm.
      ['GET /favicon.ico', () => h.call('/favicon.ico')],
      ['GET /favicon.png', () => h.call('/favicon.png')],
      ['GET /apple-touch-icon.png', () => h.call('/apple-touch-icon.png')],
      ['GET /.well-known/oauth-authorization-server', () => h.call('/.well-known/oauth-authorization-server')],
      ['GET /.well-known/openid-configuration', () => h.call('/.well-known/openid-configuration')],
      [
        'OPTIONS /oauth/token (preflight)',
        () =>
          h.call('/oauth/token', {
            method: 'OPTIONS',
            headers: { origin: 'https://client.example.com', 'access-control-request-method': 'POST' },
          }),
      ],
      [
        'OPTIONS /openapi.json (preflight)',
        () =>
          h.call('/openapi.json', {
            method: 'OPTIONS',
            headers: { origin: 'https://client.example.com', 'access-control-request-method': 'GET' },
          }),
      ],
      [
        'OPTIONS /v1/ingest-tab (preflight)',
        () =>
          h.call('/v1/ingest-tab', {
            method: 'OPTIONS',
            headers: { origin: 'https://client.example.com', 'access-control-request-method': 'POST' },
          }),
      ],
    ];
    // Cold: the hub's per-isolate memos (vault key, overlay, policy, manifest registry view) start empty, as in a
    // fresh isolate.
    invalidateHubSecretsCache();
    invalidateAccessPolicyCache();
    resetValidatedKeyMemoForTests();
    resetPagesCacheForTests();
    resetCapabilitiesCacheForTests();
    resetUpdateCheckCacheForTests();
    const engineCalls: Record<string, Record<string, number>> = {};
    for (const pass of ['cold', 'warm']) {
      for (const [label, send] of routes) {
        const res = await send();
        // This hub has a trace collector; its spans are prepared in Go once the response is out, and nothing else is.
        const { beforeResponse, afterResponse } = h.engineCalls;
        assert.equal(beforeResponse.has('otlp_prepare'), false, `${pass} ${label}: otlp_prepare must not run before response`);
        assert.ok((afterResponse.get('otlp_prepare') ?? 0) <= 1, `${pass} ${label}: at most 1 deferred otlp_prepare`);
        afterResponse.delete('otlp_prepare');
        const calls = new Map(beforeResponse);
        for (const [op, count] of afterResponse) calls.set(op, (calls.get(op) ?? 0) + count);
        assert.ok(res.status < 500, `${pass} ${label}: status ${res.status}`);
        if (calls.size > 0) engineCalls[`${pass} ${label}`] = Object.fromEntries(calls);
      }
    }
    assert.deepEqual(engineCalls, EXPECTED_ENGINE_CALLS, 'routes that called the engine (route -> op -> calls)');

    // A different owner session (new CSRF token) on the warm isolate must reuse the cached dashboard shell without invoking page_dashboard.
    const secondOwner = await createAdminSessionValue(OWNER_SECRET);
    assert.notEqual(secondOwner.csrf, h.owner.csrf);
    const secondAdminRes = await h.call('/admin', { headers: { cookie: `${ADMIN_COOKIE_NAME}=${secondOwner.value}` } });
    assert.equal(secondAdminRes.status, 200);
    const secondAdminHtml = await secondAdminRes.text();
    assert.ok(secondAdminHtml.includes(`value="${secondOwner.csrf}"`), 'new session CSRF must appear in hidden form input');
    assert.ok(secondAdminHtml.includes(`const CSRF = ${JSON.stringify(secondOwner.csrf)};`), 'new session CSRF must appear in inline script');
    assert.equal(h.engineCalls.beforeResponse.get('page_dashboard') ?? 0, 0, 'warm GET /admin with new CSRF must not re-invoke page_dashboard');

    // When tracing sinks and dev telemetry are off, public routes invoke zero Go engine calls before or after response.
    Object.assign(h.env, { OTEL_EXPORTER_OTLP_ENDPOINT: '', EDGEFETCH_CF_NATIVE_SPANS: 'off', DO_NOT_TRACK: '1' });
    const quietRes = await h.call('/openapi.json');
    assert.equal(quietRes.status, 200);
    assert.equal(h.engineCalls.beforeResponse.size, 0, 'no engine calls before response when tracing is off');
    assert.equal(h.engineCalls.afterResponse.size, 0, 'no engine calls after response when tracing is off');

    // Public routes must still avoid starting the Go engine when EDGEFETCH_PUBLIC_ORIGIN is configured.
    Object.assign(h.env, { EDGEFETCH_PUBLIC_ORIGIN: 'https://public.example.com\n' });
    resetPagesCacheForTests();
    for (const pubPath of ['/health', '/openapi.json', '/favicon.ico']) {
      const pubRes = await h.call(pubPath);
      assert.equal(pubRes.status, 200, `${pubPath} with EDGEFETCH_PUBLIC_ORIGIN`);
      assert.equal(h.engineCalls.beforeResponse.size, 0, `${pubPath} must make zero engine calls before response with EDGEFETCH_PUBLIC_ORIGIN`);
      assert.equal(h.engineCalls.afterResponse.size, 0, `${pubPath} must make zero engine calls after response with EDGEFETCH_PUBLIC_ORIGIN`);
    }
    const discRes = await h.call('/.well-known/oauth-authorization-server');
    assert.equal(discRes.status, 200);
    assert.equal(h.engineCalls.beforeResponse.has('public_origin'), false, 'publicUrl must not call public_origin engine op');
    assert.equal(((await discRes.json()) as { issuer?: string }).issuer, 'https://public.example.com', 'discovery issuer must reflect trimmed EDGEFETCH_PUBLIC_ORIGIN');
    const warmDiscRes = await h.call('/.well-known/oauth-authorization-server');
    assert.equal(warmDiscRes.status, 200);
    assert.equal(h.engineCalls.beforeResponse.size, 0, 'warm discovery with EDGEFETCH_PUBLIC_ORIGIN makes zero engine calls');
    assert.equal(h.engineCalls.afterResponse.size, 0, 'warm discovery with EDGEFETCH_PUBLIC_ORIGIN makes zero deferred engine calls');
  } finally {
    h.coordinator.close();
  }
});

test('the hub never requests a site itself: without a connected node every fetch route fails and no site is contacted', async () => {
  const requested: string[] = [];
  const unexpectedOutboundFetchSentinel = (async (input: RequestInfo | URL) => {
    requested.push(input instanceof Request ? input.url : String(input));
    return capturedFixtureResponse('example-com-index-html');
  }) as typeof fetch;
  const hubCoord = new LocalAgentHubCoordinator(':memory:');
  const env = {
    AGENT_HUB: hubCoord.asNamespace() as never,
    CALLER_TOKEN: OWNER_SECRET,
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    CRAWL4AI_API_URL: 'https://renderer.example.net',
    SAFE_FETCH: unexpectedOutboundFetchSentinel,
    SAFE_PUBLIC_FETCH: unexpectedOutboundFetchSentinel,
  };
  const pending: Promise<unknown>[] = [];
  const ctx = {
    waitUntil: (p: Promise<unknown>) => void pending.push(Promise.resolve(p).catch(() => undefined)),
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const url = 'https://site.example.com/page';
  const fetchBody = { requests: [{ id: '1', url, kind: 'page' }] };
  const prevFetch = globalThis.fetch;
  globalThis.fetch = unexpectedOutboundFetchSentinel;
  try {
    for (const [path, body] of [
      ['/fetch?target=auto', fetchBody],
      ['/fetch?target=agent', fetchBody],
      ['/fetch?target=container', fetchBody],
      ['/v1/scrape', { url }],
      ['/v1/scrape', { url, target: 'container', renderMode: 'always' }],
      ['/v1/extract', { urls: [url], query: 'page' }],
      ['/v1/map', { url: 'https://site.example.com/' }],
    ] as const) {
      const res = await prodWorker.fetch(
        new Request(`${ORIGIN}${path}`, {
          method: 'POST',
          headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
          body: JSON.stringify(body),
        }),
        env as never,
        ctx,
      );
      const text = await res.text();
      await Promise.all(pending.splice(0));
      assert.ok(res.status === 503 || /no_agents|No remote worker nodes/.test(text), `${path}: ${res.status} ${text.slice(0, 200)}`);
      assert.equal(text.includes('Example Domain'), false, path);
    }
  } finally {
    globalThis.fetch = prevFetch;
    hubCoord.close();
  }
  assert.deepEqual(requested, []);
});

test('multi-client MCP/OAuth parity: Worker /mcp trusts OAUTH_REDIRECT_ALLOWLIST + Grok/Gemini origins and /oauth/token accepts Basic client_id', async () => {
  const coord = new LocalAgentHubCoordinator(':memory:');
  const env = {
    AGENT_HUB: coord.asNamespace() as never,
    CALLER_TOKEN: OWNER_SECRET,
    OAUTH_REDIRECT_ALLOWLIST: 'custom-mcp.partner.example',
  };
  try {
    for (const origin of ['https://custom-mcp.partner.example', 'https://grok.com', 'https://x.ai', 'https://gemini.google.com', 'https://aistudio.google.com']) {
      const pre = await prodWorker.fetch(
        new Request(`${ORIGIN}/mcp`, {
          method: 'OPTIONS',
          headers: { origin },
        }),
        env as never,
      );
      assert.equal(pre.status, 204, `OPTIONS /mcp for ${origin}`);
      assert.equal(pre.headers.get('access-control-allow-origin'), origin);
    }

    const evil = await prodWorker.fetch(
      new Request(`${ORIGIN}/mcp`, {
        method: 'OPTIONS',
        headers: { origin: 'https://evil.example.com' },
      }),
      env as never,
    );
    assert.equal(evil.status, 403);

    // Register a loopback client, authorize with OIDC scopes (openid profile email), and exchange code via HTTP Basic client_id.
    const regRes = await prodWorker.fetch(
      new Request(`${ORIGIN}/oauth/register`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ client_name: 'MultiClient', redirect_uris: ['http://127.0.0.1/cb'] }),
      }),
      env as never,
    );
    assert.equal(regRes.status, 201);
    const { client_id: clientId } = (await regRes.json()) as { client_id: string };
    const verifier = 'multi-client-verifier-0123456789abcdefghijklmnopqrstuvwxyz';
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier)));
    const challenge = Buffer.from(digest).toString('base64url');
    const redirectUri = 'http://127.0.0.1:42424/cb';
    const authUrl = `${ORIGIN}/oauth/authorize?${new URLSearchParams({
      response_type: 'code',
      client_id: clientId,
      redirect_uri: redirectUri,
      code_challenge: challenge,
      code_challenge_method: 'S256',
      scope: 'openid profile email offline_access crawl:read',
      state: 'st_mc',
      resource: `${ORIGIN}/mcp`,
    }).toString()}`;
    const getAuth = await prodWorker.fetch(new Request(authUrl), env as never);
    assert.equal(getAuth.status, 200, 'GET /oauth/authorize with OIDC scopes must render consent');
    const html = await getAuth.text();
    const cookie = (getAuth.headers.get('set-cookie') ?? '').split(';')[0] ?? '';
    const sealed = html.match(/name="sealed"\s+value="([^"]+)"/)?.[1] ?? '';
    const csrf = html.match(/name="csrf"\s+value="([^"]+)"/)?.[1] ?? '';
    const postAuth = await prodWorker.fetch(
      new Request(`${ORIGIN}/oauth/authorize`, {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded', origin: ORIGIN, cookie },
        body: new URLSearchParams({ sealed, csrf, owner_token: OWNER_SECRET, decision: 'approve' }).toString(),
      }),
      env as never,
    );
    assert.equal(postAuth.status, 302);
    const code = new URL(postAuth.headers.get('location')!).searchParams.get('code') ?? '';
    assert.ok(code.startsWith('efc_'));

    const basicHeader = `Basic ${Buffer.from(`${encodeURIComponent(clientId)}:`).toString('base64')}`;
    const tokRes = await prodWorker.fetch(
      new Request(`${ORIGIN}/oauth/token`, {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded', authorization: basicHeader },
        body: new URLSearchParams({
          grant_type: 'authorization_code',
          code,
          code_verifier: verifier,
          redirect_uri: redirectUri,
          resource: `${ORIGIN}/mcp`,
        }).toString(),
      }),
      env as never,
    );
    assert.equal(tokRes.status, 200, `POST /oauth/token with HTTP Basic client_id failed: ${await tokRes.clone().text()}`);
    const tokBody = (await tokRes.json()) as { access_token?: string; scope?: string };
    assert.ok(tokBody.access_token?.startsWith('efa_'));
    assert.equal(tokBody.scope, 'crawl:read');
  } finally {
    coord.close();
  }
});
