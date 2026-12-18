// Storing, choosing and protecting the users' API keys for official APIs. keyed-adapters.test.ts checks every adapter.

import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import {
  API_KEYS_VAULT_SQLITE_SCHEMA,
  buildKeyRequiredResponse,
  createSqliteApiKeyVaultStore,
  extractSensitiveHeaderSecrets,
  fetchWithOfficialApiKey,
  redactSecretsInBody,
  resolveOfficialApiKey,
  scrubSecretFromText,
  sealUserApiKey,
  unsealUserApiKey,
} from '../src/api-keys';
import { executeFederatedMcpQuery } from '../src/mcp-federation';
import { sealVaultCredentials } from '../src/mcp-vault';
import { isVirtualMcpRestMode } from '../src/mcp-virtual';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth';
import { RequestTracer, sanitizeErrorMessageForSpan, sanitizeSpanAttributes, sanitizeUrlForSpan } from '../src/otel';
import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { normalizeVisibility } from '../src/storage';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import hubWorker from './helpers/worker-with-node';
import { postExtractHtml } from './post-fetch-wasm';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks';
import { createInMemoryApiKeyVaultStore, resolveOfficialApiOrFallback } from './support/api-keys';
import { createMemoryMcpVaultStore } from './support/mcp-vault';

const TEST_MASTER_KEY = 'wave2a-test-vault-master-key-0123456789abcdef';

const VAULT_MASTER_KEY = 'vault-master-key-sec-fixes-test-0123456789abcdef';

function requestUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

function createMemoryR2Bucket() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        body: new ReadableStream({
          start(c) {
            c.enqueue(new TextEncoder().encode(hit.body));
            c.close();
          },
        }),
        text: async () => hit.body,
        json: async () => JSON.parse(hit.body),
      };
    },
    async put(key: string, value: string | ArrayBuffer | ArrayBufferView, opts?: { customMetadata?: Record<string, string> }) {
      const body =
        typeof value === 'string'
          ? value
          : new TextDecoder().decode(value instanceof ArrayBuffer ? value : value.buffer);
      objects.set(key, { body, customMetadata: opts?.customMetadata });
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket & { objects: Map<string, { body: string; customMetadata?: Record<string, string> }> };
}

function reqUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

test('keys are encrypted for one user, chosen in order vault, request, environment, and never leak', async () => {
  // 1. SQLite + in-memory encrypted Vault isolation
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(API_KEYS_VAULT_SQLITE_SCHEMA);
  const sqliteStore = createSqliteApiKeyVaultStore({
    exec<T = Record<string, unknown>>(q: string, ...bindings: unknown[]) {
      const stmt = sqlite.prepare(q);
      const rows = /^\s*select/i.test(q) ? stmt.all(...(bindings as never[])) : (stmt.run(...(bindings as never[])), []);
      return { toArray: () => rows as T[] };
    },
  });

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
  const crossUnseal = await unsealUserApiKey({
    vaultMasterKey: TEST_MASTER_KEY,
    userId: 'bob',
    provider: 'api-data-gov',
    encryptedKey: aliceRow.encryptedKey,
  });
  assert.equal(crossUnseal.ok, false);
  assert.equal(crossUnseal.status, 403);

  // Tampered SQLite user_id fails closed inside resolveOfficialApiKey (never falls back to env!)
  const memStore = createInMemoryApiKeyVaultStore();
  const sealedAlice = await sealUserApiKey({
    vaultMasterKey: TEST_MASTER_KEY,
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'secret-alice-mem',
  });
  assert.equal(sealedAlice.ok, true);
  await memStore.putEncryptedRow({
    id: 'tampered',
    userId: 'bob',
    provider: 'api-data-gov',
    encryptedKey: sealedAlice.encryptedKey,
    keyHint: '...-mem',
    secretVersion: 1,
    createdAt: 1,
    updatedAt: 1,
  });
  const tamperedRes = await resolveOfficialApiKey({
    provider: 'congress-gov',
    adapterId: 'congress-gov',
    userId: 'bob',
    vaultStore: memStore,
    vaultMasterKey: TEST_MASTER_KEY,
    env: { DATA_GOV_API_KEY: 'env-fallback-must-not-run' },
  });
  assert.equal(tamperedRes.ok, false);
  if (!tamperedRes.ok) {
    assert.equal(tamperedRes.outcome, 'vault_error');
  }

  // 2. Precedence: (1) Vault > (2) Caller > (3) Env (`DATA_GOV_API_KEY` shared across api-data-gov adapters)
  const rVault = await resolveOfficialApiKey({
    provider: 'congress-gov',
    adapterId: 'congress-gov',
    userId: 'alice',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    callerApiKeys: { 'api-data-gov': 'caller-key' },
    env: { DATA_GOV_API_KEY: 'env-key' },
  });
  assert.equal(rVault.ok, true);
  if (rVault.ok) {
    assert.equal(rVault.source, 'vault');
    assert.equal(rVault.apiKey, 'secret-alice-datagov-999');
    assert.equal(rVault.requiresPrivateVisibility, true);
    assert.ok(!rVault.keyScope.includes('secret-alice'));
  }

  const rCaller = await resolveOfficialApiKey({
    provider: 'regulations-gov',
    adapterId: 'regulations-gov',
    userId: 'carol',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    callerApiKeys: { 'api-data-gov': 'caller-key-carol' },
    env: { DATA_GOV_API_KEY: 'env-key' },
  });
  assert.equal(rCaller.ok, true);
  if (rCaller.ok) {
    assert.equal(rCaller.source, 'caller');
    assert.equal(rCaller.apiKey, 'caller-key-carol');
    assert.equal(rCaller.requiresPrivateVisibility, true);
  }

  const rEnv = await resolveOfficialApiKey({
    provider: 'fec',
    adapterId: 'fec',
    userId: 'carol',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    env: { DATA_GOV_API_KEY: 'env-datagov-secret' },
  });
  assert.equal(rEnv.ok, true);
  if (rEnv.ok) {
    assert.equal(rEnv.source, 'env');
    assert.equal(rEnv.provider, 'api-data-gov');
    assert.equal(rEnv.envKeyName, 'DATA_GOV_API_KEY');
    assert.equal(rEnv.requiresPrivateVisibility, false);
  }

  // 3. Unconfigured fallback vs structured key_required guidance
  const fbRes = await resolveOfficialApiOrFallback({
    provider: 'fec',
    adapterId: 'fec',
    userId: 'carol',
    env: {},
    htmlFallback: () => ({ markdown: '# FEC Public HTML' }),
  });
  assert.equal(fbRes.kind, 'fallback');

  const keyReqRes = await resolveOfficialApiOrFallback({
    provider: 'fec',
    adapterId: 'fec',
    userId: 'carol',
    env: {},
  });
  assert.equal(keyReqRes.kind, 'error');
  if (keyReqRes.kind === 'error') {
    assert.equal(keyReqRes.response.status, 422);
    assert.equal(keyReqRes.response.body.error, 'key_required');
    assert.equal(keyReqRes.response.body.outcome, 'key_required');
    assert.equal(keyReqRes.response.body.envKeyName, 'DATA_GOV_API_KEY');
    assert.equal(keyReqRes.response.body.vaultProvider, 'api-data-gov');
  }
  const builtReq = buildKeyRequiredResponse({
    adapter: 'congress-gov',
    provider: 'api-data-gov',
    envKeyName: 'DATA_GOV_API_KEY',
    vaultProvider: 'api-data-gov',
    isPrivate: true,
  });
  assert.equal(builtReq.status, 422);
  assert.equal(builtReq.body.visibility, 'private');

  // 4. Origin-pinned fetchWithOfficialApiKey: blocks 3xx cross-origin redirects, respects robots.txt, scrubs keys
  resetOverflowRobotsCacheForTests();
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
    return new Response('{"results":[]}', { status: 200, headers: { 'content-type': 'application/json' } });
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

  // 5. OTel scrubbing + visibility forcing
  assert.equal(normalizeVisibility('public', undefined, { hasApiKeys: true }), 'private');
  const attrs = sanitizeSpanAttributes({
    apikey: 'abc123secret',
    webKey: 'wk-secret',
    'Authorization-Key': 'auth-secret',
    'url.full': 'https://api.data.gov/v1/test?api_key=secret999&webKey=wk123',
    note: 'Failed with api_key=secret999 and webKey=wk123',
  });
  assert.equal(attrs.apikey, '[redacted]');
  assert.equal(attrs.webKey, '[redacted]');
  assert.equal(attrs['Authorization-Key'], '[redacted]');
  assert.equal(attrs['url.full'], 'https://api.data.gov/v1/test');
  assert.ok(!String(attrs.note).includes('secret999') && !String(attrs.note).includes('wk123'));
  assert.equal(sanitizeUrlForSpan('https://api.test.example.com/v1?webKey=secret'), 'https://api.test.example.com/v1');
  assert.ok(!sanitizeErrorMessageForSpan('err webKey=secret123').includes('secret123'));
});

test('the admin key routes need a session and a CSRF token, and never show a stored key', async (t) => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-admin-keys-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const ownerTok = 'wave2a-admin-keys-owner-token-0123456789';
  const rawSecret = 'dg-live-secret-value-never-echo-987654';
  const mcpSecret = 'mcp-vault-fallback-secret-555555';
  t.after(() => {
    coord.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const env = {
    AGENT_HUB: coord.asNamespace(),
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'wave2a-admin-keys-agent-token-0123456789',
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
    provider: 'api-data-gov',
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
    provider: 'api-data-gov',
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
    provider: 'api-data-gov',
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
    assert.ok(mcpFallbackOwner.keyScope.startsWith('vault:'));
  }
  // And still strictly isolated from another userId!
  const mcpFallbackBob = await resolveOfficialApiKey({
    provider: 'api-data-gov',
    adapterId: 'college-scorecard',
    userId: 'gh_bob',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(mcpFallbackBob.ok, false);
  if (!mcpFallbackBob.ok) assert.equal(mcpFallbackBob.outcome, 'key_required');
});

test('BEA user ids are scrubbed from traces, and older environment names still work', async () => {
  // Fix 4: UserID scrubbing vs userId / admin.user_id preservation
  const sanAttrs = sanitizeSpanAttributes({
    UserID: 'SECRET_BEA_KEY_1',
    'bea.UserID': 'SECRET_BEA_KEY_2',
    userId: 'alice_123',
    'admin.user_id': 'bob_456',
    'edgefetch.user_id': 'carol_789',
    note: 'upstream failed with UserID=SECRET_BEA_3 userId=alice_123',
  });
  assert.equal(sanAttrs.UserID, '[redacted]');
  assert.equal(sanAttrs['bea.UserID'], '[redacted]');
  assert.equal(sanAttrs.userId, 'alice_123');
  assert.equal(sanAttrs['admin.user_id'], 'bob_456');
  assert.equal(sanAttrs['edgefetch.user_id'], 'carol_789');
  assert.ok(!String(sanAttrs.note).includes('SECRET_BEA_3'));
  assert.match(String(sanAttrs.note), /userId=alice_123/);

  const sanErr = sanitizeErrorMessageForSpan('upstream failed with UserID=SECRET_BEA_4 for admin.user_id=bob_456');
  assert.ok(!sanErr.includes('SECRET_BEA_4'));
  assert.match(sanErr, /UserID=\[redacted\]/);
  assert.match(sanErr, /admin\.user_id=bob_456/);

  // Fix 5: Tier-3 env lookup honors uppercase spec.aliases (LEGISCAN_API_KEY, USDA_FDC_API_KEY)
  const legiscanRes = await resolveOfficialApiKey({
    provider: 'state-legislatures',
    adapterId: 'state-legislatures',
    userId: 'owner',
    env: { LEGISCAN_API_KEY: 'legiscan-secret-env-key' },
  });
  assert.equal(legiscanRes.ok, true);
  if (legiscanRes.ok) {
    assert.equal(legiscanRes.source, 'env');
    assert.equal(legiscanRes.apiKey, 'legiscan-secret-env-key');
    assert.equal(legiscanRes.envKeyName, 'LEGISCAN_API_KEY');
  }

  // Primary envKeyName takes precedence over alias when both are present
  const openstatesPrecedence = await resolveOfficialApiKey({
    provider: 'state-legislatures',
    adapterId: 'state-legislatures',
    userId: 'owner',
    env: {
      OPENSTATES_API_KEY: 'openstates-primary-key',
      LEGISCAN_API_KEY: 'legiscan-secondary-key',
    },
  });
  assert.equal(openstatesPrecedence.ok, true);
  if (openstatesPrecedence.ok) {
    assert.equal(openstatesPrecedence.apiKey, 'openstates-primary-key');
    assert.equal(openstatesPrecedence.envKeyName, 'OPENSTATES_API_KEY');
  }

  const fdcRes = await resolveOfficialApiKey({
    provider: 'usda-nass-fdc',
    adapterId: 'usda-nass-fdc',
    userId: 'owner',
    env: { USDA_FDC_API_KEY: 'usda-fdc-secret-env-key' },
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
  const fetchFn: typeof fetch = async (input) => {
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
    fetchFn,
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
  assert.equal(isVirtualMcpRestMode(row), true, 'precondition: the hostile row is treated as REST mode');
  await vault.upsertServer(row);

  const seen: Array<{ url: string; auth: string | null }> = [];
  const res = await executeFederatedMcpQuery({
    userId: 'mallory',
    input: { action: 'call_tool', server: 'strava', tool: 'get_athlete', arguments: {} },
    vaultStore: vault,
    vaultMasterKey: VAULT_MASTER_KEY,
    fetchFn: async (input, init) => {
      const u = requestUrl(input);
      const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
      seen.push({ url: u.toString(), auth: headers.get('authorization') });
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return Response.json({ id: 1, firstname: 'Test' });
    },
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

test('key hints hide short keys', async () => {
  const shortKey = await sealUserApiKey({
    vaultMasterKey: VAULT_MASTER_KEY,
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'abcd1234',
  });
  assert.equal(shortKey.ok, true);
  if (shortKey.ok) assert.equal(shortKey.keyHint, '****');

  const longKey = await sealUserApiKey({
    vaultMasterKey: VAULT_MASTER_KEY,
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'a-long-enough-api-key-9876',
  });
  assert.equal(longKey.ok, true);
  if (longKey.ok) assert.equal(longKey.keyHint, '...9876');
});

test('NASA falls back to the demo key, and a stored key wins', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2c_science_vault_master_key_32chars_min';
  const vaultStore = createInMemoryApiKeyVaultStore();
  await vaultStore.setApiKey({
    userId: 'user-nasa-vault',
    provider: 'nasa-apis',
    apiKey: 'VAULT_NASA_SECRET_999',
    vaultMasterKey: masterKey,
  });

  // 1. Unconfigured -> falls back to DEMO_KEY
  const demoResolved = await resolveOfficialApiKey({
    provider: 'nasa-apis',
    adapterId: 'nasa-apis',
    userId: 'user-nasa-demo',
    env: {},
  });
  assert.equal(demoResolved.ok, true);
  if (demoResolved.ok) {
    assert.equal(demoResolved.apiKey, 'DEMO_KEY');
    assert.equal(demoResolved.source, 'demo');
    assert.equal(demoResolved.requiresPrivateVisibility, false);
  }

  // 2. Env beats DEMO_KEY; caller beats env; Vault beats caller & forces private visibility
  const callerResolved = await resolveOfficialApiKey({
    provider: 'nasa-apis',
    adapterId: 'nasa-apis',
    userId: 'user-nasa-caller',
    callerApiKeys: { 'nasa-apis': 'CALLER_NASA_SECRET_777' },
    env: { NASA_API_KEY: 'ENV_NASA_SECRET_555' },
  });
  assert.equal(callerResolved.ok, true);
  if (callerResolved.ok) {
    assert.equal(callerResolved.apiKey, 'CALLER_NASA_SECRET_777');
    assert.equal(callerResolved.source, 'caller');
    assert.equal(callerResolved.requiresPrivateVisibility, true);
  }

  const vaultResolved = await resolveOfficialApiKey({
    provider: 'nasa-apis',
    adapterId: 'nasa-apis',
    userId: 'user-nasa-vault',
    vaultStore,
    vaultMasterKey: masterKey,
    callerApiKeys: { 'nasa-apis': 'CALLER_NASA_SECRET_777' },
    env: { NASA_API_KEY: 'ENV_NASA_SECRET_555' },
  });
  assert.equal(vaultResolved.ok, true);
  if (vaultResolved.ok) {
    assert.equal(vaultResolved.apiKey, 'VAULT_NASA_SECRET_999');
    assert.equal(vaultResolved.source, 'vault');
    assert.equal(vaultResolved.requiresPrivateVisibility, true);
  }

  // 3. End-to-end executeScrapeCall with DEMO_KEY fallback & RequestTracer span
  const demoTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let seenDemoQueryKey = '';
  let demoScrapeRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await demoTracer.withSpan('edgefetch.scrape', async () => {
    demoScrapeRes = await executeScrapeCall({
      payload: {
        url: 'https://api.nasa.gov/planetary/apod?date=2024-07-04',
        discoverLlmsTxt: false,
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          seenDemoQueryKey = new URL(u).searchParams.get('api_key') ?? '';
          return new Response(
            JSON.stringify({
              date: '2024-07-04',
              title: 'NGC 6188',
              explanation: 'Cosmic sculpture in Ara.',
              media_type: 'image',
              url: 'https://apod.nasa.gov/apod/image/2407/ngc6188.jpg',
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      tracer: demoTracer,
      executeHubFetch: async () => {
        throw new Error('nasa-apis keyed twin must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(demoScrapeRes.status, 200);
  assert.equal(seenDemoQueryKey, 'DEMO_KEY');
  assert.ok(String(demoScrapeRes.body.markdown).includes('NGC 6188'));
  assert.equal(
    demoTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'nasa-apis',
  );

  // 4. End-to-end executeExtractCall with caller override & zero secret leakage
  const callerSecret = 'CALLER_NASA_EXTRACT_SECRET_888';
  const extTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let extRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await extTracer.withSpan('edgefetch.extract', async () => {
    extRes = await executeExtractCall({
      payload: {
        urls: ['https://api.nasa.gov/planetary/apod?date=2024-07-04'],
        apiKeys: { 'nasa-apis': callerSecret },
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          assert.equal(new URL(u).searchParams.get('api_key'), callerSecret);
          return new Response(
            JSON.stringify({
              date: '2024-07-04',
              title: 'NGC 6188',
              explanation: 'Cosmic sculpture in Ara.',
              media_type: 'image',
              url: 'https://apod.nasa.gov/apod/image/2407/ngc6188.jpg',
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-nasa-extract',
      tracer: extTracer,
      executeHubFetch: async () => {
        throw new Error('nasa-apis extract twin must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(extRes.status, 200);
  assert.equal(extRes.body.visibility, 'private');
  assert.equal(JSON.stringify(extRes.body).includes(callerSecret), false);
  assert.equal(JSON.stringify(extTracer.getRecordedSpans()).includes(callerSecret), false);
  assert.equal(
    extTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'nasa-apis',
  );
});

test('provider errors, spans and archives do not leak keys or pass as content', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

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

  const err502Res = await executeScrapeCall({
    payload: { url: 'https://marketplace.api.healthcare.gov/api/v1/plans/search', discoverLlmsTxt: false, noCache: true },
    env: {
      HEALTHCARE_GOV_API_KEY: trickySecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        throw new Error(`Upstream network error echoing key=${encSecret} and form=${formSecret}`);
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(err502Res.status, 502);
  const err502Serialized = JSON.stringify(err502Res.body);
  assert.equal(err502Serialized.includes(trickySecret), false);
  assert.equal(err502Serialized.includes(encSecret), false);
  assert.equal(err502Serialized.includes(formSecret), false);

  const spanAttrs = sanitizeSpanAttributes({
    'subscription-key': 'secret_sub_attr_1234',
    detail: 'subscription-key=secret_sub_inline_5678',
  });
  assert.equal(spanAttrs['subscription-key'], '[redacted]');
  assert.equal(String(spanAttrs.detail).includes('secret_sub_inline_5678'), false);
  assert.equal(
    sanitizeErrorMessageForSpan('header subscription-key: secret_sub_hdr_9999').includes('secret_sub_hdr_9999'),
    false,
  );

  // 2. P1: executeExtractCall detects mislabeled text/plain base64 GZIP archive on cms-price-transparency
  const mislabeledGzipBytes = new Uint8Array([0x1f, 0x8b, 0x08, 0x08, ...Buffer.from('A'.repeat(632), 'ascii')]);
  const mislabeledGzipB64 = Buffer.from(mislabeledGzipBytes).toString('base64');
  const cmsTextPlainGzip = await executeExtractCall({
    payload: { urls: ['https://nyulangone.org/content/nyu_standardcharges.csv'], noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: 'https://nyulangone.org/content/nyu_standardcharges.csv',
              outcome: 'ok',
              status: 200,
              contentType: 'text/plain',
              bodyEncoding: 'base64',
              body: mislabeledGzipB64,
            },
          ],
        }),
      };
    },
  });
  assert.equal(cmsTextPlainGzip.status, 200);
  const cmsTextPlainItem = (cmsTextPlainGzip.body.results as Array<{ extractorId?: string; chunks?: Array<{ text: string }> }>)[0]!;
  assert.equal(cmsTextPlainItem.extractorId, 'cms-price-transparency');
  assert.ok((cmsTextPlainItem.chunks ?? []).some((c) => c.text.includes('GZIP')));

  // 3. P1: ofac-sdn S3 redirect rejects /exports/error, /error.xml, /Error.aspx while allowing /Published/Current/SDN.XML
  const ofacSourceUrl = 'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML';
  for (const goodS3 of [
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/Current/SDN.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/SDN.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/CONS_PRIM.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/SDN_ENHANCED.XML',
  ]) {
    assert.equal(isTrustedTwinRedirectUrl('ofac-sdn', ofacSourceUrl, { finalUrl: goodS3 }), true, `Expected trusted S3 URL: ${goodS3}`);
    assert.equal(isTwinRedirectedToErrorPage(ofacSourceUrl, { finalUrl: goodS3 }), false);
  }
  for (const badS3 of [
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/error.xml',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Error.aspx',
  ]) {
    assert.equal(isTrustedTwinRedirectUrl('ofac-sdn', ofacSourceUrl, { finalUrl: badS3 }), false, `Must reject S3 error URL: ${badS3}`);
    assert.equal(isTwinRedirectedToErrorPage(ofacSourceUrl, { finalUrl: badS3 }), true, `Must detect error redirect: ${badS3}`);
  }
  const ofacErrRedirectScrape = await executeScrapeCall({
    payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: ofacSourceUrl,
              finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error',
              outcome: 'ok',
              status: 200,
              contentType: 'text/html',
              body: `<!doctype html><html><head><title>Notice</title></head><body><p>${'Service error details '.repeat(120)}</p></body></html>`,
            },
          ],
        }),
      };
    },
  });
  assert.notEqual(ofacErrRedirectScrape.body.contentState, 'active');

  // 4. P2: Empty <sdnList> > 8192 bytes (10 KB) classifies empty_shell, not active
  const emptyLargeSdnList = `<?xml version="1.0" encoding="utf-8"?><sdnList><publshInformation><Publish_Date>11/28/2026</Publish_Date><Record_Count>0</Record_Count></publshInformation><!-- ${'padding '.repeat(1300)} --></sdnList>`;
  assert.ok(emptyLargeSdnList.length > 8192);
  const emptySdnScrape = await executeScrapeCall({
    payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: ofacSourceUrl,
              outcome: 'ok',
              status: 200,
              contentType: 'application/xml',
              body: emptyLargeSdnList,
            },
          ],
        }),
      };
    },
  });
  assert.equal(emptySdnScrape.body.contentState, 'empty_shell');

  // 5. P2: 78 KB unhydrated CSR shells return null quickly without universal-engine fanout lag
  const csrPayloads = [
    {
      url: 'https://rulings.cbp.gov/search?term=bicycle',
      html: `<!doctype html><html><head><title>CBP CROSS</title><style>${'.a{color:#000}'.repeat(5500)}</style></head><body><app-root></app-root></body></html>`,
    },
    {
      url: 'https://hts.usitc.gov/search?query=8712',
      html: `<!doctype html><html><head><title>HTS</title><style>${'.b{color:#111}'.repeat(5500)}</style></head><body><hts-root></hts-root></body></html>`,
    },
    {
      url: 'https://search.certifications.sba.gov/profile/123',
      html: `<!doctype html><html><head><title>SBA</title><style>${'.c{color:#222}'.repeat(5500)}</style></head><body><div id="root"></div></body></html>`,
    },
  ];
  for (const tc of csrPayloads) {
    const t0 = performance.now();
    const out = postExtractHtml(tc.html, tc.url, '');
    const dt = performance.now() - t0;
    assert.equal(out, null, `78 KB CSR shell for ${tc.url} must return null`);
    assert.ok(dt < 75, `78 KB CSR shell for ${tc.url} exceeded 75ms budget: ${dt.toFixed(2)}ms`);
  }
  assert.deepEqual(
    extractSensitiveHeaderSecrets({ transactionSrc: 'edgefetch', transId: 'edgefetch-123', 'subscription-key': 'sub_secret_1234' }),
    ['sub_secret_1234'],
  );
});
