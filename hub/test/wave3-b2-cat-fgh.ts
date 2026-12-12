import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer } from '../src/otel';

import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

export const WAVE3_B2_CAT_FGH_IDS = [
  'appfolio-listings',
  'pm-listing-widgets',
  'multifamily-portals',
  'idx-broker-showcase',
  'popmenu',
  'bentobox',
  'square-toast-menu',
  'schema-menu',
  'q4-ir',
  'ir-portal-pack',
  'company-newsrooms',
] as const;

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B2CatFGHTests(): void {
  test('Wave 3 B2 Categories F/G/H: All 11 adapters registered without detect-only stubs, PSL violations, or Rule 7 violations', () => {
    const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

    for (const id of WAVE3_B2_CAT_FGH_IDS) {
      const adapter = registered.get(id);
      assert.ok(adapter, `Missing Wave 3 B2 Cat F/G/H manifest: ${id}`);
      assert.notEqual(adapter.authMode, 'detect-only', `${id} must NEVER be detect-only`);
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
        `Collector validateSingleErrorEvent rejected adapterId: ${id}`,
      );
      assert.ok(adapter.exampleUrls.length >= 1, `${id} missing exampleUrls`);
    }

    // #251 appfolio-listings: strict_robots + min_interval_ms >= 10000 + max_concurrent: 1
    const afPolicy = resolveAdapterPolicyForUrl('https://lapmg.appfolio.com/listings');
    assert.equal(afPolicy.strictRobots, true);
    assert.ok((afPolicy.minIntervalMs ?? 0) >= 10000);
    assert.equal(afPolicy.maxConcurrent, 1);

    // #253 multifamily-portals: strict_robots (honors Disallow: /*.ashx)
    const mfPolicy = resolveAdapterPolicyForUrl('https://www.canvasatmidlothian.com/');
    assert.equal(mfPolicy.strictRobots, true);

    // #257 square-toast-menu: claims order.toasttab.com (never toasttab.com / *.toasttab.com / *.square.site)
    const sqToast = registered.get('square-toast-menu')!;
    assert.equal(sqToast.universalEngine, true);
    assert.ok(sqToast.domains.includes('order.toasttab.com'));
    assert.equal(sqToast.domains.includes('toasttab.com'), false);
    assert.equal(sqToast.domains.includes('www.toasttab.com'), false);
    assert.equal(sqToast.domains.includes('*.toasttab.com'), false);
    assert.equal(sqToast.domains.includes('*.square.site'), false);

    // dining-reservations retains www.toasttab.com without collision
    const dining = registered.get('dining-reservations')!;
    assert.ok(dining.domains.includes('www.toasttab.com'));

    // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS
    const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
    const crossBlockMatch = /APPROVED_CROSS_DOMAIN_TWIN_HOSTS\s*=\s*Object\.freeze\(\s*new Map\(\[([\s\S]*?)\]\)\s*\)/.exec(compileSrc);
    assert.ok(crossBlockMatch);
    for (const id of WAVE3_B2_CAT_FGH_IDS) {
      assert.equal(crossBlockMatch[1]!.includes(`'${id}'`), false, `Rule 7 violation: ${id} added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
    }
  });

  test('Wave 3 B2 Categories F/G/H: square-online yields on Square restaurant verticals and schema-menu does not hijack plain Restaurant', () => {
    // 1. Arbitrary unclaimed *.square.site restaurant menu resolves to square-toast-menu (not square-online)
    const sqRestaurantHtml =
      '<!doctype html><html><head><title>Online Menu | Arbitrary Bistro</title><meta property="og:site_name" content="Arbitrary Bistro"></head>' +
      '<body><!--square-online-featureflags--><div id="app"></div>' +
      '<script>window.__BOOTSTRAP_STATE__ = {"selectedVertical":"restaurant","verticalV4":"quick-serve-restaurant","squareMerchantId":"MLR1122","storeInfo":{"name":"Arbitrary Bistro","currency":"USD","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Online Menu","site_link":"/shop/online-menu/ABC123"}}}};</script></body></html>';
    const sqMenuOut = postExtractHtml(sqRestaurantHtml, 'https://arbitrary-bistro.square.site/shop/online-menu/ABC123', '');
    assert.equal(sqMenuOut?.extractorId, 'square-toast-menu');

    // 2. Non-restaurant Square Online storefront still resolves to square-online
    const sqRetailHtml =
      '<!doctype html><html><head><title>Gelato</title><meta property="og:site_name" content="Pesso\'s Ices"></head>' +
      '<body><!--square-online-featureflags--><div id="app"></div>' +
      '<script>window.__BOOTSTRAP_STATE__ = {"storeInfo":{"merchant_id":"M123","currency":"USD","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Gelato","site_link":"https://www.pessosices.com/shop/gelato/2"}}}};</script></body></html>';
    const sqRetailOut = postExtractHtml(sqRetailHtml, 'https://www.pessosices.com/product/ice-cream-gelato/92', '');
    assert.equal(sqRetailOut?.extractorId, 'square-online');

    // 3. #258 schema-menu yields on plain Restaurant JSON-LD without Menu/MenuSection/MenuItem/hasMenu
    const plainRestaurantHtml =
      '<!doctype html><html><head><title>Tartine Bakery</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Restaurant","name":"Tartine Bakery","servesCuisine":"Bakery"}</script></head><body><h1>Tartine</h1></body></html>';
    const plainOut = postExtractHtml(plainRestaurantHtml, 'https://tartinebakery.com/', '');
    assert.notEqual(plainOut?.extractorId, 'schema-menu');
  });

  test('Wave 3 B2 Categories F/G/H: All 11 golden fixtures pass positive, negative, and RequestTracer scrape/extract checks', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    for (const slug of WAVE3_B2_CAT_FGH_IDS) {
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

      if (fx.mode === 'twin') {
        const twin = resolveSiteExtractorTwin(fx.inputUrl);
        assert.ok(twin && (twin.id === slug || twin.id.startsWith(`${slug}-`)), `${slug}: expected twin for ${fx.inputUrl}`);
        if (fx.expectedFetchUrl) {
          assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: fetchUrl mismatch`);
        }
        const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
        assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
        for (const nc of fx.negativeCases) {
          if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
            assert.equal(
              isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
              false,
              `${slug}:${nc.name} redirect must be rejected`,
            );
          } else {
            const neg = twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd);
            assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
          }
        }
      } else {
        const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
        assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
        for (const nc of fx.negativeCases) {
          if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
            const isErrRedirect = isTwinRedirectedToErrorPage(fx.inputUrl, { finalUrl: nc.finalUrl });
            const negOut = postExtractHtml(nc.payload, nc.finalUrl, '');
            assert.ok(isErrRedirect || negOut === null, `${slug}:${nc.name} redirect/negative HTML must not be active`);
          } else {
            const negOut = postExtractHtml(nc.payload, fx.inputUrl, '');
            assert.equal(negOut, null, `${slug}:${nc.name} must return null`);
          }
        }
      }

      // End-to-end scrape & extract RequestTracer + non-active negative contentState checks
      const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
      const contentType = fx.mode === 'twin' ? (slug === 'q4-ir' ? 'application/json' : 'application/rss+xml') : 'text/html';

      const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
      await sTracer.withSpan('edgefetch.scrape', async () => {
        const res = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
          env: {},
          tracer: sTracer,
          executeHubFetch: async (_t, body) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
              }),
            };
          },
        });
        assert.equal(res.status, 200, `${slug} scrape failed`);
        assert.equal(res.body.extractorId, slug, `${slug} scrape extractorId mismatch`);
      });
      assert.equal(
        sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
        slug,
      );

      const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
      await eTracer.withSpan('edgefetch.extract', async () => {
        const res = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true },
          env: {},
          tracer: eTracer,
          executeHubFetch: async (_t, body) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
              }),
            };
          },
        });
        assert.equal(res.status, 200, `${slug} extract failed`);
      });
      assert.equal(
        eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
        slug,
      );

      for (const nc of fx.negativeCases) {
        const ncStatus = nc.status ?? 200;
        const ncFinal = nc.finalUrl || fetchUrl;
        const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;
        const hubMock = async (_target: unknown, body: string) => {
          const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
          const req = parsed.requests?.[0];
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [
                {
                  id: req?.id ?? 'neg-cat-fgh',
                  url: req?.url ?? fx.inputUrl,
                  finalUrl: ncFinal,
                  outcome: 'ok',
                  status: ncStatus,
                  contentType: itemCt,
                  body: nc.payload,
                },
              ],
            }),
          };
        };

        const scNeg = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        assert.notEqual(
          (scNeg.body as { contentState?: string }).contentState,
          'active',
          `scrape ${slug}:${nc.name} must not return contentState=active`,
        );

        const exNeg = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        const exFirst = ((exNeg.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
        assert.notEqual(
          exFirst?.contentState,
          'active',
          `extract ${slug}:${nc.name} must not return contentState=active`,
        );
      }
    }
  });
}
