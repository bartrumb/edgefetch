import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createApiKeyVaultStore, type StoredUserApiKeyRow } from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';

import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2D_RETAIL_IDS = [
  'bestbuy',
  'walmart',
  'ebay',
  'etsy',
  'kroger',
  'target',
  'home-depot-lowes',
  'costco-sams-club',
  'electronics-retail-specs',
  'home-goods-jsonld',
  'auto-parts-fitment',
  'hardware-farm-specs',
  'google-shopping-feed',
  'product-feed-discovery',
] as const;

const KEYED_RETAIL_IDS = new Set(['bestbuy', 'walmart', 'ebay', 'etsy', 'kroger']);

interface RetailFixture {
  adapterId: string;
  mode: 'twin' | 'html' | 'detect-only';
  inputUrl: string;
  expectedFetchUrl?: string;
  bannedUrl?: string;
  mockPayload?: string;
  mockJsonLdHtml?: string;
  samsUrl?: string;
  mockSamsHtml?: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes?: string[];
  expectDetectOnlyStatus?: string;
  expectAllowJsonLdFallback?: boolean;
  expectGuidanceIncludes?: string;
  negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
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

function createMemoryVaultStore() {
  const vaultRows = new Map<string, StoredUserApiKeyRow>();
  return createApiKeyVaultStore({
    getEncryptedRow(userId, provider) {
      return vaultRows.get(`${userId}:${provider}`) ?? null;
    },
    putEncryptedRow(row) {
      vaultRows.set(`${row.userId}:${row.provider}`, row);
    },
    listUserKeys(userId) {
      return [...vaultRows.values()]
        .filter((r) => r.userId === userId)
        .map((r) => ({
          provider: r.provider,
          keyHint: r.keyHint,
          secretVersion: r.secretVersion,
          createdAt: r.createdAt,
          updatedAt: r.updatedAt,
        }));
    },
    deleteUserKey(userId, provider) {
      return vaultRows.delete(`${userId}:${provider}`);
    },
  });
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2D Category P: All 14 retail & feed adapter IDs registered with Rule 7 allowlists intact', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2D_RETAIL_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2D Category P manifest: ${id}`);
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

  const walmartAdapter = getDeclarativeSiteAdapters().find((a) => a.id === 'walmart');
  assert.ok(walmartAdapter);
  assert.equal(typeof walmartAdapter.resolveTwin, 'function', '#132 walmart must define twin routes');
  assert.equal(walmartAdapter.extractHtml, undefined, '#132 walmart must define zero htmlRoutes');

  const targetAdapter = getDeclarativeSiteAdapters().find((a) => a.id === 'target');
  assert.ok(targetAdapter);
  assert.equal(targetAdapter.detectOnly, undefined, '#136 target must not define detect-only');
  assert.equal(targetAdapter.authMode, 'html');
  assert.equal(targetAdapter.strictRobots, true);
  assert.equal(targetAdapter.resolveTwin, undefined);
  assert.equal(typeof targetAdapter.extractHtml, 'function');

  const costcoAdapter = getDeclarativeSiteAdapters().find((a) => a.id === 'costco-sams-club');
  assert.ok(costcoAdapter);
  assert.equal(costcoAdapter.detectOnly, undefined, '#138 costco-sams-club must not define detect-only');
  assert.equal(costcoAdapter.authMode, 'html');
  assert.equal(costcoAdapter.strictRobots, true);
  assert.equal(costcoAdapter.resolveTwin, undefined);
  assert.equal(typeof costcoAdapter.extractHtml, 'function');

  assert.equal(
    getDeclarativeSiteAdapters().filter((a) => a.authMode === 'detect-only' || Boolean(a.detectOnly)).length,
    0,
    'compiled.json must contain zero detect-only manifests',
  );

  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  for (const forbidden of [
    'api.bestbuy.com',
    'developer.api.walmart.com',
    'api.ebay.com',
    'openapi.etsy.com',
    'api.kroger.com',
    'redsky.target.com',
  ]) {
    assert.equal(
      compileSrc.includes(`'${forbidden}'`),
      false,
      `Rule 7 violation: ${forbidden} must not be added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`,
    );
  }
});

test('Wave 2D Category P: All 14 fixtures pass positive, RequestTracer edgefetch.adapter_id (scrape & extract), and >=4 negative checks', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_retail_test_master_key_32c!';
  const vault = createMemoryVaultStore();
  for (const pid of KEYED_RETAIL_IDS) {
    await vault.setApiKey({
      userId: 'retail-user-1',
      provider: pid,
      apiKey: `secret_key_${pid}_9911`,
      vaultMasterKey: masterKey,
    });
  }

  for (const slug of WAVE2D_RETAIL_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as RetailFixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    assert.notEqual(fx.mode, 'detect-only', `${slug} fixture must not use retired detect-only mode`);

    if (fx.mode === 'twin') {
      const twin = resolveSiteExtractorTwin(fx.inputUrl);
      assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }

      const contentType = slug === 'google-shopping-feed' || slug === 'product-feed-discovery' ? 'application/xml' : 'application/json';
      const out = twin.formatTwin(fx.mockPayload!, fx.inputUrl, noopHtmlToMd);
      assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
      if (fx.expectTitleIncludes) {
        assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes ?? []) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      if (out.records) {
        assert.ok(out.records.length <= 25, `${slug}: records[] exceeds 25`);
      }

      if (KEYED_RETAIL_IDS.has(slug)) {
        const secret = `secret_key_${slug}_9911`;
        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
        await scTracer.withSpan('edgefetch.scrape', async () => {
          scRes = await executeScrapeCall({
            payload: { url: fx.inputUrl, formats: ['markdown', 'records'], maxAgeMs: 600_000, discoverLlmsTxt: false },
            env: {
              ARTIFACTS: bucket,
              API_KEY_VAULT_MASTER_KEY: masterKey,
              SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
                const u = String(input);
                if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
                return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': contentType } });
              }) as typeof fetch,
            } as never,
            userId: 'retail-user-1',
            apiKeyVaultStore: vault,
            tracer: scTracer,
            executeHubFetch: async () => {
              throw new Error(`${slug}: keyed twin must use fetchWithOfficialApiKey, not overflow`);
            },
          });
        });
        assert.equal(scRes.status, 200, `${slug} scrape failed: ${JSON.stringify(scRes.body)}`);
        assert.equal(scRes.body.extractorId, slug);
        assert.equal(scRes.body.visibility, 'private');
        assert.equal(JSON.stringify(scRes.body).includes(secret), false);
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
        await exTracer.withSpan('edgefetch.extract', async () => {
          exRes = await executeExtractCall({
            payload: { urls: [fx.inputUrl] },
            env: {
              ARTIFACTS: bucket,
              API_KEY_VAULT_MASTER_KEY: masterKey,
              SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
                const u = String(input);
                if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
                return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': contentType } });
              }) as typeof fetch,
            } as never,
            userId: 'retail-user-1',
            apiKeyVaultStore: vault,
            tracer: exTracer,
            executeHubFetch: async () => {
              throw new Error(`${slug}: keyed extract must use fetchWithOfficialApiKey`);
            },
          });
        });
        assert.equal(exRes.status, 200);
        assert.equal(JSON.stringify(exRes.body).includes(secret), false);
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);
      } else {
        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
        await scTracer.withSpan('edgefetch.scrape', async () => {
          scRes = await executeScrapeCall({
            payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
            env: {},
            tracer: scTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [{ id: req.id, url: fx.expectedFetchUrl || fx.inputUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
                }),
              };
            },
          });
        });
        assert.equal(scRes.status, 200);
        assert.equal(scRes.body.extractorId, slug);
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
        await exTracer.withSpan('edgefetch.extract', async () => {
          exRes = await executeExtractCall({
            payload: { urls: [fx.inputUrl] },
            env: {},
            tracer: exTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [{ id: req.id, url: fx.expectedFetchUrl || fx.inputUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
                }),
              };
            },
          });
        });
        assert.equal(exRes.status, 200);
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);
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
      continue;
    }

    // fx.mode === 'html'
    const postOut = postExtractHtml(fx.mockPayload!, fx.inputUrl, '');
    assert.ok(postOut && postOut.extractorId === slug, `${slug}: post_extract_html (Go WASM) failed`);
    for (const needle of fx.expectMarkdownIncludes ?? []) {
      assert.ok(postOut.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
    }
    if (postOut.records) {
      assert.ok(postOut.records.length <= 25, `${slug}: records[] exceeds 25`);
    }

    const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
    await scTracer.withSpan('edgefetch.scrape', async () => {
      scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
        env: {},
        tracer: scTracer,
        executeHubFetch: async (_target, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
            }),
          };
        },
      });
    });
    assert.equal(scRes.status, 200);
    assert.equal(scRes.body.extractorId, slug);
    assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

    const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
    await exTracer.withSpan('edgefetch.extract', async () => {
      exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl] },
        env: {},
        tracer: exTracer,
        executeHubFetch: async (_target, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
            }),
          };
        },
      });
    });
    assert.equal(exRes.status, 200);
    assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);

    for (const nc of fx.negativeCases) {
      const targetUrl = nc.finalUrl || fx.inputUrl;
      const negPost = postExtractHtml(nc.payload, targetUrl, '');
      assert.equal(negPost, null, `${slug}:${nc.name} must return null`);
    }

    if (fx.samsUrl && fx.mockSamsHtml) {
      const samsOut = postExtractHtml(fx.mockSamsHtml, fx.samsUrl, '');
      assert.ok(samsOut && samsOut.extractorId === slug && samsOut.markdown.includes('027736055883'));
    }
    if (fx.mockJsonLdHtml) {
      const ldOut = postExtractHtml(fx.mockJsonLdHtml, fx.inputUrl, '');
      assert.ok(ldOut && ldOut.extractorId === slug && ldOut.markdown.includes('Campus Lab Pullover Hoodie'));
    }
  }
});

test('Wave 2D Category P: Guardrails (#132 walmart zero HTML, #136 redsky ban, #137 low-rate JSON-LD only, #141 fitment, GTIN, <=25 cap, #143/#144 exclusions)', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #132 walmart: unconfigured -> 422 key_required, 0 requests to www.walmart.com or developer.api.walmart.com
  let walmartHits = 0;
  const walmartUnconf = await executeScrapeCall({
    payload: { url: 'https://www.walmart.com/ip/132000132', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => {
      walmartHits++;
      return { status: 200, via: 'hub:overflow', bodyText: JSON.stringify({ results: [] }) };
    },
  });
  assert.equal(walmartUnconf.status, 422);
  assert.equal(walmartUnconf.body.error, 'key_required');
  assert.equal(walmartHits, 0, '#132 walmart must NEVER fall back to www.walmart.com HTML');

  // 2. #136 target: redsky never twin-fetched (strictRobots + minIntervalMs >= 2000), empty shell returns non-active, live SSR HTML without JSON-LD succeeds
  assert.equal(classifyDetectOnly('https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?tcin=1000000076'), null);
  assert.equal(resolveSiteExtractorTwin('https://www.target.com/p/campus-lab/-/A-1000000076'), null);
  const redskyPol = resolveAdapterPolicyForUrl('https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?tcin=1000000076');
  assert.equal(redskyPol.strictRobots, true);
  assert.ok((redskyPol.minIntervalMs ?? 0) >= 2000);
  assert.equal(redskyPol.maxConcurrent, 1);

  const noLdTarget = await executeScrapeCall({
    payload: { url: 'https://www.target.com/p/no-jsonld/-/A-99999999', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: '<html><body><div id="root"></div></body></html>' }],
        }),
      };
    },
  });
  assert.notEqual(noLdTarget.body.contentState, 'active');

  // 3. #137 home-depot-lowes: low rate + concurrency + strictRobots + JSON-LD Product only
  const hdPol = resolveAdapterPolicyForUrl('https://www.homedepot.com/p/Milwaukee-M18-FUEL/320326137');
  assert.ok((hdPol.minIntervalMs ?? 0) >= 3000, 'home-depot-lowes minIntervalMs must be >= 3000');
  assert.equal(hdPol.maxConcurrent, 1, 'home-depot-lowes maxConcurrent must be 1');
  assert.equal(hdPol.strictRobots, true, 'home-depot-lowes strictRobots must be true');
  assert.equal(
    postExtractHtml(
      '<html><head><title>Drill</title><script type="application/ld+json">{"@type":"WebPage","name":"Drill"}</script></head><body><h1>Drill</h1></body></html>',
      'https://www.lowes.com/pd/drill/12345',
      '',
    ),
    null,
    '#137 must ignore non-Product DOM/WebPage JSON-LD',
  );
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Power Tools</title></head><body><h1>Power Tools</h1><p>No Product JSON-LD present.</p></body></html>',
      'https://www.homedepot.com/p/Milwaukee-M18-FUEL-Hammer-Drill-2904-20/320326137',
      '',
    ),
    null,
    '#137 must ignore non-Product DOM without JSON-LD',
  );

  // 4. #141 auto-parts-fitment: explicit {year, make, model, engine} + sku + strict GTIN
  const apFx = JSON.parse(readFileSync(resolveAdapterFixturePath('auto-parts-fitment'), 'utf8')) as RetailFixture;
  const apOut = postExtractHtml(apFx.mockPayload!, apFx.inputUrl, '');
  assert.ok(apOut && apOut.records && apOut.records.length >= 1);
  const prod0 = apOut.records[0] as { sku?: string; gtin?: string; fitment?: { year?: string; make?: string; model?: string; engine?: string } };
  assert.equal(prod0.sku, 'DG1410');
  assert.equal(prod0.gtin, '012345678905');
  assert.deepEqual(prod0.fitment, {
    year: '2022',
    make: 'Toyota',
    model: 'Tacoma',
    engine: '3.5L V6',
  });

  // 5. Strict 8/12/13/14 GTIN validation & <= 25 records cap across Google Shopping Feed
  const gmcTwin = resolveSiteExtractorTwin('https://shoppingfeed.example.com/feeds/google-merchant.xml');
  assert.ok(gmcTwin);
  const gmcItems: string[] = [];
  for (let i = 1; i <= 30; i++) {
    const gtin = i === 1 ? '0123456789012' : i === 2 ? '123456789' : i === 3 ? 'ABCDEF123456' : '12345678901';
    gmcItems.push(
      `<item><g:id>GMC-${i}</g:id><title>Item ${i}</title><link>https://shoppingfeed.example.com/p/${i}</link><g:price>19.99 USD</g:price><g:gtin>${gtin}</g:gtin></item>`,
    );
  }
  const gmcDoc = gmcTwin.formatTwin(
    `<?xml version="1.0"?><rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel><title>Catalog</title>${gmcItems.join('')}</channel></rss>`,
    'https://shoppingfeed.example.com/feeds/google-merchant.xml',
    noopHtmlToMd,
  );
  assert.ok(gmcDoc && gmcDoc.records);
  assert.equal(gmcDoc.records.length, 25, '#143 must cap records[] at <= 25');
  assert.equal((gmcDoc.records[0] as { gtin?: string }).gtin, '0123456789012');
  assert.equal((gmcDoc.records[1] as { gtin?: string }).gtin, undefined, '9-digit GTIN must be rejected');
  assert.equal((gmcDoc.records[2] as { gtin?: string }).gtin, undefined, 'hex GTIN must be rejected');
  assert.equal((gmcDoc.records[3] as { gtin?: string }).gtin, undefined, '11-digit GTIN must be rejected');
  assert.equal(
    gmcTwin.formatTwin(
      '<?xml version="1.0"?><rss xmlns:g="http://base.google.com/ns/1.0"><channel><title>Jobs</title><item><title>Engineer</title><g:employer>Acme</g:employer></item></channel></rss>',
      'https://shoppingfeed.example.com/feeds/google-merchant.xml',
      noopHtmlToMd,
    ),
    null,
    '#143 must reject SAP RMK job feeds containing g:employer',
  );

  // 6. #143/#144 zero route hijacking on excluded feed/job/news hosts
  for (const excludedUrl of [
    'https://feeds.npr.org/1001/rss.xml',
    'https://www.pbs.org/newshour/feeds/rss/headlines',
    'https://www.prnewswire.com/rss/news-releases-list.rss',
    'https://www.businesswire.com/portal/site/home/news/rss/',
    'https://www.globenewswire.com/RssFeed/orgclass/1/feedTitle/GlobeNewswire',
    'https://medium.com/feed/@edgefetch',
    'https://ghost.org/feed/',
    'https://buttondown.com/feeds/demo.xml',
    'https://rss.beehiiv.com/feeds/demo.xml',
    'https://milkroad.beehiiv.com/feed',
    'https://wordpress.org/news/feed/',
    'https://wordpress.org/feed/',
    'https://weworkremotely.com/remote-jobs.rss',
    'https://bicycleretailer.com/rss.xml',
    'https://earthquake.usgs.gov/feeds/v1.0/summary/all_day.atom',
    'https://api.nasa.gov/feeds/neo.xml',
    'https://recruiting.paylocity.com/recruiting/api/feed/jobs/abc',
  ]) {
    const t = resolveSiteExtractorTwin(excludedUrl);
    assert.notEqual(t?.id, 'google-shopping-feed', `#143 hijacked ${excludedUrl}`);
    assert.notEqual(t?.id, 'product-feed-discovery', `#144 hijacked ${excludedUrl}`);
  }

  // 7. #144 product-feed-discovery rejects SAP RMK job feeds containing g:employer / g:job_title
  const pfdTwin = resolveSiteExtractorTwin('https://www.gymshark.com/feed/');
  assert.ok(pfdTwin);
  assert.equal(
    pfdTwin.formatTwin(
      '<?xml version="1.0"?><rss xmlns:g="http://base.google.com/ns/1.0"><channel><title>Jobs</title><item><title>Engineer</title><g:employer>Acme</g:employer><g:job_title>Engineer</g:job_title></item></channel></rss>',
      'https://www.gymshark.com/feed/',
      noopHtmlToMd,
    ),
    null,
    '#144 must reject SAP RMK job feeds containing g:employer / g:job_title',
  );
});

test('Wave 2D Category P: End-to-end negativeCases (all 14 fixtures) & P0/P1 regressions (#132 walmart, #133 ebay, #136 target ld&#x2B;json)', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_retail_e2e_neg_master_key_32!';
  const vault = createMemoryVaultStore();
  for (const pid of KEYED_RETAIL_IDS) {
    await vault.setApiKey({
      userId: 'retail-neg-user',
      provider: pid,
      apiKey: `neg_key_${pid}_1234`,
      vaultMasterKey: masterKey,
    });
  }

  // 1. All 14 fixtures' negativeCases end-to-end through BOTH executeScrapeCall and executeExtractCall
  for (const slug of WAVE2D_RETAIL_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as RetailFixture;
    const contentType =
      slug === 'google-shopping-feed' || slug === 'product-feed-discovery'
        ? 'application/xml'
        : fx.mode === 'twin'
          ? 'application/json'
          : 'text/html';

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const itemContentType = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;

      const hubMock = async (_target: unknown, body: string) => {
        const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
        const req = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-1',
                url: req?.url ?? fx.inputUrl,
                finalUrl: ncFinal,
                outcome: 'ok',
                status: ncStatus,
                contentType: itemContentType,
                body: nc.payload,
              },
            ],
          }),
        };
      };

      const safeFetchMock = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemContentType } });
      }) as typeof fetch;

      const envCfg = KEYED_RETAIL_IDS.has(slug)
        ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
        : ({} as never);

      const scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: envCfg,
        ...(KEYED_RETAIL_IDS.has(slug) ? { userId: 'retail-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active (status=${scRes.status})`,
      );

      const exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: envCfg,
        ...(KEYED_RETAIL_IDS.has(slug) ? { userId: 'retail-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active (status=${exRes.status})`,
      );
    }
  }

  // 2. #132 walmart zero HTML outbound requests across 200 API error JSON, renderMode=always, and non-/ip/ URLs
  {
    const err200Body = JSON.stringify({ errors: [{ code: 4002, message: 'Item not found' }] });
    let hubCalls = 0;
    const wmErrFetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(err200Body, { status: 200, headers: { 'content-type': 'application/json' } });
    }) as typeof fetch;

    const scErr200 = await executeScrapeCall({
      payload: { url: 'https://www.walmart.com/ip/132000132', discoverLlmsTxt: false, noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: wmErrFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart 200 API error JSON must NEVER fall back to www.walmart.com');
      },
    });
    assert.equal(hubCalls, 0);
    assert.notEqual(scErr200.body.contentState, 'active');

    const exErr200 = await executeExtractCall({
      payload: { urls: ['https://www.walmart.com/ip/132000132'], noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: wmErrFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart extract 200 API error JSON must NEVER fall back to www.walmart.com');
      },
    });
    assert.equal(hubCalls, 0);
    const exErrFirst = ((exErr200.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
    assert.notEqual(exErrFirst?.contentState, 'active');

    // renderMode: 'always' without key -> 422 key_required with 0 executeHubFetch calls
    const scAlwaysUnconf = await executeScrapeCall({
      payload: { url: 'https://www.walmart.com/ip/132000132', renderMode: 'always', discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart renderMode=always must NOT scrape www.walmart.com');
      },
    });
    assert.equal(scAlwaysUnconf.status, 422);
    assert.equal(scAlwaysUnconf.body.error, 'key_required');

    const exAlwaysUnconf = await executeExtractCall({
      payload: { urls: ['https://www.walmart.com/ip/132000132'], renderMode: 'always' },
      env: {},
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart extract renderMode=always must NOT scrape www.walmart.com');
      },
    });
    assert.equal(exAlwaysUnconf.status, 422);
    assert.equal(exAlwaysUnconf.body.error, 'key_required');
    assert.equal(hubCalls, 0);

    // renderMode: 'always' WITH key -> uses developer.api.walmart.com API twin, 0 calls to www.walmart.com / browser
    const wmFx = JSON.parse(readFileSync(resolveAdapterFixturePath('walmart'), 'utf8')) as RetailFixture;
    const scAlwaysConf = await executeScrapeCall({
      payload: { url: 'https://www.walmart.com/ip/132000132', renderMode: 'always', discoverLlmsTxt: false, noCache: true },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          return new Response(wmFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart configured renderMode=always must NOT launch browser or hit www.walmart.com');
      },
    });
    assert.equal(scAlwaysConf.status, 200);
    assert.equal(scAlwaysConf.body.extractorId, 'walmart');
    assert.equal(hubCalls, 0);

    // Non-/ip/ walmart.com URLs do not match the walmart API twin and are not blocked pre-fetch by detect_only
    for (const nonIpUrl of [
      'https://www.walmart.com/',
      'https://www.walmart.com/search?q=coffee',
      'https://walmart.com/browse/electronics/3944',
    ]) {
      assert.equal(classifyDetectOnly(nonIpUrl), null);
      assert.equal(resolveSiteExtractorTwin(nonIpUrl), null);
    }
    assert.equal(hubCalls, 0);
  }

  // 3. #133 ebay URL pipe `|` / `%7C` normalization enforces 422 key_required and blocks 302 without executeHubFetch fallback
  {
    const pipeApiUrl = 'https://api.ebay.com/buy/browse/v1/item/v1|133000133001|0';
    let ebayHubCalls = 0;

    const scPipeUnconf = await executeScrapeCall({
      payload: { url: pipeApiUrl, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay pipe URL unconfigured must return 422 key_required without executeHubFetch');
      },
    });
    assert.equal(scPipeUnconf.status, 422);
    assert.equal(scPipeUnconf.body.error, 'key_required');

    const exPipeUnconf = await executeExtractCall({
      payload: { urls: [pipeApiUrl] },
      env: {},
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay pipe URL extract unconfigured must return 422 key_required without executeHubFetch');
      },
    });
    assert.equal(exPipeUnconf.status, 422);
    assert.equal(exPipeUnconf.body.error, 'key_required');
    assert.equal(ebayHubCalls, 0);

    let redirectHit = false;
    const redirFetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      if (u.includes('evil.example.com')) {
        redirectHit = true;
        return new Response('leaked', { status: 200 });
      }
      return new Response(null, { status: 302, headers: { location: 'https://evil.example.com/steal' } });
    }) as typeof fetch;

    const scPipeRedir = await executeScrapeCall({
      payload: { url: pipeApiUrl, discoverLlmsTxt: false, noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: redirFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay 302 must NOT fall back to executeHubFetch');
      },
    });
    assert.notEqual(scPipeRedir.status, 200);
    assert.equal(redirectHit, false);

    const exPipeRedir = await executeExtractCall({
      payload: { urls: [pipeApiUrl], noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: redirFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay extract 302 must NOT fall back to executeHubFetch');
      },
    });
    assert.equal(((exPipeRedir.body as { results?: unknown[] }).results ?? []).length, 0);
    assert.equal(((exPipeRedir.body as { failedResults?: unknown[] }).failedResults ?? []).length, 1);
    assert.equal(redirectHit, false);
    assert.equal(ebayHubCalls, 0);
  }

  // 4. #136 target entity-encoded ld&#x2B;json succeeds in BOTH executeScrapeCall and executeExtractCall
  {
    const targetUrl = 'https://www.target.com/p/demo-coffee-maker/-/A-136000136';
    const targetEntityHtml =
      '<!doctype html><html><head><title>Target Demo Maker</title><script type="application/ld&#x2B;json">' +
      JSON.stringify({
        '@context': 'https://schema.org',
        '@type': 'Product',
        name: 'Target Demo Drip Coffee Maker',
        brand: { '@type': 'Brand', name: 'BrewCo' },
        sku: '136000136',
        offers: { '@type': 'Offer', price: '49.99', priceCurrency: 'USD', availability: 'https://schema.org/InStock' },
      }) +
      '</script></head><body><div id="root"></div></body></html>';

    const targetMock = async (_target: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: targetEntityHtml }],
        }),
      };
    };

    const scTarget = await executeScrapeCall({
      payload: { url: targetUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: targetMock,
    });
    assert.equal(scTarget.status, 200);
    assert.equal(scTarget.body.extractorId, 'target');
    assert.ok(String(scTarget.body.markdown).includes('Target Demo Drip Coffee Maker'));

    const exTarget = await executeExtractCall({
      payload: { urls: [targetUrl], noCache: true },
      env: {},
      executeHubFetch: targetMock,
    });
    assert.equal(exTarget.status, 200);
    const exTargetFirst = ((exTarget.body as { results?: Array<{ chunks?: Array<{ text?: string }> }> }).results ?? [])[0];
    assert.ok(exTargetFirst?.chunks?.some((c) => String(c.text).includes('Target Demo Drip Coffee Maker')));
  }
});
