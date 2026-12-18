// Which redirects of an API request are trusted.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { fetchWithOfficialApiKey, redactSecretsInBody, scrubSecretFromText } from '../src/api-keys';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { fakeNodeFetch, resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { postExtractHtml } from './post-fetch-wasm';

interface B3Fixture {
  adapterId: string;
  mode: 'twin' | 'html';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    inputUrl?: string;
    finalUrl?: string;
    payload: string;
  }>;
}

function reqUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

test('redirects within a site pass; other hosts and loopback addresses are refused', () => {
  // 1. Wildcard *.zendesk.com: same-host passes; cross-host redirect to custom HC domain fails open.
  assert.equal(
    isTrustedTwinRedirectUrl(
      'zendesk-hc',
      'https://acme.zendesk.com/api/v2/help_center/en-us/articles/440.json',
      { finalUrl: 'https://acme.zendesk.com/api/v2/help_center/en-us/articles/440.json' },
    ),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl(
      'zendesk-hc',
      'https://acme.zendesk.com/api/v2/help_center/en-us/articles/440.json',
      { finalUrl: 'https://help.customdomain.com/api/v2/help_center/en-us/articles/440.json' },
    ),
    false,
  );

  // 2. Open Library same-host 302 redirect (/isbn/*.json -> /books/OL...M.json) passes.
  assert.equal(
    isTrustedTwinRedirectUrl(
      'wikidata-openlibrary',
      'https://openlibrary.org/isbn/9780140328721.json',
      { finalUrl: 'https://openlibrary.org/books/OL7353617M.json' },
    ),
    true,
  );

  // 3. CPSC non-wildcard cross-host redirect (saferproducts.gov -> www.saferproducts.gov) passes.
  assert.equal(
    isTrustedTwinRedirectUrl(
      'cpsc-recalls',
      'https://saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123',
      { finalUrl: 'https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123' },
    ),
    true,
  );

  // 4. SSRF loopback redirect is blocked.
  assert.equal(
    isTrustedTwinRedirectUrl(
      'maven-central',
      'https://search.maven.org/solrsearch/select?q=g:a',
      { finalUrl: 'https://127.0.0.1/secret' },
    ),
    false,
  );
});

test('a sanctions list that redirects to an unknown bucket or an error file is refused, and encoded secrets are scrubbed', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. P1: ofac-sdn S3 redirect rejects /exports/error/SDN.XML, /Published/error/SDN.XML, evil-bucket, wrong region, and notice.html
  //    AND both executeScrapeCall + executeExtractCall fail closed (contentState !== 'active', zero second-hop retry)
  const ofacSourceUrl = 'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML';
  const ofacFx = JSON.parse(readFileSync(resolveAdapterFixturePath('ofac-sdn'), 'utf8')) as B3Fixture;
  for (const goodS3 of [
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/Current/SDN.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/2026-11-20/SDN.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/4bd23a9b-4fdf-4f09-a396-4d7e72836c71/2026-11-20/6b7c553e-b803-4d42-8b47-9585baa70caa/SDN.XML?X-Amz-Expires=3600',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/SDN.XML',
  ]) {
    assert.equal(isTrustedTwinRedirectUrl('ofac-sdn', ofacSourceUrl, { finalUrl: goodS3 }), true, `good S3 must pass: ${goodS3}`);
    assert.equal(isTwinRedirectedToErrorPage(ofacSourceUrl, { finalUrl: goodS3 }), false);
    const okScrape = await executeScrapeCall({
      payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: ofacSourceUrl, finalUrl: goodS3, outcome: 'ok', status: 200, contentType: 'application/xml', body: ofacFx.mockPayload }],
          }),
        };
      },
    });
    assert.equal(okScrape.body.contentState, 'active', `good S3 scrape must stay active: ${goodS3}`);
  }

  const untrustedRedirects = [
    {
      name: 'nested /exports/error/SDN.XML',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'nested /Published/error/SDN.XML',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/error/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'nested /Published/error_page/SDN.XML',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/error_page/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'nested /Published/error-page/SDN.XML',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/error-page/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'nested /Published/maintenance/SDN.XML',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/maintenance/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'arbitrary S3 bucket',
      finalUrl: 'https://evil-bucket.s3.us-gov-west-1.amazonaws.com/Published/Current/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'wrong S3 region',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.amazonaws.com/Published/Current/SDN.XML',
      contentType: 'application/xml',
      body: ofacFx.mockPayload,
    },
    {
      name: 'non-XML notice.html on S3 host',
      finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/Current/notice.html',
      contentType: 'text/html',
      body: `<!doctype html><html><head><title>Notice</title></head><body><main><h1>OFAC Notice</h1><p>${'Please download the latest list from our portal. '.repeat(20)}</p></main></body></html>`,
    },
  ];
  for (const tc of untrustedRedirects) {
    assert.equal(
      isTrustedTwinRedirectUrl('ofac-sdn', ofacSourceUrl, { finalUrl: tc.finalUrl }),
      false,
      `${tc.name} must fail isTrustedTwinRedirectUrl`,
    );
    let scrapeFetchCount = 0;
    const scRes = await executeScrapeCall({
      payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        scrapeFetchCount += 1;
        const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: ofacSourceUrl, finalUrl: tc.finalUrl, outcome: 'ok', status: 200, contentType: tc.contentType, body: tc.body }],
          }),
        };
      },
    });
    assert.equal(scrapeFetchCount, 1, `${tc.name}: scrape must fail closed without second-hop fallthrough`);
    assert.notEqual(scRes.body.contentState, 'active', `${tc.name}: scrape contentState must not be active`);
    assert.equal(scRes.body.markdown ?? '', '', `${tc.name}: scrape must not leak untrusted body`);

    let extractFetchCount = 0;
    const exRes = await executeExtractCall({
      payload: { urls: [ofacSourceUrl], noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        extractFetchCount += 1;
        const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: ofacSourceUrl, finalUrl: tc.finalUrl, outcome: 'ok', status: 200, contentType: tc.contentType, body: tc.body }],
          }),
        };
      },
    });
    assert.equal(extractFetchCount, 1, `${tc.name}: extract must fail closed without retry fallthrough`);
    const exItem = (exRes.body.results as Array<{ contentState?: string; markdown?: string }>)[0]!;
    assert.notEqual(exItem.contentState, 'active', `${tc.name}: extract contentState must not be active`);
    assert.equal(exItem.markdown ?? '', '', `${tc.name}: extract must not leak untrusted body`);
  }

  // 2. P2: URLSearchParams (! ' ( ) *) and lowercase %xx secret scrubbing in scrubSecretFromText & HTTP 502
  const uspSecret = "sec!ret'with(parens)*99";
  const uspEncoded = new URLSearchParams([['k', uspSecret]]).toString().slice(2);
  const uspLower = uspEncoded.replace(/%[0-9A-F]{2}/g, (m) => m.toLowerCase());
  assert.equal(
    scrubSecretFromText(`Upstream query param failed: val=${uspEncoded} lower=${uspLower}`, [uspSecret]).includes('sec%21ret'),
    false,
  );
  const plusLowerSecret = 'sec+ret/with space=99&token';
  const plusLowerEnc = encodeURIComponent(plusLowerSecret).replace(/%[0-9A-F]{2}/g, (m) => m.toLowerCase());
  assert.equal(scrubSecretFromText(`Upstream error val=${plusLowerEnc}`, [plusLowerSecret]).includes('%2b'), false);

  const err502UspRes = await executeScrapeCall({
    payload: { url: 'https://marketplace.api.healthcare.gov/api/v1/plans/search', discoverLlmsTxt: false, noCache: true },
    env: {
      HEALTHCARE_GOV_API_KEY: uspSecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        throw new Error(`Upstream failed on param value=${uspEncoded} and lower=${uspLower}`);
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(err502UspRes.status, 502);
  const err502UspStr = JSON.stringify(err502UspRes.body);
  assert.equal(err502UspStr.includes(uspSecret), false);
  assert.equal(err502UspStr.includes(uspEncoded), false);
  assert.equal(err502UspStr.includes(uspLower), false);

  // 2b. Mixed-case %xx escapes (e.g. sec%2bret%2Fwith+space%3d99%26token) redacted across redactSecretsInBody, scrubSecretFromText, fetchWithOfficialApiKey, and HTTP 502
  const mixedCaseEncoded = 'sec%2bret%2Fwith+space%3d99%26token';
  const nonMatchingCase = 'SEC%2bret%2Fwith+space%3d99%26token';
  assert.equal(
    redactSecretsInBody(`val=${mixedCaseEncoded} keep=${nonMatchingCase}`, [plusLowerSecret]),
    `val=[redacted] keep=${nonMatchingCase}`,
  );
  assert.equal(
    scrubSecretFromText(`Upstream mixed val=${mixedCaseEncoded}`, [plusLowerSecret]),
    'Upstream mixed val=[redacted]',
  );
  const mixedFetchRes = await fetchWithOfficialApiKey({
    url: 'https://api.va.gov/services/va_facilities/v1/facilities?state=TX',
    apiKey: plusLowerSecret,
    injection: { kind: 'header', name: 'apikey' },
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(JSON.stringify({ echoed: mixedCaseEncoded, ok: true }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    },
  });
  assert.equal(mixedFetchRes.ok, true);
  if (mixedFetchRes.ok) {
    assert.equal(mixedFetchRes.body.includes(mixedCaseEncoded), false);
    assert.ok(mixedFetchRes.body.includes('[redacted]'));
  }
  const err502MixedRes = await executeScrapeCall({
    payload: { url: 'https://marketplace.api.healthcare.gov/api/v1/plans/search', discoverLlmsTxt: false, noCache: true },
    env: {
      HEALTHCARE_GOV_API_KEY: plusLowerSecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        throw new Error(`Upstream failed on mixed-case key=${mixedCaseEncoded}`);
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(err502MixedRes.status, 502);
  const err502MixedStr = JSON.stringify(err502MixedRes.body);
  assert.equal(err502MixedStr.includes(plusLowerSecret), false);
  assert.equal(err502MixedStr.includes(mixedCaseEncoded), false);
  assert.ok(err502MixedStr.includes('[redacted]'));

  // 3. Minor edge hardening: attribute-first <div class="shell" id="root"></div> (<75ms), minimal var dd= on bis.gov, BOM empty <sdnList>
  const attrShellHtml = (title: string) =>
    `<!doctype html><html><head><title>${title}</title><style>${'.s{margin:0}'.repeat(5500)}</style></head><body><div class="shell" id="root"></div></body></html>`;
  for (const targetUrl of ['https://www.nlrb.gov/case/01-CA-123456', 'https://example.com/page']) {
    const t0 = performance.now();
    const res = postExtractHtml(attrShellHtml('App'), targetUrl, '');
    const dt = performance.now() - t0;
    assert.equal(res, null, `attribute-first CSR shell on ${targetUrl} must return null`);
    assert.ok(dt < 75, `attribute-first CSR shell on ${targetUrl} exceeded 75ms budget: ${dt.toFixed(2)}ms`);
  }
  const ddMinimalHtml = `<!doctype html><html><head><title>BIS</title><script>var dd={};</script></head><body><p>Please enable JS and disable any ad blocker.</p></body></html>`;
  assert.equal(postExtractHtml(ddMinimalHtml, 'https://www.bis.gov/entity-list', ''), null);

  const bomEmptySdn = `\uFEFF<?xml version="1.0" encoding="utf-8"?><sdnList><publshInformation><Publish_Date>11/28/2026</Publish_Date><Record_Count>0</Record_Count></publshInformation><!-- ${'padding '.repeat(1300)} --></sdnList>`;
  const bomSdnScrape = await executeScrapeCall({
    payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: ofacSourceUrl, outcome: 'ok', status: 200, contentType: 'application/xml', body: bomEmptySdn }],
        }),
      };
    },
  });
  assert.equal(bomSdnScrape.body.contentState, 'empty_shell');
});

test('Cover Art Archive redirects only to archive.org', async () => {
  const caaUrl = 'https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd';
  const mbUrl = 'https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json';

  assert.equal(resolveSiteExtractorTwin(caaUrl)?.allowCrossOriginRedirects, true);
  assert.notEqual(resolveSiteExtractorTwin(mbUrl)?.allowCrossOriginRedirects, true);

  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://archive.org/download/mbid-76df3287-6cda-33eb-8e9a-044b5e15ffdd/index.json',
    }),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://ia801234.us.archive.org/12/items/mbid-76df3287-6cda-33eb-8e9a-044b5e15ffdd/index.json',
    }),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://evil.example.org/index.json',
    }),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://archive.org/error',
    }),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', mbUrl, {
      finalUrl: 'https://archive.org/download/other.json',
    }),
    false,
  );

  resetOverflowRobotsCacheForTests();
  const caaRes = await executeScrapeCall({
    payload: { url: caaUrl, noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const res = await fakeNodeFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
        useSharedRobotsCache: false,
        fetchFn: async (input) => {
          const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
          if (u.endsWith('/robots.txt')) {
            return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          }
          if (u === caaUrl) {
            return new Response(null, {
              status: 307,
              headers: { location: 'https://archive.org/download/mbid-76df3287-6cda-33eb-8e9a-044b5e15ffdd/index.json' },
            });
          }
          return new Response(
            JSON.stringify({
              release: 'https://musicbrainz.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd',
              images: [
                {
                  id: 1,
                  front: true,
                  types: ['Front'],
                  image: 'https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd/1.jpg',
                },
              ],
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        },
      });
      return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
    },
  });
  assert.equal(caaRes.status, 200);
  assert.equal(caaRes.body.extractorId, 'musicbrainz-coverart');
  assert.match(String(caaRes.body.markdown ?? ''), /Front/);
});
