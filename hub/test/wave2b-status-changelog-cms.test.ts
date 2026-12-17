import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { discoverPlatformCompanionTwin, scrubTwinUrlSecrets } from '../src/extractors/twin-companions';
import { executeScrapeCall } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

const WAVE2B_STATUS_CMS_IDS = [
  'status-page-pack',
  'changelog-roadmap-pack',
  'headless-cms-delivery',
  'hubspot-cms',
];

const noopHtmlToMd = () => ({ markdown: '', links: [] });

test('Wave 2B M2B-2 Status/Changelogs/CMS: All 4 adapter IDs registered and Rule 7 allowlists untouched', () => {
  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));
  for (const id of WAVE2B_STATUS_CMS_IDS) {
    const adapter = registered.get(id);
    assert.ok(adapter, `Missing Wave 2B M2B-2 manifest: ${id}`);
    assert.equal(adapter.universalEngine, true, `Expected universalEngine: true on ${id}`);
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

  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  assert.ok(compileSrc.includes("VALID_CATALOG_PLATFORMS = new Set(['shopify', 'woocommerce'])"));
  for (const forbidden of ['api.hubapi.com', 'cdn.contentful.com', 'api.storyblok.com', 'cdn.builder.io', '*.apicdn.sanity.io', '*.cdn.prismic.io', 'api.status.io']) {
    assert.equal(compileSrc.includes(`'${forbidden}'`), false, `Rule 7 violation: ${forbidden} must not be added to allowlists`);
  }
});

test('Wave 2B M2B-2 #56 status-page-pack: Instatus, Better Stack, Status.io soft-404 rejection, Cachet & Atlassian non-collision', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('status-page-pack'), 'utf8'));
  const res = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'sp', url: fx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
      }),
    }),
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'status-page-pack');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(String(res.body.markdown).includes(needle), `status-page-pack missing ${needle}`);
  }

  // Status.io HTTP 200 {"error":"status page not found"} MUST return null
  const sioTwin = resolveSiteExtractorTwin('https://status.gitlab.com/1.0/status/000000000000000000000000');
  assert.ok(sioTwin);
  assert.equal(sioTwin.formatTwin('{"error":"status page not found"}', 'https://status.gitlab.com/1.0/status/000000000000000000000000', noopHtmlToMd), null);

  // Instatus __next_error__ MUST return null
  assert.equal(
    postExtractHtml('<!doctype html><html id="__next_error__"><body>Application error: a client-side exception</body></html>', 'https://deno.instatus.com/', ''),
    null,
  );

  // Atlassian Statuspage /api/v2/* MUST NOT be hijacked
  const atTwin = resolveSiteExtractorTwin('https://www.githubstatus.com/api/v2/summary.json');
  assert.equal(atTwin?.id, 'atlassian-statuspage');
});

test('Wave 2B M2B-2 #57 changelog-roadmap-pack: Canny :undefined, Productboard, Headway, LaunchNotes & Beamer /loadMoreNews companion upgrade', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('changelog-roadmap-pack'), 'utf8'));
  const cannyRes = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
  assert.equal(cannyRes?.extractorId, 'changelog-roadmap-pack');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(cannyRes?.markdown.includes(needle), `Canny missing ${needle}`);
  }

  // Beamer empty .feature.mockup skeleton MUST NOT be emitted as HTML; instead companion upgrades same-origin to /loadMoreNews (text/html)
  const beamerSkeletonHtml = '<!doctype html><html><head><title>Beamer Changelog</title></head><body data-powered-by="Powered by Beamer - www.getbeamer.com"><script>var _changelogView = true; var _product_id = "mZXqptmd65"; var _language = "EN";</script><div class="feature mockup"><div class="featureDate"><div class="category"></div><span></span></div><h3 class="featureTitle"><a class="redirected"></a></h3><div class="featureContent"></div></div></body></html>';
  assert.equal(postExtractHtml(beamerSkeletonHtml, 'https://app.getbeamer.com/beamer/changelog', ''), null);

  const beamerNewsHtml = '<div class="feature" data-description-id="182023664" data-post-title="Search Filters"><div class="featureDate"><div class="category">Improvement</div><span>2026-11-22</span></div><h3 class="featureTitle"><a href="/p/1">Search Filters</a></h3><div class="featureContent"><p>Filter releases by tag.</p></div></div>';
  let calledLoadMore = false;
  const beamerScrapeRes = await executeScrapeCall({
    payload: { url: 'https://app.getbeamer.com/beamer/changelog', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawReq) => {
      const req = JSON.parse(rawReq);
      const u = String(req.requests[0].url);
      if (u.includes('/loadMoreNews')) {
        calledLoadMore = true;
        assert.equal(u, 'https://app.getbeamer.com/loadMoreNews?app_id=mZXqptmd65&language=EN&page=0');
        assert.equal(req.requests[0].kind, 'text');
        assert.equal(req.requests[0].accept, 'text/html');
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: 'bm', url: u, outcome: 'ok', status: 200, contentType: 'text/html', body: beamerNewsHtml }],
          }),
        };
      }
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'bm-page', url: u, outcome: 'ok', status: 200, contentType: 'text/html', body: beamerSkeletonHtml }],
        }),
      };
    },
  });
  assert.equal(calledLoadMore, true);
  assert.equal(beamerScrapeRes.status, 200);
  assert.equal(beamerScrapeRes.body.extractorId, 'changelog-roadmap-pack');
  assert.ok(String(beamerScrapeRes.body.markdown).includes('Search Filters'));
  assert.ok(String(beamerScrapeRes.body.markdown).includes('Filter releases by tag.'));
});

test('Wave 2B M2B-2 #59 headless-cms-delivery: page-key OFF fallback, single-page doc only, bulk rejection & Rule 7 ch==ph', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('headless-cms-delivery'), 'utf8'));

  // 1. Explicit opt-out (allowPageKeyTwins=false or EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false"): MUST NOT resolve twin; falls back cleanly to HTML/JSON-LD without leaking keys
  assert.equal(resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: false }), null);
  assert.equal(resolveSiteExtractorTwin(fx.inputUrl)?.id, 'headless-cms-delivery');
  const offDocUrl = 'https://www.sanity.io/docs/content-lake';
  const offHtml = '<!doctype html><html><head><title>Content Lake | Sanity</title><script id="page-key-config" type="application/json">{"provider":"sanity","apiKey":"sk_secret_59","endpoint":"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*[slug.current==%22content-lake%22][0]"}</script><script type="application/ld+json">{"@type":"TechArticle","headline":"Content Lake","articleBody":"<p>Sanity Content Lake HTML fallback.</p>"}</script></head><body><main><h1>Content Lake</h1><p>Sanity Content Lake HTML fallback.</p></main></body></html>';
  let offTwinCalls = 0;
  const offScrape = await executeScrapeCall({
    payload: { url: offDocUrl, formats: ['markdown'], allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, rawReq) => {
      const req = JSON.parse(rawReq);
      if (String(req.requests[0].url).includes('apicdn.sanity.io')) offTwinCalls++;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'san-off', url: offDocUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: offHtml }],
        }),
      };
    },
  });
  assert.equal(offTwinCalls, 0);
  assert.equal(offScrape.status, 200);
  assert.ok(String(offScrape.body.markdown).includes('Sanity Content Lake HTML fallback.'));
  assert.equal(String(offScrape.body.markdown).includes('sk_secret_59'), false);

  let envOffTwinCalls = 0;
  const envOffScrape = await executeScrapeCall({
    payload: { url: offDocUrl, formats: ['markdown'], discoverLlmsTxt: false },
    env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' },
    executeHubFetch: async (_t, rawReq) => {
      const req = JSON.parse(rawReq);
      if (String(req.requests[0].url).includes('apicdn.sanity.io')) envOffTwinCalls++;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'san-env-off', url: offDocUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: offHtml }],
        }),
      };
    },
  });
  assert.equal(envOffTwinCalls, 0);
  assert.equal(envOffScrape.status, 200);
  assert.ok(String(envOffScrape.body.markdown).includes('Sanity Content Lake HTML fallback.'));

  // 2. Opted in (allowPageKeyTwins=true): single-page doc resolves, bulk lists rejected, Rule 7 cross-origin blocked
  const onTwin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: true });
  assert.ok(onTwin);
  assert.equal(onTwin.id, 'headless-cms-delivery');
  assert.equal(onTwin.requiresPageKeyOptIn, true);

  for (const bulkUrl of [
    'https://cdn.contentful.com/spaces/s1/environments/master/entries?access_token=tok',
    'https://api.storyblok.com/v2/cdn/stories?token=tok',
    'https://cdn.builder.io/api/v3/content/docs?apiKey=tok',
    'https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D',
    'https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%20%26%26%20tags%5B0%5D%3D%3D%22news%22%5D',
    'https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D%5B0..50%5D%7Btitle%2Cbody%5B0%5D%7D',
    'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D',
    'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D&pageSize=10',
    'https://cms.example.com/api/articles',
    'https://shop.example.com/api/2024-01/graphql.json',
    'https://api.example.com/api/v5/users',
  ]) {
    assert.equal(resolveSiteExtractorTwin(bulkUrl, { allowPageKeyTwins: true }), null, `Bulk/non-CMS URL must be rejected: ${bulkUrl}`);
  }

  // Prismic UID / pageSize=1 and Strapi single-doc routes still resolve when allowPageKeyTwins=true
  assert.equal(
    resolveSiteExtractorTwin(
      'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.uid%2C%22hello%22)%5D%5D',
      { allowPageKeyTwins: true },
    )?.id,
    'headless-cms-delivery',
  );
  assert.equal(
    resolveSiteExtractorTwin(
      'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D&pageSize=1',
      { allowPageKeyTwins: true },
    )?.id,
    'headless-cms-delivery',
  );
  assert.equal(
    resolveSiteExtractorTwin('https://cms.example.com/api/articles/42', { allowPageKeyTwins: true })?.id,
    'headless-cms-delivery',
  );

  // Non-CMS GraphQL endpoint + {"data":{"shop":...}} payload MUST NOT be hijacked or mislabeled as Strapi
  const gqlScrape = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/api/2024-01/graphql.json', formats: ['markdown'], discoverLlmsTxt: false, allowPageKeyTwins: true },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{
          id: 'gql',
          url: 'https://shop.example.com/api/2024-01/graphql.json',
          outcome: 'ok',
          status: 200,
          contentType: 'application/json',
          body: '{"data":{"shop":{"name":"MyShop","description":"Storefront GraphQL"}}}',
        }],
      }),
    }),
  });
  assert.notEqual(gqlScrape.body.extractorId, 'headless-cms-delivery');

  // Cross-domain companion MUST be blocked under Rule 7 even with allowPageKeyTwins=true
  assert.equal(discoverPlatformCompanionTwin({ rawHtml: offHtml, pageUrl: offDocUrl, allowPageKeyTwins: true }).matched, false);
  // Secret query parameter scrubbed cleanly
  assert.equal(scrubTwinUrlSecrets('https://cdn.builder.io/api/v3/content/docs/123?apiKey=secret123').includes('secret123'), false);
});

test('Wave 2B M2B-2 #60 hubspot-cms: Same-origin HubDB JSON, HTML extraction & page_id:0 404 rejection', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('hubspot-cms'), 'utf8'));
  const res = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'hs', url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
      }),
    }),
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'hubspot-cms');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(String(res.body.markdown).includes(needle), `hubspot-cms missing ${needle}`);
  }

  // Same-origin HubDB v3 & v2 twin routes
  const v3Twin = resolveSiteExtractorTwin('https://www.hubspot.com/_hcms/api/hubdb/v3/tables/12345/rows');
  assert.equal(v3Twin?.id, 'hubspot-cms');
  const v2Twin = resolveSiteExtractorTwin('https://www.hubspot.com/hs/api/hubdb/v2/tables/12345/rows');
  assert.equal(v2Twin?.id, 'hubspot-cms');

  // page_id: 0 + empty <title> 404 rejected
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title></title><meta name="generator" content="HubSpot"><script>var hsVars = { page_id: 0 };</script></head><body><main><p>No view mapper</p></main></body></html>',
      'https://www.hubspot.com/nonexistent-page-999',
      '',
    ),
    null,
  );
});
