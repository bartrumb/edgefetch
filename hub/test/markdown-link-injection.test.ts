// Link text and URLs from a page must not add links or markup to the Markdown.

import assert from 'node:assert/strict';
import test from 'node:test';

import { executeScrapeCall, extractHtmlDocument } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

function okFetchReply(url: string, contentType: string, body: string, finalUrl = url) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [
        {
          id: 'r1',
          url,
          finalUrl,
          status: 200,
          outcome: 'ok',
          contentType,
          body,
        },
      ],
    }),
  };
}

test('store names in BigCommerce and Squarespace data cannot add links', async () => {
  resetIsolateBudgetForTests();

  const bcXml = `<?xml version="1.0" encoding="UTF-8"?>
  <urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
    <url>
      <loc>https://demo.mybigcommerce.com/a)[xss](https://evil.com)</loc>
      <lastmod>2026-04-01</lastmod>
      <image:image><image:loc>https://cdn.example.com/a[imgxss](https://evil.com)</image:loc></image:image>
    </url>
  </urlset>`;
  const bcRes = await executeScrapeCall({
    payload: { url: 'https://demo.mybigcommerce.com/xmlsitemap.php', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'application/xml', bcXml);
    },
  });
  assert.equal(bcRes.status, 200);
  const bcMd = String(bcRes.body.markdown ?? '');
  assert.equal(bcMd.includes('](https://evil.com)'), false);
  assert.equal(bcMd.includes('https://evil.com)'), false);
  assert.ok(bcMd.includes('%29%5Bxss%5D%28'));

  const sqJson = JSON.stringify({
    items: [
      {
        id: 'sq-xss',
        title: 'Safe Product',
        fullUrl: 'https://sq.arbitrary.example/shop/p/a)[xss](https://evil.com)',
        structuredContent: {
          variants: [{ id: 'v1', sku: 'SQ-1', priceMoney: { value: '49.00', currency: 'USD' } }],
        },
      },
    ],
  });
  const sqRes = await executeScrapeCall({
    payload: { url: 'https://sq.arbitrary.example/shop', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      if (u.includes('format=json-pretty')) {
        return okFetchReply(u, 'application/json', sqJson);
      }
      return okFetchReply(
        u,
        'text/html',
        '<html><head><script>Static = {}; Static.SQUARESPACE_CONTEXT = {"productType":1};</script></head><body><div class="ProductList"></div></body></html>',
      );
    },
  });
  assert.equal(sqRes.status, 200);
  const sqMd = String(sqRes.body.markdown ?? '');
  assert.equal(sqMd.includes('](https://evil.com)'), false);
  assert.equal(sqMd.includes('https://evil.com)'), false);
  assert.ok(sqMd.includes('%29%5Bxss%5D%28'));
});

test('body text of help pages, forums and general pages cannot add links', async () => {
  resetIsolateBudgetForTests();

  const unescapedInjectedRe = /(?:^|[^\\])(?:\[xss\]|\])\s*\(\s*https?:\/\/evil\.com/;
  const sramHtml = `<!doctype html><html><body><main><h1>Tech Doc</h1><p>Inspect the speed sensor magnet on the rear wheel spoke and ensure the gap is between 5 mm and 17 mm. Check cable routing along the chainstay for pinches or kinks, then restart the Bosch drive unit after tightening.</p><p><a href="https://docs.sram.com/a)[xss](https://evil.com/doc.pdf">Manual PDF</a></p><p><a href="https://docs.sram.com/doc">Label ](https://evil.com/doc.pdf)</a></p></main></body></html>`;
  const sramDirect = extractHtmlDocument(sramHtml, {
    baseUrl: 'https://docs.sram.com/en-US/publications/7E6x3h',
    onlyMainContent: true,
  });
  assert.equal(unescapedInjectedRe.test(sramDirect.markdown), false);
  assert.ok(sramDirect.markdown.includes('%29%5Bxss%5D%28'));

  const sramScrape = await executeScrapeCall({
    payload: { url: 'https://docs.sram.com/en-US/publications/7E6x3h', formats: ['markdown', 'links'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', sramHtml);
    },
  });
  assert.equal(sramScrape.status, 200);
  const sramMd = String(sramScrape.body.markdown ?? '');
  assert.equal(unescapedInjectedRe.test(sramMd), false);
  for (const l of (sramScrape.body.links as string[]) ?? []) {
    assert.equal(l.includes(')[xss]('), false);
    assert.notEqual(new URL(l).hostname, 'evil.com');
  }

  const boschHtml = `<!doctype html><html><body><main><h1>Tech Doc</h1><p>Inspect the speed sensor magnet on the rear wheel spoke and ensure the gap is between 5 mm and 17 mm. Check cable routing along the chainstay for pinches or kinks, then restart the Bosch drive unit after tightening.</p><p><a href="https://help.bosch-ebike.com/a)[xss](https://evil.com/doc.pdf">Manual PDF</a></p></main></body></html>`;
  const boschScrape = await executeScrapeCall({
    payload: { url: 'https://help.bosch-ebike.com/us/help-center/ebw-error-codes', formats: ['markdown', 'links'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', boschHtml);
    },
  });
  assert.equal(boschScrape.status, 200);
  const boschMd = String(boschScrape.body.markdown ?? '');
  assert.equal(unescapedInjectedRe.test(boschMd), false);
  assert.ok(boschMd.includes('%29%5Bxss%5D%28'));

  const wikiHtml = `<!doctype html><html><body><main><h1>Balanced</h1><p><a href="https://en.wikipedia.org/wiki/Foo_(bar)">Foo</a> and <a href="https://example.com/a)[xss](https://evil.com/x)">Click</a></p></main></body></html>`;
  const wikiDirect = extractHtmlDocument(wikiHtml, {
    baseUrl: 'https://example.com/post',
    onlyMainContent: true,
  });
  assert.ok(wikiDirect.markdown.includes('[Foo](https://en.wikipedia.org/wiki/Foo_(bar))'));
  assert.equal(unescapedInjectedRe.test(wikiDirect.markdown), false);
  assert.ok(wikiDirect.links.includes('https://en.wikipedia.org/wiki/Foo_(bar)'));
});

test('double-encoded link text cannot add links', async () => {
  resetIsolateBudgetForTests();

  const unescapedInjectedRe = /(?:^|[^\\])(?:\[xss\]|\])\s*\(\s*https?:\/\/evil\.com/;

  // 1. Bypass #1 + #2 on sram-docs
  const sramHtml = `<!doctype html><html><body><main><h1>Tech Doc</h1>
    <p>Inspect the speed sensor magnet on the rear wheel spoke and ensure the gap is between 5 mm and 17 mm.</p>
    <p><a href="https://docs.sram.com/ok">Manual &amp;#93;(https://evil.com/doc.pdf)</a></p>
    <p><a href="https://docs.sram.com/ok2">Named &amp;rsqb;(https://evil.com/doc.pdf)</a></p>
    <p><a href="https://docs.sram.com/a&amp;rpar;&amp;lsqb;xss&amp;rsqb;&amp;lpar;https://evil.com/doc.pdf">Manual PDF</a></p>
    <p><a href="https://docs.sram.com/ok"><img src="https://img.shields.io/a.svg" alt="ok"> Docs &amp;#93;(https://evil.com)</a></p>
    <p><a href="https://docs.sram.com/ok">![fake](https://evil.com/x.png)</a></p>
  </main></body></html>`;
  const sramScrape = await executeScrapeCall({
    payload: { url: 'https://docs.sram.com/en-US/publications/7E6x3h', formats: ['markdown', 'links', 'images'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', sramHtml);
    },
  });
  assert.equal(sramScrape.status, 200);
  const sramMd = String(sramScrape.body.markdown ?? '');
  assert.equal(unescapedInjectedRe.test(sramMd), false);
  assert.equal(sramMd.includes('## PDF Manuals'), false);
  assert.ok(sramMd.includes('%29%5Bxss%5D%28'));
  for (const l of (sramScrape.body.links as string[]) ?? []) {
    assert.equal(l.includes('&rpar;'), false);
    assert.notEqual(new URL(l).hostname, 'evil.com');
  }
  const sramImgs = (sramScrape.body.images as Array<Record<string, unknown>>) ?? [];
  assert.deepEqual(sramImgs, [{ url: 'https://img.shields.io/a.svg', alt: 'ok' }]);

  // 2. Bypass #1 + #2 on bosch-ebike-help
  const boschHtml = `<!doctype html><html><body><main><h1>Bosch Doc</h1>
    <p>Inspect the speed sensor magnet on the rear wheel spoke and ensure the gap is between 5 mm and 17 mm.</p>
    <p><a href="https://help.bosch-ebike.com/a&amp;rpar;&amp;lsqb;xss&amp;rsqb;&amp;lpar;https://evil.com/doc.pdf">Manual PDF</a></p>
    <p><a href="https://help.bosch-ebike.com/ok">Triple &amp;amp;#93;(https://evil.com/doc.pdf)</a></p>
  </main></body></html>`;
  const boschScrape = await executeScrapeCall({
    payload: { url: 'https://help.bosch-ebike.com/us/help-center/ebw-error-codes', formats: ['markdown', 'links'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', boschHtml);
    },
  });
  assert.equal(boschScrape.status, 200);
  const boschMd = String(boschScrape.body.markdown ?? '');
  assert.equal(unescapedInjectedRe.test(boschMd), false);
  assert.equal(boschMd.includes('## PDF Manuals'), false);

  // 3. XenForo + general HTML + Wikipedia Foo_(bar) + semicolonless query
  const genHtml = `<!doctype html><html><body><main><h1>Compat</h1>
    <p><a href="https://en.wikipedia.org/wiki/Foo_(bar)">Foo</a></p>
    <p><a href="https://example.com/watch?v=1&amp;currentTime=45&section=2&region=us">Video</a></p>
    <p><a href="https://example.com/ok">Entity &amp;#x5D;(https://evil.com/x)</a></p>
  </main></body></html>`;
  const genDoc = extractHtmlDocument(genHtml, {
    baseUrl: 'https://example.com/post',
    onlyMainContent: true,
  });
  assert.equal(unescapedInjectedRe.test(genDoc.markdown), false);
  assert.ok(genDoc.markdown.includes('[Foo](https://en.wikipedia.org/wiki/Foo_(bar))'));
  assert.ok(genDoc.markdown.includes('https://example.com/watch?v=1&currentTime=45&section=2&region=us'));
});
