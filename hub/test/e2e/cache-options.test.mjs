// Scrape options that change the result must not share a cached page.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { createHubInstance, createOutboundRouter, withFreshHub } from './harness.mjs';
import {
  WOOCOMMERCE,
  SQUARESPACE,
  SFCC,
  SHOPWARE_MAGENTO,
  TERRAFORM,
  OSV,
  JSONFILTER_RECORDS,
} from './site-fixtures.mjs';
describe('cached pages and jsonFilter', () => {
  test('an unfiltered cached page is not served to a jsonFilter request', async () => {
    const router = createOutboundRouter();
    router.json('https://l01-a.example.com/roles.json', JSONFILTER_RECORDS);
    await withFreshHub({ router }, async (hub) => {
      const plain = await hub.scrape({
        url: 'https://l01-a.example.com/roles.json',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(plain.status, 200);
      assert.match(plain.body.markdown, /Sales Role Bravo/);

      const filtered = await hub.scrape({
        url: 'https://l01-a.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: 'team=Platform',
        discoverLlmsTxt: false,
      });
      assert.equal(filtered.status, 200);
      assert.equal(filtered.body.cached, false);
      assert.match(filtered.body.markdown, /Platform Role Alpha/);
      assert.equal(filtered.body.markdown.includes('Sales Role Bravo'), false);
    });
  });

  test('the same jsonFilter hits its own cached result', async () => {
    const router = createOutboundRouter();
    router.json('https://l01-b.example.com/roles.json', JSONFILTER_RECORDS);
    await withFreshHub({ router }, async (hub) => {
      const first = await hub.scrape({
        url: 'https://l01-b.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: 'team=Platform',
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);

      const second = await hub.scrape({
        url: 'https://l01-b.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: 'team=Platform',
        discoverLlmsTxt: false,
      });
      assert.equal(second.status, 200);
      assert.equal(second.body.cached, true);
      assert.match(second.body.markdown, /Platform Role Alpha/);
      assert.equal(second.body.markdown.includes('Sales Role Bravo'), false);
    });
  });

  test('two jsonFilter values never share a cached result', async () => {
    const router = createOutboundRouter();
    router.json('https://l01-c.example.com/roles.json', JSONFILTER_RECORDS);
    await withFreshHub({ router }, async (hub) => {
      const plat = await hub.scrape({
        url: 'https://l01-c.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: 'team=Platform',
        discoverLlmsTxt: false,
      });
      assert.equal(plat.status, 200);
      assert.equal(plat.body.markdown.includes('Sales Role Bravo'), false);

      const sales = await hub.scrape({
        url: 'https://l01-c.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: 'team=Sales',
        discoverLlmsTxt: false,
      });
      assert.equal(sales.status, 200);
      assert.equal(sales.body.cached, false);
      assert.match(sales.body.markdown, /Sales Role Bravo/);
      assert.equal(sales.body.markdown.includes('Platform Role Alpha'), false);
    });
  });

  test('a filtered scrape does not change the next unfiltered one', async () => {
    const router = createOutboundRouter();
    router.json('https://l01-d.example.com/roles.json', JSONFILTER_RECORDS);
    await withFreshHub({ router }, async (hub) => {
      const filtered = await hub.scrape({
        url: 'https://l01-d.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: 'team=Platform',
        discoverLlmsTxt: false,
      });
      assert.equal(filtered.status, 200);
      assert.equal(filtered.body.markdown.includes('Sales Role Bravo'), false);

      const plain = await hub.scrape({
        url: 'https://l01-d.example.com/roles.json',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(plain.status, 200);
      assert.match(plain.body.markdown, /Platform Role Alpha/);
      assert.match(plain.body.markdown, /Sales Role Bravo/);
    });
  });

  test('a blank jsonFilter counts as no filter', async () => {
    const router = createOutboundRouter();
    router.json('https://l01-e.example.com/roles.json', JSONFILTER_RECORDS);
    await withFreshHub({ router }, async (hub) => {
      const plain = await hub.scrape({
        url: 'https://l01-e.example.com/roles.json',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(plain.status, 200);

      const blankFilter = await hub.scrape({
        url: 'https://l01-e.example.com/roles.json',
        maxAgeMs: 600_000,
        jsonFilter: '   ',
        discoverLlmsTxt: false,
      });
      assert.equal(blankFilter.status, 200);
      assert.equal(blankFilter.body.cached, true);
      assert.match(blankFilter.body.markdown, /Sales Role Bravo/);
    });
  });
});
describe('jsonFilter cache keys', () => {
  test('two filters are both fetched', async () => {
    const r = createOutboundRouter();
    r.json('https://l01-t2-1.example.com/items.json', [
      { name: 'Lock', price: 45 },
      { name: 'Motor', price: 450 },
    ]);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://l01-t2-1.example.com/items.json',
        jsonFilter: 'price=45',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://l01-t2-1.example.com/items.json',
        jsonFilter: 'price!=45',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r1.body.cached, false);
      assert.match(r1.body.markdown, /Lock/);
      assert.equal(r1.body.markdown.includes('Motor'), false);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.match(r2.body.markdown, /Motor/);
      assert.equal(r2.body.markdown.includes('Lock'), false);
      assert.equal(r.countRequests('l01-t2-1.example.com', '/items.json'), 2);
    });
  });

  test('a filter of spaces shares the unfiltered cache entry', async () => {
    const r = createOutboundRouter();
    r.json('https://l01-t2-2.example.com/items.json', [{ name: 'Lock', price: 45 }]);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://l01-t2-2.example.com/items.json',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://l01-t2-2.example.com/items.json',
        jsonFilter: '   ',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r1.body.cached, false);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, true);
      assert.equal(r.countRequests('l01-t2-2.example.com', '/items.json'), 1);
    });
  });

  test('an unfiltered scrape does not reach a filtered request', async () => {
    const r = createOutboundRouter();
    r.json('https://l01-t2-3.example.com/items.json', [
      { name: 'Lock', price: 45 },
      { name: 'Motor', price: 450 },
    ]);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://l01-t2-3.example.com/items.json',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://l01-t2-3.example.com/items.json',
        jsonFilter: 'price=45',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.equal(r2.body.markdown.includes('Motor'), false);
    });
  });

  test('noCache with a filter fetches again', async () => {
    const r = createOutboundRouter();
    let hit = 0;
    r.route('https://l01-t2-4.example.com/items.json', (_u, _req, MfRes) => {
      hit++;
      return new MfRes(JSON.stringify([{ name: hit === 1 ? 'Lock V1' : 'Lock V2', price: 45 }]), {
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
      });
    });
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://l01-t2-4.example.com/items.json',
        jsonFilter: 'price=45',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://l01-t2-4.example.com/items.json',
        jsonFilter: 'price=45',
        maxAgeMs: 60_000,
        noCache: true,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.match(r2.body.markdown, /Lock V2/);
      assert.equal(r.countRequests('l01-t2-4.example.com', '/items.json'), 2);
    });
  });

  test('a redacted, filtered page has its own cache entry', async () => {
    const r = createOutboundRouter();
    r.json('https://l01-t2-5.example.com/items.json', [{ name: 'Lock', price: 45, email: 'bob@example.com' }]);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://l01-t2-5.example.com/items.json',
        jsonFilter: 'price=45',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://l01-t2-5.example.com/items.json',
        jsonFilter: 'price=45',
        maxAgeMs: 60_000,
        redactPii: true,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.equal(r2.body.markdown.includes('bob@example.com'), false);
    });
  });
});
describe('options together', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Shopify custom-domain product HTML + .json twin
    router.html(
      'https://voltride-t3.example.com/products/apex-commuter-500',
      `<!doctype html><html><head><title>Apex Commuter 500</title><script>window.Shopify = { shop: "voltride-t3.myshopify.com", currency: { active: "USD" } };</script></head><body><main><h1>Apex Commuter 500</h1><p>500W hub motor commuter e-bike.</p></main></body></html>`,
    );

    // WooCommerce custom-domain product HTML + Store API with PII
    const wcProdWithPii = {
      ...WOOCOMMERCE.storeProductsUsd[0],
      permalink: 'https://rideshop-t3.example.com/product/city-cruiser-st/',
      short_description: '<p>Lightweight urban step-through e-bike. Support: support@rideshop.example.com or 555-867-5309.</p>',
    };
    router.html(
      'https://rideshop-t3.example.com/product/city-cruiser-st/',
      `<!doctype html><html><head><title>City Cruiser ST - RideShop</title><meta name="generator" content="WooCommerce 9.3.1"></head><body class="single-product woocommerce"><main><h1>City Cruiser ST</h1><p>Urban commuter bike. Email support@rideshop.example.com or call 555-867-5309.</p></main></body></html>`,
    );
    router.json(
      (u) => u.hostname === 'rideshop-t3.example.com' && u.pathname === '/wp-json/wc/store/v1/products',
      [wcProdWithPii],
    );

    // Squarespace product with PII + ?format=json-pretty
    const sqProdWithPii = {
      item: {
        ...SQUARESPACE.productJsonPretty.item,
        body: '<p>Chromoly steel front cargo rack. Call 555-234-5678 or email orders@urbancycle-t3.example.com.</p>',
      },
    };
    router.json('https://urbancycle-t3.example.com/shop/p/porteur-front-rack?format=json-pretty', sqProdWithPii);
    router.json(
      (u) => u.hostname === 'bikes-t3.example.com' && u.pathname.includes('Product-Variation'),
      SFCC.productVariationJson,
    );

    // Shopware 6 & Magento 2 with PII
    const shopwareWithPii = SHOPWARE_MAGENTO.shopware6Html.replace(
      '</tbody>',
      '<tr><th>Support</th><td>service@oem-t3.example.de</td></tr></tbody>',
    );
    const magentoWithPii = SHOPWARE_MAGENTO.magentoSwatchHtml
      .replace(
        '<h1>Magura MT7 Pro Disc Brake</h1>',
        '<h1>Magura MT7 Pro Disc Brake</h1><p>Tech desk: tech@parts-t3.example.com</p>',
      )
      .replace(
        '"currencyFormat": "$%s"',
        '"index": { "2001": { "93": "10" }, "2002": { "93": "11" } },\n            "currencyFormat": "$%s"',
      );
    router.html('https://oem-t3.example.de/supernova-m99-mini.html', shopwareWithPii);
    router.html('https://parts-t3.example.com/magura-mt7-pro.html', magentoWithPii);

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('redacted and raw pages are cached apart, and an identical request hits', async () => {
    const localRouter = createOutboundRouter();
    const contacts = [
      { id: 'c1', team: 'Eng', title: 'Alice Eng', description: 'Email alice@eng.example.com or call 555-111-2222.' },
      { id: 'c2', team: 'Sales', title: 'Bob Sales', description: 'Email bob@sales.example.com or call 555-333-4444.' },
    ];
    localRouter.json('https://l01-pii.example.com/contacts.json', contacts);
    await withFreshHub({ router: localRouter }, async (localHub) => {
      const first = await localHub.scrape({
        url: 'https://l01-pii.example.com/contacts.json',
        jsonFilter: 'team=Eng',
        redactPii: true,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);
      assert.equal(first.body.markdown.includes('alice@eng.example.com'), false);
      assert.equal(first.body.markdown.includes('bob@sales.example.com'), false);

      const unredacted = await localHub.scrape({
        url: 'https://l01-pii.example.com/contacts.json',
        jsonFilter: 'team=Eng',
        redactPii: false,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(unredacted.status, 200);
      assert.equal(unredacted.body.cached, false);
      assert.match(unredacted.body.markdown, /alice@eng\.example\.com/);

      const replay = await localHub.scrape({
        url: 'https://l01-pii.example.com/contacts.json',
        jsonFilter: 'team=Eng',
        redactPii: true,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(replay.status, 200);
      assert.equal(replay.body.cached, true);
      assert.equal(replay.body.markdown.includes('alice@eng.example.com'), false);
      assert.equal(localRouter.countRequests('l01-pii.example.com', '/contacts.json'), 2);
    });
  });

  test('formats and onlyMainContent are part of the cache key', async () => {
    const localRouter = createOutboundRouter();
    localRouter.json('https://l01-opts.example.com/catalog.json', [
      { id: 'p1', cat: 'ebike', name: 'Commuter 500', url: 'https://l01-opts.example.com/p1' },
      { id: 'p2', cat: 'helmet', name: 'Urban Lid', url: 'https://l01-opts.example.com/p2' },
    ]);
    await withFreshHub({ router: localRouter }, async (localHub) => {
      const r1 = await localHub.scrape({
        url: 'https://l01-opts.example.com/catalog.json',
        jsonFilter: 'cat=ebike',
        formats: ['markdown'],
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r1.body.cached, false);

      const r2 = await localHub.scrape({
        url: 'https://l01-opts.example.com/catalog.json',
        jsonFilter: 'cat=ebike',
        formats: ['markdown', 'links'],
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);

      const r3 = await localHub.scrape({
        url: 'https://l01-opts.example.com/catalog.json',
        jsonFilter: 'cat=ebike',
        onlyMainContent: false,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r3.status, 200);
      assert.equal(r3.body.cached, false);

      const r1Replay = await localHub.scrape({
        url: 'https://l01-opts.example.com/catalog.json',
        jsonFilter: 'cat=ebike',
        formats: ['markdown'],
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1Replay.status, 200);
      assert.equal(r1Replay.body.cached, true);
    });
  });

  test('includeTags and excludeTags are part of the cache key', async () => {
    const localRouter = createOutboundRouter();
    localRouter.html(
      'https://l01-tags.example.com/items.html',
      `<!doctype html><html><body><aside>Sidebar Noise</aside><article><h1>Main Article</h1><p>Battery cell thermal management guide.</p></article></body></html>`,
    );
    await withFreshHub({ router: localRouter }, async (localHub) => {
      const inc1 = await localHub.scrape({
        url: 'https://l01-tags.example.com/items.html',
        includeTags: ['article'],
        jsonFilter: 'team=Platform',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(inc1.status, 200);
      assert.equal(inc1.body.cached, false);
      assert.match(inc1.body.markdown, /Main Article/);
      assert.equal(inc1.body.markdown.includes('Sidebar Noise'), false);

      const exc1 = await localHub.scrape({
        url: 'https://l01-tags.example.com/items.html',
        excludeTags: ['aside'],
        jsonFilter: 'team=Platform',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(exc1.status, 200);
      assert.equal(exc1.body.cached, false);

      const incReplay = await localHub.scrape({
        url: 'https://l01-tags.example.com/items.html',
        includeTags: ['article'],
        jsonFilter: 'team=Platform',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(incReplay.status, 200);
      assert.equal(incReplay.body.cached, true);
    });
  });
});
describe('options together (2)', () => {

  test('extract skips the unfiltered cache when a filter is set', async () => {
    const router = createOutboundRouter();
    router.json('https://extract-l01.example.com/roles.json', JSONFILTER_RECORDS);
    router.json('https://api.osv.dev/v1/vulns/GHSA-jfh8-c2jp-5v3q', OSV.ghsaVulnJson(3));
    router.json('https://registry.terraform.io/v1/providers/hashicorp/random', TERRAFORM.providerJson);

    await withFreshHub({ router }, async (hub) => {
      const first = await hub.extract({
        urls: [
          'https://extract-l01.example.com/roles.json',
          'https://osv.dev/vulnerability/GHSA-jfh8-c2jp-5v3q',
          'https://registry.terraform.io/providers/hashicorp/random',
        ],
        maxAgeMs: 600_000,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.results.length, 3);

      const filtered = await hub.extract({
        urls: [
          'https://extract-l01.example.com/roles.json',
          'https://osv.dev/vulnerability/GHSA-jfh8-c2jp-5v3q',
          'https://registry.terraform.io/providers/hashicorp/random',
        ],
        jsonFilter: 'team=Platform',
        maxAgeMs: 600_000,
      });
      assert.equal(filtered.status, 200);
      const rolesItem = filtered.body.results.find((r) => r.url.includes('roles.json'));
      assert.ok(rolesItem, 'Expected roles.json result');
      assert.equal(rolesItem.cached, false);
      assert.match(JSON.stringify(rolesItem.chunks), /Platform Role Alpha/);
      assert.equal(JSON.stringify(rolesItem.chunks).includes('Sales Role Bravo'), false);
    });
  });
});
