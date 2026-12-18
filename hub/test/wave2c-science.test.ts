import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';
import { USER_AGENT_PROFILES } from './support/adapter-policy.ts';
import { resolveOfficialApiKey } from '../src/api-keys';
import { createInMemoryApiKeyVaultStore } from './support/api-keys.ts';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';

import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2C_SCIENCE_IDS = [
  'weather-gov',
  'noaa-ncei-cdo',
  'noaa-tides-currents',
  'usgs-water',
  'usgs-earthquakes',
  'nasa-apis',
  'epa-envirofacts-echo',
  'airnow',
  'fema-openfema',
  'nps',
  'recreation-gov-ridb',
  'usfs-blm-trails',
  'openstreetmap',
] as const;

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

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2C Group B: All 13 Science, Weather & Places adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2C_SCIENCE_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2C Group B manifest: ${id}`);
    assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing getKnownTelemetryAdapterIds() entry: ${id}`);
    assert.equal(
      validateSingleErrorEvent({
        schemaVersion: 1,
        version: '2.8.32',
        runtime: 'workers',
        os: 'cloudflare',
        arch: 'v8',
        mode: 'hub',
        spanName: 'edgefetch.scrape',
        adapterId: id,
        wafVendor: '',
        httpStatus: 500,
        errorClass: 'timeout',
      }).ok,
      true,
      `Missing telemetry/src/index.ts entry: ${id}`,
    );
  }
});

test('Wave 2C Group B: Routing, policies, robots guardrails & usfs-blm-trails vs arcgis separation', () => {
  // #102 weather-gov UA & strict_robots
  const wPol = resolveAdapterPolicyForUrl('https://api.weather.gov/points/39.7456,-97.0892');
  assert.equal(wPol.userAgentProfile, 'weather-gov');
  assert.equal(wPol.strictRobots, true);
  assert.equal(resolveUserAgentProfile('weather-gov'), USER_AGENT_PROFILES['weather-gov']);

  // #114 openstreetmap UA + 1000ms pacing + strict_robots
  const osmPol = resolveAdapterPolicyForUrl('https://nominatim.openstreetmap.org/search?q=Yosemite+Valley&format=jsonv2');
  assert.equal(osmPol.userAgentProfile, 'openstreetmap');
  assert.ok((osmPol.minIntervalMs ?? 0) >= 1000);
  assert.equal(osmPol.strictRobots, true);
  assert.equal(resolveUserAgentProfile('openstreetmap'), USER_AGENT_PROFILES.openstreetmap);

  // #108 epa-envirofacts-echo strict_robots + 10000ms + data.epa.gov in exampleUrls
  const epaAdapter = getDeclarativeSiteAdapters().find((a) => a.id === 'epa-envirofacts-echo');
  assert.ok(epaAdapter);
  assert.ok(epaAdapter.exampleUrls.some((u) => u.startsWith('https://data.epa.gov/')));
  const epaPol = resolveAdapterPolicyForUrl('https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON');
  assert.equal(epaPol.strictRobots, true);
  assert.ok((epaPol.minIntervalMs ?? 0) >= 10000);

  // #110 fema-openfema strict_robots + 15000ms
  const femaPol = resolveAdapterPolicyForUrl('https://www.fema.gov/api/open/v2/DisasterDeclarationsSummaries');
  assert.equal(femaPol.strictRobots, true);
  assert.ok((femaPol.minIntervalMs ?? 0) >= 15000);

  // #112 recreation-gov-ridb strict_robots + 10000ms
  const ridbPol = resolveAdapterPolicyForUrl('https://www.recreation.gov/camping/campgrounds/232447');
  assert.equal(ridbPol.strictRobots, true);
  assert.ok((ridbPol.minIntervalMs ?? 0) >= 10000);

  // #105 usgs-water RDB vs JSON routing
  const rdbTwin = resolveSiteExtractorTwin('https://waterservices.usgs.gov/nwis/site/?format=rdb&sites=01646500');
  const jsonTwin = resolveSiteExtractorTwin('https://waterservices.usgs.gov/nwis/iv/?format=json&sites=01646500');
  assert.equal(rdbTwin?.id, 'usgs-water');
  assert.equal(rdbTwin?.kind, 'text');
  assert.equal(rdbTwin?.accept, 'text/plain');
  assert.equal(jsonTwin?.id, 'usgs-water');
  assert.equal(jsonTwin?.kind, 'json');

  // #107 nasa-apis key on api.nasa.gov vs pub on images-api.nasa.gov
  const nasaKeyTwin = resolveSiteExtractorTwin('https://api.nasa.gov/neo/rest/v1/feed/today?detailed=false');
  const nasaImgTwin = resolveSiteExtractorTwin('https://images-api.nasa.gov/search?q=apollo+11');
  assert.equal(nasaKeyTwin?.id, 'nasa-apis');
  assert.equal(nasaKeyTwin?.authMode, 'key');
  assert.equal(nasaImgTwin?.id, 'nasa-apis');
  assert.equal(nasaImgTwin?.authMode, 'pub');

  // #113 usfs-blm-trails vs arcgis.yaml separation
  const usfsQueryTwin = resolveSiteExtractorTwin(
    'https://apps.fs.usda.gov/arcx/rest/services/EDW/EDW_TrailNFSPublish_01/MapServer/0/query?where=1%3D1&f=json',
  );
  const blmLayerTwin = resolveSiteExtractorTwin(
    'https://gis.blm.gov/arcgis/rest/services/recreation/BLM_Natl_Recs_pts/MapServer/0',
  );
  const arcgisTwin = resolveSiteExtractorTwin(
    'https://services.arcgis.com/P3ePLMYs2RVChkJx/arcgis/rest/services/USA_States_Generalized/FeatureServer/0',
  );
  assert.equal(usfsQueryTwin?.id, 'usfs-blm-trails');
  assert.equal(blmLayerTwin?.id, 'usfs-blm-trails');
  assert.equal(arcgisTwin?.id, 'arcgis');
});

test('Wave 2C Group B: All 13 adapter fixtures pass positive & >=4 negative checks', () => {
  for (const slug of WAVE2C_SCIENCE_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
      adapterId: string;
      mode: 'twin' | 'html';
      inputUrl: string;
      expectedFetchUrl?: string;
      mockPayload: string;
      expectTitleIncludes?: string;
      expectMarkdownIncludes: string[];
      negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
    };
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    const twin = resolveSiteExtractorTwin(fx.inputUrl);
    assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
    if (fx.expectedFetchUrl) {
      assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
    }
    const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
    assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
    if (fx.expectTitleIncludes) {
      assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
    }
    for (const needle of fx.expectMarkdownIncludes) {
      assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
    }
    for (const nc of fx.negativeCases) {
      if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
        assert.equal(
          isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
          false,
          `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
        );
      } else {
        const neg = twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd);
        assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
      }
    }
  }
});

test('Wave 2C Group B: #102 weather-gov UA & #114 openstreetmap 1 req/s pacing + UA enforced with RequestTracer spans', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const wScrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let seenWeatherUaProfile = '';
  let wScrapeRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await wScrapeTracer.withSpan('edgefetch.scrape', async () => {
    wScrapeRes = await executeScrapeCall({
      payload: {
        url: 'https://api.weather.gov/points/39.7456,-97.0892',
        discoverLlmsTxt: false,
      },
      env: {},
      tracer: wScrapeTracer,
      executeHubFetch: async (_target, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string; userAgentProfile?: string }> }).requests[0]!;
        seenWeatherUaProfile = req.userAgentProfile ?? '';
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                outcome: 'ok',
                status: 200,
                contentType: 'application/geo+json',
                body: JSON.stringify({
                  properties: {
                    cwa: 'TOP',
                    gridId: 'TOP',
                    gridX: 32,
                    gridY: 81,
                    forecast: 'https://api.weather.gov/gridpoints/TOP/32,81/forecast',
                    relativeLocation: { properties: { city: 'Linn', state: 'KS' } },
                  },
                }),
              },
            ],
          }),
        };
      },
    });
  });
  assert.equal(wScrapeRes.status, 200);
  assert.equal(seenWeatherUaProfile, 'weather-gov');
  assert.equal(
    wScrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'weather-gov',
  );

  const osmExtractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let seenOsmUaProfile = '';
  let seenOsmMinInterval = 0;
  let osmExtractRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await osmExtractTracer.withSpan('edgefetch.extract', async () => {
    osmExtractRes = await executeExtractCall({
      payload: {
        urls: ['https://nominatim.openstreetmap.org/search?q=Yosemite+Valley&format=jsonv2&limit=2'],
      },
      env: {},
      tracer: osmExtractTracer,
      executeHubFetch: async (_target, body) => {
        const req = (
          JSON.parse(body) as {
            requests: Array<{ id: string; url: string; userAgentProfile?: string; minIntervalMs?: number }>;
          }
        ).requests[0]!;
        seenOsmUaProfile = req.userAgentProfile ?? '';
        seenOsmMinInterval = req.minIntervalMs ?? 0;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                outcome: 'ok',
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify([
                  {
                    place_id: 334292117,
                    osm_type: 'relation',
                    osm_id: 1643367,
                    lat: '37.7456',
                    lon: '-119.5936',
                    category: 'boundary',
                    type: 'protected_area',
                    name: 'Yosemite Valley',
                    display_name: 'Yosemite Valley, California, United States',
                  },
                ]),
              },
            ],
          }),
        };
      },
    });
  });
  assert.equal(osmExtractRes.status, 200);
  assert.equal(seenOsmUaProfile, 'openstreetmap');
  assert.ok(seenOsmMinInterval >= 1000, `openstreetmap minIntervalMs must be >= 1000, got ${seenOsmMinInterval}`);
  assert.equal(
    osmExtractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'openstreetmap',
  );
});

test('Wave 2C Group B: #107 nasa-apis DEMO_KEY fallback + Vault/caller/env override precedence & zero secret leakage', async () => {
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

test('Wave 2C Group B: key_required vs HTML fallback on #103 noaa-ncei-cdo, #109 airnow, #111 nps & #112 recreation-gov-ridb', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const directKeyedCases = [
    {
      url: 'https://www.ncei.noaa.gov/cdo-web/api/v2/datasets?limit=2',
      adapter: 'noaa-ncei-cdo',
    },
    {
      url: 'https://www.airnowapi.org/aq/observation/zipCode/current/?format=application/json&zipCode=20002&distance=25',
      adapter: 'airnow',
    },
    {
      url: 'https://developer.nps.gov/api/v1/parks?parkCode=yell&limit=1',
      adapter: 'nps',
    },
    {
      url: 'https://ridb.recreation.gov/api/v1/facilities/232447',
      adapter: 'recreation-gov-ridb',
    },
  ];

  for (const tc of directKeyedCases) {
    let hubCalls = 0;
    const scrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await scrapeTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: tc.url, discoverLlmsTxt: false },
        env: {},
        tracer: scrapeTracer,
        executeHubFetch: async () => {
          hubCalls++;
          throw new Error(`unconfigured ${tc.adapter} must never call executeHubFetch`);
        },
      });
      assert.equal(res.status, 422, `${tc.adapter} expected 422`);
      assert.equal(res.body.error, 'key_required', `${tc.adapter} expected key_required`);
    });
    assert.equal(hubCalls, 0);
    assert.equal(
      scrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );

    const extTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await extTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [tc.url] },
        env: {},
        tracer: extTracer,
        executeHubFetch: async () => {
          hubCalls++;
          throw new Error(`unconfigured ${tc.adapter} extract must never call executeHubFetch`);
        },
      });
      assert.equal(res.status, 422, `${tc.adapter} extract expected 422`);
      assert.equal(res.body.error, 'key_required', `${tc.adapter} extract expected key_required`);
    });
    assert.equal(hubCalls, 0);
    assert.equal(
      extTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );
  }

  // HTML fallback when unconfigured on www.nps.gov & www.recreation.gov
  const npsFallback = await executeScrapeCall({
    payload: { url: 'https://www.nps.gov/yell/index.htm', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              outcome: 'ok',
              status: 200,
              contentType: 'text/html',
              body: '<!doctype html><html><head><title>Yellowstone National Park</title><meta name="description" content="World first national park."></head><body><main><h1>Yellowstone National Park</h1><p>Explore geysers, canyons, and wildlife across Wyoming, Montana, and Idaho.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(npsFallback.status, 200);
  assert.equal(npsFallback.body.extractorId, 'nps');
  assert.ok(String(npsFallback.body.markdown).includes('Yellowstone National Park'));

  // Empty recApp SPA shell rejected; SSR + JSON-LD extracted
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Recreation.gov</title></head><body><div id="recApp"></div></body></html>',
      'https://www.recreation.gov/camping/campgrounds/232447',
      '',
    ),
    null,
  );
  const recFallback = await executeScrapeCall({
    payload: { url: 'https://www.recreation.gov/camping/campgrounds/232447', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              outcome: 'ok',
              status: 200,
              contentType: 'text/html',
              body: '<!doctype html><html><head><title>Upper Pines Campground</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Campground","name":"Upper Pines Campground","description":"Yosemite Valley campground.","makesOffer":{"price":"36.00","priceCurrency":"USD"}}</script></head><body><div id="recApp"></div><div id="rec-sr-content"><h1>Upper Pines Campground</h1><p>Reserve campsites in Yosemite Valley.</p></div></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(recFallback.status, 200);
  assert.equal(recFallback.body.extractorId, 'recreation-gov-ridb');
  assert.ok(String(recFallback.body.markdown).includes('Upper Pines Campground'));
});

test('Wave 2C Group B: RequestTracer emits edgefetch.adapter_id for remaining 6 Science adapters & HTTP 200 API error envelopes are non-active end-to-end', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const remainingTraceSlugs = [
    'noaa-tides-currents',
    'usgs-water',
    'usgs-earthquakes',
    'epa-envirofacts-echo',
    'fema-openfema',
    'usfs-blm-trails',
  ] as const;

  for (const slug of remainingTraceSlugs) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
      inputUrl: string;
      expectedFetchUrl?: string;
      mockPayload: string;
    };
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;

    const scrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await scrapeTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false },
        env: {},
        tracer: scrapeTracer,
        executeHubFetch: async () => ({
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: `${slug}-s`, url: fetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
          }),
        }),
      });
      assert.equal(res.status, 200, `${slug} scrape failed`);
      assert.equal(res.body.extractorId, slug);
    });
    assert.equal(
      scrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );

    const extractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await extractTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [fx.inputUrl] },
        env: {},
        tracer: extractTracer,
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200, `${slug} extract failed`);
    });
    assert.equal(
      extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );
  }

  // HTTP 200 API error envelopes (AirNow WebServiceError, EPA ECHO Results.Error, Weather.gov ProblemDetail) -> non-active
  const bucket = createMemoryR2Bucket();
  const airnowUrl = 'https://www.airnowapi.org/aq/observation/zipCode/current/?format=application/json&zipCode=20002&distance=25';
  const airnowErr = JSON.stringify({ WebServiceError: [{ Message: 'Request not authenticated.' }] });
  const airScrape = await executeScrapeCall({
    payload: { url: airnowUrl, apiKeys: { airnow: 'TEST_AIRNOW_KEY' }, discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        return new Response(airnowErr, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-airnow-err',
    executeHubFetch: async () => {
      throw new Error('keyed airnow error check must not call executeHubFetch');
    },
  });
  assert.equal(airScrape.status, 200);
  assert.notEqual(airScrape.body.contentState, 'active');

  const airExtract = await executeExtractCall({
    payload: { urls: [airnowUrl], apiKeys: { airnow: 'TEST_AIRNOW_KEY' } },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        return new Response(airnowErr, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-airnow-err',
    executeHubFetch: async () => {
      throw new Error('keyed airnow extract error check must not call executeHubFetch');
    },
  });
  assert.equal(airExtract.status, 200);
  assert.notEqual((airExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'active');

  for (const tc of [
    {
      url: 'https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON',
      contentType: 'application/json',
      body: JSON.stringify({ Results: { Error: { ErrorMessage: 'Invalid p_id' } } }),
    },
    {
      url: 'https://api.weather.gov/points/0,0',
      contentType: 'application/problem+json',
      body: JSON.stringify({
        type: 'https://api.weather.gov/problems/InvalidParameter',
        title: 'Invalid Parameter',
        status: 400,
        detail: 'Unable to provide data for requested point',
      }),
    },
  ]) {
    const sRes = await executeScrapeCall({
      payload: { url: tc.url, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'err-s', url: tc.url, outcome: 'ok', status: 200, contentType: tc.contentType, body: tc.body }],
        }),
      }),
    });
    assert.equal(sRes.status, 200);
    assert.notEqual(sRes.body.contentState, 'active', `${tc.url} scrape must not be active`);

    const eRes = await executeExtractCall({
      payload: { urls: [tc.url] },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: tc.url, outcome: 'ok', status: 200, contentType: tc.contentType, body: tc.body }],
          }),
        };
      },
    });
    assert.equal(eRes.status, 200);
    assert.notEqual(
      (eRes.body.results as Array<{ contentState?: string }>)[0]?.contentState,
      'active',
      `${tc.url} extract must not be active`,
    );
  }
});
