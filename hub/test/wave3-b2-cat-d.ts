import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer } from '../src/otel';

import { executeScrapeCall, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

export const WAVE3_B2_CAT_D_IDS = [
  'schema-recipe',
  'schema-event',
  'schema-localbusiness',
  'schema-vehicle',
  'schema-faq-howto',
  'schema-dataset',
  'schema-software-app',
  'schema-medical',
] as const;

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B2CatDTests(): void {
  test('Wave 3 B2 Category D: All 8 Universal Schema.org adapters registered with universalEngine, telemetry IDs, and Rule 7 compliance', () => {
    const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

    for (const id of WAVE3_B2_CAT_D_IDS) {
      const adapter = registered.get(id);
      assert.ok(adapter, `Missing Wave 3 B2 Category D manifest: ${id}`);
      assert.equal(adapter.universalEngine, true, `${id} must set universalEngine: true`);
      assert.equal(adapter.authMode, 'html', `${id} must use auth_mode: html`);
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

    const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
    const crossBlockMatch = /APPROVED_CROSS_DOMAIN_TWIN_HOSTS\s*=\s*Object\.freeze\(\s*new Map\(\[([\s\S]*?)\]\)\s*\)/.exec(compileSrc);
    assert.ok(crossBlockMatch);
    for (const id of WAVE3_B2_CAT_D_IDS) {
      assert.equal(crossBlockMatch[1]!.includes(`'${id}'`), false, `Rule 7 violation: ${id} added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
    }
  });

  test('Wave 3 B2 Category D: Precedence & yield rules across reg.universal (FAQ/HowTo->Recipe, LocalBusiness->Product/Commerce, Vehicle VIN, Event host exclusions)', () => {
    // 1. schema-faq-howto (`f` < `r`) must yield to schema-recipe on Recipe + FAQPage @graph
    const recipeFaqHtml =
      '<!doctype html><html><head><title>Cookies</title><script type="application/ld+json">' +
      JSON.stringify({
        '@context': 'https://schema.org',
        '@graph': [
          {
            '@type': ['WebPage', 'FAQPage'],
            mainEntity: [{ '@type': 'Question', name: 'Why chill?', acceptedAnswer: { '@type': 'Answer', text: 'Less spread.' } }],
          },
          {
            '@type': 'Recipe',
            name: 'Chocolate Chip Cookies',
            recipeIngredient: ['2 cups flour', '1 cup chocolate chips'],
            recipeInstructions: [{ '@type': 'HowToStep', text: 'Bake at 350F.' }],
          },
        ],
      }) +
      '</script></head><body><h1>Chocolate Chip Cookies</h1></body></html>';
    const recipeOut = postExtractHtml(recipeFaqHtml, 'https://custom-baking.example.org/cookies', '');
    assert.equal(recipeOut?.extractorId, 'schema-recipe');

    // 2. schema-localbusiness must yield on Product / Shopify.shop so shopify_html claims /products/...
    const shopifyLbHtml =
      '<!doctype html><html><head><title>Canvas Tote</title><script>Shopify.shop = "demo.myshopify.com";</script>' +
      '<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"LocalBusiness","name":"Demo Store","telephone":"555-0100"},{"@type":"Product","name":"Canvas Tote","offers":{"@type":"Offer","price":"29.00","priceCurrency":"USD"}}]}</script>' +
      '</head><body><h1>Canvas Tote</h1></body></html>';
    const shopifyOut = postExtractHtml(shopifyLbHtml, 'https://demo-shop.example.com/products/canvas-tote', '');
    assert.notEqual(shopifyOut?.extractorId, 'schema-localbusiness');
    assert.notEqual(shopifyOut?.extractorId, 'schema-medical');

    // 3. schema-vehicle must omit invalid VINs containing I, O, or Q
    const badVinHtml =
      '<!doctype html><html><head><title>2023 Honda Civic</title><script type="application/ld+json">' +
      JSON.stringify({
        '@context': 'https://schema.org',
        '@type': ['Product', 'Car'],
        name: '2023 Honda Civic',
        vehicleIdentificationNumber: '1HGCM826I3A004352',
        brand: { '@type': 'Brand', name: 'Honda' },
        model: 'Civic',
        vehicleModelDate: '2023',
      }) +
      '</script></head><body><h1>2023 Honda Civic</h1></body></html>';
    const vehOut = postExtractHtml(badVinHtml, 'https://auto.example.com/listings/civic-2023', '');
    assert.equal(vehOut?.extractorId, 'schema-vehicle');
    assert.equal(vehOut?.markdown.includes('1HGCM826I3A004352'), false);
    assert.equal(Boolean(vehOut?.records?.[0]?.vin), false);

    // 4. schema-event must not match excluded ticketing hosts
    const excludedEvHtml =
      '<!doctype html><html><head><title>Event</title><script type="application/ld+json">' +
      JSON.stringify({ '@context': 'https://schema.org', '@type': 'Event', name: 'Tech Meetup', startDate: '2026-12-15T18:00:00Z' }) +
      '</script></head><body><h1>Tech Meetup</h1></body></html>';
    const ebOut = postExtractHtml(excludedEvHtml, 'https://www.eventbrite.com/e/tech-meetup-123456', '');
    assert.notEqual(ebOut?.extractorId, 'schema-event');
  });

  test('Wave 3 B2 Category D: All 8 golden fixtures pass positive, RequestTracer edgefetch.adapter_id, and >=4 negative checks', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    for (const slug of WAVE3_B2_CAT_D_IDS) {
      const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
        adapterId: string;
        mode: 'html';
        inputUrl: string;
        mockPayload: string;
        expectTitleIncludes?: string;
        expectMarkdownIncludes: string[];
        negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
      };
      assert.equal(fx.adapterId, slug);
      assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

      const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
      assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
      if (fx.expectTitleIncludes) {
        assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }

      const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
      let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
      await sTracer.withSpan('edgefetch.scrape', async () => {
        scRes = await executeScrapeCall({
          payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
          env: {},
          tracer: sTracer,
          executeHubFetch: async (_t, body) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
              }),
            };
          },
        });
      });
      assert.equal(scRes.status, 200, `${slug} scrape failed`);
      assert.equal(scRes.body.extractorId, slug);
      assert.equal(scRes.body.contentState, 'active');
      assert.equal(sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

      const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
      let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
      await eTracer.withSpan('edgefetch.extract', async () => {
        exRes = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true },
          env: {},
          tracer: eTracer,
          executeHubFetch: async (_t, body) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
              }),
            };
          },
        });
      });
      assert.equal(exRes.status, 200, `${slug} extract failed`);
      assert.equal(eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);

      for (const nc of fx.negativeCases) {
        const ncStatus = nc.status ?? 200;
        const ncFinal = nc.finalUrl || fx.inputUrl;
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          const isErrRedirect = isTwinRedirectedToErrorPage(fx.inputUrl, { finalUrl: nc.finalUrl });
          const negOut = postExtractHtml(nc.payload, nc.finalUrl, '');
          assert.ok(isErrRedirect || negOut === null, `${slug}:${nc.name} redirect/negative HTML must not match`);
        } else {
          const negOut = postExtractHtml(nc.payload, fx.inputUrl, '');
          assert.equal(negOut, null, `${slug}:${nc.name} must return null`);
        }

        const hubMock = async (_target: unknown, body: string) => {
          const req = (JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> }).requests?.[0];
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [
                {
                  id: req?.id ?? 'neg-cat-d',
                  url: req?.url ?? fx.inputUrl,
                  finalUrl: ncFinal,
                  outcome: 'ok',
                  status: ncStatus,
                  contentType: 'text/html',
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

  test('Wave 3 B2 Category D: schema-software-app yields on deep docs articles with site-wide SoftwareApplication JSON-LD', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    const fxDir = resolve('..', 'internal', 'extract', 'testdata', 'software_app');
    const docsHtml = readFileSync(resolve(fxDir, 'docs_subpage_site_root_jsonld.html'), 'utf8');
    const efSearchHtml = readFileSync(resolve(fxDir, 'edgefetch_concepts_search.html'), 'utf8');

    assert.equal(postExtractHtml(docsHtml, 'https://northstar-mesh.example/docs/routing-policies', ''), null);
    assert.equal(postExtractHtml(efSearchHtml, 'https://edgefetch.dev/concepts/search/', ''), null);

    const scRes = await executeScrapeCall({
      payload: { url: 'https://edgefetch.dev/concepts/search/', formats: ['markdown'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: 'https://edgefetch.dev/concepts/search/', outcome: 'ok', status: 200, contentType: 'text/html', body: efSearchHtml }],
          }),
        };
      },
    });
    assert.equal(scRes.status, 200);
    assert.equal(scRes.body.extractorId, undefined);
    assert.ok((scRes.body.wordCount as number) >= 650, `expected >= 650 words, got ${scRes.body.wordCount}`);
    assert.match(String(scRes.body.markdown ?? ''), /# How search works/);
    assert.match(String(scRes.body.markdown ?? ''), /## Providers are YAML manifests/);
    assert.match(String(scRes.body.markdown ?? ''), /## Measured accuracy/);
    assert.match(String(scRes.body.markdown ?? ''), /## Compared with open-source search gateways/);
  });
}
