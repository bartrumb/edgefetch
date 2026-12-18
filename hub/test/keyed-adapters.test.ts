import assert from 'node:assert/strict';
import test from 'node:test';

import { isSameApiEndpointOriginAndPath } from '../src/api-keys';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { recordedFixtures, type RecordedFixture } from './helpers/adapter-layout';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { createInMemoryApiKeyVaultStore } from './support/api-keys';

// What must hold for every adapter that calls an official API with the user's key. KEY_PLACE is written out by hand: a key
// sent in another header or parameter is a change somebody has to look at.

const KEY_PLACE: Record<string, string> = {
  'airnow www.airnowapi.org': '?API_KEY=',
  'bea apps.bea.gov': '?UserID=',
  'bestbuy api.bestbuy.com': '?apiKey=',
  'bls api.bls.gov': '?registrationkey=',
  'carrier-tracking-official apis.fedex.com': 'authorization: Bearer',
  'carrier-tracking-official apis.usps.com': 'authorization: Bearer',
  'carrier-tracking-official onlinetools.ups.com': 'authorization: Bearer',
  'census api.census.gov': '?key=',
  'college-scorecard api.data.gov': 'x-api-key:',
  'congress-gov api.congress.gov': 'x-api-key:',
  'core-ac api.core.ac.uk': 'authorization: Bearer',
  'courtlistener www.courtlistener.com': 'authorization: Token',
  'dol-enforcement apiprod.dol.gov': 'x-api-key:',
  'dpla api.dp.la': '?api_key=',
  'ebay api.ebay.com': 'authorization: Bearer',
  'eia api.eia.gov': '?api_key=',
  'etsy openapi.etsy.com': 'x-api-key:',
  'eventbrite www.eventbriteapi.com': 'authorization: Bearer',
  'farcaster-hub hub-api.neynar.com': 'x-api-key:',
  'fcc-ecfs publicapi.fcc.gov': 'x-api-key:',
  'fec api.open.fec.gov': 'x-api-key:',
  'ffiec-cdr ffieccdr.azure-api.us': 'authorization: Bearer',
  'fmcsa-safer mobile.fmcsa.dot.gov': '?webKey=',
  'foursquare-places api.foursquare.com': 'authorization:',
  'fpds-sam-contract-awards api.sam.gov': '?api_key=',
  'fred api.stlouisfed.org': '?api_key=',
  'google-places places.googleapis.com': 'x-goog-api-key:',
  'gs1-us-datahub api.gs1us.org': 'authorization: Bearer',
  'gsa-site-scanning api.gsa.gov': 'x-api-key:',
  'healthcare-gov-marketplace marketplace.api.healthcare.gov': '?apikey=',
  'hud-fhfa huduser.gov': 'authorization: Bearer',
  'hud-fhfa www.huduser.gov': 'authorization: Bearer',
  'igdb api.igdb.com': 'authorization: Bearer',
  'kaggle www.kaggle.com': 'authorization: Bearer',
  'kroger api.kroger.com': 'authorization: Bearer',
  'libraries-io libraries.io': '?api_key=',
  'market-quotes-pack www.alphavantage.co': '?apikey=',
  'nasa-ads api.adsabs.harvard.edu': 'authorization: Bearer',
  'nasa-apis api.nasa.gov': '?api_key=',
  'nasdaq-data-link data.nasdaq.com': '?api_key=',
  'national-archives catalog.archives.gov': 'x-api-key:',
  'noaa-ncei-cdo www.ncei.noaa.gov': 'token:',
  'nps developer.nps.gov': 'x-api-key:',
  'nyt-api api.nytimes.com': '?api-key=',
  'opencorporates api.opencorporates.com': '?api_token=',
  'podcast-index api.podcastindex.org': 'x-auth-key:',
  'product-hunt api.producthunt.com': 'authorization: Bearer',
  'recreation-gov-ridb ridb.recreation.gov': 'apikey:',
  'regulations-gov api.regulations.gov': 'x-api-key:',
  'sam-gov api.sam.gov': '?api_key=',
  'setlist-lastfm api.setlist.fm': 'x-api-key:',
  'setlist-lastfm ws.audioscrobbler.com': '?api_key=',
  'smithsonian-open-access api.si.edu': 'x-api-key:',
  'spotify-web-api api.spotify.com': 'authorization: Bearer',
  'state-legislatures api.legiscan.com': '?key=',
  'state-legislatures v3.openstates.org': 'x-api-key:',
  'strava-segments www.strava.com': 'authorization: Bearer',
  'substack-notes-beehiiv api.beehiiv.com': 'authorization: Bearer',
  'threads-api graph.threads.net': 'authorization: Bearer',
  'ticketmaster-discovery app.ticketmaster.com': '?apikey=',
  'tmdb api.themoviedb.org': '?api_key=',
  'trade-gov-csl api.trade.gov': 'subscription-key:',
  'trade-gov-csl data.trade.gov': 'subscription-key:',
  'trailforks-mtb-project www.trailforks.com': '?key=',
  'transitland-gtfs transit.land': 'apikey:',
  'tumblr api.tumblr.com': '?api_key=',
  'twitch-kick api.kick.com': 'authorization: Bearer',
  'twitch-kick api.twitch.tv': 'authorization: Bearer',
  'upcitemdb-barcodelookup api.barcodelookup.com': '?key=',
  'upcitemdb-barcodelookup api.upcitemdb.com': 'user_key:',
  'usajobs data.usajobs.gov': 'authorization-key:',
  'usda-nass-fdc api.nal.usda.gov': '?api_key=',
  'usda-nass-fdc quickstats.nass.usda.gov': '?key=',
  'usps-addresses apis.usps.com': 'authorization: Bearer',
  'uspto-patentsview api.patentsview.org': 'x-api-key:',
  'uspto-patentsview api.uspto.gov': 'x-api-key:',
  'uspto-tsdr tsdrapi.uspto.gov': 'uspto-api-key:',
  'va-lighthouse-facilities api.va.gov': 'apikey:',
  'walmart developer.api.walmart.com': 'wm_sec.key_version:',
  'yelp-fusion api.yelp.com': 'authorization: Bearer',
  'youtube-data-api www.googleapis.com': '?key=',
};

const MASTER_KEY = 'keyed-adapters-test-master-key-32-chars!';
// Second secrets that some providers need beside the key.
const SECOND_SECRETS = {
  PODCASTINDEX_API_SECRET: 'second-secret-podcastindex/+ 0123456789',
  TWITCH_CLIENT_ID: 'second-secret-twitch-client-0123456789',
};

function createMemoryR2Bucket() {
  const store = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    store,
    async put(key: string, body: unknown, opts?: { customMetadata?: Record<string, string> }) {
      store.set(key, { body: typeof body === 'string' ? body : String(body), customMetadata: opts?.customMetadata });
    },
    async get(key: string) {
      const v = store.get(key);
      if (!v) return null;
      return { customMetadata: v.customMetadata, text: async () => v.body, json: async () => JSON.parse(v.body) };
    },
  };
}

interface Keyed {
  file: string;
  fx: RecordedFixture;
  apiUrl: URL;
  /** The recorded URL is the API itself, so there is no page to fall back to. */
  isApiUrl: boolean;
}

// One recorded page for each adapter and API host.
function keyedCases(): Keyed[] {
  const seen = new Set<string>();
  const out: Keyed[] = [];
  for (const { file, fx } of recordedFixtures()) {
    if (fx.mode !== 'twin') continue;
    const twin = resolveSiteExtractorTwin(fx.inputUrl);
    if (twin?.authMode !== 'key') continue;
    const apiUrl = new URL(twin.fetchUrl);
    const isApiUrl = isSameApiEndpointOriginAndPath(twin.fetchUrl, fx.inputUrl);
    const id = `${twin.id} ${apiUrl.host} ${isApiUrl}`;
    if (seen.has(id)) continue;
    seen.add(id);
    out.push({ file, fx, apiUrl, isApiUrl });
  }
  return out;
}

const cases = keyedCases();

interface Call {
  user: string;
  keyed: boolean;
  respond: (url: URL) => Response;
  bucket?: ReturnType<typeof createMemoryR2Bucket>;
}

const keyOf = (adapterId: string) => `test key/${adapterId}+0123456789abcdef`;

async function runBoth({ fx, apiUrl }: Keyed, call: Call) {
  const key = keyOf(fx.adapterId);
  const vault = createInMemoryApiKeyVaultStore();
  if (call.keyed) {
    await vault.setApiKey({ userId: call.user, provider: fx.adapterId, apiKey: key, vaultMasterKey: MASTER_KEY });
  }
  const run = async (
    span: string,
    start: (common: Record<string, unknown>) => Promise<{ status: number; body: unknown }>,
  ) => {
    resetOverflowRobotsCacheForTests();
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    const sent: Array<{ url: URL; headers: Headers }> = [];
    let nodeCalls = 0;
    const env = {
      API_KEY_VAULT_MASTER_KEY: MASTER_KEY,
      ...(call.keyed ? SECOND_SECRETS : {}),
      ...(call.bucket ? { ARTIFACTS: call.bucket } : {}),
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(input instanceof Request ? input.url : String(input));
        sent.push({ url, headers: new Headers(init?.headers) });
        return url.pathname === '/robots.txt' ? new Response('User-agent: *\nAllow: /\n') : call.respond(url);
      }) as typeof fetch,
    };
    const executeHubFetch = async (_target: unknown, body: string) => {
      nodeCalls++;
      return {
        status: 200,
        via: 'node:test',
        bodyText: JSON.stringify({
          results: (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests.map((req) => ({
            id: req.id,
            url: req.url,
            outcome: 'not_found',
            status: 404,
            contentType: 'text/html',
            body: '<html><body>Not found</body></html>',
          })),
        }),
        sentBody: body,
      };
    };
    let res!: { status: number; body: unknown };
    await tracer.withSpan(span, async () => {
      res = await start({ env, tracer, userId: call.user, apiKeyVaultStore: vault, executeHubFetch });
    });
    const body = res.body as Record<string, unknown> & { results?: Array<Record<string, unknown>> };
    const spans = tracer.getRecordedSpans();
    const everything = JSON.stringify([body, spans]);
    const secrets = [key, ...Object.values(SECOND_SECRETS)].flatMap((s) => [s, encodeURIComponent(s), s.replaceAll(' ', '+')]);
    return {
      status: res.status,
      body,
      result: body.results?.[0] ?? body,
      api: sent.filter((s) => s.url.pathname !== '/robots.txt'),
      sent,
      nodeCalls,
      spanAdapterId: spans.find((s) => s.name === span)?.attributes?.['edgefetch.adapter_id'],
      leaks: secrets.some((s) => everything.includes(s)),
    };
  };
  const cache = call.bucket ? { maxAgeMs: 600_000 } : { noCache: true };
  return {
    scrape: await run('edgefetch.scrape', (common) =>
      executeScrapeCall({ payload: { url: fx.inputUrl, discoverLlmsTxt: false, ...cache }, ...common } as never),
    ),
    extract: await run('edgefetch.extract', (common) =>
      executeExtractCall({ payload: { urls: [fx.inputUrl], ...cache }, ...common } as never),
    ),
    apiUrl,
  };
}

function placeOfKey(adapterId: string, sent: { url: URL; headers: Headers }): string {
  const key = keyOf(adapterId);
  const places: string[] = [];
  for (const [name, value] of sent.url.searchParams) if (value === key) places.push(`?${name}=`);
  sent.headers.forEach((value, name) => {
    if (value.includes(key)) places.push(value === key ? `${name}:` : `${name}: ${value.replace(key, '').trim()}`);
  });
  return places.join(' and ');
}

const recordedReply = (fx: RecordedFixture) => () =>
  new Response(fx.mockPayload, {
    headers: { 'content-type': fx.mockPayload.trimStart().startsWith('<') ? 'application/xml' : 'application/json' },
  });

function reportAll(problems: string[]): void {
  assert.deepEqual(problems, []);
}

test('without a key, an API URL is refused before any request, and a page URL never reaches the API', async () => {
  const problems: string[] = [];
  for (const c of cases) {
    const runs = await runBoth(c, { user: 'alice', keyed: false, respond: recordedReply(c.fx) });
    for (const [name, got] of [['scrape', runs.scrape], ['extract', runs.extract]] as const) {
      const at = `${c.file} ${name}`;
      // NASA publishes a shared demo key, which is used when there is no other.
      if (c.fx.adapterId === 'nasa-apis') {
        if (got.api[0]?.url.searchParams.get('api_key') !== 'DEMO_KEY') problems.push(`${at}: the demo key was not used`);
        continue;
      }
      if (got.api.length > 0) problems.push(`${at}: called ${got.api[0].url.href} without a key`);
      if (got.spanAdapterId !== c.fx.adapterId && c.isApiUrl) problems.push(`${at}: span names adapter ${got.spanAdapterId}`);
      if (c.isApiUrl) {
        const error = got.body.error ?? got.result.error ?? got.result.failedReason;
        if (error !== 'key_required') problems.push(`${at}: ${got.status} ${error}, want key_required`);
        if (got.nodeCalls > 0) problems.push(`${at}: sent the API URL to a node`);
      }
    }
  }
  reportAll(problems);
});

test("a stored key goes only to the provider, in the provider's own place, and never into the reply or the spans", async () => {
  const problems: string[] = [];
  const places: Record<string, string> = {};
  for (const c of cases) {
    const runs = await runBoth(c, { user: 'alice', keyed: true, respond: recordedReply(c.fx) });
    for (const [name, got] of [['scrape', runs.scrape], ['extract', runs.extract]] as const) {
      const at = `${c.file} ${name}`;
      if (got.status !== 200) problems.push(`${at}: status ${got.status}`);
      if (got.api.length !== 1) problems.push(`${at}: ${got.api.length} API requests`);
      for (const sent of got.sent) {
        const place = placeOfKey(c.fx.adapterId, sent);
        if (sent.url.pathname === '/robots.txt') {
          if (place) problems.push(`${at}: the key was sent with the robots.txt request`);
          continue;
        }
        if (sent.url.origin !== c.apiUrl.origin) problems.push(`${at}: called ${sent.url.origin}`);
        places[`${c.fx.adapterId} ${c.apiUrl.host}`] = place;
      }
      if (got.leaks) problems.push(`${at}: the key is in the reply or the spans`);
      if (got.nodeCalls > 0) problems.push(`${at}: the call went through a node`);
      if (name === 'scrape' && got.body.visibility !== 'private') problems.push(`${at}: visibility ${got.body.visibility}`);
    }
  }
  reportAll(problems);
  assert.deepEqual(places, KEY_PLACE);
});

test('a provider that redirects elsewhere or echoes the key does not leak it', async () => {
  const problems: string[] = [];
  for (const c of cases) {
    const key = keyOf(c.fx.adapterId);
    const echo = `bad key ${key} ${encodeURIComponent(key)} ${new URLSearchParams({ k: key })}`;
    const replies: Record<string, () => Response> = {
      redirect: () => new Response(null, { status: 302, headers: { location: `https://elsewhere.example.net/?k=${encodeURIComponent(key)}` } }),
      'error 500': () => new Response(echo, { status: 500 }),
      'error 401': () => Response.json({ error: echo }, { status: 401 }),
    };
    for (const [what, respond] of Object.entries(replies)) {
      const runs = await runBoth(c, { user: 'alice', keyed: true, respond });
      for (const [name, got] of [['scrape', runs.scrape], ['extract', runs.extract]] as const) {
        const at = `${c.file} ${name}, ${what}`;
        if (got.leaks) problems.push(`${at}: the key is in the reply or the spans`);
        if (got.api.some((s) => s.url.origin !== c.apiUrl.origin)) problems.push(`${at}: followed the redirect`);
        if (got.result.contentState === 'active') problems.push(`${at}: reported as active`);
      }
    }
  }
  reportAll(problems);
});

test("one user's keyed result is never served to another user", async () => {
  const problems: string[] = [];
  for (const c of cases.filter((x) => x.isApiUrl && x.fx.adapterId !== 'nasa-apis')) {
    const bucket = createMemoryR2Bucket();
    await runBoth(c, { user: 'alice', keyed: true, respond: recordedReply(c.fx), bucket });
    if ([...bucket.store].some(([k, v]) => `${k}${v.body}`.includes(keyOf(c.fx.adapterId)))) problems.push(`${c.file}: the key is in storage`);
    const bob = await runBoth(c, { user: 'bob', keyed: false, respond: recordedReply(c.fx), bucket });
    for (const [name, got] of [['scrape', bob.scrape], ['extract', bob.extract]] as const) {
      const error = got.body.error ?? got.result.error ?? got.result.failedReason;
      if (error !== 'key_required' || got.body.cached === true) problems.push(`${c.file} ${name}: ${got.status} ${error} cached=${got.body.cached}`);
    }
  }
  reportAll(problems);
});

test('the keyed adapters are found', () => {
  assert.ok(cases.length > 50, `found ${cases.length}`);
});
