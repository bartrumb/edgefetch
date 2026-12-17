import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { discoverPlatformCompanionTwin } from '../src/extractors/twin-companions';
import { RequestTracer } from '../src/otel';

import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

export const WAVE3_B2_CAT_I_IDS = [
  'shopify-storefront-graphql',
  'shopify-hydrogen',
  'recharge-bold-subscriptions',
  'shopify-filter-apps',
  'rebuy-searchanise',
  'aftership-tracking-page',
  'branded-tracking-pack',
  'gorgias-reamaze',
  'klaviyo-attentive-forms',
] as const;

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B2CatITests(): void {
  test('Wave 3 B2 Category I: All 9 Store Add-Ons registered in manifests and telemetry allowlists with Rule 7 & strict_robots compliance', () => {
    const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

    for (const id of WAVE3_B2_CAT_I_IDS) {
      const adapter = registered.get(id);
      assert.ok(adapter, `Missing Wave 3 B2 Cat I manifest: ${id}`);
      assert.equal(adapter.category, 'commerce-social', `${id} must use category: commerce-social`);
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

    // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS
    const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
    const crossBlockMatch = /APPROVED_CROSS_DOMAIN_TWIN_HOSTS\s*=\s*Object\.freeze\(\s*new Map\(\[([\s\S]*?)\]\)\s*\)/.exec(compileSrc);
    assert.ok(crossBlockMatch);
    for (const id of WAVE3_B2_CAT_I_IDS) {
      assert.equal(crossBlockMatch[1]!.includes(`'${id}'`), false, `Rule 7 violation: ${id} added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
    }

    // #267 aftership-tracking-page strict_robots: true mandatory
    const aftershipPolicy = resolveAdapterPolicyForUrl('https://nealsyardremedies.aftership.com/');
    assert.equal(aftershipPolicy.strictRobots, true, 'aftership-tracking-page must enforce strict_robots: true');
  });

  test('Wave 3 B2 Category I: page-key default ON + explicit opt-out and alphabetical non-preemption of shopify_html', () => {
    // 1. #262 shopify-storefront-graphql companion twin discovery (same-origin ch == ph, page-key gate)
    const gqlHtml =
      '<!doctype html><html><head><title>The Layering Collection</title>' +
      '<script>window.Shopify={shop:"henryrose.myshopify.com"};const storefrontAccessToken="c6f547549c3f539b991db94e4c0fb111";</script>' +
      '</head><body><h1>The Layering Collection</h1></body></html>';
    const twinOff = discoverPlatformCompanionTwin({
      rawHtml: gqlHtml,
      pageUrl: 'https://www.henryrose.com/products/the-layering-collection',
      allowPageKeyTwins: false,
    });
    assert.equal(twinOff.matched, false, 'shopify-storefront-graphql must honor allowPageKeyTwins: false');

    const twinDefault = discoverPlatformCompanionTwin({
      rawHtml: gqlHtml,
      pageUrl: 'https://www.henryrose.com/products/the-layering-collection',
    });
    assert.equal(twinDefault.matched, true);
    assert.equal(twinDefault.adapterId, 'shopify-storefront-graphql');
    assert.equal(twinDefault.fetchUrl, 'https://www.henryrose.com/api/2024-10/graphql.json');
    assert.equal(twinDefault.requiresPageKeyOptIn, true);

    // 2. Tokenless #262 Storefront API route + direct page-key route twins (#265, #266) default ON & opt-out false
    const sfPubTwin = resolveSiteExtractorTwin('https://henryrose.com/api/2025-07/graphql.json?handle=the-layering-collection');
    assert.ok(sfPubTwin && sfPubTwin.id === 'shopify-storefront-graphql');
    const pageKeyRouteUrls = [
      'https://services.mybcapps.com/bc-sf-filter/filter?shop=get-casely.myshopify.com&page=1&limit=5',
      'https://www.searchserverapi.com/getresults?apiKey=1Q7P8A7s4h&q=&output=json&maxResults=3',
    ];
    for (const u of pageKeyRouteUrls) {
      assert.ok(resolveSiteExtractorTwin(u), `page-key twin should default ON for ${u}`);
      assert.equal(resolveSiteExtractorTwin(u, { allowPageKeyTwins: false }), null, `page-key twin should honor false opt-out for ${u}`);
    }

    // 3. Alphabetical non-preemption: shopify PDP with Klaviyo & dormant Recharge must resolve to shopify, NOT Cat I add-ons
    const shopifyPdpHtml =
      '<!doctype html><html><head><title>The Layering Collection | Henry Rose</title>' +
      '<script src="https://cdn.shopify.com/s/files/1/app.js"></script>' +
      '<script async src="https://static.klaviyo.com/onsite/js/QwhQKT/klaviyo.js?company_id=QwhQKT"></script>' +
      '<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"The Layering Collection","offers":{"@type":"Offer","price":"45.00","priceCurrency":"USD"}}</script>' +
      '</head><body><h1>The Layering Collection</h1></body></html>';
    const pdpOut = postExtractHtml(
      shopifyPdpHtml,
      'https://www.henryrose.com/products/the-layering-collection',
      '',

    );
    assert.equal(pdpOut?.extractorId, 'shopify', 'Category I add-ons must NEVER preempt shopify_html on normal PDPs');

    // 4. #268 branded-tracking-pack must reject 1KB Route empty CSR shell
    const routeEmptyShell =
      '<!doctype html><html><head><title>Route Tracking</title><script defer src="https://tracking.route.com/static/js/main.js"></script></head>' +
      '<body><noscript>You need to enable JavaScript to run this app.</noscript><div id="root"></div></body></html>';
    assert.equal(
      postExtractHtml(routeEmptyShell, 'https://tracking.route.com/', ''),
      null,
      'Route 1KB empty CSR shell must return null',
    );

    // 5. #263 shopify-hydrogen must NOT match plain non-Shopify Remix apps
    const plainRemixHtml =
      '<!doctype html><html><head><title>Plain Remix Blog</title><script>window.__remixContext = {"basename":"/","state":{"loaderData":{"root":{"title":"Plain Remix App"}}}};</script></head><body><h1>Plain Remix Blog</h1></body></html>';
    assert.equal(
      postExtractHtml(plainRemixHtml, 'https://plain-remix.example.com/', ''),
      null,
      'Plain non-Shopify Remix app must not match shopify-hydrogen',
    );
  });

  test('Wave 3 B2 Category I: All 9 golden fixtures pass positive & >=4 negative checks (direct + end-to-end)', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    for (const slug of WAVE3_B2_CAT_I_IDS) {
      const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
        adapterId: string;
        mode: 'twin' | 'html';
        allowPageKeyTwins?: boolean;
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
        const twin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: fx.allowPageKeyTwins ?? true });
        assert.ok(twin && (twin.id === slug || twin.id.startsWith(`${slug}-`)), `${slug}: expected twin for ${fx.inputUrl}`);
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
      } else {
        const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
        assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
        if (fx.expectTitleIncludes) {
          assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
        }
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

      const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
      const contentType = fx.mode === 'twin' ? 'application/json' : 'text/html';

      const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
      await sTracer.withSpan('edgefetch.scrape', async () => {
        const res = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true, ...(fx.allowPageKeyTwins !== undefined ? { allowPageKeyTwins: fx.allowPageKeyTwins } : {}) },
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
        assert.equal(res.body.extractorId, slug, `${slug} extractorId mismatch`);
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(String(res.body.markdown).includes(needle), `${slug} scrape markdown missing "${needle}"`);
        }
      });
      assert.equal(
        sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
        slug,
      );

      const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
      await eTracer.withSpan('edgefetch.extract', async () => {
        const res = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true, ...(fx.allowPageKeyTwins !== undefined ? { allowPageKeyTwins: fx.allowPageKeyTwins } : {}) },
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
                  id: req?.id ?? 'neg-cat-i',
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
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true, ...(fx.allowPageKeyTwins !== undefined ? { allowPageKeyTwins: fx.allowPageKeyTwins } : {}) },
          env: {},
          executeHubFetch: hubMock,
        });
        assert.notEqual(
          (scNeg.body as { contentState?: string }).contentState,
          'active',
          `scrape ${slug}:${nc.name} must not return contentState=active`,
        );

        const exNeg = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true, ...(fx.allowPageKeyTwins !== undefined ? { allowPageKeyTwins: fx.allowPageKeyTwins } : {}) },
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
