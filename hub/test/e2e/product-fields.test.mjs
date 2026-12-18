// The product and json fields of a scrape reply.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { createHubInstance, createOutboundRouter, MAX_WASM_INPUT_BYTES, withFreshHub } from './harness.mjs';
import { SQUARESPACE } from './site-fixtures.mjs';

const over4Mib = (unit) => unit.repeat(Math.ceil((MAX_WASM_INPUT_BYTES + 64 * 1024) / unit.length));

function exactBytesJson(baseObj, padKey, targetBytes) {
  const probe = JSON.stringify({ ...baseObj, [padKey]: '' });
  const overhead = Buffer.byteLength(probe, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < json overhead ${overhead}`);
  }
  return JSON.stringify({ ...baseObj, [padKey]: 'x'.repeat(targetBytes - overhead) });
}
describe('product fields', () => {
  test('a relative JSON-LD url is resolved', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://l04-shop.example.com/cat/index.html',
      `<!doctype html><html><head><script type="application/ld+json">{"@type":"Product","name":"Aero Helmet","url":"/products/aero-helmet?color=red","offers":{"price":"129.00","priceCurrency":"USD"}}</script></head><body><h1>Aero Helmet</h1></body></html>`,
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://l04-shop.example.com/cat/index.html',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://l04-shop.example.com/products/aero-helmet?color=red');
    });
  });

  test('a javascript: url is replaced by the page URL', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://l04-xss.example.com/item',
      `<!doctype html><html><head><script type="application/ld+json">{"@type":"Product","name":"Safe Lock","url":"javascript:alert(1)","offers":{"price":"49.00","priceCurrency":"USD"}}</script></head><body><h1>Safe Lock</h1></body></html>`,
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://l04-xss.example.com/item',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://l04-xss.example.com/item');
    });
  });

  test('a relative og:url is resolved', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://l04-og.example.com/browse',
      `<!doctype html><html><head><meta property="og:title" content="Trail Light"/><meta property="og:url" content="/items/trail-light"/><meta property="product:price:amount" content="79.50"/><meta property="product:price:currency" content="USD"/></head><body><h1>Trail Light</h1></body></html>`,
    );
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://l04-og.example.com/browse',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://l04-og.example.com/items/trail-light');
      assert.equal(res.body.product?.price, 79.5);
    });
  });

  test('a Shopify page on its own domain fills product and json', async () => {
    const router = createOutboundRouter();
    router.html(
      'https://boutique.example.com/products/canvas-pack',
      `<!doctype html><html><head><title>Canvas Pack</title><script>window.Shopify = { shop: "boutique.myshopify.com" };</script></head><body><main><h1>Canvas Pack</h1><p>Durable waxed canvas pack.</p></main></body></html>`,
    );
    router.json('https://boutique.example.com/products/canvas-pack.json', {
      product: {
        id: 9001,
        title: 'Canvas Pack',
        handle: 'canvas-pack',
        vendor: 'Boutique',
        body_html: '<p>Durable waxed canvas pack.</p>',
        images: [{ src: 'https://cdn.example.com/canvas-pack.jpg' }],
        variants: [{ id: 101, title: 'Default', sku: 'CP-1', price: '149.00', available: true }],
      },
    });
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://boutique.example.com/products/canvas-pack',
        formats: [
          'markdown',
          'product',
          { type: 'json', schema: { type: 'object', properties: { sku: { type: 'string' }, price: { type: 'number' } } } },
        ],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.sku, 'CP-1');
      assert.equal(res.body.product?.price, 149);
      assert.equal(res.body.product?.brand, 'Boutique');
      assert.equal(res.body.product?.availability, 'InStock');
      assert.equal(res.body.json?.sku, 'CP-1');
    });
  });

  test('a Shopify API result fills product', async () => {
    const router = createOutboundRouter();
    router.json('https://boutique.myshopify.com/products/canvas-pack.json', {
      product: {
        id: 9001,
        title: 'Canvas Pack',
        handle: 'canvas-pack',
        vendor: 'Boutique',
        body_html: '<p>Durable waxed canvas pack.</p>',
        images: [{ src: 'https://cdn.example.com/canvas-pack.jpg' }],
        variants: [{ id: 101, title: 'Default', sku: 'CP-1', price: '149.00', available: true }],
      },
    });
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://boutique.myshopify.com/products/canvas-pack',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.sku, 'CP-1');
      assert.equal(res.body.product?.brand, 'Boutique');
      assert.equal(res.body.product?.price, 149);
    });
  });
});
describe('product field edge cases', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    router.text(
      (u) => u.hostname === 'custom-sh-t2.example.com' && u.pathname === '/collections/ebikes/products.json',
      '{"products":[{"id":1',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.status(
      (u) => u.hostname === 'woo-t2-2.example.com' && u.pathname === '/wp-json/wc/store/v1/products',
      404,
      JSON.stringify({ code: 'rest_no_route' }),
      { 'content-type': 'application/json' },
    );
    router.json(
      (u) => u.hostname === 'woo-t2-3.example.com' && u.pathname === '/wp-json/wc/store/v1/products',
      [],
    );
    router.json(
      (u) => u.hostname === 'woo-t2-4.example.com' && u.pathname === '/wp-json/wc/store/v1/products',
      [
        {
          id: 601,
          name: 'Tokyo Bell',
          slug: 'tokyo-bell',
          permalink: 'https://woo-t2-4.example.com/product/tokyo-bell/',
          sku: 'JPY-BELL-1',
          is_in_stock: true,
          prices: { price: '15000', regular_price: '15000', currency_code: 'JPY', currency_minor_unit: 0 },
        },
        {
          id: 602,
          name: 'US Mirror',
          slug: 'us-mirror',
          permalink: 'https://woo-t2-4.example.com/product/us-mirror/',
          sku: 'USD-MIR-2',
          is_in_stock: true,
          prices: { price: '2999', regular_price: '2999', currency_code: 'USD', currency_minor_unit: 2 },
        },
      ],
    );
    router.text(
      (u) => u.hostname === 'woo-t2-5.example.com' && u.pathname === '/wp-json/wc/store/v1/products',
      '[{"id":1',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );

    // Squarespace Commerce
    router.html(
      (u) => u.hostname === 'sq-t2-1.example.com' && u.pathname === '/shop' && !u.searchParams.has('format'),
      SQUARESPACE.shopHtml.replace(
        'Static = { SQUARESPACE_CONTEXT: { website: { id: "sq-site-1" } } };',
        'Static = {}; Static.SQUARESPACE_CONTEXT = { website: { id: "sq-site-1" } };',
      ),
    );
    router.status(
      (u) => u.hostname === 'sq-t2-1.example.com' && u.pathname === '/shop' && u.searchParams.get('format') === 'json-pretty',
      403,
      'Forbidden',
    );

    router.html(
      (u) => u.hostname === 'sq-t2-2.example.com' && u.pathname === '/about' && !u.searchParams.has('format'),
      '<!doctype html><html><head><title>About Us</title><script>Static={};Static.SQUARESPACE_CONTEXT={website:{id:"sq2"}};</script></head><body><main><h1>About Our Workshop</h1><p>Founded in 2018.</p></main></body></html>',
    );
    router.json(
      (u) => u.hostname === 'sq-t2-2.example.com' && u.pathname === '/about' && u.searchParams.get('format') === 'json-pretty',
      { collection: { title: 'About' } },
    );

    router.html(
      (u) => u.hostname === 'sq-t2-3.example.com' && u.pathname === '/shop/p/helmet' && !u.searchParams.has('format'),
      '<!doctype html><html><head><title>Helmet</title><script>Static={};Static.SQUARESPACE_CONTEXT={website:{id:"sq3"}};</script></head><body><main data-controller="ProductList"><h1>Commuter Helmet</h1><p>HTML fallback.</p></main></body></html>',
    );
    router.text(
      (u) => u.hostname === 'sq-t2-3.example.com' && u.pathname === '/shop/p/helmet' && u.searchParams.get('format') === 'json-pretty',
      '{bad',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );

    router.html(
      (u) => u.hostname === 'sq-t2-4.example.com' && u.pathname === '/shop/p/zero-price' && !u.searchParams.has('format'),
      '<!doctype html><html><head><title>Free Manual</title><script>Static={};Static.SQUARESPACE_CONTEXT={website:{id:"sq4"}};</script></head><body><main data-controller="ProductList"><h1>Free Manual</h1></main></body></html>',
    );
    router.json(
      (u) => u.hostname === 'sq-t2-4.example.com' && u.pathname === '/shop/p/zero-price' && u.searchParams.get('format') === 'json-pretty',
      {
        item: {
          id: 'sq-free-0',
          title: 'Free Manual',
          fullUrl: '/shop/p/zero-price',
          structuredContent: {
            variants: [{ sku: 'MAN-0', priceMoney: { value: '0.00', currency: 'USD' }, stock: { unlimited: true } }],
          },
        },
      },
    );

    router.html(
      (u) => u.hostname === 'sq-t2-5.example.com' && u.pathname === '/shop' && !u.searchParams.has('format'),
      '<!doctype html><html><head><title>SQ Shop Fallback</title><script>Static={};Static.SQUARESPACE_CONTEXT={website:{id:"sq5"}};</script></head><body><main data-controller="ProductList"><h1>SQ Shop Fallback</h1><p>Recovered HTML.</p></main></body></html>',
    );
    router.text(
      (u) => u.hostname === 'sq-t2-5.example.com' && u.pathname === '/shop' && u.searchParams.get('format') === 'json-pretty',
      exactBytesJson({ ...SQUARESPACE.shopJsonPretty }, 'padding', MAX_WASM_INPUT_BYTES + 1),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.xml(
      (u) => u.hostname === 'bc-t2-4.example.com' && u.pathname === '/xmlsitemap.php',
      '<urlset><url><loc>https://bc-t2-4.example.com/p1',
    );
    router.status(
      (u) => u.hostname === 'sfcc-t2-1.example.com' && u.pathname.includes('Product-Variation'),
      403,
      'WAF Blocked',
    );
    router.status(
      (u) => u.hostname === 'sfcc-t2-2.example.com' && u.pathname.includes('Product-Variation'),
      404,
      'Not Found',
    );
    router.json(
      (u) => u.hostname === 'sfcc-t2-3.example.com' && u.pathname.includes('Product-Variation'),
      { product: null },
    );
    router.json(
      (u) => u.hostname === 'sfcc-t2-4.example.com' && u.pathname.includes('Product-Variation'),
      {
        product: {
          id: 'SF-0',
          productName: 'Domane SL',
          price: { sales: { value: 3499.99, currency: 'USD' } },
          availability: { inStock: false, ats: 0 },
        },
      },
    );
    router.status((u) => u.hostname === 'mg-t2-2.example.com' && u.pathname.startsWith('/rest/V1/'), 401, 'Unauthorized');
    router.status('https://docs.sram.com/api/khub/maps', 404, 'Not Found');
    router.status('https://docs.sram.com/en-US/publications/pub404/missing', 404, '<html><body><h1>404 Not Found</h1></body></html>', {
      'content-type': 'text/html',
    });
    router.html(
      'https://docs.sram.com/en-US/publications/pub-huge/manual',
      `<!doctype html><html><head><title>Huge SRAM Manual</title></head><body><main class="ft-topic-content">${over4Mib('<p>torque spec row</p>')}</main></body></html>`,
    );
    router.html(
      'https://f14-t2-4.example.com/microdata-xss',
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

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('microdata cannot return javascript: or data: URLs', async () => {
    const res = await hub.scrape({
      url: 'https://f14-t2-4.example.com/microdata-xss',
      formats: ['product'],
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.product?.url, 'https://f14-t2-4.example.com/microdata-xss');
    assert.equal((res.body.product?.images ?? []).some((u) => u.startsWith('data:')), false);
  });
});
describe('product field edge cases (2)', () => {
  test('a ../ path with a fragment is resolved', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://l04-t2-1.example.com/cat/sub/page.html',
      '<!doctype html><html><head><script type="application/ld+json">{"@type":"Product","name":"Gravel Pro","url":"../bikes/gravel#frame","offers":{"price":"2100.00","priceCurrency":"USD"}}</script></head><body><h1>Gravel Pro</h1></body></html>',
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://l04-t2-1.example.com/cat/sub/page.html',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://l04-t2-1.example.com/cat/bikes/gravel#frame');
    });
  });

  test('a // url becomes https', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://l04-t2-2.example.com/shop/item',
      '<!doctype html><html><head><script type="application/ld+json">{"@type":"Product","name":"Hub Motor","url":"//l04-t2-2.example.com/p/123","offers":{"price":"399.00","priceCurrency":"USD"}}</script></head><body><h1>Hub Motor</h1></body></html>',
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://l04-t2-2.example.com/shop/item',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://l04-t2-2.example.com/p/123');
    });
  });

  test('a loopback url is replaced by the page URL', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://l04-t2-3.example.com/shop/ssrf-url',
      '<!doctype html><html><head><script type="application/ld+json">{"@type":"Product","name":"Safe Lock","url":"https://127.0.0.1/internal","offers":{"price":"49.00","priceCurrency":"USD"}}</script></head><body><h1>Safe Lock</h1></body></html>',
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://l04-t2-3.example.com/shop/ssrf-url',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.url, 'https://l04-t2-3.example.com/shop/ssrf-url');
    });
  });

  test('missing fields are filled without replacing the page\'s own', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://l04-t2-4.example.com/products/ebike',
      `<!doctype html><html><head><title>City E-Bike</title>
      <script>window.Shopify = { shop: "l04-t2-4.myshopify.com" };</script>
      <script type="application/ld+json">{"@type":"Product","name":"City E-Bike","sku":"EXPLICIT-SKU","offers":{"@type":"Offer","price":"1999.00","priceCurrency":"USD"}}</script>
      </head><body><main><h1>City E-Bike</h1></main></body></html>`,
    );
    r.json('https://l04-t2-4.example.com/products/ebike.json', {
      product: {
        id: 5001,
        title: 'City E-Bike',
        handle: 'ebike',
        vendor: 'AcmeCycles',
        body_html: '<p>Urban commuter.</p>',
        variants: [{ id: 1, title: 'Default', sku: 'TWIN-SKU', price: '2499.00', available: true }],
      },
    });
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://l04-t2-4.example.com/products/ebike',
        formats: ['product'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.sku, 'EXPLICIT-SKU');
      assert.equal(res.body.product?.price, 1999);
      assert.equal(res.body.product?.brand, 'AcmeCycles');
      assert.equal(res.body.product?.availability, 'InStock');
    });
  });

  test('a WooCommerce page without JSON-LD is filled from the Store API', async () => {
    const r = createOutboundRouter();
    r.html(
      'https://l04-t2-5.example.com/product/no-ld/',
      '<!doctype html><html><head><title>Woo Product</title><meta name="generator" content="WooCommerce 9.3.1"></head><body class="woocommerce single-product"><main><h1>Woo Product</h1></main></body></html>',
    );
    r.json(
      (u) => u.hostname === 'l04-t2-5.example.com' && u.pathname.startsWith('/wp-json/wc/store/v1/products'),
      {
        id: 77,
        name: 'Woo Product',
        slug: 'no-ld',
        permalink: 'https://l04-t2-5.example.com/product/no-ld/',
        sku: 'WC-55',
        brands: [{ name: 'WooBrand' }],
        is_in_stock: true,
        prices: { price: '49900', currency_code: 'USD', currency_minor_unit: 2 },
      },
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://l04-t2-5.example.com/product/no-ld/',
        formats: [
          'product',
          { type: 'json', schema: { type: 'object', properties: { sku: { type: 'string' }, brand: { type: 'string' } } } },
        ],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.product?.sku, 'WC-55');
      assert.equal(res.body.product?.price, 499);
      assert.equal(res.body.json?.sku, 'WC-55');
    });
  });
});
