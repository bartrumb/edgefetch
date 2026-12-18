// Error pages behind a 200, and maxChars shared between Markdown and records.

import assert from 'node:assert/strict';
import test from 'node:test';

import { sanitizeErrorMessageForSpan, sanitizeSpanAttributes } from '../src/otel';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { validateManifest } from '../scripts/compile-manifests.mjs';

test('label templates, redirects to error pages, record limits, cookie headers and encoded secrets', async (t) => {
  // 1. Rule 2: compile-manifests validateManifest rejects `{...}` in `label:` across routes & htmlRoutes
  const { validateManifest } = await import('../scripts/compile-manifests.mjs');
  const baseManifest = {
    id: 'rule2-test-adapter',
    name: 'Rule2 Test Adapter',
    category: 'developer',
    description: 'Test manifest for Rule 2 label template rejection.',
    domains: ['rule2.example.com'],
    exampleUrls: ['https://rule2.example.com/items/1'],
    auth_mode: 'pub',
    routes: [
      {
        match: { hosts: ['rule2.example.com'], pathSegments: ['items', { param: 'id', charset: 'alnum' }] },
        twin: { fetchUrl: 'https://rule2.example.com/api/items/{id}', kind: 'json', accept: 'application/json' },
        extract: {
          titleTemplate: '{title}',
          vars: { title: { paths: ['title'] }, severityType: { paths: ['type'] } },
          bullets: [{ label: 'Severity ({severityType})', template: '{title}' }],
        },
      },
    ],
  };
  assert.throws(() => validateManifest(baseManifest, 'rule2-test-adapter.yaml'), /template/i);

  const baseHtmlManifest = {
    id: 'rule2-html-test',
    name: 'Rule2 HTML Test',
    category: 'developer',
    description: 'Test HTML manifest for Rule 2 label template rejection.',
    domains: ['rule2html.example.com'],
    exampleUrls: ['https://rule2html.example.com/items/1'],
    auth_mode: 'html',
    htmlRoutes: [
      {
        match: { hosts: ['rule2html.example.com'], pathSegments: ['items', { param: 'id', charset: 'alnum' }] },
        mode: 'dom',
        vars: { title: { cssText: ['h1'] } },
        titleTemplate: '{title}',
        bullets: [{ label: 'Tag ({title})', template: '{title}' }],
      },
    ],
  };
  assert.throws(() => validateManifest(baseHtmlManifest, 'rule2-html-test.yaml'), /template/i);

  // 2. Rule 3: isTrustedTwinRedirectUrl rejects redirects to /error, /404, /not-found, ?error=true
  const { isTrustedTwinRedirectUrl, executeScrapeCall } = await import('../src/scrape.ts');
  for (const errUrl of [
    'https://api.example.com/error',
    'https://api.example.com/404',
    'https://api.example.com/404.html',
    'https://api.example.com/not-found/',
    'https://api.example.com/items?error=true',
  ]) {
    assert.equal(
      isTrustedTwinRedirectUrl('storerocket', 'https://storerocket.io/api/user/vk8Po9mJbm/locations', { finalUrl: errUrl }),
      false,
      `Expected redirect to ${errUrl} to be rejected`,
    );
  }

  // End-to-end executeScrapeCall redirect-to-/error never reports contentState='active'
  const redirOut = await executeScrapeCall({
    payload: { url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'r1',
            url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
            finalUrl: 'https://storerocket.io/error',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: '<html><body><h1>Error</h1><p>Something went wrong.</p></body></html>',
          },
        ],
      }),
    }),
  });
  assert.notEqual(redirOut.body.contentState, 'active');

  // 3. Rule 6: records[] is trimmed under maxChars budget and sets truncated=true
  const bigLocations = Array.from({ length: 12 }, (_, idx) => ({
    id: 1000 + idx,
    name: `Regional Store Location Number ${idx + 1} Flagship`,
    address_line_1: `${100 + idx} Commerce Parkway Suite ${idx + 10}`,
    city: 'Austin',
    state: 'TX',
    postcode: '78701',
    country: 'US',
  }));
  const budgetOut = await executeScrapeCall({
    payload: {
      url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
      maxChars: 900,
      discoverLlmsTxt: false,
    },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'r1',
            url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
            finalUrl: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({ success: true, results: { locations: bigLocations } }),
          },
        ],
      }),
    }),
  });
  assert.equal(budgetOut.status, 200);
  const recOut = budgetOut.body.records as unknown[] | undefined;
  assert.ok(Array.isArray(recOut) && recOut.length < bigLocations.length, `Expected records[] trimmed under maxChars, got ${recOut?.length}`);
  assert.equal(budgetOut.body.truncated, true);

  // 4. M1A Caveat 1: index.ts rejects options.headers.Cookie on POST /fetch and POST /fetch/batch
  const { default: worker } = await import('../src/index.ts');
  const callerTok = 'owner-caller-token-0123456789abcdef';
  const dummyCtx = { waitUntil: () => {}, passThroughOnException: () => {} } as unknown as ExecutionContext;
  const fetchCookieRes = await worker.fetch(
    new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${callerTok}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        url: 'https://example.com',
        options: { headers: { Cookie: 'session=secret123' } },
      }),
    }),
    { CALLER_TOKEN: callerTok } as unknown as Parameters<typeof worker.fetch>[1],
    dummyCtx,
  );
  assert.equal(fetchCookieRes.status, 400);

  const batchCookieRes = await worker.fetch(
    new Request('https://hub.example.com/fetch/batch', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${callerTok}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        requests: [{ id: '1', url: 'https://example.com', options: { headers: { cookie: 'sid=xyz' } } }],
      }),
    }),
    { CALLER_TOKEN: callerTok } as unknown as Parameters<typeof worker.fetch>[1],
    dummyCtx,
  );
  assert.equal(batchCookieRes.status, 400);

  // 5. M1A Caveat 2: otel.ts redacts JSON-quoted and URL-encoded %3D secrets
  const jsonErr = sanitizeErrorMessageForSpan('payload={"apikey": "SECRET_JSON_1", "x-api-key": "SECRET_JSON_2"} url=https://ex.com/?apikey%3DSECRET_ENC_3');
  assert.ok(!jsonErr.includes('SECRET_JSON_1'), `Expected JSON apikey redacted in: ${jsonErr}`);
  assert.ok(!jsonErr.includes('SECRET_JSON_2'), `Expected JSON x-api-key redacted in: ${jsonErr}`);
  assert.ok(!jsonErr.includes('SECRET_ENC_3'), `Expected %3D apikey redacted in: ${jsonErr}`);

  const jsonAttrs = sanitizeSpanAttributes({
    msg: '"token":"SECRET_TOK_4" & access_token%3DSECRET_TOK_5',
  });
  assert.ok(!String(jsonAttrs.msg).includes('SECRET_TOK_4'));
  assert.ok(!String(jsonAttrs.msg).includes('SECRET_TOK_5'));

  // 6. M1A Caveat 3: search-index.ts does not set renderedVia='browser' for upgraded target_html Product JSON-LD under default renderMode='auto'
  const { executeExtractCall } = await import('../src/search-index.ts');
  const targetUrl = 'https://www.target.com/p/widget/-/A-12345678';
  const extOut = await executeExtractCall({
    payload: {
      urls: [targetUrl],
      renderMode: 'auto',
      noCache: true,
    },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'ext-1',
            url: targetUrl,
            finalUrl: targetUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>Widget</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Target Widget","offers":{"@type":"Offer","price":"19.99","priceCurrency":"USD"}}</script></head><body><h1>Target Widget</h1></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(extOut.status, 200);
  const items = (extOut.body as { results?: Array<{ url: string; renderedVia?: string }> }).results ?? [];
  assert.equal(items.length, 1);
  assert.notEqual(items[0].renderedVia, 'browser');
});

test('localized error redirects, short 404 pages and small maxChars values', async () => {
  resetIsolateBudgetForTests();
  const { isTrustedTwinRedirectUrl } = await import('../src/scrape.ts');
  const { classifyContentState } = await import('../src/waf.ts');

  // 1. Rule 3: localized/nested error redirects & ?error=1
  const origTwinUrl = 'https://site.example/api/items/123';
  for (const badFinal of [
    'https://site.example/en-us/error/',
    'https://site.example/error/404',
    'https://site.example/errors/not-found',
    'https://site.example/not-found/item',
    'https://site.example/404-page.html',
    'https://site.example/catalog?error=1',
  ]) {
    assert.equal(
      isTrustedTwinRedirectUrl('stockist', origTwinUrl, { finalUrl: badFinal }),
      false,
      `Expected redirect to ${badFinal} to be rejected`,
    );
    const cs = classifyContentState({
      status: 200,
      url: origTwinUrl,
      finalUrl: badFinal,
      markdown: 'Navigation header links and footer prose repeated '.repeat(35),
    });
    assert.equal(cs.state, 'soft_404', `Expected redirect to ${badFinal} to classify soft_404`);
  }

  // Non-redirected 180-word nav-chrome HTML with <title>404 Page Not Found</title> -> soft_404
  const nav180 = 'navlink '.repeat(180);
  const titleSoft404 = classifyContentState({
    status: 200,
    url: 'https://site.example/missing',
    finalUrl: 'https://site.example/missing',
    rawHtml: `<html><head><title>404 Page Not Found</title></head><body><nav>${nav180}</nav><h1>Page Not Found</h1></body></html>`,
    markdown: nav180,
  });
  assert.equal(titleSoft404.state, 'soft_404');

  // Technical article discussing HTTP 404 Not Found stays active
  const techWords = 'Detailed explanation of HTTP status codes and server error routing in Go. '.repeat(25);
  const techActive = classifyContentState({
    status: 200,
    url: 'https://docs.example/http-404',
    finalUrl: 'https://docs.example/http-404',
    rawHtml: `<html><head><title>How to Handle HTTP 404 Not Found Errors in Go</title></head><body><main><p>${techWords}</p></main></body></html>`,
    markdown: techWords,
  });
  assert.equal(techActive.state, 'active');

  // 2. Rule 6: maxChars < 500 is NOT clamped up to 500, and ['markdown', 'records'] shares budget
  const stockistUrl = 'https://stockist.co/api/v1/map_93wm75n3/locations/all';
  const bigLocations = Array.from({ length: 25 }, (_, i) => ({
    id: i + 1,
    name: `Metro Shop ${i + 1}`,
    address_line_1: `${100 + i} Oak Ave`,
    city: 'Denver',
    state: 'CO',
    postal_code: '80202',
  }));
  const runStockistScrape = (formats: string[], maxChars: number) =>
    executeScrapeCall({
      payload: { url: stockistUrl, formats, maxChars, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, rawReq) => {
        const req = (JSON.parse(rawReq) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'application/json', body: JSON.stringify(bigLocations) }],
          }),
        };
      },
    });

  // maxChars: 300 with ['markdown', 'records'] -> combined <= 300
  const r300Both = await runStockistScrape(['markdown', 'records'], 300);
  assert.equal(r300Both.status, 200);
  const md300 = String(r300Both.body.markdown ?? '');
  const recs300 = r300Both.body.records as unknown[] | undefined;
  assert.ok(md300.length + (recs300 ? JSON.stringify(recs300).length : 0) <= 300, `Expected combined <= 300, got md=${md300.length} recs=${JSON.stringify(recs300).length}`);

  // maxChars: 300 with ['records'] only -> JSON.stringify(records).length <= 300
  const r300RecsOnly = await runStockistScrape(['records'], 300);
  assert.equal(r300RecsOnly.status, 200);
  const recsOnly300 = r300RecsOnly.body.records as unknown[] | undefined;
  assert.ok(Array.isArray(recsOnly300) && recsOnly300.length >= 1 && JSON.stringify(recsOnly300).length <= 300);

  // maxChars: 50 with ['markdown', 'records'] -> combined <= 50
  const r50Both = await runStockistScrape(['markdown', 'records'], 50);
  assert.equal(r50Both.status, 200);
  const md50 = String(r50Both.body.markdown ?? '');
  const recs50 = r50Both.body.records as unknown[] | undefined;
  assert.ok(md50.length + (recs50 ? JSON.stringify(recs50).length : 0) <= 50, `Expected combined <= 50, got md=${md50.length} recs=${recs50 ? JSON.stringify(recs50).length : 0}`);

  // maxChars: 800 with ['markdown', 'records'] -> shares budget so records is non-empty AND combined <= 800
  const r800Both = await runStockistScrape(['markdown', 'records'], 800);
  assert.equal(r800Both.status, 200);
  const md800 = String(r800Both.body.markdown ?? '');
  const recs800 = r800Both.body.records as unknown[] | undefined;
  assert.ok(Array.isArray(recs800) && recs800.length >= 1, 'Expected non-empty records[] at maxChars: 800 when both markdown and records requested');
  assert.ok(md800.length + JSON.stringify(recs800).length <= 800);

  // Budget invariant holds even at small maxChars: 50 when 'records' is omitted
  const r50MdOnly = await runStockistScrape(['markdown'], 50);
  assert.equal(r50MdOnly.status, 200);
  const md50Only = String(r50MdOnly.body.markdown ?? '');
  const recs50Only = r50MdOnly.body.records as unknown[] | undefined;
  assert.ok(md50Only.length + (recs50Only ? JSON.stringify(recs50Only).length : 0) <= 50);
});
