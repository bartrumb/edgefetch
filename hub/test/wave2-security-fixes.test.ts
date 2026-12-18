import assert from 'node:assert/strict';
import test from 'node:test';
import { fetchWithOfficialApiKey, redactSecretsInBody, sealUserApiKey } from '../src/api-keys.ts';
import { executeFederatedMcpQuery } from '../src/mcp-federation.ts';
import { isVirtualMcpRestMode } from '../src/mcp-virtual.ts';
import { sealVaultCredentials } from '../src/mcp-vault.ts';
import { createMemoryMcpVaultStore } from './support/mcp-vault.ts';

const VAULT_MASTER_KEY = 'vault-master-key-sec-fixes-test-0123456789abcdef';

function requestUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

test('SEC-W2-1: keyed upstream success bodies never echo the injected key (raw or URL-encoded)', async () => {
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

test('SEC-W2-2: virtual REST calls only ever go to the vendor API base, never to the row remoteUrl host', async () => {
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

test('SEC-W2-3: key hints never reveal the tail of short keys', async () => {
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
