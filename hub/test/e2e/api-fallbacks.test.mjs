// What a scrape does when the API behind a page fails. One adapter stands for each kind of failure.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { loadCapturedFixture } from '../helpers/captured-fixtures.mjs';
import { createHubInstance, createOutboundRouter, MAX_WASM_INPUT_BYTES, withFreshHub } from './harness.mjs';

const zendeskApiFixture = loadCapturedFixture('zendesk-article-4408885959066-api');
const zendeskApiJson = JSON.parse(zendeskApiFixture.body);
const zendeskHtmlFixture = loadCapturedFixture('zendesk-article-4408885959066-html');

const frHtmlFixture = loadCapturedFixture('federal-register-2026-25962-html');
const cpscRecallHtmlFixture = loadCapturedFixture('cpsc-cipton-recall-html');

const govinfoDetailFixture = loadCapturedFixture('govinfo-cfr-title16-vol2-detail-api');
const govinfoDetailJson = JSON.parse(govinfoDetailFixture.body);
const govinfoShellFixture = loadCapturedFixture('govinfo-cfr-title16-vol2-shell-html');

const shopifySudoHtmlFixture = loadCapturedFixture('shopify-xkcd-sudo-product-html');
const dockerAlpineFixture = loadCapturedFixture('docker-hub-alpine-repo-api');

const planetscaleCareersFixture = loadCapturedFixture('planetscale-careers-html');
const greenhouseBoardFixture = loadCapturedFixture('greenhouse-board-jobs');
const outreachCareersFixture = loadCapturedFixture('outreach-careers-html');
const leverOutreachFixture = loadCapturedFixture('lever-outreach-jobs');
const ashbyResendFixture = loadCapturedFixture('ashby-board-jobs');
const paylocityBoardFixture = loadCapturedFixture('paylocity-jobs-board-html');
const doverRobotsFixture = loadCapturedFixture('dover-robots-txt');

const openLibraryRobotsFixture = loadCapturedFixture('openlibrary-robots-txt');
const openLibraryBookFixture = loadCapturedFixture('openlibrary-book-ol7353617m-api');
const openLibraryIsbnHtmlFixture = loadCapturedFixture('openlibrary-isbn-9780140328721-html');

/** Build an exact-byte HTML boundary document for >4 MiB truncation testing. */
function exactBytesBoundaryHtml(targetBytes, titleMarker, bodySnippet = '') {
  const prefix = `<!doctype html><html><head><title>${titleMarker}</title></head><body><main><h1>${titleMarker}</h1>${bodySnippet}<p>`;
  const suffix = '</p></main></body></html>';
  const overhead = Buffer.byteLength(prefix, 'utf8') + Buffer.byteLength(suffix, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < overhead ${overhead}`);
  }
  return `${prefix}${'a'.repeat(targetBytes - overhead)}${suffix}`;
}

/** Pad a real captured JSON payload to an exact byte size for >4 MiB boundary testing. */
function exactBytesBoundaryJson(baseObj, padKey, targetBytes) {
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

    // Zendesk Help Center failure & boundary cases paired with real captured Zendesk HTML/JSON
    router.status(
      'https://zd-401.zendesk.com/api/v2/help_center/en-us/articles/4408885959066.json',
      401,
      JSON.stringify({ error: "Couldn't authenticate you" }),
      { 'content-type': 'application/json' },
    );
    router.html(
      'https://zd-401.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      zendeskHtmlFixture.body,
    );

    // Hostile truncated JSON twin -> falls back to real captured HTML
    router.text(
      'https://zd-cut.zendesk.com/api/v2/help_center/en-us/articles/4408885959066.json',
      '{"article":{"id":4408885959066,',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://zd-cut.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      zendeskHtmlFixture.body,
    );

    // >4 MiB boundary JSON built from real captured Zendesk article payload
    router.text(
      'https://zd-over4mb.zendesk.com/api/v2/help_center/en-us/articles/4408885959066.json',
      exactBytesBoundaryJson(zendeskApiJson, 'padding', MAX_WASM_INPUT_BYTES + 1),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://zd-over4mb.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      zendeskHtmlFixture.body,
    );

    // Hostile cross-host redirect on API twin -> rejected, falls back to real captured origin HTML
    router.redirect(
      'https://zd-redir.zendesk.com/api/v2/help_center/en-us/articles/4408885959066.json',
      'https://untrusted-redirect-trap.example.org/api/v2/help_center/en-us/articles/4408885959066.json',
      302,
    );
    router.json('https://untrusted-redirect-trap.example.org/api/v2/help_center/en-us/articles/4408885959066.json', {
      article: { id: 4408885959066, title: 'UNTRUSTED_ZD_MARKER', body: '<p>Cross-host</p>', draft: false },
    });
    router.html(
      'https://zd-redir.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      zendeskHtmlFixture.body,
    );

    // Federal Register failure & XSS-field sanitization cases
    router.status('https://www.federalregister.gov/api/v1/documents/2024-99999.json', 404, '{"error":"not found"}', {
      'content-type': 'application/json',
    });
    router.status(
      'https://www.federalregister.gov/documents/2024/01/02/2024-99999/missing',
      404,
      '<html><body><h1>Not Found</h1></body></html>',
      { 'content-type': 'text/html' },
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2026-25962.json', {});
    router.html(
      'https://www.federalregister.gov/documents/2026/12/21/2026-25962/heavy-walled-rectangular-welded-carbon-steel-pipes-and-tubes-from-mexico-final-results-of',
      frHtmlFixture.body,
    );
    // Hostile XSS/null-field boundary JSON input
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00003.json', {
      document_number: '2024-00003',
      title: 'Minimal Notice',
      agencies: [],
      cfr_references: [],
      docket_ids: [],
      effective_on: null,
      pdf_url: 'javascript:alert(1)',
    });

    // CPSC & SaferProducts: real captured recall HTML with and without recall ID
    router.status(
      (u) =>
        u.hostname === 'www.saferproducts.gov' &&
        u.pathname === '/RestWebServices/Recall' &&
        (u.searchParams.get('RecallNumber') === '27098' || u.searchParams.get('RecallNumber') === '27-098'),
      500,
      'Internal Server Error',
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2027/No-Recall-Number-Page',
      cpscRecallHtmlFixture.body.replaceAll('27-098', '').replaceAll('27098', ''),
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2027/Cipton-Recalls-Bicycle-Helmets-Due-to-Risk-of-Serious-Injury-or-Death-from-Head-Injury-Violate-Mandatory-Standard-for-Bicycle-Helmets',
      cpscRecallHtmlFixture.body,
    );

    // US CFR GovInfo: >4 MiB boundary document + double-404 on real captured Angular SPA shell
    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol2/html/CFR-2023-title16-vol2.htm',
      exactBytesBoundaryHtml(MAX_WASM_INPUT_BYTES + 1, '16 CFR Vol 2 Huge'),
    );
    router.json(
      (u) =>
        u.hostname === 'www.govinfo.gov' &&
        u.pathname === '/wssearch/getContentDetail' &&
        u.searchParams.get('packageId') === 'CFR-2023-title16-vol2',
      govinfoDetailJson,
    );
    router.html('https://www.govinfo.gov/app/details/CFR-2023-title16-vol2', govinfoShellFixture.body);

    // Hostile empty Angular SPA shell boundary input when both GovInfo document & summary 404
    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title49-404/html/CFR-2023-title49-404.htm', 404, 'Not Found');
    router.status(
      (u) =>
        u.hostname === 'www.govinfo.gov' &&
        u.pathname === '/wssearch/getContentDetail' &&
        u.searchParams.get('packageId') === 'CFR-2023-title49-404',
      404,
      'Not Found',
    );
    router.html(
      'https://www.govinfo.gov/app/details/CFR-2023-title49-404',
      '<!doctype html><html><head><title>GovInfo</title></head><body><app-root></app-root></body></html>',
    );

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('401: the page is read', async () => {
    const res = await hub.scrape({
      url: 'https://zd-401.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.match(res.body.markdown, /Business rules/i);
    assert.ok(router.countRequests('zd-401.zendesk.com', '/hc/en-us/articles/4408885959066-Lesson-4-Business-rules') >= 1);
  });

  test('cut JSON: the page is read', async () => {
    const res = await hub.scrape({
      url: 'https://zd-cut.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.match(res.body.markdown, /Business rules/i);
  });

  test('an article over 4 MiB is read from the API', async () => {
    const res = await hub.scrape({
      url: 'https://zd-over4mb.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.extractorId, 'zendesk-hc');
  });

  test('a redirect to another host is refused', async () => {
    const res = await hub.scrape({
      url: 'https://zd-redir.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'zendesk-hc');
    assert.equal(res.body.markdown.includes('UNTRUSTED_ZD_MARKER'), false);
    assert.match(res.body.markdown, /Business rules/i);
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
      url: 'https://www.federalregister.gov/documents/2026/12/21/2026-25962/heavy-walled-rectangular-welded-carbon-steel-pipes-and-tubes-from-mexico-final-results-of',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'federal-register');
    assert.match(res.body.markdown, /Carbon Steel Pipes/i);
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
      url: 'https://www.cpsc.gov/Recalls/2027/No-Recall-Number-Page',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.match(res.body.markdown, /Cipton/i);
    assert.equal(router.countRequests('www.saferproducts.gov'), 0);
  });

  test('a 500 from the second request keeps the page', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.cpsc.gov/Recalls/2027/Cipton-Recalls-Bicycle-Helmets-Due-to-Risk-of-Serious-Injury-or-Death-from-Head-Injury-Violate-Mandatory-Standard-for-Bicycle-Helmets',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.match(res.body.markdown, /27-098/);
    assert.ok(router.countRequests('www.saferproducts.gov', '/RestWebServices/Recall') >= 1);
  });

  test('a document over 4 MiB is read, and its answer says where it stops', async () => {
    const res = await hub.scrape({
      url: 'https://www.govinfo.gov/app/details/CFR-2023-title16-vol2',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.equal(res.body.extractorId, 'us-cfr-govinfo');
    assert.match(res.body.markdown, /16 CFR Vol 2 Huge/);
    assert.ok((res.body.warnings ?? []).some((w) => /first 2 MiB/.test(w)));
  });

  test('the document and its summary both 404: an empty page is not an answer', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.govinfo.gov/app/details/CFR-2023-title49-404',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 503);
    assert.equal(res.body.error, 'adapter_unavailable');
    assert.ok(router.countRequests('www.govinfo.gov', '/wssearch/getContentDetail') >= 1);
  });
});

describe('API failures (2)', () => {
  test('a 403 for the second request keeps the page', async () => {
    const router = createOutboundRouter();
    router.html('https://store.xkcd.com/products/xkc-tshirt-00073-sudo', shopifySudoHtmlFixture.body);
    router.status('https://store.xkcd.com/products/xkc-tshirt-00073-sudo.json', 403, 'WAF Blocked');
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://store.xkcd.com/products/xkc-tshirt-00073-sudo',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      assert.match(res.body.markdown, /Sudo/i);
      assert.ok(router.countRequests('store.xkcd.com', '/products/xkc-tshirt-00073-sudo.json') >= 1);
    });
  });
});

describe('API failures (3)', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Docker Hub repo JSON succeeds while secondary /tags returns 429
    router.json('https://hub.docker.com/v2/repositories/library/alpine/', JSON.parse(dockerAlpineFixture.body));
    router.status(
      (u) => u.hostname === 'hub.docker.com' && u.pathname === '/v2/repositories/library/alpine/tags',
      429,
      'Too Many Requests',
    );

    // Hostile Maven Central Solr injection path guard
    router.html(
      (u) => u.hostname === 'central.sonatype.com' && u.pathname.startsWith('/artifact/com.example/inject'),
      '<!doctype html><html><head><title>Invalid Artifact</title></head><body><main><h1>Invalid Artifact</h1></main></body></html>',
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
    assert.match(res.body.markdown, /Alpine/i);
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

    // Hostile Workday error and Cloudflare challenge responses
    router.status(
      (u) => u.hostname === 'glean-422.wd5.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      422,
      JSON.stringify({ errorCode: 'S123', errorCaseId: 'case-1', httpStatus: 422, message: 'Invalid tenant or site' }),
      { 'content-type': 'application/json' },
    );
    router.html('https://glean-422.wd5.myworkdayjobs.com/en-US/Glean', '<main>Error</main>');

    router.status(
      (u) => u.hostname === 'temporal-500.wd1.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      500,
      JSON.stringify({ errorCode: 'S500', errorCaseId: 'case-2', httpStatus: 500, message: 'Internal server error' }),
      { 'content-type': 'application/json' },
    );
    router.html('https://temporal-500.wd1.myworkdayjobs.com/en-US/Temporal', '<main>Error</main>');

    router.status(
      (u) => u.hostname === 'waf-wd.wd1.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      422,
      '<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Just a moment...</h1><p>Enable JavaScript and cookies to continue</p></body></html>',
      { 'content-type': 'text/html', 'cf-mitigated': 'challenge' },
    );
    router.status(
      'https://waf-wd.wd1.myworkdayjobs.com/en-US/Careers',
      422,
      '<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Just a moment...</h1></body></html>',
      { 'content-type': 'text/html', 'cf-mitigated': 'challenge' },
    );

    // Real captured Greenhouse board for planetscale.com stops Workday wd1/wd5 guesses
    router.html('https://planetscale.com/careers', planetscaleCareersFixture.body);
    router.html('https://planetscale.com/', planetscaleCareersFixture.body);
    router.json(
      (u) => u.hostname === 'boards-api.greenhouse.io' && u.pathname === '/v1/boards/planetscale/jobs',
      JSON.parse(greenhouseBoardFixture.body),
    );
    router.status(
      (u) => u.hostname === 'planetscale.wd1.myworkdayjobs.com' || u.hostname === 'planetscale.wd5.myworkdayjobs.com',
      422,
      JSON.stringify({ errorCode: 'S123', errorCaseId: 'case-3', httpStatus: 422 }),
      { 'content-type': 'application/json' },
    );

    // Hostile cross-host redirect on Open Library ISBN JSON -> falls back to real captured ISBN HTML
    router.redirect('https://openlibrary.org/isbn/9780140328721.json', 'https://untrusted-books.example.com/OL1.json', 302);
    router.json('https://untrusted-books.example.com/OL1.json', { title: 'EVIL_OL', isbn_13: ['9780140328721'] });
    router.html('https://openlibrary.org/isbn/9780140328721', openLibraryIsbnHtmlFixture.body);

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a Workday 422 ends the scrape', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://glean-422.wd5.myworkdayjobs.com/en-US/Glean?q=engineer&offset=20',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 404);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'not_found');
    assert.equal(res.body.upstreamStatus, 422);
    assert.equal(res.body.extractorId, 'workday-board');
    assert.equal(router.countRequests('glean-422.wd5.myworkdayjobs.com', '/en-US/Glean'), 0);
  });

  test('so does a 500 in JSON', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://temporal-500.wd1.myworkdayjobs.com/en-US/Temporal',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 404);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'not_found');
    assert.equal(res.body.upstreamStatus, 500);
    assert.equal(router.countRequests('temporal-500.wd1.myworkdayjobs.com', '/en-US/Temporal'), 0);
  });

  test('a 422 challenge page is a challenge', async () => {
    const res = await hub.scrape({
      url: 'https://waf-wd.wd1.myworkdayjobs.com/en-US/Careers',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 403);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.outcome, 'challenge');
  });

  test('a Greenhouse board found first stops the Workday guesses', async () => {
    router.clearLog();
    const res = await hub.jobs({ domains: ['planetscale.com'], company: 'planetscale' });
    assert.equal(res.status, 200);
    assert.equal(res.body.ok, true);
    assert.ok(router.countRequests('boards-api.greenhouse.io', '/v1/boards/planetscale/jobs') >= 1);
    assert.ok((res.body.jobs?.length ?? 0) >= 1, `Expected >= 1 job, got ${res.body.jobs?.length ?? 0}`);
    assert.equal(
      router.countRequests('planetscale.wd1.myworkdayjobs.com') +
        router.countRequests('planetscale.wd5.myworkdayjobs.com'),
      0,
    );
  });

  test('a redirect within Open Library is followed', async () => {
    const r = createOutboundRouter();
    r.setRobots('openlibrary.org', openLibraryRobotsFixture.body);
    r.redirect('https://openlibrary.org/isbn/9780140328721.json', 'https://openlibrary.org/books/OL7353617M.json', 302);
    r.json('https://openlibrary.org/books/OL7353617M.json', JSON.parse(openLibraryBookFixture.body));
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({ url: 'https://openlibrary.org/isbn/9780140328721', discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.equal(res.body.extractorId, 'wikidata-openlibrary');
      assert.ok(r.countRequests('openlibrary.org', '/books/OL7353617M.json') >= 1);
      assert.equal(r.countRequests('openlibrary.org', '/api'), 0);
    });
  });

  test('a redirect from Open Library to another host is refused', async () => {
    const res = await hub.scrape({ url: 'https://openlibrary.org/isbn/9780140328721', discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.extractorId, 'wikidata-openlibrary');
    assert.equal(res.body.markdown.includes('EVIL_OL'), false);
    assert.match(res.body.markdown, /Fantastic Mr\. Fox/i);
  });
});

describe('jobs over several boards', () => {
  test('one jobs search reads four boards and filters them', async () => {
    const localRouter = createOutboundRouter();

    // Board 1: Greenhouse (planetscale.com)
    localRouter.html('https://planetscale.com/careers', planetscaleCareersFixture.body);
    localRouter.html('https://planetscale.com/', planetscaleCareersFixture.body);
    localRouter.json(
      (u) => u.hostname === 'boards-api.greenhouse.io' && u.pathname === '/v1/boards/planetscale/jobs',
      JSON.parse(greenhouseBoardFixture.body),
    );

    // Board 2: Lever (www.outreach.ai)
    localRouter.html('https://www.outreach.ai/company/working-at-outreach', outreachCareersFixture.body);
    localRouter.html('https://www.outreach.ai/careers', outreachCareersFixture.body);
    localRouter.html('https://www.outreach.ai/', outreachCareersFixture.body);
    localRouter.json(
      (u) => u.hostname === 'api.lever.co' && u.pathname === '/v0/postings/outreach',
      JSON.parse(leverOutreachFixture.body),
    );

    // Board 3: Ashby (resend.com)
    localRouter.json(
      (u) => u.hostname === 'api.ashbyhq.com' && u.pathname === '/posting-api/job-board/resend',
      JSON.parse(ashbyResendFixture.body),
    );

    // Board 4: Paylocity (direct captured board HTML) + Dover robots guard
    localRouter.html(
      'https://recruiting.paylocity.com/Recruiting/Jobs/All/cfe0e892-760a-4f34-b732-e6d0be968d4f',
      paylocityBoardFixture.body,
    );
    localRouter.setRobots('app.dover.com', doverRobotsFixture.body);

    await withFreshHub({ router: localRouter }, async (localHub) => {
      const res = await localHub.jobs({
        domains: ['planetscale.com', 'www.outreach.ai', 'resend.com'],
        urls: ['https://recruiting.paylocity.com/Recruiting/Jobs/All/cfe0e892-760a-4f34-b732-e6d0be968d4f'],
        query: 'Engineer',
        remote: true,
        minBase: 140000,
        strictPay: true,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      const foundBoards = (res.body.discoveredBoards ?? []).filter(
        (b) => b.boardStatus !== 'not_found' && b.platform !== 'unknown' && Boolean(b.boardUrl),
      );
      const platforms = [...new Set(foundBoards.map((b) => b.platform))].sort();
      assert.ok(foundBoards.length >= 3, `Expected >= 3 discovered boards, got ${foundBoards.length}`);
      assert.ok(platforms.includes('greenhouse') && platforms.includes('lever') && platforms.includes('ashby'));
      assert.ok(localRouter.countRequests('recruiting.paylocity.com', '/Recruiting/Jobs/All/') >= 1);
      assert.ok(Array.isArray(res.body.jobs) && res.body.jobs.length >= 1);
      for (const job of res.body.jobs) {
        assert.ok(job.workplaceType === 'remote' || job.locations?.some((l) => /remote/i.test(l)));
        assert.ok((job.pay?.min ?? job.pay?.max ?? 0) >= 140000);
      }
      assert.equal(localRouter.countRequests('app.dover.com', '/api'), 0);
    });
  });
});
