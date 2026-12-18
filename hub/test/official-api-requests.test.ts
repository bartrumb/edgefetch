// Official APIs that want a key: how each one gets it, and who may see it.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import {
  DATA_GOV_ADAPTER_IDS,
  fetchWithOfficialApiKey,
  redactSecretsInBody,
  resolveOfficialApiExtraHeadersAsync,
  resolveOfficialApiExtraSecrets,
  resolveOfficialApiProviderSpec,
  resolveOfficialApiProviderSpecForUrl,
  scrubSecretFromText,
  sealUserApiKey,
} from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { RequestTracer } from '../src/otel';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { nodeReading } from './helpers/ask-node';
import { resolveOfficialApiExtraHeaders } from './support/api-keys';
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
      assert.deepEqual([out.status, out.body.error, out.sent.length], [422, 'key_required', 0], url);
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

test('each API host has its own key name and place for the key', () => {
  assert.equal(resolveAdapterPolicyForUrl('https://data.usajobs.gov/api/search?Keyword=software').userAgentProfile, 'usajobs');
  assert.equal(resolveOfficialApiProviderSpecForUrl('twitch-kick', 'https://api.kick.com/public/v1/channels').envKeyName, 'KICK_API_TOKEN');
  const uspsTrackUrl = 'https://apis.usps.com/tracking/v3/tracking/9400111899223344556677';

  assert.equal(resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', uspsTrackUrl).envKeyName, 'USPS_ACCESS_TOKEN');
  assert.equal(
    resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', 'https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784').envKeyName,
    'UPS_ACCESS_TOKEN',
  );
  assert.equal(
    resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', 'https://apis.fedex.com/track/v1/trackingnumbers').envKeyName,
    'FEDEX_ACCESS_TOKEN',
  );
  assert.ok(DATA_GOV_ADAPTER_IDS.has('gsa-site-scanning'));
  assert.equal(resolveOfficialApiProviderSpecForUrl('va-lighthouse-facilities').defaultInjection?.name, 'apikey');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('healthcare-gov-marketplace').defaultInjection, { kind: 'query', name: 'apikey' });
  assert.equal(resolveOfficialApiProviderSpecForUrl('upcitemdb-barcodelookup', 'https://api.upcitemdb.com/prod/v1/lookup?upc=012000161155').envKeyName, 'UPCITEMDB_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('upcitemdb-barcodelookup', 'https://api.barcodelookup.com/v3/products?barcode=012000161155').defaultInjection, {
    kind: 'query',
    name: 'key',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('setlist-lastfm', 'https://api.setlist.fm/rest/1.0/setlist/3ba45068').envKeyName, 'SETLISTFM_API_KEY');
  assert.equal(resolveOfficialApiProviderSpecForUrl('setlist-lastfm', 'https://ws.audioscrobbler.com/2.0/?method=artist.getinfo').envKeyName, 'LASTFM_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://www.alphavantage.co/query?function=GLOBAL_QUOTE').defaultInjection, {
    kind: 'query',
    name: 'apikey',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.polygon.io/v2/aggs/ticker/AAPL/prev').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.massive.com/v2/aggs/ticker/AAPL/prev').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.tiingo.com/tiingo/daily/aapl/prices').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Token ',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('substack-notes-beehiiv', 'https://api.beehiiv.com/v2/publications/pub_1/posts').envKeyName, 'BEEHIIV_API_KEY');
  assert.equal(resolveOfficialApiProviderSpec('open-icecat').envKeyName, 'ICECAT_API_TOKEN');
  assert.equal(resolveOfficialApiProviderSpec('discogs').defaultInjection?.prefix, 'Discogs token=');
});

test('Yelp limits how long its data is kept, and its public pages are read as usual', () => {
  assert.equal(resolveAdapterPolicyForUrl('https://api.yelp.com/v3/businesses/search').maxCacheTtlMs, 86_400_000);
  assert.equal(classifyDetectOnly('https://www.yelp.com/biz/example-bistro'), null);
});

test('Podcast Index requests are signed, and a client id counts as a secret', async () => {
  const piKey = 'pi-key-secret-0123456789'; // gitleaks:allow
  const piSecret = 'pi-api-secret-xyz+987 654';
  const fixedNowMs = 1_732_860_000_000;
  const expectedSha1 = createHash('sha1')
    .update(`${piKey}${piSecret}1732860000`)
    .digest('hex');
  const piHeaders = await resolveOfficialApiExtraHeadersAsync({
    provider: 'podcast-index',
    apiKey: piKey,
    targetUrl: 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666',
    env: { PODCASTINDEX_API_SECRET: piSecret },
    nowMs: fixedNowMs,
  });
  assert.equal(piHeaders?.['X-Auth-Key'], piKey);
  assert.equal(piHeaders?.['X-Auth-Date'], '1732860000');
  assert.equal(piHeaders?.Authorization, expectedSha1);

  const env = { TWITCH_CLIENT_ID: CLIENT };
  const extraHeaders = resolveOfficialApiExtraHeaders({ provider: 'igdb', targetUrl: 'https://api.igdb.com/v4/games', env });
  assert.equal(extraHeaders?.['Client-ID'], CLIENT);
  assert.ok(resolveOfficialApiExtraSecrets({ provider: 'igdb', env, extraHeaders }).includes(CLIENT));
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
