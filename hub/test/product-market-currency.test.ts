import assert from 'node:assert/strict';
import test from 'node:test';
import { executeScrapeCall } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

// Single-product Shopify scrapes price the document in the currency of the response they parsed: the node reports
// Shopify's cart_currency cookie as `x-edgefetch-cart-currency`, and Go formats with it.

function reply(url: string, contentType: string, body: string, headers: Record<string, string> = {}) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [{ id: 'r1', url, finalUrl: url, status: 200, outcome: 'ok', contentType, headers: { 'content-type': contentType, ...headers }, body }],
    }),
  };
}

const productJson = JSON.stringify({
  product: {
    id: 501,
    title: 'Trail Board',
    handle: 'trail-board',
    vendor: 'Peak',
    product_type: 'Boards',
    variants: [{ id: 1, title: 'Default Title', sku: 'TB-1', price: '1764.00', compare_at_price: '2047.00', available: true }],
  },
});

test('Shopify .json twin is priced in the currency the node saw, and pins the requested market', async () => {
  resetIsolateBudgetForTests();
  const seen: string[] = [];
  const out = await executeScrapeCall({
    payload: { url: 'https://board-market.example.com/products/trail-board.json?country=ca', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const u = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!.url;
      seen.push(u);
      return reply(u, 'application/json', productJson, { 'x-edgefetch-cart-currency': 'CAD' });
    },
  });
  assert.equal(out.status, 200);
  const md = String((out.body as { markdown?: string }).markdown ?? '');
  assert.match(md, /CAD 1764\.00/, md);
  assert.doesNotMatch(md, /\$1764\.00/, md);
  assert.ok(seen.some((u) => u === 'https://board-market.example.com/products/trail-board.json?country=CA'), seen.join(', '));
});

test('custom-domain Shopify product page uses the twin response currency over the page markers', async () => {
  resetIsolateBudgetForTests();
  // The page was rendered in USD; the product JSON fetched for it came back priced in CAD (another market).
  const html = `<!doctype html><html><head>
    <script src="https://cdn.shopify.com/s/files/1/shop.js"></script>
    <script>Shopify.currency = {"active":"USD","rate":"1.0"};</script>
  </head><body><h1>Trail Board</h1><p>A board for trails.</p></body></html>`;
  const seen: string[] = [];
  const out = await executeScrapeCall({
    payload: { url: 'https://board-shop.example.com/products/trail-board?country=CA', formats: ['markdown', 'records'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const u = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!.url;
      seen.push(u);
      if (u.includes('/products/trail-board.json')) return reply(u, 'application/json', productJson, { 'x-edgefetch-cart-currency': 'CAD' });
      if (u.includes('/products/trail-board.js')) return reply(u, 'application/json', '{}');
      return reply(u, 'text/html', html);
    },
  });
  assert.equal(out.status, 200);
  const md = String((out.body as { markdown?: string }).markdown ?? '');
  assert.match(md, /CAD 1764\.00/, md);
  assert.ok(seen.includes('https://board-shop.example.com/products/trail-board.json?country=CA'), seen.join(', '));
});

test('custom-domain Shopify product page keeps the page currency when the node reports none', async () => {
  resetIsolateBudgetForTests();
  const html = `<!doctype html><html><head>
    <script src="https://cdn.shopify.com/s/files/1/shop.js"></script>
    <script>Shopify.currency = {"active":"GBP","rate":"1.0"};</script>
  </head><body><h1>Trail Board</h1></body></html>`;
  const out = await executeScrapeCall({
    payload: { url: 'https://board-shop2.example.com/products/trail-board', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const u = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!.url;
      if (u.includes('/products/trail-board.json')) return reply(u, 'application/json', productJson);
      if (u.includes('/products/trail-board.js')) return reply(u, 'application/json', '{}');
      return reply(u, 'text/html', html);
    },
  });
  assert.equal(out.status, 200);
  assert.match(String((out.body as { markdown?: string }).markdown ?? ''), /GBP 1764\.00/);
});
