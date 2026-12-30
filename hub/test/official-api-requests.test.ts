// Official APIs that want a key: how each one gets it, and who may see it.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';

import { officialApiCompanions } from '../src/api-keys';
import { fetchWithOfficialApiKey, redactSecretsInBody, scrubSecretFromText } from '../src/keyed-fetch';
import { resetRobotsCacheForTests } from '../src/robots';
import { RequestTracer } from '../src/otel';
import { nodeReadingCaptured, loadCapturedFixture } from './helpers/captured-fixtures';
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
  const node = nodeReadingCaptured('podcastindex-podcast-920666-html', {
    env: { API_KEY_VAULT_MASTER_KEY: MASTER_KEY, SAFE_PUBLIC_FETCH: fetchFn, ...env },
    keys: { apiKeys: vault },
  });
  const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com${path}`));
  const payload = { ...(path === '/v1/extract' ? { urls: [url] } : { url }), ...(apiKeys ? { apiKeys } : {}) };
  const out = await tracer.withSpan('request', () => node({ path, payload, userId: 'user-1', source: 'test' }));
  return { ...out, sent, span: tracer.getRecordedSpans().find((s) => s.name === 'request')! };
}

const PODCASTINDEX_CAPTURE = loadCapturedFixture('podcastindex-podcast-920666-html');
const json = (body: string) => new Response(body, { headers: { 'content-type': 'application/json' } });

/** Spec-documented wire payloads for keyed third-party official APIs used to verify header/query auth injection and redaction. */
function buildKeyedOfficialApiWireProtocolBody(
  adapter: 'nasa-apis' | 'nyt-api' | 'usajobs' | 'twitch-kick' | 'igdb' | 'google-places',
  secrets: { key: string; clientId: string },
): { url: string; body: string } {
  switch (adapter) {
    case 'nasa-apis':
      return {
        url: 'https://api.nasa.gov/planetary/apod?date=2024-07-04',
        body: JSON.stringify({
          date: '2024-07-04',
          title: 'APOD Protocol Entry',
          explanation: 'NASA APOD wire protocol payload.',
          media_type: 'image',
          url: 'https://apod.nasa.gov/apod/image/2407/apod.jpg',
        }),
      };
    case 'nyt-api':
      return {
        url: 'https://api.nytimes.com/svc/topstories/v2/home.json',
        body: JSON.stringify({
          status: 'OK',
          section: 'home',
          num_results: 1,
          results: [{ title: 'NYT Wire Protocol Entry', abstract: 'Top story payload.', url: 'https://www.nytimes.com/2026/01/01/wire.html' }],
        }),
      };
    case 'usajobs':
      return {
        url: 'https://data.usajobs.gov/api/search?Keyword=software',
        body: JSON.stringify({
          SearchResult: {
            SearchResultCount: 1,
            SearchResultCountAll: 1,
            SearchResultItems: [
              {
                MatchedObjectId: '1001',
                MatchedObjectDescriptor: {
                  PositionTitle: 'Software Engineer',
                  OrganizationName: 'Federal Agency',
                  PositionURI: 'https://www.usajobs.gov/job/1001',
                },
              },
            ],
          },
        }),
      };
    case 'twitch-kick':
      return {
        url: 'https://api.twitch.tv/helix/users?login=twitch',
        body: JSON.stringify({
          data: [{ id: '12826', login: 'twitch', display_name: 'Twitch', description: 'Twitch Helix wire protocol payload.' }],
        }),
      };
    case 'igdb':
      return {
        url: 'https://www.igdb.com/games/portal-2',
        // Intentionally echoes caller secrets in summary to verify secret scrubbing on keyed responses.
        body: JSON.stringify([{ id: 72, name: 'Portal 2', slug: 'portal-2', summary: `Echo ${secrets.key} ${secrets.clientId}`, rating: 91.8 }]),
      };
    case 'google-places':
      return {
        url: 'https://places.googleapis.com/v1/places/ChIJN1t_tDeuEmsRUsoyG83frY4',
        body: JSON.stringify({
          id: 'ChIJN1t_tDeuEmsRUsoyG83frY4',
          displayName: { text: 'Google Places Wire Entry' },
          formattedAddress: '48 Pirrama Rd, Pyrmont NSW 2009, Australia',
          rating: 4.5,
        }),
      };
  }
}

test('each official API gets the key the way it wants it, and nobody else sees the key', async () => {
  const nasa = buildKeyedOfficialApiWireProtocolBody('nasa-apis', { key: KEY, clientId: CLIENT });
  const nyt = buildKeyedOfficialApiWireProtocolBody('nyt-api', { key: KEY, clientId: CLIENT });
  const usajobs = buildKeyedOfficialApiWireProtocolBody('usajobs', { key: KEY, clientId: CLIENT });
  const twitch = buildKeyedOfficialApiWireProtocolBody('twitch-kick', { key: KEY, clientId: CLIENT });
  const igdb = buildKeyedOfficialApiWireProtocolBody('igdb', { key: KEY, clientId: CLIENT });
  const places = buildKeyedOfficialApiWireProtocolBody('google-places', { key: KEY, clientId: CLIENT });
  const cases: Array<Ask & { adapter: string; body: string; headers?: Record<string, string>; query?: [string, string]; own?: boolean }> = [
    { adapter: 'nasa-apis', url: nasa.url, body: nasa.body, query: ['api_key', 'DEMO_KEY'] },
    { adapter: 'nasa-apis', url: nasa.url, body: nasa.body, apiKeys: { 'nasa-apis': KEY }, query: ['api_key', KEY], own: true },
    { adapter: 'nyt-api', url: nyt.url, body: nyt.body, vaultKey: 'nyt-api', query: ['api-key', KEY], own: true },
    {
      adapter: 'usajobs',
      url: usajobs.url,
      body: usajobs.body,
      env: { USAJOBS_API_KEY: KEY, USAJOBS_USER_AGENT: 'key-owner@agency.example' },
      headers: { 'authorization-key': KEY, 'user-agent': 'key-owner@agency.example' },
    },
    {
      adapter: 'twitch-kick',
      url: twitch.url,
      body: twitch.body,
      apiKeys: { 'twitch-kick': KEY, 'twitch-client-id': CLIENT },
      headers: { authorization: `Bearer ${KEY}`, 'client-id': CLIENT },
      own: true,
    },
    {
      adapter: 'igdb',
      url: igdb.url,
      body: igdb.body,
      env: { TWITCH_API_TOKEN: KEY, TWITCH_CLIENT_ID: CLIENT },
      headers: { authorization: `Bearer ${KEY}`, 'client-id': CLIENT },
    },
    {
      adapter: 'google-places',
      url: places.url,
      body: places.body,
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
  const page = await askWith({ url: PODCASTINDEX_CAPTURE.url, env: { PODCASTINDEX_API_KEY: KEY } });
  assert.deepEqual([page.status, page.sent.length], [200, 0]);
  assert.match(String(page.body.markdown), /preserve podcasting|open, categorized index/i);

  const moved = await askWith({
    url: buildKeyedOfficialApiWireProtocolBody('usajobs', { key: KEY, clientId: CLIENT }).url,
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

test('a reply that repeats the key is redacted however it is encoded', async () => {
  const piSecret = 'pi-api-secret-xyz+987 654';
  const plusSecret = 'sec+ret with=b6&99';
  const hostileSecretEchoingApiFetch: typeof fetch = async (input) => {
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
  };
  const fetchCheck = await fetchWithOfficialApiKey({
    url: 'https://api.themoviedb.org/3/movie/550',
    apiKey: plusSecret,
    injection: { kind: 'query', name: 'api_key' },
    extraSecrets: [piSecret],
    fetchFn: hostileSecretEchoingApiFetch,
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
  const hostileTruncatedStreamApiFetch: typeof fetch = async (input) =>
    reqUrl(input).pathname === '/robots.txt'
      ? ALLOW_ALL()
      : new Response(new ReadableStream({
          async pull(stream) {
            await new Promise((r) => setTimeout(r, 150));
            stream.enqueue(new TextEncoder().encode('{"id":1}\n'));
          },
        }));
  const out = await fetchWithOfficialApiKey({
    url: 'https://api.example.com/items',
    apiKey: KEY,
    injection: { kind: 'header', name: 'x-api-key' },
    timeoutMs: 500,
    fetchFn: hostileTruncatedStreamApiFetch,
  });
  assert.equal(out.ok, false);
  assert.equal(out.ok || out.error, 'upstream_fetch_failed');
});

test('keyed official API returns 504 upstream_timeout when robots.txt exhausts timeoutMs', async () => {
  const apiHits: string[] = [];
  const slowRobotsFetch: typeof fetch = async (input) => {
    const u = reqUrl(input);
    if (u.pathname === '/robots.txt') {
      await new Promise((r) => setTimeout(r, 650));
      return new Response('User-agent: *\nAllow: /\n');
    }
    apiHits.push(u.href);
    return new Response(JSON.stringify({ ok: true }), { headers: { 'content-type': 'application/json' } });
  };
  resetRobotsCacheForTests(slowRobotsFetch);

  const reply = await fetchWithOfficialApiKey({
    url: 'https://slow-robots.example.com/v1/items',
    apiKey: 'test-api-key-0001',
    injection: { kind: 'header', name: 'x-api-key' },
    timeoutMs: 500,
    fetchFn: slowRobotsFetch,
  });

  assert.equal(reply.ok, false);
  if (!reply.ok) {
    assert.equal(reply.status, 504);
    assert.equal(reply.error, 'upstream_timeout');
    assert.match(reply.message, /timed out during robots\.txt check/i);
  }
  assert.equal(apiHits.length, 0, 'API must not be called after robots.txt exhausted timeout budget');
});

test('keyed official API marks robotsPageUrl refusals with robots_page_disallowed and blockedBy robots_page', async () => {
  const apiHits: string[] = [];
  const pageBlockedFetch: typeof fetch = async (input) => {
    const u = reqUrl(input);
    if (u.hostname === 'www.site.example' && u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nDisallow: /private\n');
    }
    if (u.hostname === 'api.site.example' && u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n');
    }
    apiHits.push(u.href);
    return new Response(JSON.stringify({ ok: true }), { headers: { 'content-type': 'application/json' } });
  };
  resetRobotsCacheForTests(pageBlockedFetch);

  const reply = await fetchWithOfficialApiKey({
    url: 'https://api.site.example/v1/private',
    robotsPageUrl: 'https://www.site.example/private',
    apiKey: 'test-api-key-0002',
    injection: { kind: 'header', name: 'x-api-key' },
    fetchFn: pageBlockedFetch,
  });

  assert.equal(reply.ok, false);
  if (!reply.ok) {
    assert.equal(reply.status, 422);
    assert.equal(reply.error, 'robots_page_disallowed');
    assert.equal(reply.blockedBy, 'robots_page');
  }
  assert.equal(apiHits.length, 0, 'API must not be called when robotsPageUrl is disallowed');
});

test('keyed official API keeps robots_disallowed (without robots_page) when only the API host disallows', async () => {
  const apiBlockedFetch: typeof fetch = async (input) => {
    const u = reqUrl(input);
    if (u.hostname === 'www.open-site.example' && u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n');
    }
    if (u.hostname === 'api.open-site.example' && u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nDisallow: /v1/\n');
    }
    return new Response(JSON.stringify({ ok: true }), { headers: { 'content-type': 'application/json' } });
  };
  resetRobotsCacheForTests(apiBlockedFetch);

  const reply = await fetchWithOfficialApiKey({
    url: 'https://api.open-site.example/v1/item',
    robotsPageUrl: 'https://www.open-site.example/item',
    apiKey: 'test-api-key-0003',
    injection: { kind: 'header', name: 'x-api-key' },
    fetchFn: apiBlockedFetch,
  });

  assert.equal(reply.ok, false);
  if (!reply.ok) {
    assert.equal(reply.status, 422);
    assert.equal(reply.error, 'robots_disallowed');
    assert.equal(reply.blockedBy, undefined);
  }
});
