import assert from 'node:assert/strict';
import test from 'node:test';

import { executeScrapeCall } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { fakeNodeFetch } from './helpers/fake-node';

test('a GraphQL shop is read with POST, and only safe headers are forwarded', async () => {
  resetIsolateBudgetForTests();

  let sawMethod: string | undefined;
  let sawContentType: string | undefined;
  let sawBody: string | undefined;
  const saleorRes = await executeScrapeCall({
    payload: {
      url: 'https://storefront1.saleor.cloud/graphql/',
      formats: ['markdown', 'records'],
      discoverLlmsTxt: false,
    },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as {
        requests: Array<{ id: string; url: string; method?: string; contentType?: string; requestBody?: string }>;
      };
      const req = parsed.requests[0]!;
      sawMethod = req.method;
      sawContentType = req.contentType;
      sawBody = req.requestBody;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                data: {
                  products: {
                    pageInfo: { hasNextPage: false, endCursor: '' },
                    edges: [
                      {
                        node: {
                          id: 'P1',
                          slug: 'mighty-mug',
                          name: 'Mighty Mug',
                          description: '{"blocks":[{"type":"paragraph","data":{"text":"No-tip <b>mug</b>."}}]}',
                          pricing: { priceRange: { start: { gross: { amount: 11.99, currency: 'USD' } } } },
                          variants: [{ id: 'V1', name: 'Default', sku: 'MM-1', quantityAvailable: 5 }],
                        },
                      },
                    ],
                  },
                },
              }),
            },
          ],
        }),
      };
    },
  });
  assert.equal(saleorRes.status, 200);
  assert.equal(sawMethod, 'POST');
  assert.equal(sawContentType, 'application/json');
  assert.ok(sawBody && sawBody.includes('products(first: 25'));
  assert.ok(String(saleorRes.body.markdown).includes('Mighty Mug'));
  assert.ok(String(saleorRes.body.markdown).includes('MM-1'));
  const saleorRecs = saleorRes.body.records as Array<{ descriptionText?: string }>;
  assert.ok(Array.isArray(saleorRecs) && saleorRecs[0]?.descriptionText?.includes('No-tip mug.'));

  // Verify fakeNodeFetch forwards safe x-publishable-api-key and strips forbidden headers
  let sentHeaders: Headers | undefined;
  const ovResp = await fakeNodeFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: false },
      requests: [
        {
          id: 'h1',
          url: 'https://shop.example.com/store/products',
          kind: 'json',
          headers: {
            'x-publishable-api-key': 'pk_safe_12345', // gitleaks:allow
            authorization: 'Bearer leak',
            cookie: 'session=abc',
            'x-forwarded-for': '127.0.0.1',
            'cf-connecting-ip': '10.0.0.1',
          },
        },
      ],
    }),
    'EdgeFetch/2.7 (+https://github.com/bartrumb/edgefetch)',
    'edgefetch.example.com',
    {
      bypassAllowlist: ['shop.example.com'],
      fetchFn: async (_input, init) => {
        sentHeaders = new Headers(init?.headers);
        return new Response('{"products":[]}', {
          status: 200,
          headers: { 'content-type': 'application/json' },
        });
      },
    },
  );
  assert.equal(ovResp.status, 200);
  assert.equal(sentHeaders?.get('x-publishable-api-key'), 'pk_safe_12345');
  assert.equal(sentHeaders?.get('authorization'), null);
  assert.equal(sentHeaders?.get('cookie'), null);
  assert.equal(sentHeaders?.get('x-forwarded-for'), null);
  assert.equal(sentHeaders?.get('cf-connecting-ip'), null);

  // Verify DEL (0x7f) and control chars (<= 0x1f) are rejected on accept, acceptLanguage, ifNoneMatch, ifModifiedSince, contentType, and headers[]
  let sanitizedHeaders: Headers | undefined;
  const ctrlResp = await fakeNodeFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: false },
      requests: [
        {
          id: 'h-ctrl',
          url: 'https://shop.example.com/graphql',
          kind: 'json',
          method: 'POST',
          requestBody: '{}',
          accept: 'application/json\x7fX-Del:1',
          acceptLanguage: 'en-US\x7fX-Bad:1',
          ifNoneMatch: '"abc"\x7f',
          ifModifiedSince: 'Wed, 21 Oct 2015 07:28:00 GMT\x1b',
          contentType: 'application/json\x7f',
          headers: {
            Accept: 'text/plain\x7f',
            'Accept-Language': 'fr-FR\x07',
          },
        },
      ],
    }),
    'EdgeFetch/2.7 (+https://github.com/bartrumb/edgefetch)',
    'edgefetch.example.com',
    {
      bypassAllowlist: ['shop.example.com'],
      fetchFn: async (_input, init) => {
        sanitizedHeaders = new Headers(init?.headers);
        return new Response('{"data":{}}', {
          status: 200,
          headers: { 'content-type': 'application/json' },
        });
      },
    },
  );
  assert.equal(ctrlResp.status, 200);
  assert.equal(sanitizedHeaders?.get('accept'), 'application/json');
  assert.equal(sanitizedHeaders?.get('accept-language'), null);
  assert.equal(sanitizedHeaders?.get('if-none-match'), null);
  assert.equal(sanitizedHeaders?.get('if-modified-since'), null);
  assert.equal(sanitizedHeaders?.get('content-type'), 'application/json');
});
