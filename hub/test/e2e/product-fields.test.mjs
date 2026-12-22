// The product and json fields of a scrape reply.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { loadCapturedFixture } from '../helpers/captured-fixtures.mjs';
import { createOutboundRouter, withFreshHub } from './harness.mjs';

const shopifySudoHtml = loadCapturedFixture('shopify-xkcd-sudo-product-html');
const shopifySudoApi = loadCapturedFixture('shopify-xkcd-sudo-product-api');
const shopifySudoProduct = JSON.parse(shopifySudoApi.body).product;
const shopifyFirstVariant = shopifySudoProduct.variants[0];

const wcYithemesHtml = loadCapturedFixture('woocommerce-yithemes-product-html');
const wcYithemesApi = loadCapturedFixture('woocommerce-yithemes-product-api');
const wcYithemesProduct = JSON.parse(wcYithemesApi.body)[0];

/** Strip embedded JSON-LD, Shopify `var meta`, and OG/product meta tags from a real captured HTML page. */
function stripEmbeddedProductMeta(rawHtml) {
  return rawHtml
    .replace(/<script[^>]*type=["']application\/ld\+json["'][^>]*>[\s\S]*?<\/script>/gi, '')
    .replace(/<script[^>]*>[^<]*\bvar\s+meta\s*=[\s\S]*?<\/script>/gi, '')
    .replace(/<link[^>]*rel=["']canonical["'][^>]*>/gi, '')
    .replace(/<meta[^>]*property=["'](?:og:url|og:title|product:price:[^"']*|og:price:[^"']*)["'][^>]*>/gi, '');
}

/** Strip existing product metadata tags from a real captured HTML page and inject one test head snippet. */
function withTestProductHead(rawHtml, headSnippet) {
  return stripEmbeddedProductMeta(rawHtml).replace(/<\/head>/i, `${headSnippet}\n</head>`);
}

describe('product fields', () => {
  test('a relative JSON-LD url is resolved', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://store.xkcd.com/cat/index.html',
      withTestProductHead(
        shopifySudoHtml.body,
        `<script type="application/ld+json">{"@type":"Product","name":"Sudo","url":"/products/xkc-tshirt-00073-sudo?color=black","offers":{"price":"29.00","priceCurrency":"USD"}}</script>`,
      ),
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://store.xkcd.com/cat/index.html',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://store.xkcd.com/products/xkc-tshirt-00073-sudo?color=black');
    });
  });

  test('a javascript: url is replaced by the page URL', async () => {
    const router = createOutboundRouter();
    // Hostile URL sanitization input: javascript: scheme inside JSON-LD Product.url
    router.html(
      'https://hostile-xss-product.example.com/item',
      withTestProductHead(
        shopifySudoHtml.body,
        `<script type="application/ld+json">{"@type":"Product","name":"Safe Lock","url":"javascript:alert(1)","offers":{"price":"49.00","priceCurrency":"USD"}}</script>`,
      ),
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://hostile-xss-product.example.com/item',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://hostile-xss-product.example.com/item');
    });
  });

  test('a relative og:url is resolved', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://store.xkcd.com/browse',
      withTestProductHead(
        shopifySudoHtml.body,
        `<meta property="og:title" content="Sudo"/><meta property="og:url" content="/items/xkc-tshirt-00073-sudo"/><meta property="product:price:amount" content="29.00"/><meta property="product:price:currency" content="USD"/>`,
      ),
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://store.xkcd.com/browse',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://store.xkcd.com/items/xkc-tshirt-00073-sudo');
      assert.equal(res.body.product?.price, 29);
    });
  });

  test('a Shopify page on its own domain fills product and json', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://store.xkcd.com/products/xkc-tshirt-00073-sudo',
      stripEmbeddedProductMeta(shopifySudoHtml.body),
    );
    router.json('https://store.xkcd.com/products/xkc-tshirt-00073-sudo.json', JSON.parse(shopifySudoApi.body));
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://store.xkcd.com/products/xkc-tshirt-00073-sudo',
        formats: [
          'markdown',
          'product',
          { type: 'json', schema: { type: 'object', properties: { sku: { type: 'string' }, price: { type: 'number' } } } },
        ],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.ok(router.countRequests('store.xkcd.com', '/products/xkc-tshirt-00073-sudo.json') >= 1);
      assert.equal(res.body.product?.sku, shopifyFirstVariant.sku);
      assert.equal(res.body.product?.price, Number(shopifyFirstVariant.price));
      assert.equal(res.body.product?.currency, shopifyFirstVariant.price_currency);
      assert.equal(res.body.product?.brand, shopifySudoProduct.vendor);
      assert.equal(res.body.json?.sku, shopifyFirstVariant.sku);
    });
  });

  test('a Shopify API result fills product', async () => {
    const router = createOutboundRouter();
    router.json('https://xkcd-shop.myshopify.com/products/xkc-tshirt-00073-sudo.json', JSON.parse(shopifySudoApi.body));
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://xkcd-shop.myshopify.com/products/xkc-tshirt-00073-sudo',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.sku, shopifyFirstVariant.sku);
      assert.equal(res.body.product?.brand, shopifySudoProduct.vendor);
      assert.equal(res.body.product?.price, Number(shopifyFirstVariant.price));
    });
  });
});

describe('product field edge cases', () => {
  test('microdata cannot return javascript: or data: URLs', async () => {
    const router = createOutboundRouter();
    // Hostile URL sanitization input: javascript: and data: URLs inside schema.org/Product microdata
    router.html(
      'https://hostile-microdata-xss.example.com/microdata-xss',
      `<!doctype html><html><head><title>XSS Microdata Test</title></head><body><main itemscope itemtype="https://schema.org/Product">
        <h1 itemprop="name">Secure Lock</h1>
        <link itemprop="url" href="javascript:alert(1)" />
        <img itemprop="image" src="data:text/html,xss" alt="bad" />
        <div itemprop="offers" itemscope itemtype="https://schema.org/Offer">
          <meta itemprop="price" content="99.00" />
          <meta itemprop="priceCurrency" content="USD" />
        </div>
      </main></body></html>`,
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://hostile-microdata-xss.example.com/microdata-xss',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://hostile-microdata-xss.example.com/microdata-xss');
      assert.equal((res.body.product?.images ?? []).some((u) => u.startsWith('data:')), false);
    });
  });
});

describe('product field edge cases (2)', () => {
  test('a ../ path with a fragment is resolved', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://store.xkcd.com/cat/sub/page.html',
      withTestProductHead(
        shopifySudoHtml.body,
        `<script type="application/ld+json">{"@type":"Product","name":"Sudo","url":"../products/xkc-tshirt-00073-sudo#size","offers":{"price":"29.00","priceCurrency":"USD"}}</script>`,
      ),
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://store.xkcd.com/cat/sub/page.html',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://store.xkcd.com/cat/products/xkc-tshirt-00073-sudo#size');
    });
  });

  test('a // url becomes https', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://store.xkcd.com/shop/item',
      withTestProductHead(
        shopifySudoHtml.body,
        `<script type="application/ld+json">{"@type":"Product","name":"Sudo","url":"//store.xkcd.com/p/123","offers":{"price":"29.00","priceCurrency":"USD"}}</script>`,
      ),
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://store.xkcd.com/shop/item',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://store.xkcd.com/p/123');
    });
  });

  test('a loopback url is replaced by the page URL', async () => {
    const r = createOutboundRouter();
    // Hostile URL sanitization input: loopback address in JSON-LD Product.url
    r.html(
      'https://hostile-ssrf-product.example.com/shop/ssrf-url',
      withTestProductHead(
        shopifySudoHtml.body,
        `<script type="application/ld+json">{"@type":"Product","name":"Safe Lock","url":"https://127.0.0.1/internal","offers":{"price":"49.00","priceCurrency":"USD"}}</script>`,
      ),
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://hostile-ssrf-product.example.com/shop/ssrf-url',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://hostile-ssrf-product.example.com/shop/ssrf-url');
    });
  });

  test("missing fields are filled without replacing the page's own", async () => {
    const r = createOutboundRouter();
    r.html(
      'https://store.xkcd.com/products/xkc-tshirt-00073-sudo',
      withTestProductHead(
        shopifySudoHtml.body,
        `<script type="application/ld+json">{"@type":"Product","name":"Sudo","sku":"EXPLICIT-SKU","offers":{"@type":"Offer","price":"1999.00","priceCurrency":"USD"}}</script>`,
      ),
    );
    r.json('https://store.xkcd.com/products/xkc-tshirt-00073-sudo.json', JSON.parse(shopifySudoApi.body));
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://store.xkcd.com/products/xkc-tshirt-00073-sudo',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.ok(r.countRequests('store.xkcd.com', '/products/xkc-tshirt-00073-sudo.json') >= 1);
      assert.equal(res.body.product?.sku, 'EXPLICIT-SKU');
      assert.equal(res.body.product?.price, 1999);
      assert.equal(res.body.product?.currency, 'USD');
      assert.equal(res.body.product?.brand, shopifySudoProduct.vendor);
    });
  });

  test('a WooCommerce page without JSON-LD is filled from the Store API', async () => {
    const r = createOutboundRouter();
    const wcHtmlWithoutJsonLd = wcYithemesHtml.body.replace(
      /<script[^>]*type=["']application\/ld\+json["'][^>]*>[\s\S]*?<\/script>/gi,
      '',
    );
    r.html(
      'https://yithemes.com/product/yith-live-push-notifications-for-woocommerce/',
      wcHtmlWithoutJsonLd,
    );
    r.json(
      (u) => u.hostname === 'yithemes.com' && u.pathname.startsWith('/wp-json/wc/store/v1/products'),
      JSON.parse(wcYithemesApi.body),
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://yithemes.com/product/yith-live-push-notifications-for-woocommerce/',
        formats: [
          'product',
          { type: 'json', schema: { type: 'object', properties: { name: { type: 'string' }, price: { type: 'number' } } } },
        ],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      const expectedPrice = Number(wcYithemesProduct.prices.price) / 10 ** wcYithemesProduct.prices.currency_minor_unit;
      assert.equal(res.body.product?.price, expectedPrice);
      assert.equal(res.body.product?.availability, 'InStock');
      assert.equal(res.body.json?.price, expectedPrice);
      assert.ok(r.countRequests('yithemes.com', '/wp-json/wc/store/v1/products') >= 1);
    });
  });
});
