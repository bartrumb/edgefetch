// What a scrape does after an API answers with an error: which second requests it makes, and how many.

import assert from 'node:assert/strict';
import test from 'node:test';

import { recoverSsrHydrationContent } from '../src/extractors/framework-hydration';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { buildCrawlChildSpans } from '../src/otel';
import { executeScrapeCall, extractHtmlDocument } from '../src/scrape';
import { callCoreWasm, resetIsolateBudgetForTests } from '../src/wasm-bridge';

function okReply(url: string, contentType: string, body: string, finalUrl = url) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [{ id: 'r1', url, finalUrl, status: 200, outcome: 'ok', contentType, body }],
    }),
  };
}

test('Workday 422 and 500 JSON replies are not_found at once, and a 422 challenge page is not', async () => {
  resetIsolateBudgetForTests();
  const res422 = await executeScrapeCall({
    payload: { url: 'https://glean.wd5.myworkdayjobs.com/en-US/Glean?q=engineer&offset=20', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'ats-workday-board',
            url: 'https://glean.wd5.myworkdayjobs.com/wday/cxs/glean/Glean/jobs',
            finalUrl: 'https://glean.wd5.myworkdayjobs.com/wday/cxs/glean/Glean/jobs',
            status: 422,
            outcome: 'http_error',
            contentType: 'application/json',
            body: JSON.stringify({ errorCode: 'S17', errorCaseId: 'case-1', httpStatus: 422, message: 'invalid site' }),
          },
        ],
      }),
    }),
  });
  assert.equal(res422.status, 404);
  assert.equal(res422.body.outcome, 'not_found');
  assert.equal(res422.body.upstreamStatus, 422);

  const res500 = await executeScrapeCall({
    payload: { url: 'https://temporal.wd1.myworkdayjobs.com/en-US/Temporal', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'ats-workday-board',
            url: 'https://temporal.wd1.myworkdayjobs.com/wday/cxs/temporal/Temporal/jobs',
            finalUrl: 'https://temporal.wd1.myworkdayjobs.com/wday/cxs/temporal/Temporal/jobs',
            status: 500,
            outcome: 'http_error',
            contentType: 'application/json',
            body: JSON.stringify({ errorCode: 'INTERNAL_SERVER_ERROR', message: 'Internal Server Error' }),
          },
        ],
      }),
    }),
  });
  assert.equal(res500.status, 404);
  assert.equal(res500.body.upstreamStatus, 500);

  let html422Calls = 0;
  const cf422 = await executeScrapeCall({
    payload: { url: 'https://cf.wd5.myworkdayjobs.com/en-US/Board', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => {
      html422Calls++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'r1',
              url: 'https://cf.wd5.myworkdayjobs.com/wday/cxs/cf/Board/jobs',
              finalUrl: 'https://cf.wd5.myworkdayjobs.com/wday/cxs/cf/Board/jobs',
              status: 422,
              outcome: 'http_error',
              contentType: 'text/html',
              body: '<!doctype html><html><title>Just a moment...</title><body>cf-challenge</body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.notEqual(cf422.status, 404);
  assert.ok(html422Calls >= 1);
});

test('a 422 for an unknown Workday site is not_found after one fetch', async () => {
  for (const [label, body] of [
    ['json without case id', JSON.stringify({ errorCode: 'HTTP_422', httpStatus: 422, message: 'Unprocessable Entity' })],
    ['empty body', ''],
  ] as const) {
    resetIsolateBudgetForTests();
    const fetched: string[] = [];
    const res = await executeScrapeCall({
      payload: { url: 'https://synthco.wd5.myworkdayjobs.com/SYNTHCOExternalCareerSite', discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_target, rawCall) => {
        const req0 = (JSON.parse(rawCall) as { requests: Array<{ url: string }> }).requests[0]!;
        fetched.push(req0.url);
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'ats-workday-board',
                url: req0.url,
                finalUrl: req0.url,
                status: 422,
                outcome: 'error',
                contentType: 'application/json',
                body,
              },
            ],
          }),
        };
      },
    });
    assert.equal(res.status, 404, `${label}: ${JSON.stringify(res.body).slice(0, 300)}`);
    assert.equal(res.body.outcome, 'not_found', label);
    assert.equal(res.body.retryable, false, label);
    assert.equal(res.body.upstreamStatus, 422, label);
    assert.deepEqual(
      fetched,
      ['https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/SYNTHCOExternalCareerSite/jobs'],
      `${label}: only the CXS API is asked; the HTML board page is never fetched`,
    );
  }
});

test('fetch spans record an unknown Workday site as not_found and not as an error', () => {
  const replyText = JSON.stringify({
    results: [
      {
        id: 'ats-workday-board',
        url: 'https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/External/jobs',
        status: 422,
        outcome: 'error',
        contentType: 'application/json',
        body: JSON.stringify({ errorCode: 'S17', errorCaseId: 'case-9', httpStatus: 422 }),
      },
      {
        id: 'ats-workday-board-waf',
        url: 'https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/Careers/jobs',
        status: 422,
        outcome: 'error',
        contentType: 'text/html',
        body: '<html><title>Access denied</title></html>',
      },
    ],
  });
  const isExpectedMiss = (it: { status: number; contentType: string; body: string }) =>
    callCoreWasm<{ ok: boolean }>('jobs_probe_policy', {
      kind: 'workday_definitive_miss',
      specId: 'workday-board',
      status: it.status,
      contentType: it.contentType,
      body: it.body,
    }).ok;
  const base = { traceId: 'a'.repeat(32), parentSpanId: 'b'.repeat(16), via: 'container', endTimeMs: Date.now(), replyText };
  const [miss, waf] = buildCrawlChildSpans({ ...base, isExpectedMiss });
  assert.equal(miss!.statusOk, true);
  assert.equal(miss!.attributes?.['crawler.outcome'], 'not_found');
  assert.equal(miss!.attributes?.['edgefetch.expected_miss'], true);
  assert.equal(waf!.statusOk, false, 'a WAF-looking 422 stays an error span');
  assert.equal(waf!.attributes?.['crawler.outcome'], 'error');
  const [plain] = buildCrawlChildSpans(base);
  assert.equal(plain!.statusOk, false, 'without the check (non-Workday sources) a 422 stays an error span');
});

test('a 403 from the NHTSA API is not requested twice, and a cut body adds a warning', async () => {
  resetIsolateBudgetForTests();
  let nhtsaCalls = 0;
  const nhtsaUrl = 'https://api.nhtsa.gov/recalls/recallsByVehicle?make=blocked&model=test&modelYear=2024';
  const nhtsaRes = await executeScrapeCall({
    payload: { url: nhtsaUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => {
      nhtsaCalls++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{ id: 'twin', url: nhtsaUrl, finalUrl: nhtsaUrl, status: 403, outcome: 'http_error', body: '' }],
        }),
      };
    },
  });
  assert.equal(nhtsaCalls, 1);
  assert.ok(nhtsaRes.status === 403 || nhtsaRes.status === 422);

  // F06.T2.1 GovInfo large body omitted -> summary fallback + truncated warning
  const govUrl = 'https://www.govinfo.gov/app/details/CFR-2023-title16-vol2/CFR-2023-title16-vol2-part1500';
  const govPkgUrl = 'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol2/html/CFR-2023-title16-vol2-part1500.htm';
  const govRes = await executeScrapeCall({
    payload: { url: govUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawCall) => {
      const req0 = (JSON.parse(rawCall) as { requests: Array<{ url: string }> }).requests[0]!;
      if (req0.url.includes('/wssearch/getContentDetail')) {
        return okReply(
          req0.url,
          'application/json',
          JSON.stringify({
            title: '16 CFR Part 1500 — Hazardous Substances and Articles',
            packageId: 'CFR-2023-title16-vol2',
            granuleId: 'CFR-2023-title16-vol2-part1500',
            collectionName: 'Code of Federal Regulations',
            download: {
              pdfLink: '/content/pkg/CFR-2023-title16-vol2/pdf/CFR-2023-title16-vol2-part1500.pdf',
              htmlLink: '/content/pkg/CFR-2023-title16-vol2/html/CFR-2023-title16-vol2-part1500.htm',
            },
          }),
        );
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'twin',
              url: govPkgUrl,
              finalUrl: govPkgUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              bodyOmitted: true,
              truncated: true,
              body: '',
            },
          ],
        }),
      };
    },
  });
  assert.equal(govRes.status, 200);
  const warnings = (govRes.body.warnings ?? []) as string[];
  assert.ok(warnings.some((w) => /truncat|4\s*MiB|body/i.test(w)), `expected large-body warning, got: ${JSON.stringify(warnings)}`);
});

test('NFPA and YouTube pages skip the automatic render, and iCIMS pages include the job', async () => {
  resetIsolateBudgetForTests();
  const renderRequests: string[] = [];

  const nfpaHtml = `<!doctype html><html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"layoutData":{"sitecore":{"route":{"placeholders":{"jss-main":[{"componentName":"PageTitle","fields":{"Title":{"value":"NFPA 70"}}}]}}}}}}}</script></body></html>`;
  const nfpaRes = await executeScrapeCall({
    payload: { url: 'https://www.nfpa.org/codes-and-standards/nfpa-70-standard-development/70', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, rawCall) => {
      const req0 = (JSON.parse(rawCall) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req0.id.includes('render')) renderRequests.push(req0.id);
      return okReply(req0.url, 'text/html', nfpaHtml);
    },
  });
  assert.equal(nfpaRes.status, 200);
  assert.equal(nfpaRes.body.rendered, false);

  const ytHtml = `<html><head><title>Test Video</title></head><body><script>var ytInitialPlayerResponse = {"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Torque Test","author":"Lab","lengthSeconds":"120","shortDescription":"Bosch CX Gen5 85 Nm"}};</script></body></html>`;
  const ytRes = await executeScrapeCall({
    payload: { url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, rawCall) => {
      const req0 = (JSON.parse(rawCall) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req0.id.includes('render')) renderRequests.push(req0.id);
      return okReply(req0.url, 'text/html', ytHtml);
    },
  });
  assert.equal(ytRes.status, 200);
  assert.equal(ytRes.body.rendered, false);
  assert.equal(renderRequests.length, 0);

  const icimsHtml = `<!doctype html><html><head><title>Firmware Engineer</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Firmware Engineer","url":"https://careers-acme.icims.com/jobs/4123/firmware-engineer/job","hiringOrganization":{"@type":"Organization","name":"Acme"}}</script></head><body><main><h1>Firmware Engineer</h1><p>Build CAN-bus motor firmware.</p></main></body></html>`;
  const icimsRes = await executeScrapeCall({
    payload: { url: 'https://careers-acme.icims.com/jobs/4123/firmware-engineer/job', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, rawCall) => {
      const req0 = (JSON.parse(rawCall) as { requests: Array<{ url: string }> }).requests[0]!;
      return okReply(req0.url, 'text/html', icimsHtml);
    },
  });
  assert.equal(icimsRes.status, 200);
  assert.equal(icimsRes.body.extractorId, 'icims');
  assert.equal((icimsRes.body.jobPosting as { title?: string } | undefined)?.title, 'Firmware Engineer');
});

test('GovInfo truncation, Dover pages, large link lists and Shimano documents recover their text', async () => {
  resetIsolateBudgetForTests();

  // 1. GovInfo outcome: 'ok', truncated: true, non-empty body triggers /wssearch/getContentDetail + 4 MiB warning
  const govUrl = 'https://www.govinfo.gov/app/details/CFR-2023-title16-vol2/CFR-2023-title16-vol2-part1500';
  const govPkgUrl = 'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol2/html/CFR-2023-title16-vol2-part1500.htm';
  let summaryCalled = false;
  const govTruncRes = await executeScrapeCall({
    payload: { url: govUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawCall) => {
      const req0 = (JSON.parse(rawCall) as { requests: Array<{ url: string }> }).requests[0]!;
      if (req0.url.includes('/wssearch/getContentDetail')) {
        summaryCalled = true;
        return okReply(
          req0.url,
          'application/json',
          JSON.stringify({
            title: '16 CFR Part 1500 — Truncated Fallback',
            packageId: 'CFR-2023-title16-vol2',
            granuleId: 'CFR-2023-title16-vol2-part1500',
            collectionName: 'Code of Federal Regulations',
          }),
        );
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'twin',
              url: govPkgUrl,
              finalUrl: govPkgUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              truncated: true,
              body: '<html><title>Partial CFR</title><body><main><h1>16 CFR 1500</h1><p>Truncated primary body.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(govTruncRes.status, 200);
  assert.equal(summaryCalled, true);
  const truncWarnings = (govTruncRes.body.warnings ?? []) as string[];
  assert.ok(truncWarnings.some((w) => /4\s*MiB|truncat/i.test(w)), `expected 4 MiB warning, got ${JSON.stringify(truncWarnings)}`);

  // 2. sap-rmk-jibe must not match jobs.dover.com or app.dover.com
  assert.equal(resolveSiteExtractorTwin('https://jobs.dover.com/api/jobs'), null);
  assert.equal(resolveSiteExtractorTwin('https://app.dover.com/api/jobs'), null);
  const doverSitemapDoc = extractHtmlDocument(
    `<rss xmlns:g="http://base.google.com/ns/1.0"><channel><item><title>Eng</title><link>https://jobs.dover.com/1</link><g:location>Remote</g:location><g:employer>Dover</g:employer></item></channel></rss>`,
    { baseUrl: 'https://jobs.dover.com/sitemap.xml', onlyMainContent: true },
  );
  assert.notEqual(doverSitemapDoc.extractorId, 'sap-rmk-jibe');
  assert.notEqual(doverSitemapDoc.extractorId, 'sap-rmk');

  // 3. giant-liv-bikes WASM round-trip: nested <p>, /shop/ link exclusion, /int/shop/cart rejected
  const giantDoc = extractHtmlDocument(
    `<!doctype html><html><body><main><h1>Defy</h1><div><p>Nested overview for Giant Defy.</p></div><nav><a href="https://uk.giant-bicycles.com/us/shop/checkout">Cart</a></nav><a href="https://uk.giant-bicycles.com/manuals/defy.pdf">Manual</a></main></body></html>`,
    { baseUrl: 'https://uk.giant-bicycles.com/us/defy', onlyMainContent: true },
  );
  assert.equal(giantDoc.extractorId, 'giant-liv-bikes');
  assert.ok(giantDoc.markdown.includes('Nested overview for Giant Defy'));
  assert.ok(!giantDoc.links.some((l) => l.includes('/shop/checkout')));

  const giantIntShop = extractHtmlDocument(`<html><body><main><h1>Cart</h1></main></body></html>`, {
    baseUrl: 'https://www.giant-bicycles.com/int/shop/cart',
    onlyMainContent: true,
  });
  assert.notEqual(giantIntShop.extractorId, 'giant-liv-bikes');

  // 4. Shimano RSC sibling object before TableSpecContents via WASM
  const rscHtml = `<!doctype html><html><body><div id="__next"><div>Loading...</div></div><script>self.__next_f.push([1,"1:[\\"$\\",\\"$L1\\",null,{\\"meta\\":{\\"foo\\":1},\\"TableSpecContents\\":[{\\"categoryName\\":\\"Drive Unit\\",\\"specs\\":[{\\"specName\\":\\"Peak Power\\",\\"specValue\\":\\"600 W\\"}]}]},BROKEN_TAIL\\n"])</script></body></html>`;
  const hyd = recoverSsrHydrationContent(rscHtml, 'https://productinfo.shimano.com/en/product/DU-EP801');
  assert.ok(hyd && hyd.markdown.includes('600 W'));
});
