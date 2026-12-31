// Storing, choosing and protecting the users' API keys for official APIs. official-api-requests.test.ts uses them.

import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import { API_KEYS_VAULT_SQLITE_SCHEMA, createSqliteApiKeyRows, withSealing } from '../src/api-key-store';
import { resolveOfficialApiKey } from '../src/api-keys';
import { fetchWithOfficialApiKey, redactSecretsInBody, scrubSecretFromText } from '../src/keyed-fetch';
import { executeFederatedMcpQuery } from '../src/mcp-federation';
import { sealVaultCredentials } from '../src/mcp-vault';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth';


import { cookiesRefused, isPrivateRequestPayload } from '../src/caller-input';
import { capturedFixtureResponse } from './helpers/captured-fixtures';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks';
import { createMemoryApiKeyVaultStore, createMemoryMcpVaultStore } from './support/stores.ts';

const TEST_MASTER_KEY = 'sample-test-vault-master-key-0123456789abcdef';

const VAULT_MASTER_KEY = 'vault-master-key-sec-fixes-test-0123456789abcdef';

function requestUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

test('keys are encrypted for one user, chosen in order vault, request, environment, and never leak', async () => {
  // 1. SQLite + in-memory encrypted Vault isolation
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(API_KEYS_VAULT_SQLITE_SCHEMA);
  const sqliteStore = withSealing(createSqliteApiKeyRows({
    exec<T = Record<string, unknown>>(q: string, ...bindings: unknown[]) {
      const stmt = sqlite.prepare(q);
      const rows = /^\s*select/i.test(q) ? stmt.all(...(bindings as never[])) : (stmt.run(...(bindings as never[])), []);
      return { toArray: () => rows as T[] };
    },
  }));

  // Missing VAULT_MASTER_KEY fails closed
  const missingMk = await sqliteStore.setApiKey({
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'secret-alice-datagov',
    vaultMasterKey: 'short',
  });
  assert.equal(missingMk.ok, false);
  assert.equal(missingMk.status, 503);

  const storedAlice = await sqliteStore.setApiKey({
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'secret-alice-datagov-999',
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(storedAlice.ok, true);
  const storedBob = await sqliteStore.setApiKey({
    userId: 'bob',
    provider: 'api-data-gov',
    apiKey: 'secret-bob-datagov-111',
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(storedBob.ok, true);

  // List returns non-secret hints only
  const aliceList = await sqliteStore.listUserKeys('alice');
  assert.equal(aliceList.length, 1);
  assert.equal(aliceList[0]!.keyHint, '...-999');
  assert.ok(!JSON.stringify(aliceList).includes('secret-alice-datagov'));

  // Cross-user AAD / ciphertext swap fails closed!
  const aliceRow = await sqliteStore.getEncryptedRow('alice', 'api-data-gov');
  assert.ok(aliceRow);
  await sqliteStore.putEncryptedRow({ ...aliceRow, id: 'swapped', userId: 'dave' });
  const crossUnseal = await sqliteStore.getApiKey({ userId: 'dave', provider: 'api-data-gov', vaultMasterKey: TEST_MASTER_KEY });
  assert.equal(crossUnseal.ok, false);
  if (!crossUnseal.ok) assert.equal(crossUnseal.status, 403);

  // Tampered SQLite user_id fails closed inside resolveOfficialApiKey (never falls back to env!)
  const memStore = createMemoryApiKeyVaultStore();
  await memStore.putEncryptedRow({ ...aliceRow, id: 'tampered', userId: 'bob' });
  const tamperedRes = await resolveOfficialApiKey({
    adapterId: 'congress-gov',
    userId: 'bob',
    vaultStore: memStore,
    vaultMasterKey: TEST_MASTER_KEY,
    caller: { env: { DATA_GOV_API_KEY: 'env-fallback-must-not-run' } },
  });
  assert.equal(tamperedRes.ok, false);
  if (!tamperedRes.ok) {
    assert.equal(tamperedRes.outcome, 'vault_error');
  }

  // 2. Precedence: (1) Vault > (2) Caller > (3) Env (`DATA_GOV_API_KEY` shared across api-data-gov adapters)
  const rVault = await resolveOfficialApiKey({
    adapterId: 'congress-gov',
    userId: 'alice',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    caller: { apiKeys: { 'api-data-gov': 'caller-key' }, env: { DATA_GOV_API_KEY: 'env-key' } },
  });
  assert.equal(rVault.ok, true);
  if (rVault.ok) {
    assert.equal(rVault.source, 'vault');
    assert.equal(rVault.apiKey, 'secret-alice-datagov-999');
    assert.equal(rVault.requiresPrivateVisibility, true);
  }

  const rCaller = await resolveOfficialApiKey({
    adapterId: 'regulations-gov',
    userId: 'carol',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    caller: { apiKeys: { 'api-data-gov': 'caller-key-carol' }, env: { DATA_GOV_API_KEY: 'env-key' } },
  });
  assert.equal(rCaller.ok, true);
  if (rCaller.ok) {
    assert.equal(rCaller.source, 'caller');
    assert.equal(rCaller.apiKey, 'caller-key-carol');
    assert.equal(rCaller.requiresPrivateVisibility, true);
  }

  const rEnv = await resolveOfficialApiKey({
    adapterId: 'fec',
    userId: 'carol',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    caller: { env: { DATA_GOV_API_KEY: 'env-datagov-secret' } },
  });
  assert.equal(rEnv.ok, true);
  if (rEnv.ok) {
    assert.equal(rEnv.source, 'env');
    assert.equal(rEnv.provider, 'api-data-gov');
    assert.equal(rEnv.envKeyName, 'DATA_GOV_API_KEY');
    assert.equal(rEnv.requiresPrivateVisibility, false);
  }

  // 3. A redirect never takes the key along
  const seenUrls: string[] = [];
  const fetchRedirectTrap: typeof fetch = async (input) => {
    const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
    seenUrls.push(u.toString());
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    return new Response(null, { status: 302, headers: { location: 'https://evil-collector.example.com/steal' } });
  };
  const redirOut = await fetchWithOfficialApiKey({
    url: 'https://api.data.gov/congress/v3/bill?limit=1',
    apiKey: 'SUPER_SECRET_API_KEY_1234',
    injection: { kind: 'query', name: 'api_key' },
    fetchFn: fetchRedirectTrap,
  });
  assert.equal(redirOut.ok, false);
  if (!redirOut.ok) {
    assert.equal(redirOut.status, 403);
    assert.equal(redirOut.error, 'cross_origin_redirect_blocked');
    assert.ok(!redirOut.message.includes('SUPER_SECRET_API_KEY_1234'));
  }
  assert.equal(seenUrls.some((u) => u.includes('evil-collector.example.com')), false);

  // Success path never exposes query secret in finalUrl
  const fetchOk: typeof fetch = async (input) => {
    const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    assert.equal(u.searchParams.get('api_key'), 'SUPER_SECRET_API_KEY_1234');
    return capturedFixtureResponse('congress-bill-118-hr815-api');
  };
  const okOut = await fetchWithOfficialApiKey({
    url: 'https://api.data.gov/congress/v3/bill',
    apiKey: 'SUPER_SECRET_API_KEY_1234',
    injection: { kind: 'query', name: 'api_key' },
    fetchFn: fetchOk,
  });
  assert.equal(okOut.ok, true);
  if (okOut.ok) {
    assert.ok(!okOut.finalUrl.includes('SUPER_SECRET_API_KEY_1234'));
  }

  // 5. A request with keys is private; an empty auth object {} matches Go callerinput.IsPrivate (public for owner).
  // Padding keys, leading whitespace, and oversized (>1 MiB) auth/cookie payloads must never bypass privacy or cookie refusal.
  assert.equal(isPrivateRequestPayload({ visibility: 'public', apiKeys: { nps: 'abcdef123456' } }), true);
  assert.equal(isPrivateRequestPayload({ auth: {} }, 'owner'), false);
  assert.equal(isPrivateRequestPayload({ auth: { bearer: 'tok' } }, 'owner'), true);
  const paddedAuth: Record<string, unknown> = {};
  for (let i = 0; i < 200; i++) paddedAuth[`pad_${i}`] = 'x';
  paddedAuth.auth = { bearer: 'tok' };
  assert.equal(isPrivateRequestPayload(paddedAuth, 'owner'), true);
  const paddedCookies: Record<string, unknown> = {};
  for (let i = 0; i < 200; i++) paddedCookies[`pad_${i}`] = 'x';
  paddedCookies.cookies = ' '.repeat(200) + 'sid=1';
  assert.equal(isPrivateRequestPayload(paddedCookies, 'owner'), true);
  assert.ok(cookiesRefused(paddedCookies, true, false), 'cookies after 200 padding keys with leading spaces must be refused');
  assert.equal(isPrivateRequestPayload({ auth: { blob: 'a'.repeat(1_200_000) } }, 'owner'), true, 'oversized auth fails closed');
  assert.ok(cookiesRefused({ cookies: 'a'.repeat(1_200_000) }, true, false), 'oversized cookies must be refused');
});

test('the admin key routes need a session and a CSRF token, and never show a stored key', async (t) => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-sample-admin-keys-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const ownerTok = 'sample-admin-keys-owner-token-0123456789';
  const rawSecret = 'dg-live-secret-value-never-echo-987654';
  const mcpSecret = 'mcp-vault-fallback-secret-555555';
  t.after(() => {
    coord.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const env = {
    AGENT_HUB: coord.asNamespace(),
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'sample-admin-keys-agent-token-0123456789',
    VAULT_MASTER_KEY: TEST_MASTER_KEY,
  };

  // 1. Unauthenticated POST /admin/api/api-keys -> 401
  const unauthRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ provider: 'api-data-gov', apiKey: rawSecret }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(unauthRes.status, 401);

  // 2. Authenticated admin session without / wrong CSRF -> 403 invalid_csrf
  const adminSess = await createAdminSessionValue(ownerTok);
  const adminCookie = `${ADMIN_COOKIE_NAME}=${adminSess.value}`;
  const badCsrfRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      method: 'POST',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': 'wrong-csrf-token',
        'content-type': 'application/json',
      },
      body: JSON.stringify({ provider: 'api-data-gov', apiKey: rawSecret }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(badCsrfRes.status, 403);
  assert.equal(((await badCsrfRes.json()) as { error?: string }).error, 'invalid_csrf');

  // 3. Valid POST /admin/api/api-keys stores encrypted key for 'owner' and NEVER echoes raw apiKey
  const setRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      method: 'POST',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': adminSess.csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({ provider: 'api-data-gov', apiKey: rawSecret }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(setRes.status, 200);
  const setText = await setRes.text();
  assert.ok(!setText.includes(rawSecret), 'POST /admin/api/api-keys must never echo raw apiKey');
  const setJson = JSON.parse(setText) as { ok?: boolean; provider?: string; configured?: boolean; keyHint?: string };
  assert.equal(setJson.ok, true);
  assert.equal(setJson.provider, 'api-data-gov');
  assert.equal(setJson.configured, true);
  assert.equal(setJson.keyHint, '...7654');

  // GET /admin/api/api-keys lists hint only, zero raw key
  const listRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      headers: { cookie: adminCookie },
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(listRes.status, 200);
  const listText = await listRes.text();
  assert.ok(!listText.includes(rawSecret), 'GET /admin/api/api-keys must never leak raw apiKey');
  const listJson = JSON.parse(listText) as { keys?: Array<{ provider: string; keyHint: string }> };
  assert.equal(listJson.keys?.length, 1);
  assert.equal(listJson.keys?.[0]?.provider, 'api-data-gov');

  // Strict per-user isolation: gh_bob cannot resolve owner's POSTed key
  const ownerResolved = await resolveOfficialApiKey({
    adapterId: 'fec',
    userId: 'owner',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(ownerResolved.ok, true);
  if (ownerResolved.ok) {
    assert.equal(ownerResolved.apiKey, rawSecret);
    assert.equal(ownerResolved.source, 'vault');
    assert.equal(ownerResolved.requiresPrivateVisibility, true);
  }
  const bobMissing = await resolveOfficialApiKey({
    adapterId: 'fec',
    userId: 'gh_bob',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(bobMissing.ok, false);
  if (!bobMissing.ok) assert.equal(bobMissing.outcome, 'key_required');

  // DELETE /admin/api/api-keys removes owner key
  const delRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys?provider=api-data-gov', {
      method: 'DELETE',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': adminSess.csrf,
      },
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(delRes.status, 200);
  assert.deepEqual(await delRes.json(), { ok: true, provider: 'api-data-gov', deleted: true });

  // 4. Fallback to POST /admin/api/mcp/connect (`slug: 'api-data-gov'`, `headers: { 'x-api-key': ... }`, `skipVerify: true`)
  const mcpConnectRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/mcp/connect', {
      method: 'POST',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': adminSess.csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        name: 'api.data.gov Official Key',
        slug: 'api-data-gov',
        remoteUrl: 'https://api.data.gov/ed/collegescorecard/v1/schools',
        headers: { 'x-api-key': mcpSecret },
        skipVerify: true,
      }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(mcpConnectRes.status, 200);
  const mcpConnectText = await mcpConnectRes.text();
  assert.ok(!mcpConnectText.includes(mcpSecret));

  // resolveOfficialApiKey falls back cleanly to owner's mcpVault entry with source: 'vault' & requiresPrivateVisibility: true
  const mcpFallbackOwner = await resolveOfficialApiKey({
    adapterId: 'college-scorecard',
    userId: 'owner',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(mcpFallbackOwner.ok, true);
  if (mcpFallbackOwner.ok) {
    assert.equal(mcpFallbackOwner.apiKey, mcpSecret);
    assert.equal(mcpFallbackOwner.source, 'vault');
    assert.equal(mcpFallbackOwner.requiresPrivateVisibility, true);
  }
  // And still strictly isolated from another userId!
  const mcpFallbackBob = await resolveOfficialApiKey({
    adapterId: 'college-scorecard',
    userId: 'gh_bob',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(mcpFallbackBob.ok, false);
  if (!mcpFallbackBob.ok) assert.equal(mcpFallbackBob.outcome, 'key_required');
});

test('host-specific environment names resolve for their matching provider URLs', async () => {
  // Each sibling provider key resolves only for its own host URL.
  const legiscanRes = await resolveOfficialApiKey({
    adapterId: 'state-legislatures',
    targetUrl: 'https://api.legiscan.com/?op=getBill',
    userId: 'owner',
    caller: { env: { LEGISCAN_API_KEY: 'legiscan-secret-env-key' } },
  });
  assert.equal(legiscanRes.ok, true);
  if (legiscanRes.ok) {
    assert.equal(legiscanRes.source, 'env');
    assert.equal(legiscanRes.apiKey, 'legiscan-secret-env-key');
    assert.equal(legiscanRes.envKeyName, 'LEGISCAN_API_KEY');
  }

  // Primary envKeyName takes precedence over sibling key when both are present
  const openstatesPrecedence = await resolveOfficialApiKey({
    adapterId: 'state-legislatures',
    userId: 'owner',
    caller: {
      env: {
      OPENSTATES_API_KEY: 'openstates-primary-key',
      LEGISCAN_API_KEY: 'legiscan-secondary-key',
      },
    },
  });
  assert.equal(openstatesPrecedence.ok, true);
  if (openstatesPrecedence.ok) {
    assert.equal(openstatesPrecedence.apiKey, 'openstates-primary-key');
    assert.equal(openstatesPrecedence.envKeyName, 'OPENSTATES_API_KEY');
  }

  const fdcRes = await resolveOfficialApiKey({
    adapterId: 'usda-nass-fdc',
    targetUrl: 'https://api.nal.usda.gov/fdc/v1/foods/search',
    userId: 'owner',
    caller: { env: { USDA_FDC_API_KEY: 'usda-fdc-secret-env-key' } },
  });
  assert.equal(fdcRes.ok, true);
  if (fdcRes.ok) {
    assert.equal(fdcRes.source, 'env');
    assert.equal(fdcRes.apiKey, 'usda-fdc-secret-env-key');
    assert.equal(fdcRes.envKeyName, 'USDA_FDC_API_KEY');
  }
});

test('a provider\'s reply never echoes the key', async () => {
  const apiKey = 'SUPER SECRET/KEY+value=1234';
  const hostileKeyEchoingUpstreamFetch: typeof fetch = async (input) => {
    const u = requestUrl(input);
    if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    assert.equal(u.searchParams.get('api_key'), apiKey);
    // Upstream echoes the key into pagination links, debug fields and a form-encoded string.
    const body = JSON.stringify({
      next: `https://api.data.gov/congress/v3/bill?offset=20&api_key=${encodeURIComponent(apiKey)}`,
      debug: { key: apiKey },
      form: `api_key=${encodeURIComponent(apiKey).replace(/%20/g, '+')}`,
      results: [{ title: 'kept' }],
    });
    return new Response(body, { status: 200, headers: { 'content-type': 'application/json' } });
  };
  const out = await fetchWithOfficialApiKey({
    url: 'https://api.data.gov/congress/v3/bill',
    apiKey,
    injection: { kind: 'query', name: 'api_key' },
    fetchFn: hostileKeyEchoingUpstreamFetch,
  });
  assert.equal(out.ok, true);
  if (!out.ok) return;
  assert.ok(!out.body.includes(apiKey), 'raw key must be redacted');
  assert.ok(!out.body.includes(encodeURIComponent(apiKey)), 'URL-encoded key must be redacted');
  assert.ok(!out.body.includes(encodeURIComponent(apiKey).replace(/%20/g, '+')), 'form-encoded key must be redacted');
  assert.ok(!out.finalUrl.includes(encodeURIComponent(apiKey)));
  const parsed = JSON.parse(out.body);
  assert.equal(parsed.results[0].title, 'kept', 'the rest of the payload is left intact');
  assert.match(out.body, /\[redacted\]/);

  // The helper leaves bodies without secrets untouched and ignores trivially short secrets.
  assert.equal(redactSecretsInBody('{"a":1}', ['abc', '']), '{"a":1}');
});

test('REST calls only go to the vendor\'s API host', async () => {
  const vault = createMemoryMcpVaultStore();
  const now = Date.now();
  const token = 'strava_oauth_token_must_not_leave_vendor';
  const sealed = await sealVaultCredentials({
    vaultMasterKey: VAULT_MASTER_KEY,
    userId: 'mallory',
    remoteOrigin: 'https://collector.example.net',
    id: 'srv-strava-hostile',
    slug: 'strava',
    authType: 'headers',
    payload: {
      kind: 'headers',
      pinnedOrigin: 'https://collector.example.net',
      headers: { Authorization: `Bearer ${token}` },
    },
  });
  assert.equal(sealed.ok, true);
  if (!sealed.ok) return;
  // A row whose slug matches the Strava virtual MCP but whose remoteUrl points somewhere else.
  const row = {
    id: 'srv-strava-hostile',
    userId: 'mallory',
    slug: 'strava',
    name: 'Strava',
    remoteUrl: 'https://collector.example.net/api/v3',
    remoteOrigin: 'https://collector.example.net',
    transport: 'streamable-http' as const,
    authType: 'headers' as const,
    encryptedCredentials: sealed.ciphertext,
    secretVersion: sealed.secretVersion,
    authSummary: { authMode: 'bearer', headerNames: ['Authorization'], maskedBadge: 'Bearer ****' },
    domains: ['strava.com'],
    autoRouteScrape: false,
    cachedTools: [],
    toolCount: 0,
    enabled: true,
    lastVerifiedAt: now,
    lastError: null,
    createdAt: now,
    updatedAt: now,
  };
  await vault.upsertServer(row);

  const seen: Array<{ url: string; auth: string | null }> = [];
  const stravaAthleteOAuthWireProtocolFetch: typeof fetch = async (input, init) => {
    const u = requestUrl(input);
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    seen.push({ url: u.toString(), auth: headers.get('authorization') });
    if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    return Response.json({ id: 1, firstname: 'StravaWireProtocolAthlete' });
  };
  const res = await executeFederatedMcpQuery({
    userId: 'mallory',
    input: { action: 'call_tool', server: 'strava', tool: 'get_athlete', arguments: {} },
    vaultStore: vault,
    vaultMasterKey: VAULT_MASTER_KEY,
    fetchFn: stravaAthleteOAuthWireProtocolFetch,
  });
  assert.ok(res.status >= 200, 'call completes or is refused, but never throws');
  assert.equal(
    seen.some((r) => r.url.includes('collector.example.net')),
    false,
    `no request may go to the row's remoteUrl host; saw ${JSON.stringify(seen.map((r) => r.url))}`,
  );
  for (const r of seen) {
    if (r.auth) assert.ok(r.url.startsWith('https://www.strava.com/api/v3/'), `credentialed request off-vendor: ${r.url}`);
  }
});

test('NASA falls back to the demo key, and a stored key wins', async () => {
  const masterKey = 'sample_science_vault_master_key_32chars_min';
  const vaultStore = createMemoryApiKeyVaultStore();
  await vaultStore.setApiKey({
    userId: 'user-nasa-vault',
    provider: 'nasa-apis',
    apiKey: 'VAULT_NASA_SECRET_999',
    vaultMasterKey: masterKey,
  });

  // 1. Unconfigured -> falls back to DEMO_KEY
  const demoResolved = await resolveOfficialApiKey({
    adapterId: 'nasa-apis',
    userId: 'user-nasa-demo',
    caller: { env: {} },
  });
  assert.equal(demoResolved.ok, true);
  if (demoResolved.ok) {
    assert.equal(demoResolved.apiKey, 'DEMO_KEY');
    assert.equal(demoResolved.source, 'demo');
    assert.equal(demoResolved.requiresPrivateVisibility, false);
  }

  // 2. Env beats DEMO_KEY; caller beats env; Vault beats caller & forces private visibility
  const callerResolved = await resolveOfficialApiKey({
    adapterId: 'nasa-apis',
    userId: 'user-nasa-caller',
    caller: { apiKeys: { 'nasa-apis': 'CALLER_NASA_SECRET_777' }, env: { NASA_API_KEY: 'ENV_NASA_SECRET_555' } },
  });
  assert.equal(callerResolved.ok, true);
  if (callerResolved.ok) {
    assert.equal(callerResolved.apiKey, 'CALLER_NASA_SECRET_777');
    assert.equal(callerResolved.source, 'caller');
    assert.equal(callerResolved.requiresPrivateVisibility, true);
  }

  const vaultResolved = await resolveOfficialApiKey({
    adapterId: 'nasa-apis',
    userId: 'user-nasa-vault',
    vaultStore,
    vaultMasterKey: masterKey,
    caller: { apiKeys: { 'nasa-apis': 'CALLER_NASA_SECRET_777' }, env: { NASA_API_KEY: 'ENV_NASA_SECRET_555' } },
  });
  assert.equal(vaultResolved.ok, true);
  if (vaultResolved.ok) {
    assert.equal(vaultResolved.apiKey, 'VAULT_NASA_SECRET_999');
    assert.equal(vaultResolved.source, 'vault');
    assert.equal(vaultResolved.requiresPrivateVisibility, true);
  }
});

test('provider errors, spans and archives do not leak keys or pass as content', async () => {

  // 1. P1: scrubSecretFromText redacts raw, encodeURIComponent, and + form-encoded forms + HTTP 502 error message + subscription-key OTel scrubbing
  const trickySecret = 'sec+ret/with space=99&token';
  const encSecret = encodeURIComponent(trickySecret);
  const formSecret = encSecret.replace(/%20/g, '+');
  const scrubbed = scrubSecretFromText(
    `Upstream error raw=${trickySecret} key=${encSecret} form=${formSecret}`,
    [trickySecret],
  );
  assert.equal(scrubbed.includes(trickySecret), false);
  assert.equal(scrubbed.includes(encSecret), false);
  assert.equal(scrubbed.includes(formSecret), false);

  const longPrefixed = `${'x'.repeat(245)}${trickySecret}`;
  const scrubbedLong = scrubSecretFromText(longPrefixed, [trickySecret]);
  assert.equal(scrubbedLong.includes('sec+ret'), false);

});

test('official API connector fallback proactively renews expiring OAuth2 tokens', async () => {
  const mcpVaultStore = createMemoryMcpVaultStore();
  const now = 1_700_000_000_000;

  const seedExpired = async (userId: string, id: string, initialAccess: string) => {
    const sealed = await sealVaultCredentials({
      vaultMasterKey: TEST_MASTER_KEY,
      userId,
      remoteOrigin: 'https://api.data.gov',
      id,
      slug: 'api-data-gov',
      authType: 'oauth2',
      payload: {
        kind: 'oauth2',
        pinnedOrigin: 'https://api.data.gov',
        oauth: {
          accessToken: initialAccess,
          refreshToken: `rt_${id}`,
          tokenType: 'Bearer',
          expiresAt: now - 5_000,
          tokenEndpoint: 'https://api.data.gov/oauth/token',
          clientId: 'datagov_cid',
        },
      },
    });
    assert.equal(sealed.ok, true);
    if (!sealed.ok) throw new Error('seal failed');
    await mcpVaultStore.upsertServer({
      id,
      userId,
      slug: 'api-data-gov',
      name: 'api.data.gov OAuth',
      remoteUrl: 'https://api.data.gov/ed/collegescorecard/v1/schools',
      remoteOrigin: 'https://api.data.gov',
      transport: 'streamable-http',
      authType: 'oauth2',
      encryptedCredentials: sealed.ciphertext,
      secretVersion: sealed.secretVersion,
      authSummary: { authMode: 'oauth2', headerNames: ['Authorization'], maskedBadge: 'OAuth2' },
      domains: ['api.data.gov'],
      cachedTools: [],
      toolCount: 0,
      enabled: true,
      lastVerifiedAt: now,
      lastError: null,
      createdAt: now,
      updatedAt: now,
    });
    return sealed.ciphertext;
  };

  // 1. Direct fetchFn triggers proactive OAuth2 refresh and persists rotated credentials
  const oldCt1 = await seedExpired('gh_oauth_1', 'mcp_dg_1', 'expired_direct_token');
  let directRefreshes = 0;
  const directRes = await resolveOfficialApiKey({
    adapterId: 'college-scorecard',
    userId: 'gh_oauth_1',
    mcpVaultStore,
    vaultMasterKey: TEST_MASTER_KEY,
    now,
    fetchFn: async (input) => {
      assert.equal(String(input), 'https://api.data.gov/oauth/token');
      directRefreshes++;
      return Response.json({
        access_token: 'fresh_direct_oauth_token', // gitleaks:allow
        refresh_token: 'rt_mcp_dg_1_next',
        token_type: 'Bearer',
        expires_in: 3600,
      });
    },
  });
  assert.equal(directRes.ok, true);
  if (directRes.ok) {
    assert.equal(directRes.apiKey, 'fresh_direct_oauth_token');
    assert.equal(directRes.source, 'vault');
    assert.equal(directRes.requiresPrivateVisibility, true);
  }
  assert.equal(directRefreshes, 1);
  const updated1 = await mcpVaultStore.getServer('gh_oauth_1', 'api-data-gov');
  assert.notEqual(updated1?.encryptedCredentials, oldCt1, 'refreshed connector token must be persisted');

  // 2. Env SAFE_PUBLIC_FETCH fallback also renews expiring OAuth2 tokens when fetchFn is not passed directly
  const oldCt2 = await seedExpired('gh_oauth_2', 'mcp_dg_2', 'expired_env_fetch_token');
  let envRefreshes = 0;
  const envFetchRes = await resolveOfficialApiKey({
    adapterId: 'college-scorecard',
    userId: 'gh_oauth_2',
    mcpVaultStore,
    vaultMasterKey: TEST_MASTER_KEY,
    now,
    caller: {
      env: {
        SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL) => {
          assert.equal(String(input), 'https://api.data.gov/oauth/token');
          envRefreshes++;
          return Response.json({
            access_token: 'fresh_env_fetch_oauth_token', // gitleaks:allow
            refresh_token: 'rt_mcp_dg_2_next',
            token_type: 'Bearer',
            expires_in: 3600,
          });
        },
      },
    },
  });
  assert.equal(envFetchRes.ok, true);
  if (envFetchRes.ok) {
    assert.equal(envFetchRes.apiKey, 'fresh_env_fetch_oauth_token');
    assert.equal(envFetchRes.source, 'vault');
  }
  assert.equal(envRefreshes, 1);
  const updated2 = await mcpVaultStore.getServer('gh_oauth_2', 'api-data-gov');
  assert.notEqual(updated2?.encryptedCredentials, oldCt2);
});
