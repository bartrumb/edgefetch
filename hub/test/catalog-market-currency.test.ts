import assert from 'node:assert/strict';
import test from 'node:test';
import { type CatalogHubFetchParams, executeCatalogCall } from '../src/catalog';

// A Shopify store priced by market: the node reports the currency it was served in (from Shopify's cart_currency
// cookie) as `x-edgefetch-cart-currency`; the catalog records it, and a page in another currency stops the run.
function shopifyNode(currencyForPage: (page: number) => string, seen: string[]) {
  return async (args: CatalogHubFetchParams) => {
    const u = args.url;
    seen.push(u);
    const ok = (b: string, headers: Record<string, string> = {}) => ({ status: 200, body: { results: [{ id: '1', url: u, status: 200, outcome: 'ok', headers, body: b }] } });
    if (u.endsWith('/robots.txt')) return ok('User-agent: *\nAllow: /\n');
    if (u.includes('/products.json')) {
      const page = Number(new URL(u).searchParams.get('page') ?? '1');
      const products =
        page <= 2
          ? [{ id: page, title: `Board ${page}`, handle: `board-${page}`, vendor: 'V', product_type: 'T', variants: [{ id: page * 10, price: '1764.00', available: true }] }]
          : [];
      return ok(JSON.stringify({ products }), { 'x-edgefetch-cart-currency': currencyForPage(page), 'content-language': 'en-US' });
    }
    return ok('{}');
  };
}

test('catalog pins the Shopify market and records the currency the node saw', async () => {
  const seen: string[] = [];
  const out = await executeCatalogCall({
    payload: { url: 'https://market.example.com/', platform: 'shopify', country: 'us', maxPages: 5, pauseMs: 0, limit: 10 },
    env: {},
    executeHubFetch: shopifyNode(() => 'USD', seen),
  });
  assert.equal(out.status, 200);
  const body = out.body as { currency?: string; country?: string; records?: Array<{ variants: Array<{ currency?: string | null }> }> };
  assert.equal(body.currency, 'USD');
  assert.equal(body.country, 'US');
  const pageUrls = seen.filter((u) => u.includes('/products.json'));
  assert.ok(pageUrls.length >= 2, `pages: ${pageUrls.join(', ')}`);
  for (const u of pageUrls) assert.match(u, /[?&]country=US(&|$)/, u);
  assert.ok(!seen.some((u) => u.includes('/cart.js') || u.includes('/meta.json')), 'no separate currency probe once the node reported it');
  for (const r of body.records ?? []) for (const v of r.variants) assert.equal(v.currency, 'USD');
});

test('catalog stops instead of mixing currencies when the market changes mid-run', async () => {
  const out = await executeCatalogCall({
    payload: { url: 'https://market-flip.example.com/', platform: 'shopify', maxPages: 5, pauseMs: 0, limit: 10 },
    env: {},
    executeHubFetch: shopifyNode((page) => (page === 1 ? 'USD' : 'CAD'), []),
  });
  assert.equal(out.status, 200);
  const body = out.body as { reason?: string; currency?: string; products?: number };
  assert.equal(body.reason, 'currency_changed');
  assert.equal(body.currency, 'USD');
  assert.equal(body.products, 1);
});

test('catalog rejects a malformed country', async () => {
  const out = await executeCatalogCall({
    payload: { url: 'https://market.example.com/', country: 'USA' },
    env: {},
    executeHubFetch: async () => ({ status: 200, body: { results: [] } }),
  });
  assert.equal(out.status, 400);
  assert.equal((out.body as { error?: string }).error, 'invalid_country');
});

// A WooCommerce store names its currency on every product (`prices.currency_code`, prices in minor units). A currency
// switcher or a geo-priced page mid-run would mix currencies in one catalog, so the run stops there.
function wooNode(currencyForPage: (page: number) => string) {
  return async (args: CatalogHubFetchParams) => {
    const u = args.url;
    const ok = (b: string, headers: Record<string, string> = {}) => ({ status: 200, body: { results: [{ id: '1', url: u, status: 200, outcome: 'ok', headers, body: b }] } });
    if (u.endsWith('/robots.txt')) return ok('User-agent: *\nAllow: /\n');
    if (u.includes('/wp-json/wc/store/v1/products')) {
      const page = Number(new URL(u).searchParams.get('page') ?? '1');
      // A full first page (per_page=100) so the run reads page 2; page 2 is short, so it is the last.
      const count = page === 1 ? 100 : page === 2 ? 1 : 0;
      const products = Array.from({ length: count }, (_, i) => {
        const id = page * 1000 + i;
        return { id, name: `Fork ${id}`, slug: `fork-${id}`, prices: { price: '69900', regular_price: '69900', currency_code: currencyForPage(page), currency_minor_unit: 2 }, is_in_stock: true };
      });
      return ok(JSON.stringify(products), { 'x-edgefetch-cart-currency': 'CAD' });
    }
    return ok('{}');
  };
}

test('WooCommerce catalog records the Store API currency of every page', async () => {
  const out = await executeCatalogCall({
    payload: { url: 'https://woo-market.example.com/', platform: 'woocommerce', maxPages: 5, pauseMs: 0, limit: 10 },
    env: {},
    executeHubFetch: wooNode(() => 'EUR'),
  });
  assert.equal(out.status, 200);
  const body = out.body as { currency?: string; products?: number; records?: Array<{ variants: Array<{ currency?: string | null; price?: number | null }> }> };
  assert.equal(body.currency, 'EUR', 'the Shopify header is ignored on a WooCommerce store');
  assert.equal(body.products, 101);
  for (const r of body.records ?? []) {
    for (const v of r.variants) {
      assert.equal(v.currency, 'EUR');
      assert.equal(v.price, 699);
    }
  }
});

test('WooCommerce catalog stops instead of mixing currencies when the store switches mid-run', async () => {
  const out = await executeCatalogCall({
    payload: { url: 'https://woo-flip.example.com/', platform: 'woocommerce', maxPages: 5, pauseMs: 0, limit: 10 },
    env: {},
    executeHubFetch: wooNode((page) => (page === 1 ? 'EUR' : 'USD')),
  });
  assert.equal(out.status, 200);
  const body = out.body as { reason?: string; currency?: string; products?: number };
  assert.equal(body.reason, 'currency_changed');
  assert.equal(body.currency, 'EUR');
  assert.equal(body.products, 100);
});
