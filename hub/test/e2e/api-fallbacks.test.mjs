// What a scrape does when the API behind a page fails. One adapter stands for each kind of failure.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { createHubInstance, createOutboundRouter, MAX_WASM_INPUT_BYTES, withFreshHub } from './harness.mjs';
import {
  ZENDESK,
  FEDERAL_REGISTER,
  CPSC_RECALLS,
  GOVINFO,
  SQUARESPACE,
  SFCC,
  DOCKER_HUB,
  MAVEN_CENTRAL,
  HOMEBREW,
  WORKDAY_ICIMS,
  UKG_PAYLOCITY_DOVER,
  WIKIDATA_OPENLIBRARY,
  BUMM,
} from './site-fixtures.mjs';

const over4Mib = (unit) => unit.repeat(Math.ceil((MAX_WASM_INPUT_BYTES + 64 * 1024) / unit.length));

function exactBytesHtml(targetBytes, titleMarker, bodySnippet = '') {
  const prefix = `<!doctype html><html><head><title>${titleMarker}</title></head><body><main><h1>${titleMarker}</h1>${bodySnippet}<p>`;
  const suffix = '</p></main></body></html>';
  const overhead = Buffer.byteLength(prefix, 'utf8') + Buffer.byteLength(suffix, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < overhead ${overhead}`);
  }
  return `${prefix}${'a'.repeat(targetBytes - overhead)}${suffix}`;
}

function exactBytesJson(baseObj, padKey, targetBytes) {
  const probe = JSON.stringify({ ...baseObj, [padKey]: '' });
  const overhead = Buffer.byteLength(probe, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < json overhead ${overhead}`);
  }
  return JSON.stringify({ ...baseObj, [padKey]: 'x'.repeat(targetBytes - overhead) });
}
describe('API failures', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Zendesk Help Center boundary routes
    router.status(
      'https://zd-t2-1.zendesk.com/api/v2/help_center/en-us/articles/101.json',
      401,
      JSON.stringify({ error: "Couldn't authenticate you" }),
      { 'content-type': 'application/json' },
    );
    router.html(
      'https://zd-t2-1.zendesk.com/hc/en-us/articles/101-private',
      '<!doctype html><html><head><title>Public Mirror</title></head><body><main><h1>Public Mirror</h1><p>Fallback HTML body text.</p></main></body></html>',
    );

    router.text(
      'https://zd-t2-3.zendesk.com/api/v2/help_center/en-us/articles/103.json',
      '{"article":{"id":103,',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://zd-t2-3.zendesk.com/hc/en-us/articles/103-malformed',
      '<!doctype html><html><head><title>HTML Recovery</title></head><body><main><h1>HTML Recovery</h1><p>Recovered cleanly.</p></main></body></html>',
    );

    router.text(
      'https://zd-t2-4.zendesk.com/api/v2/help_center/en-us/articles/104.json',
      exactBytesJson(
        { article: { ...ZENDESK.articleJson.article, id: 104, title: 'Huge Twin' } },
        'padding',
        MAX_WASM_INPUT_BYTES + 1,
      ),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://zd-t2-4.zendesk.com/hc/en-us/articles/104-huge',
      '<!doctype html><html><head><title>Huge Article Fallback</title></head><body><main><h1>Huge Article Fallback</h1><p>Safe size.</p></main></body></html>',
    );

    router.redirect(
      'https://zd-t2-5.zendesk.com/api/v2/help_center/en-us/articles/105.json',
      'https://custom-help.example.org/api/v2/help_center/en-us/articles/105.json',
      302,
    );
    router.json('https://custom-help.example.org/api/v2/help_center/en-us/articles/105.json', {
      article: { id: 105, title: 'UNTRUSTED_ZD_MARKER', body: '<p>Cross-host</p>', draft: false },
    });
    router.html(
      'https://zd-t2-5.zendesk.com/hc/en-us/articles/105-crosshost',
      '<!doctype html><html><head><title>Origin Fallback</title></head><body><main><h1>Origin Fallback</h1><p>Trusted origin HTML.</p></main></body></html>',
    );

    // Federal Register
    router.status('https://www.federalregister.gov/api/v1/documents/2024-99999.json', 404, '{"error":"not found"}', {
      'content-type': 'application/json',
    });
    router.status(
      'https://www.federalregister.gov/documents/2024/01/02/2024-99999/missing',
      404,
      '<html><body><h1>Not Found</h1></body></html>',
      { 'content-type': 'text/html' },
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00002.json', {});
    router.html(
      'https://www.federalregister.gov/documents/2024/01/02/2024-00002/empty-json',
      '<!doctype html><html><head><title>FR HTML Fallback</title></head><body><main><h1>FR HTML Fallback</h1><p>Rule text.</p></main></body></html>',
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00003.json', {
      document_number: '2024-00003',
      title: 'Minimal Notice',
      agencies: [],
      cfr_references: [],
      docket_ids: [],
      effective_on: null,
      pdf_url: 'javascript:alert(1)',
    });
    router.text(
      'https://www.federalregister.gov/api/v1/documents/2024-00004.json',
      exactBytesJson({ ...FEDERAL_REGISTER.doc2024_00001, document_number: '2024-00004' }, 'abstract', MAX_WASM_INPUT_BYTES + 1),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://www.federalregister.gov/documents/2024/01/02/2024-00004/over-4mb',
      '<!doctype html><html><head><title>Oversized FR Fallback</title></head><body><main><h1>Oversized FR Fallback</h1><p>Safe fallback.</p></main></body></html>',
    );

    // CPSC & SaferProducts
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && u.searchParams.get('RecallNumber') === '99999',
      [],
    );
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && !u.searchParams.get('RecallNumber'),
      [{ RecallID: 1, RecallNumber: '00001', Title: 'UNBOUNDED_DUMP_MARKER' }],
    );
    router.status(
      (u) =>
        u.hostname === 'www.saferproducts.gov' &&
        u.pathname === '/RestWebServices/Recall' &&
        (u.searchParams.get('RecallNumber') === '24777' || u.searchParams.get('RecallNumber') === '24-777'),
      500,
      'Internal Server Error',
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2024/No-Recall-Number-Page',
      '<!doctype html><html><head><title>Safety Notice</title></head><body><main><h1>Safety Notice</h1><p>General consumer advisory without recall ID.</p></main></body></html>',
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2024/Cpsc-Lookup-500',
      CPSC_RECALLS.cpscHtmlRecall.replaceAll('24-123', '24-777'),
    );

    // US CFR GovInfo
    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol9/html/CFR-2023-title16-vol9.htm',
      exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, '16 CFR Vol 9 Huge'),
    );
    router.json(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol9',
      { ...GOVINFO.wssearchContentDetail, packageId: 'CFR-2023-title16-vol9', title: 'Title 16 Volume 9 Summary' },
    );
    router.html('https://www.govinfo.gov/app/details/CFR-2023-title16-vol9', GOVINFO.angularSpaShell);

    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol8/html/CFR-2023-title16-vol8.htm',
      exactBytesHtml(MAX_WASM_INPUT_BYTES, '16 CFR Part 1512', '<p>Bicycle safety standard exact 4 MiB body.</p>'),
    );
    router.html('https://www.govinfo.gov/app/details/CFR-2023-title16-vol8', GOVINFO.angularSpaShell);

    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title49-404/html/CFR-2023-title49-404.htm', 404, 'Not Found');
    router.status(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title49-404',
      404,
      'Not Found',
    );
    router.html('https://www.govinfo.gov/app/details/CFR-2023-title49-404', GOVINFO.angularSpaShell);

    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol7/html/CFR-2023-title16-vol7.htm', 404, 'Not Found');
    router.text(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol7',
      '{"title":',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://www.govinfo.gov/app/details/CFR-2023-title16-vol7',
      '<!doctype html><html><head><title>Details Shell</title></head><body><main><h1>Details Shell</h1><p>GovInfo fallback shell.</p></main></body></html>',
    );

    router.status(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol6/html/CFR-2023-title16-vol6-sec1.htm',
      404,
      'Not Found',
    );
    router.json(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol6',
      {
        ...GOVINFO.wssearchContentDetail,
        packageId: 'CFR-2023-title16-vol6',
        granuleId: 'CFR-2023-title16-vol6-sec1',
        title: 'Granule Section 1',
      },
    );
    router.html('https://www.govinfo.gov/app/details/CFR-2023-title16-vol6/CFR-2023-title16-vol6-sec1', GOVINFO.angularSpaShell);

    // EUR-Lex
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'EUR-Lex Over 4MiB'),
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      '<!doctype html><html><head><title>EU Regulation Overview</title></head><body><main><h1>EU Regulation Overview</h1><p>Fallback summary.</p></main></body></html>',
    );
    router.status(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/FR/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32016R0679',
      500,
      'Internal Server Error',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/FR/TXT/' && u.searchParams.get('uri') === 'CELEX:32016R0679',
      '<!doctype html><html><head><title>GDPR Portal Fallback</title></head><body><main><h1>GDPR Portal Fallback</h1><p>French regulation fallback.</p></main></body></html>',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:EMPTY',
      '<html><body></body></html>',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/' && u.searchParams.get('uri') === 'CELEX:EMPTY',
      '<!doctype html><html><head><title>Empty HTML Fallback</title></head><body><main><h1>Empty HTML Fallback</h1><p>EUR-Lex portal fallback.</p></main></body></html>',
    );

    // XenForo 2
    router.html(
      'https://forums.electricbikereview.com/threads/empty-thread.100/',
      `<!doctype html><html><head><title>Empty Thread</title></head><body>
        <div class="p-title"><h1 class="p-title-value">Empty Thread</h1></div>
        <article class="message message--post" data-author="bob" id="post-1">
          <div class="message-content"><div class="bbWrapper">   </div><aside class="message-signature">Signed: Bob</aside></div>
        </article>
      </body></html>`,
    );
    router.html(
      'https://forums.electricbikereview.com/threads/nested-quotes.101/',
      `<!doctype html><html><head><title>Nested Quotes</title></head><body>
        <div class="p-body-sidebar"><div>SIDEBAR_PROMO</div></div>
        <div class="p-body-main">
          <div class="p-title"><h1 class="p-title-value">Nested Quotes Thread</h1></div>
          <article class="message message--post" data-author="alice" id="post-1">
            <div class="message-userDetails"><h4 class="message-name">alice</h4></div>
            <header class="message-attribution"><time class="u-dt" datetime="2026-10-01T10:00:00Z">Oct 1, 2026</time><a href="#post-1">#1</a></header>
            <div class="message-content"><div class="bbWrapper">Initial motor torque measurement is 85 Nm.</div></div>
          </article>
          <article class="message message--post" data-author="charlie" id="post-2">
            <div class="message-userDetails"><h4 class="message-name">charlie</h4></div>
            <header class="message-attribution"><time class="u-dt" datetime="2026-10-01T11:00:00Z">Oct 1, 2026</time><a href="#post-2">#2</a></header>
            <div class="message-content"><div class="bbWrapper">
              <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">
                <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">
                  <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">Deep level 3 quote</div></blockquote>
                  Level 2 quote
                </div></blockquote>
                Initial motor torque measurement is 85 Nm.
              </div></blockquote>
              Confirmed with calibrated wrench.
            </div></div>
          </article>
        </div>
      </body></html>`,
    );
    router.html(
      'https://forums.electricbikereview.com/threads/huge-thread.102/',
      `<!doctype html><html><head><title>Huge Thread</title></head><body><main>${over4Mib(
        '<article class="message message--post" data-author="spam"><div class="bbWrapper">Post payload row</div></article>',
      )}</main></body></html>`,
    );

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });
  test('401: the page is read', async () => {
    const res = await hub.scrape({ url: 'https://zd-t2-1.zendesk.com/hc/en-us/articles/101-private', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.match(res.body.markdown, /Public Mirror/);
    assert.match(res.body.markdown, /Fallback HTML body text/);
    assert.ok(router.countRequests('zd-t2-1.zendesk.com', '/hc/en-us/articles/101-private') >= 1);
  });

  test('cut JSON: the page is read', async () => {
    const res = await hub.scrape({ url: 'https://zd-t2-3.zendesk.com/hc/en-us/articles/103-malformed', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.match(res.body.markdown, /HTML Recovery/);
  });

  test('over 4 MiB: the page is read', async () => {
    const res = await hub.scrape({ url: 'https://zd-t2-4.zendesk.com/hc/en-us/articles/104-huge', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.match(res.body.markdown, /Huge Article Fallback/);
  });

  test('a redirect to another host is refused', async () => {
    const res = await hub.scrape({ url: 'https://zd-t2-5.zendesk.com/hc/en-us/articles/105-crosshost', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.equal(res.body.markdown.includes('UNTRUSTED_ZD_MARKER'), false);
    assert.match(res.body.markdown, /Origin Fallback/);
  });

  test('404 for the API and the page is not_found', async () => {
    const res = await hub.scrape({
      url: 'https://www.federalregister.gov/documents/2024/01/02/2024-99999/missing',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 422);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'not_found');
    assert.equal(res.body.status, 404);
  });

  test('an empty object: the page is read', async () => {
    const res = await hub.scrape({
      url: 'https://www.federalregister.gov/documents/2024/01/02/2024-00002/empty-json',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'federal-register');
    assert.match(res.body.markdown, /FR HTML Fallback/);
  });

  test('empty fields are skipped and a javascript: link is dropped', async () => {
    const res = await hub.scrape({
      url: 'https://www.federalregister.gov/documents/2024/01/02/2024-00003/null-fields',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.extractorId, 'federal-register');
    assert.match(res.body.markdown, /Minimal Notice/);
    assert.equal(res.body.markdown.includes('javascript:'), false);
  });

  test('a recall page without a number makes no API request', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.cpsc.gov/Recalls/2024/No-Recall-Number-Page',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.match(res.body.markdown, /Safety Notice/);
    assert.equal(router.countRequests('www.saferproducts.gov'), 0);
  });

  test('a 500 from the second request keeps the page', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.cpsc.gov/Recalls/2024/Cpsc-Lookup-500',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.match(res.body.markdown, /24-777/);
    assert.ok(router.countRequests('www.saferproducts.gov', '/RestWebServices/Recall') >= 1);
  });
  test('a document over 4 MiB is replaced by its summary', async () => {
    const res = await hub.scrape({
      url: 'https://www.govinfo.gov/app/details/CFR-2023-title16-vol9',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.equal(res.body.extractorId, 'us-cfr-govinfo');
    assert.match(res.body.markdown, /Title 16 Volume 9 Summary/);
    assert.ok((res.body.warnings ?? []).some((w) => /4 MiB/i.test(w)));
  });

  test('the document and its summary both 404: the first page is used', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.govinfo.gov/app/details/CFR-2023-title49-404',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.notEqual(res.body.extractorId, 'us-cfr-govinfo');
    assert.ok(router.countRequests('www.govinfo.gov', '/wssearch/getContentDetail') >= 1);
  });
});
describe('API failures (2)', () => {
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

    // SFCC Demandware
    router.html('https://sfcc-t2-1.example.com/p/trek-domane', SFCC.productHtml('sfcc-t2-1.example.com'));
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

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });
  test('a 403 for the second request keeps the page', async () => {
    const res = await hub.scrape({ url: 'https://sfcc-t2-1.example.com/p/trek-domane', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.match(res.body.markdown, /Stack/);
    assert.match(res.body.markdown, /Reach/);
  });
});
describe('API failures (3)', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Terraform Registry
    router.status('https://registry.terraform.io/v1/providers/hashicorp/nonexistent', 404, JSON.stringify({ errors: ['Not Found'] }), {
      'content-type': 'application/json',
    });
    router.status('https://registry.terraform.io/providers/hashicorp/nonexistent', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });
    router.html(
      'https://registry.terraform.io/modules/terraform-aws-modules/huge/aws',
      '<!doctype html><html><head><title>Huge Module HTML</title></head><body><main><h1>Huge Module HTML</h1><p>Fallback module docs.</p></main></body></html>',
    );
    router.text(
      (u) => u.hostname === 'registry.terraform.io' && u.pathname.startsWith('/v1/providers/hashicorp/aws'),
      '{broken',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://registry.terraform.io/providers/hashicorp/aws/5.40.0/docs/resources/s3_bucket',
      '<!doctype html><html><head><title>aws_s3_bucket</title></head><body><main><h1>aws_s3_bucket</h1><p>Resource docs.</p></main></body></html>',
    );
    router.redirect(
      'https://registry.terraform.io/v1/providers/hashicorp/random',
      'https://evil-tf.example.com/provider.json',
      302,
    );
    router.json('https://evil-tf.example.com/provider.json', {
      id: 'hashicorp/random/9.9.9',
      namespace: 'hashicorp',
      name: 'random',
      version: '9.9.9',
      description: 'EVIL_TF',
    });
    router.html(
      'https://registry.terraform.io/providers/hashicorp/random',
      '<!doctype html><html><head><title>Random Provider HTML</title></head><body><main><h1>Random Provider HTML</h1><p>Trusted origin.</p></main></body></html>',
    );

    // Docker Hub
    router.status('https://hub.docker.com/v2/repositories/privateorg/secretrepo/', 401, JSON.stringify({ message: 'object not found' }), {
      'content-type': 'application/json',
    });
    router.html(
      'https://hub.docker.com/r/privateorg/secretrepo',
      '<!doctype html><html><head><title>Sign in</title></head><body><main><h1>Sign in</h1><p>Private repository.</p></main></body></html>',
    );
    router.json('https://hub.docker.com/v2/repositories/library/alpine/', DOCKER_HUB.alpineRepoJson);
    router.status(
      (u) => u.hostname === 'hub.docker.com' && u.pathname === '/v2/repositories/library/alpine/tags',
      429,
      'Too Many Requests',
    );
    router.json('https://hub.docker.com/v2/repositories/myorg/emptytags/', {
      user: 'myorg',
      name: 'emptytags',
      namespace: 'myorg',
      description: 'Repo with no tags',
      star_count: 1,
      pull_count: 10,
      full_description: null,
    });
    router.json(
      (u) => u.hostname === 'hub.docker.com' && u.pathname === '/v2/repositories/myorg/emptytags/tags',
      { count: 0, results: [] },
    );
    router.text('https://hub.docker.com/v2/repositories/myorg/badjson/', '{"name":', {
      headers: { 'content-type': 'application/json; charset=utf-8' },
    });
    router.html(
      'https://hub.docker.com/r/myorg/badjson',
      '<!doctype html><html><head><title>Docker HTML Fallback</title></head><body><main><h1>Docker HTML Fallback</h1><p>Fallback page.</p></main></body></html>',
    );
    router.text(
      'https://hub.docker.com/v2/repositories/myorg/over4mb/',
      exactBytesJson({ ...DOCKER_HUB.alpineRepoJson, name: 'over4mb', namespace: 'myorg' }, 'full_description', MAX_WASM_INPUT_BYTES + 1),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://hub.docker.com/r/myorg/over4mb',
      '<!doctype html><html><head><title>Docker Over Budget</title></head><body><main><h1>Docker Over Budget</h1><p>Over 4 MiB fallback.</p></main></body></html>',
    );

    // Maven Central
    router.json(
      (u) => u.hostname === 'search.maven.org' && u.pathname === '/solrsearch/select' && (u.searchParams.get('q') ?? '').includes('missing-lib'),
      { responseHeader: { status: 0 }, response: { numFound: 0, docs: [] } },
    );
    router.html(
      'https://central.sonatype.com/artifact/com.example/missing-lib',
      '<!doctype html><html><head><title>Artifact Not Found</title></head><body><main><h1>Artifact Not Found</h1><p>No such artifact.</p></main></body></html>',
    );
    router.status(
      (u) => u.hostname === 'search.maven.org' && u.pathname === '/solrsearch/select' && (u.searchParams.get('q') ?? '').includes('solr-500'),
      500,
      'Internal Server Error',
    );
    router.html(
      'https://central.sonatype.com/artifact/com.example/solr-500',
      '<!doctype html><html><head><title>Sonatype HTML</title></head><body><main><h1>Sonatype HTML</h1><p>HTML fallback.</p></main></body></html>',
    );
    router.html(
      (u) => u.hostname === 'central.sonatype.com' && u.pathname.startsWith('/artifact/com.example/inject'),
      '<!doctype html><html><head><title>Invalid Artifact</title></head><body><main><h1>Invalid Artifact</h1></main></body></html>',
    );
    router.redirect(
      (u) => u.hostname === 'search.maven.org' && u.pathname === '/solrsearch/select' && (u.searchParams.get('q') ?? '').includes('cross-redir'),
      'https://evil-maven.example.com/solr.json',
      302,
    );
    router.json('https://evil-maven.example.com/solr.json', {
      response: { numFound: 1, docs: [{ id: 'EVIL_MAVEN', g: 'com.example', a: 'EVIL_MAVEN', latestVersion: '9.9.9' }] },
    });
    router.html(
      'https://central.sonatype.com/artifact/com.example/cross-redir',
      '<!doctype html><html><head><title>Safe Sonatype</title></head><body><main><h1>Safe Sonatype</h1><p>Safe fallback.</p></main></body></html>',
    );
    router.route(
      (u) => u.hostname === 'search.maven.org' && u.pathname === '/solrsearch/select' && (u.searchParams.get('q') ?? '').includes('over4mb'),
      (_u, _req, MfRes) =>
        new MfRes(exactBytesJson(MAVEN_CENTRAL.guavaSolrJson, 'padding', MAX_WASM_INPUT_BYTES + 1), {
          status: 200,
          headers: { 'content-type': 'application/json; charset=utf-8' },
        }),
    );
    router.html(
      'https://central.sonatype.com/artifact/com.example/over4mb',
      '<!doctype html><html><head><title>Maven Fallback</title></head><body><main><h1>Maven Fallback</h1><p>Over 4 MiB fallback.</p></main></body></html>',
    );
    router.json('https://api.nuget.org/v3/registration5-gz-semver2/huge.uninlined.pkg/index.json', {
      count: 1,
      items: [
        {
          '@id': 'https://api.nuget.org/v3/registration5-gz-semver2/huge.uninlined.pkg/page/1.0.0/2.0.0.json',
          lower: '1.0.0',
          upper: '2.0.0',
          count: 64,
        },
      ],
    });
    router.status('https://api.nuget.org/v3/registration5-gz-semver2/missing.pkg/index.json', 404, 'Not Found');
    router.status('https://www.nuget.org/packages/Missing.Pkg', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });
    router.text('https://api.nuget.org/v3/registration5-gz-semver2/badjson.pkg/index.json', '{"count":', {
      headers: { 'content-type': 'application/json; charset=utf-8' },
    });
    router.html(
      'https://www.nuget.org/packages/BadJson.Pkg',
      '<!doctype html><html><head><title>NuGet HTML Fallback</title></head><body><main><h1>NuGet HTML Fallback</h1></main></body></html>',
    );
    router.html(
      'https://www.nuget.org/packages/Over4Mb.Pkg',
      '<!doctype html><html><head><title>NuGet Over Budget</title></head><body><main><h1>NuGet Over Budget</h1></main></body></html>',
    );

    // Homebrew Formulae
    router.json(
      (u) =>
        u.hostname === 'formulae.brew.sh' &&
        (u.pathname === '/api/formula/python@3.8.json' || u.pathname === '/api/formula/python%403.8.json'),
      HOMEBREW.deprecatedFormulaJson,
    );
    router.status('https://formulae.brew.sh/api/formula/does-not-exist.json', 404, 'Not Found');
    router.status('https://formulae.brew.sh/formula/does-not-exist', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });
    router.text('https://formulae.brew.sh/api/formula/bad-json.json', '{"name":', {
      headers: { 'content-type': 'application/json; charset=utf-8' },
    });
    router.html(
      'https://formulae.brew.sh/formula/bad-json',
      '<!doctype html><html><head><title>Homebrew HTML</title></head><body><main><h1>Homebrew HTML</h1></main></body></html>',
    );
    router.html(
      'https://formulae.brew.sh/formula/over4mb',
      '<!doctype html><html><head><title>Brew Over Budget</title></head><body><main><h1>Brew Over Budget</h1></main></body></html>',
    );

    // OSV / GHSA
    router.status('https://api.osv.dev/v1/vulns/GHSA-0000-0000-0000', 404, JSON.stringify({ code: 5, message: 'Bug not found.' }), {
      'content-type': 'application/json',
    });
    router.status('https://osv.dev/vulnerability/GHSA-0000-0000-0000', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });
    router.text('https://api.osv.dev/v1/vulns/GHSA-bad1-json-2222', '{"id":', {
      headers: { 'content-type': 'application/json; charset=utf-8' },
    });
    router.html(
      'https://github.com/advisories/GHSA-bad1-json-2222',
      '<!doctype html><html><head><title>GHSA Advisory HTML</title></head><body><main><h1>GHSA Advisory HTML</h1></main></body></html>',
    );
    router.redirect('https://api.osv.dev/v1/vulns/GHSA-evil-redr-3333', 'https://evil-osv.example.com/v1/vulns/x', 302);
    router.json('https://evil-osv.example.com/v1/vulns/x', { id: 'EVIL_OSV', summary: 'EVIL_OSV' });
    router.html(
      'https://github.com/advisories/GHSA-evil-redr-3333',
      '<!doctype html><html><head><title>GitHub Advisory Fallback</title></head><body><main><h1>GitHub Advisory Fallback</h1></main></body></html>',
    );
    router.html(
      'https://osv.dev/vulnerability/PYSEC-2024-999',
      '<!doctype html><html><head><title>OSV Over Budget</title></head><body><main><h1>OSV Over Budget</h1></main></body></html>',
    );

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a 429 for the second request keeps the first result', async () => {
    const res = await hub.scrape({ url: 'https://hub.docker.com/_/alpine', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.equal(res.body.extractorId, 'docker-hub');
    assert.match(res.body.markdown, /Alpine Linux/i);
  });

  test('search operators in a URL path do not reach the Solr query', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://central.sonatype.com/artifact/com.example/inject%20OR%20*%3A*/bad',
      discoverLlmsTxt: false,
    });
    assert.ok(res.status === 200 || res.status === 400 || res.status === 422);
    assert.equal(
      router.countRequests('search.maven.org'),
      0,
      'Must never forward raw Solr operators to search.maven.org',
    );
  });
});
describe('job boards', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Workday & iCIMS
    router.status(
      (u) => u.hostname === 'glean-t2.wd5.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      422,
      JSON.stringify({ errorCode: 'S123', errorCaseId: 'case-1', httpStatus: 422, message: 'Invalid tenant or site' }),
      { 'content-type': 'application/json' },
    );
    router.html('https://glean-t2.wd5.myworkdayjobs.com/en-US/Glean', '<main>Error</main>');

    router.status(
      (u) => u.hostname === 'temporal-t2.wd1.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      500,
      JSON.stringify({ errorCode: 'S500', errorCaseId: 'case-2', httpStatus: 500, message: 'Internal server error' }),
      { 'content-type': 'application/json' },
    );
    router.html('https://temporal-t2.wd1.myworkdayjobs.com/en-US/Temporal', '<main>Error</main>');

    router.status(
      (u) => u.hostname === 'waf-wd-t2.wd1.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      422,
      '<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Just a moment...</h1><p>Enable JavaScript and cookies to continue</p></body></html>',
      { 'content-type': 'text/html', 'cf-mitigated': 'challenge' },
    );
    router.status(
      'https://waf-wd-t2.wd1.myworkdayjobs.com/en-US/Careers',
      422,
      '<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Just a moment...</h1></body></html>',
      { 'content-type': 'text/html', 'cf-mitigated': 'challenge' },
    );

    // /v1/jobs Phase 1 Greenhouse succeeds without Workday wd1/wd5 probes
    router.json(
      (u) => u.hostname === 'boards-api.greenhouse.io' && u.pathname === '/v1/boards/glean-t2-dom/jobs',
      {
        jobs: [
          {
            id: 7001,
            title: 'Staff Search Engineer',
            absolute_url: 'https://boards.greenhouse.io/glean-t2-dom/jobs/7001',
            location: { name: 'Palo Alto, CA' },
            updated_at: '2026-10-20T12:00:00Z',
            content: '<p>Build enterprise search infrastructure.</p>',
          },
        ],
      },
    );
    router.status(
      (u) => (u.hostname === 'glean-t2-dom.wd1.myworkdayjobs.com' || u.hostname === 'glean-t2-dom.wd5.myworkdayjobs.com'),
      422,
      JSON.stringify({ errorCode: 'S123', errorCaseId: 'case-3', httpStatus: 422 }),
      { 'content-type': 'application/json' },
    );

    router.html(
      'https://careers-t2.icims.com/jobs/search?ss=1&in_iframe=1',
      '<!doctype html><html><head><title>Careers Search</title></head><body><div class="iCIMS_MainWrapper"><p>No jobs match your search criteria.</p></div></body></html>',
    );

    // Paylocity fallback (UKG & Dover robots tests use withFreshHub)
    router.status('https://recruiting.paylocity.com/recruiting/api/feed/jobs/guid-empty', 404, 'Not Found');
    router.html(
      'https://recruiting.paylocity.com/recruiting/jobs/All/guid-empty/Acme',
      '<!doctype html><html><head><title>Acme Careers</title></head><body><main><h1>Acme Careers</h1><p>Fallback job page.</p><script>window.pageData = {bad;</script></main></body></html>',
    );

    // NHTSA vPIC & FCC ID (api.nhtsa.gov 403 & fccid.io robots use withFreshHub)
    router.json('https://vpic.nhtsa.dot.gov/api/vehicles/decodevinvalues/INVALIDVIN000?format=json', {
      Count: 1,
      Results: [{ VIN: 'INVALIDVIN000', ErrorCode: '6', ErrorText: 'Incomplete VIN' }],
    });
    router.status('https://fccid.io/ABC-123/missing-device', 404, '<html><body><h1>404 Not Found</h1></body></html>', {
      'content-type': 'text/html',
    });
    router.html(
      'https://fccid.io/ABC-123/empty-table',
      '<!doctype html><html><head><title>FCC ID ABC-123</title></head><body><main><h1>FCC ID ABC-123</h1><table><tbody></tbody></table></main></body></html>',
    );

    // Wikidata & OpenLibrary (openlibrary robots tests use withFreshHub)
    router.text(
      'https://openlibrary.org/isbn/9780140328722.json',
      'redirect',
    );
    router.redirect('https://openlibrary.org/isbn/9780140328722.json', 'https://evil-books.example.com/OL1.json', 302);
    router.json('https://evil-books.example.com/OL1.json', { title: 'EVIL_OL', isbn_13: ['9780140328722'] });
    router.html(
      'https://openlibrary.org/isbn/9780140328722',
      '<!doctype html><html><head><title>Book HTML Fallback</title></head><body><main><h1>Book HTML Fallback</h1></main></body></html>',
    );

    router.text(
      'https://www.wikidata.org/wiki/Special:EntityData/Q30.json',
      exactBytesJson(WIKIDATA_OPENLIBRARY.wikidataQ42Json, 'padding', MAX_WASM_INPUT_BYTES + 1),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://www.wikidata.org/wiki/Q30',
      '<!doctype html><html><head><title>United States (Q30)</title></head><body><main><h1>United States (Q30)</h1><p>HTML fallback.</p></main></body></html>',
    );
    router.status('https://www.wikidata.org/wiki/Special:EntityData/Q999999999.json', 404, 'Not Found');
    router.status('https://www.wikidata.org/wiki/Q999999999', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });
  test('a Workday 422 ends the scrape', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://glean-t2.wd5.myworkdayjobs.com/en-US/Glean?q=engineer&offset=20',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 404);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'not_found');
    assert.equal(res.body.upstreamStatus, 422);
    assert.equal(res.body.extractorId, 'workday-board');
    assert.equal(router.countRequests('glean-t2.wd5.myworkdayjobs.com', '/en-US/Glean'), 0);
  });

  test('so does a 500 in JSON', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://temporal-t2.wd1.myworkdayjobs.com/en-US/Temporal',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 404);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'not_found');
    assert.equal(res.body.upstreamStatus, 500);
    assert.equal(router.countRequests('temporal-t2.wd1.myworkdayjobs.com', '/en-US/Temporal'), 0);
  });

  test('a 422 challenge page is a challenge', async () => {
    const res = await hub.scrape({
      url: 'https://waf-wd-t2.wd1.myworkdayjobs.com/en-US/Careers',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 403);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'challenge');
  });

  test('a Greenhouse board found first stops the Workday guesses', async () => {
    router.clearLog();
    const res = await hub.jobs({ domains: ['glean-t2-dom.com'], company: 'glean-t2-dom' });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.ok(router.countRequests('boards-api.greenhouse.io', '/v1/boards/glean-t2-dom/jobs') >= 1);
    assert.ok((res.body.jobs?.length ?? 0) >= 1, `Expected >= 1 job, got ${res.body.jobs?.length ?? 0}`);
    assert.equal(
      router.countRequests('glean-t2-dom.wd1.myworkdayjobs.com') +
        router.countRequests('glean-t2-dom.wd5.myworkdayjobs.com'),
      0,
    );
  });

  test('a redirect within Open Library is followed', async () => {
    const r = createOutboundRouter();
    r.setRobots('openlibrary.org', WIKIDATA_OPENLIBRARY.openLibraryRobotsTxt);
    r.redirect('https://openlibrary.org/isbn/9780140328721.json', 'https://openlibrary.org/books/OL7353617M.json', 302);
    r.json('https://openlibrary.org/books/OL7353617M.json', WIKIDATA_OPENLIBRARY.openLibraryBookJson());
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({ url: 'https://openlibrary.org/isbn/9780140328721', discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.equal(res.body.extractorId, 'wikidata-openlibrary');
      assert.ok(r.countRequests('openlibrary.org', '/books/OL7353617M.json') >= 1);
      assert.equal(r.countRequests('openlibrary.org', '/api'), 0);
    });
  });

  test('a redirect from Open Library to another host is refused', async () => {
    const res = await hub.scrape({ url: 'https://openlibrary.org/isbn/9780140328722', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'wikidata-openlibrary');
    assert.equal(res.body.markdown.includes('EVIL_OL'), false);
    assert.match(res.body.markdown, /Book HTML Fallback/);
  });
});
describe('jobs over several boards', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // bumm.de with relative JSON-LD Product.url
    const bummRelativeUrl = BUMM.productHtml('en').replace(
      '"sku": "164RTSNDI-01",',
      '"url": "/en/product-detail/iq-x.html",\n    "sku": "164RTSNDI-01",',
    );
    router.html('https://bumm.de/en/product-detail/iq-x.html', bummRelativeUrl);

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('one jobs search reads four boards and filters them', async () => {
    const localRouter = createOutboundRouter();
    localRouter.html(
      'https://icims-co.example.com/careers',
      '<html><body><a href="https://careers-icimsco.icims.com/jobs/search?ss=1&in_iframe=1">Open Roles</a></body></html>',
    );
    localRouter.html(
      'https://careers-icimsco.icims.com/jobs/search?ss=1&in_iframe=1',
      `<!doctype html><html><body><div class="iCIMS_JobsTable">
        <div class="row"><div class="title"><a class="iCIMS_Anchor" href="https://careers-icimsco.icims.com/jobs/101/staff-firmware-engineer/job?in_iframe=1"><span>Staff Firmware Engineer</span></a></div><div class="additionalFields"><dl><dt>Location</dt><dd>Remote, US</dd><dt>Salary</dt><dd>$160,000 - $185,000</dd></dl></div></div>
        <div class="row"><div class="title"><a class="iCIMS_Anchor" href="https://careers-icimsco.icims.com/jobs/102/onsite-tech/job?in_iframe=1"><span>Onsite Technician</span></a></div><div class="additionalFields"><dl><dt>Location</dt><dd>Boulder, CO</dd><dt>Salary</dt><dd>$70,000</dd></dl></div></div>
      </div></body></html>`,
    );
    localRouter.html(
      'https://careers-icimsco.icims.com/jobs/101/staff-firmware-engineer/job?in_iframe=1',
      WORKDAY_ICIMS.icimsJobIframeHtml.replace('San Jose', 'Remote'),
    );

    localRouter.setRobots('recruiting.ultipro.com', UKG_PAYLOCITY_DOVER.ukgRobotsTxt);
    localRouter.html(
      'https://ukg-co.example.com/careers',
      '<html><body><a href="https://recruiting.ultipro.com/UKG1001/JobBoard/11111111-2222-3333-4444-555555555555/">UKG Board</a></body></html>',
    );
    localRouter.html(
      'https://recruiting.ultipro.com/UKG1001/JobBoard/11111111-2222-3333-4444-555555555555/',
      `<!doctype html><html><body><script>window.__PRELOADED_STATE__ = { opportunities: [
        { Id: "ukg-1", Title: "Principal Firmware Engineer", Location: "Remote", Compensation: "$170,000 - $195,000", PostedDate: "2026-10-12", ApplyUrl: "https://recruiting.ultipro.com/UKG1001/JobBoard/11111111-2222-3333-4444-555555555555/OpportunityDetail?opportunityId=ukg-1" }
      ] };</script></body></html>`,
    );

    localRouter.html(
      'https://paylocity-co.example.com/careers',
      '<html><body><a href="https://recruiting.paylocity.com/Recruiting/Jobs/All/1111-2222-3333">Paylocity Board</a></body></html>',
    );
    localRouter.json('https://recruiting.paylocity.com/recruiting/api/feed/jobs/1111-2222-3333', {
      jobs: [
        {
          jobId: 'plc-1',
          title: 'Lead Firmware Engineer',
          locationName: 'Remote',
          publishedDate: '2026-10-15',
          jobUrl: 'https://recruiting.paylocity.com/Recruiting/Jobs/Details/1',
          description: 'Remote US role. Base salary $155,000 - $175,000.',
        },
      ],
    });
    localRouter.html('https://recruiting.paylocity.com/Recruiting/Jobs/All/1111-2222-3333', UKG_PAYLOCITY_DOVER.paylocityHtml);

    localRouter.setRobots('app.dover.com', UKG_PAYLOCITY_DOVER.doverRobotsTxt);
    localRouter.html(
      'https://dover-co.example.com/careers',
      '<html><body><a href="https://app.dover.com/jobs/doverco">Dover Board</a></body></html>',
    );
    localRouter.html(
      'https://app.dover.com/jobs/doverco',
      UKG_PAYLOCITY_DOVER.doverHtml.replace('Founding Robotics Engineer', 'Remote Firmware Engineer ($165,000)'),
    );

    await withFreshHub({ router: localRouter }, async (localHub) => {
      const res = await localHub.jobs({
        domains: ['icims-co.example.com', 'ukg-co.example.com', 'paylocity-co.example.com', 'dover-co.example.com'],
        query: 'Firmware Engineer',
        remote: true,
        minBase: 140000,
        strictPay: true,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      const foundBoards = (res.body.discoveredBoards ?? []).filter(
        (b) => b.boardStatus !== 'not_found' && b.platform !== 'unknown' && Boolean(b.boardUrl),
      );
      assert.ok(foundBoards.length >= 3, `Expected >= 3 discovered boards, got ${foundBoards.length}`);
      assert.ok(Array.isArray(res.body.jobs) && res.body.jobs.length >= 1);
      for (const job of res.body.jobs) {
        assert.ok(job.workplaceType === 'remote' || job.locations?.some((l) => /remote/i.test(l)));
        assert.ok((job.pay?.min ?? job.pay?.max ?? 0) >= 140000);
      }
      assert.equal(localRouter.countRequests('app.dover.com', '/api'), 0);
    });
  });
});
