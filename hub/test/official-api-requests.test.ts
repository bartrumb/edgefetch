// Official APIs that want a key: how each one gets it, and who may see it.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { sealUserApiKey } from '../src/api-key-store';
import { officialApiCompanions } from '../src/api-keys';
import { fetchWithOfficialApiKey, redactSecretsInBody, scrubSecretFromText } from '../src/keyed-fetch';
import { RequestTracer } from '../src/otel';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { nodeReading } from './helpers/ask-node';
import { createMemoryApiKeyVaultStore } from './support/stores.ts';

const reqUrl = (input: RequestInfo | URL): URL => new URL(input instanceof Request ? input.url : String(input));
const ALLOW_ALL = () => new Response('User-agent: *\nAllow: /\n');
const MASTER_KEY = 'made-up-vault-master-key-0123456789';
const KEY = 'made-up+api key/0123456789';
const CLIENT = 'made-up-client-id-9876';

interface Ask {
  url: string;
  path?: '/v1/scrape' | '/v1/extract';
  apiKeys?: Record<string, string>;
  env?: Record<string, string>;
  vaultKey?: string;
  answer?: (request: { url: URL; headers: Headers }) => Response;
}

/** Sends a request the way the hub does, with the test as the API. The page's own site answers with `PAGE`. */
async function askWith({ url, path = '/v1/scrape', apiKeys, env = {}, vaultKey, answer }: Ask) {
  const sent: Array<{ url: URL; headers: Headers }> = [];
  const vault = createMemoryApiKeyVaultStore();
  if (vaultKey) await vault.setApiKey({ userId: 'user-1', provider: vaultKey, apiKey: KEY, vaultMasterKey: MASTER_KEY });
  const fetchFn: typeof fetch = async (input, init) => {
    const request = { url: reqUrl(input), headers: new Headers(init?.headers) };
    if (request.url.pathname === '/robots.txt') return ALLOW_ALL();
    sent.push(request);
    return answer!(request);
  };
  const node = nodeReading(
    async () => ({ status: 200, bodyText: JSON.stringify({ results: [{ status: 200, contentType: 'text/html', body: PAGE }] }) }),
    { env: { API_KEY_VAULT_MASTER_KEY: MASTER_KEY, SAFE_PUBLIC_FETCH: fetchFn, ...env }, keys: { apiKeys: vault } },
  );
  const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com${path}`));
  const payload = { ...(path === '/v1/extract' ? { urls: [url] } : { url }), ...(apiKeys ? { apiKeys } : {}) };
  const out = await tracer.withSpan('request', () => node({ path, payload, userId: 'user-1', source: 'test' }));
  return { ...out, sent, span: tracer.getRecordedSpans().find((s) => s.name === 'request')! };
}

const PAGE = '<!doctype html><title>Podcasting 2.0</title><main><h1>Podcasting 2.0</h1><p>Keeping podcasting open and independent.</p></main>';
const recorded = (adapter: string) => JSON.parse(readFileSync(resolveAdapterFixturePath(adapter), 'utf8')) as { inputUrl: string; mockPayload: string };
const json = (body: string) => new Response(body, { headers: { 'content-type': 'application/json' } });

test('each official API gets the key the way it wants it, and nobody else sees the key', async () => {
  const apod = JSON.stringify({ date: '2024-07-04', title: 'NGC 6188', explanation: 'Cosmic sculpture in Ara.', media_type: 'image', url: 'https://apod.nasa.gov/a.jpg' });
  const game = JSON.stringify([{ id: 72, name: 'Portal 2', slug: 'portal-2', summary: `Echo ${KEY} ${CLIENT}`, rating: 91.8 }]);
  const channel = JSON.stringify({ data: [{ id: '12826', login: 'twitch', display_name: 'Twitch', description: 'Official channel' }] });
  const usajobs = recorded('usajobs');
  const places = recorded('google-places');
  const nyt = recorded('nyt-api');
  const cases: Array<Ask & { adapter: string; body: string; headers?: Record<string, string>; query?: [string, string]; own?: boolean }> = [
    { adapter: 'nasa-apis', url: 'https://api.nasa.gov/planetary/apod?date=2024-07-04', body: apod, query: ['api_key', 'DEMO_KEY'] },
    { adapter: 'nasa-apis', url: 'https://api.nasa.gov/planetary/apod?date=2024-07-04', body: apod, apiKeys: { 'nasa-apis': KEY }, query: ['api_key', KEY], own: true },
    { adapter: 'nyt-api', url: nyt.inputUrl, body: nyt.mockPayload, vaultKey: 'nyt-api', query: ['api-key', KEY], own: true },
    {
      adapter: 'usajobs',
      url: usajobs.inputUrl,
      body: usajobs.mockPayload,
      env: { USAJOBS_API_KEY: KEY, USAJOBS_USER_AGENT: 'key-owner@agency.example' },
      headers: { 'authorization-key': KEY, 'user-agent': 'key-owner@agency.example' },
    },
    {
      adapter: 'twitch-kick',
      url: 'https://api.twitch.tv/helix/users?login=twitch',
      body: channel,
      apiKeys: { 'twitch-kick': KEY, 'twitch-client-id': CLIENT },
      headers: { authorization: `Bearer ${KEY}`, 'client-id': CLIENT },
      own: true,
    },
    {
      adapter: 'igdb',
      url: 'https://www.igdb.com/games/portal-2',
      body: game,
      env: { TWITCH_API_TOKEN: KEY, TWITCH_CLIENT_ID: CLIENT },
      headers: { authorization: `Bearer ${KEY}`, 'client-id': CLIENT },
    },
    {
      adapter: 'google-places',
      url: places.inputUrl,
      body: places.mockPayload,
      apiKeys: { 'google-places': KEY },
      headers: { 'x-goog-api-key': KEY, 'x-goog-fieldmask': 'id,displayName,formattedAddress,rating,userRatingCount,websiteUri,nationalPhoneNumber,googleMapsUri,primaryType,businessStatus,priceLevel,regularOpeningHours' },
      own: true,
    },
  ];
  for (const { adapter, body, headers = {}, query, own, ...ask } of cases) {
    for (const path of ['/v1/scrape', '/v1/extract'] as const) {
      const out = await askWith({ ...ask, path, answer: () => json(body) });
      assert.equal(out.status, 200, `${adapter}: ${JSON.stringify(out.body)}`);
      assert.equal(out.sent.length, 1, adapter);
      for (const [name, value] of Object.entries(headers)) assert.equal(out.sent[0]!.headers.get(name), value, `${adapter} ${name}`);
      if (query) assert.equal(out.sent[0]!.url.searchParams.get(query[0]), query[1], adapter);
      assert.equal(out.body.visibility, 'private', 'a member sees only their own pages');
      assert.equal(out.span.attributes?.['edgefetch.adapter_id'], adapter);
      for (const secret of [KEY, encodeURIComponent(KEY), CLIENT]) {
        assert.equal(JSON.stringify([out.body, out.span]).includes(secret), false, `${adapter} shows ${own ? 'the caller' : 'the hub'}'s key`);
      }
    }
  }
});

test('an API that wants a key is not asked without one, and never sends it to another site', async () => {
  const podcast = 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666';
  for (const [url, env] of [
    ['https://data.usajobs.gov/api/search?Keyword=software', {}],
    ['https://api.nytimes.com/svc/topstories/v2/home.json', {}],
    ['https://api.twitch.tv/helix/users?login=twitch', {}],
    ['https://api.kick.com/public/v1/channels', {}],
    ['https://api.themoviedb.org/3/movie/550', {}],
    [podcast, { PODCASTINDEX_API_KEY: KEY }],
  ] as const) {
    for (const path of ['/v1/scrape', '/v1/extract'] as const) {
      const out = await askWith({ url, env, path });
      assert.deepEqual([out.status, out.body.error, out.body.visibility, out.sent.length], [422, 'key_required', 'private', 0], url);
      if (url === podcast) assert.equal(out.body.envKeyName, 'PODCASTINDEX_API_SECRET');
    }
  }

  // The public page of the same site needs no key.
  const page = await askWith({ url: 'https://podcastindex.org/podcast/920666', env: { PODCASTINDEX_API_KEY: KEY } });
  assert.deepEqual([page.status, page.sent.length], [200, 0]);
  assert.match(String(page.body.markdown), /open and independent/);

  const moved = await askWith({
    url: recorded('usajobs').inputUrl,
    apiKeys: { usajobs: KEY },
    answer: () => new Response(null, { status: 302, headers: { location: 'https://other.example.com/steal' } }),
  });
  assert.notEqual(moved.status, 200);
  assert.deepEqual(moved.sent.map((s) => s.url.hostname), ['data.usajobs.gov']);
  assert.equal(JSON.stringify(moved.body).includes(KEY), false);
});

test('Podcast Index requests are signed, and a client id counts as a secret', async () => {
  const piKey = 'pi-key-secret-0123456789'; // gitleaks:allow
  const piSecret = 'pi-api-secret-xyz+987 654';
  const fixedNowMs = 1_732_860_000_000;
  const expectedSha1 = createHash('sha1')
    .update(`${piKey}${piSecret}1732860000`)
    .digest('hex');
  const { headers, secrets } = await officialApiCompanions({
    provider: 'podcast-index',
    apiKey: piKey,
    targetUrl: 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666',
    caller: { env: { PODCASTINDEX_API_SECRET: piSecret } },
    nowMs: fixedNowMs,
  });
  assert.deepEqual(headers, { 'X-Auth-Key': piKey, 'X-Auth-Date': '1732860000', Authorization: expectedSha1 });
  assert.deepEqual(secrets, [piSecret]);

  const igdb = await officialApiCompanions({
    provider: 'igdb',
    apiKey: KEY,
    targetUrl: 'https://api.igdb.com/v4/games',
    caller: { env: { TWITCH_CLIENT_ID: CLIENT } },
  });
  assert.equal(igdb.headers['Client-ID'], CLIENT);
  assert.ok(igdb.secrets.includes(CLIENT));
});

test('a reply that repeats the key is redacted however it is encoded, and a short key has no hint', async () => {
  const piSecret = 'pi-api-secret-xyz+987 654';
  const masterKey = 'made-up-vault-master-key-0123456789';
  const shortKey = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'tmdb', apiKey: 'short-15-chars!' });
  assert.equal(shortKey.ok, true);
  if (shortKey.ok) assert.equal(shortKey.keyHint, '****');
  const longKey = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'youtube-data-api', apiKey: 'long-enough-16ch' });
  assert.equal(longKey.ok, true);
  if (longKey.ok) assert.equal(longKey.keyHint, '...16ch');

  const plusSecret = 'sec+ret with=b6&99';
  const fetchCheck = await fetchWithOfficialApiKey({
    url: 'https://api.themoviedb.org/3/movie/550',
    apiKey: plusSecret,
    injection: { kind: 'query', name: 'api_key' },
    extraSecrets: [piSecret],
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(
        JSON.stringify({
          raw: plusSecret,
          enc: encodeURIComponent(plusSecret),
          plus: encodeURIComponent(plusSecret).replace(/%20/g, '+'),
          aux: encodeURIComponent(piSecret),
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    },
  });
  assert.equal(fetchCheck.ok, true);
  if (fetchCheck.ok) {
    assert.equal(fetchCheck.body.includes(plusSecret), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(plusSecret)), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(plusSecret).replace(/%20/g, '+')), false);
    assert.equal(fetchCheck.body.includes(piSecret), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(piSecret)), false);
  }
  assert.equal(redactSecretsInBody(`k=${encodeURIComponent('a b+c')}`, ['a b+c']), 'k=[redacted]');
  assert.equal(scrubSecretFromText(`err=${encodeURIComponent('a b+c')}`, ['a b+c']), 'err=[redacted]');
});

test('a reply that stops halfway is an error, and not a shorter reply', async () => {
  const out = await fetchWithOfficialApiKey({
    url: 'https://api.example.com/items',
    apiKey: KEY,
    injection: { kind: 'header', name: 'x-api-key' },
    timeoutMs: 500,
    fetchFn: async (input) =>
      reqUrl(input).pathname === '/robots.txt'
        ? ALLOW_ALL()
        : new Response(new ReadableStream({
            async pull(stream) {
              await new Promise((r) => setTimeout(r, 150));
              stream.enqueue(new TextEncoder().encode('{"id":1}\n'));
            },
          })),
  });
  assert.equal(out.ok, false);
  assert.equal(out.ok || out.error, 'upstream_fetch_failed');
});
