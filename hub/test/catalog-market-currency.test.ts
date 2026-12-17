import assert from 'node:assert/strict';
import test from 'node:test';
import { executeCatalogCall } from '../src/catalog';

// A Shopify store priced by market: the node reports the currency it was served in (from Shopify's cart_currency
// cookie) as `x-edgefetch-cart-currency`; the catalog records it, and a page in another currency stops the run.
function shopifyNode(currencyForPage: (page: number) => string, seen: string[]) {
  return async (_t: unknown, body: string) => {
    const p = JSON.parse(body) as { requests?: Array<{ url?: string }> };
    const u = p.requests?.[0]?.url ?? '';
    seen.push(u);
    const ok = (b: string, headers: Record<string, string> = {}) => ({
      status: 200,
      via: 'agent',
      bodyText: JSON.stringify({ results: [{ id: '1', url: u, status: 200, outcome: 'ok', headers, body: b }] }),
    });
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
    executeHubFetch: shopifyNode(() => 'USD', seen) as never,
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
    executeHubFetch: shopifyNode((page) => (page === 1 ? 'USD' : 'CAD'), []) as never,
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
    executeHubFetch: (async () => ({ status: 200, body: { results: [] } })) as never,
  });
  assert.equal(out.status, 400);
  assert.equal((out.body as { error?: string }).error, 'invalid_country');
});
