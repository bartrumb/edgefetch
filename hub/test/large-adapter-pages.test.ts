// Pages of many megabytes, compressed data files and pages built to be slow. The time limits need the one-at-a-time pass.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { registerTemporarySiteAdapterForTests, resolveSiteExtractorTwin } from '../src/extractors/registry';
import { checkUnboundedTwinEndpointGuard } from '../src/extractors/twin-companions';
import { decodeBoundedGzipTsvFromBase64, executeScrapeCall, extractHtmlDocument } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { classifyWafAndChallenge } from '../src/waf';
import { callCoreWasm, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { assertFastAsync, assertFastUnscaledSync, PERF_SCALE } from './perf-budget';
import { postExtractHtml } from './post-fetch-wasm';

const WAVE3_B5_CAT_O1_IDS = [
  'fox-ridefox',
  'park-tool',
  'ifixit',
  'ebike-drive-systems',
  'specialized-turbo-support',
  'bicycle-tire-specs',
  'wheel-hub-specs',
  'bicycle-brake-docs',
  'suspension-cockpit-compat',
] as const;

const WAVE3_B5_CAT_O2_IDS = [
  'cargo-ebike-oems',
  'us-ebike-oems',
  'qbp-frame-brands',
  'mtb-geometry-brands',
  'geometrygeeks-99spokes',
  'sheldon-brown',
  'ul-product-iq',
  'e-bike-state-laws',
  'cpsc-ebike-incidents',
] as const;

const WAVE3_B5_CAT_P_IDS = [
  'reverb',
  'pinkbike-buysell',
  'used-bikes-shopify',
  'bicycle-blue-book',
  'back-market-swappa',
  'peer-resale-fashion',
  'local-classifieds-marketplaces',
  'creator-digital-stores',
  'chairish-1stdibs',
] as const;

const ALL_B5_IDS = [
  ...WAVE3_B5_CAT_O1_IDS,
  ...WAVE3_B5_CAT_O2_IDS,
  ...WAVE3_B5_CAT_P_IDS,
] as const;

interface B5Fixture {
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

function makeOverflowMock(statusCode: number, bodyStr: string, ct: string, finalUrl?: string) {
  return async (_t: unknown, body: string) => {
    const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    const outcome =
      statusCode >= 200 && statusCode < 300
        ? 'ok'
        : statusCode === 404
          ? 'not_found'
          : statusCode === 410
            ? 'gone'
            : statusCode === 403
              ? 'blocked'
              : 'error';
    return {
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: req.id,
            url: req.url,
            ...(finalUrl ? { finalUrl } : {}),
            outcome,
            status: statusCode,
            contentType: ct,
            body: bodyStr,
          },
        ],
      }),
    };
  };
}

const WAVE3_B6_CAT_Q_IDS = [
  'gs1-us-datahub',
  'open-icecat',
  'upcitemdb-barcodelookup',
  'open-product-wikidata-gtin',
  'energy-star',
  'fcc-test-report',
  'prop65-warnings',
] as const;

const WAVE3_B6_CAT_R_IDS = [
  'tmdb',
  'imdb-datasets',
  'tvmaze',
  'musicbrainz-coverart',
  'discogs',
  'podcast-index',
  'spotify-web-api',
  'setlist-lastfm',
  'steam-store',
  'igdb',
  'bandcamp',
  'genius-lyrics',
] as const;

const WAVE3_B6_CAT_S_IDS = [
  'fed-h15-datadownload',
  'nasdaq-data-link',
  'market-quotes-pack',
  'sec-xbrl-frames',
  'msrb-emma',
  'ffiec-cdr',
] as const;

const WAVE3_B6_CAT_T_IDS = [
  'youtube-data-api',
  'threads-api',
  'tumblr',
  'farcaster-hub',
  'nostr-relays',
  'product-hunt',
  'substack-notes-beehiiv',
  'patreon-public',
] as const;

const ALL_B6_IDS = [
  ...WAVE3_B6_CAT_Q_IDS,
  ...WAVE3_B6_CAT_R_IDS,
  ...WAVE3_B6_CAT_S_IDS,
  ...WAVE3_B6_CAT_T_IDS,
] as const;

interface B6Fixture {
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

test('pages over 4 MiB, cut lists and not-found pages of research and developer sites', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const makeMock = (statusCode: number, bodyStr: string, ct: string, urlStr: string) => async (_t: unknown, reqBody: string) => {
    const req = (JSON.parse(reqBody) as { requests: Array<{ id: string }> }).requests[0]!;
    return {
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: req.id, url: urlStr, outcome: 'ok', status: statusCode, contentType: ct, body: bodyStr }],
      }),
    };
  };

  // 1. [P0] Soft-404 headings (#332, #336, #333)
  const soft404HeadingCases = [
    {
      url: 'https://wordpress.org/plugins/missing-plugin/',
      html: '<!doctype html><html><head><title>Plugin not found | WordPress.org</title></head><body><h1>Plugin not found</h1></body></html>',
    },
    {
      url: 'https://forge.puppet.com/modules/puppetlabs/nope',
      html: '<!doctype html><html><head><title>Module not found | Puppet Forge</title></head><body><h1>Module not found</h1></body></html>',
    },
    {
      url: 'https://marketplace.visualstudio.com/items?itemName=missing.nope',
      html: '<!doctype html><html><head><title>Extension not found | Visual Studio Marketplace</title></head><body><h1>Extension not found</h1></body></html>',
    },
  ];
  for (const tc of soft404HeadingCases) {
    const res = await executeScrapeCall({
      payload: { url: tc.url, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeMock(200, tc.html, 'text/html', tc.url),
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.contentState, 'soft_404', `${tc.url} must classify as soft_404`);
  }

  // 2. [P1 + P2] #326 bgp-asn 4.5 MiB (>4 MiB) & 3.29 MiB pre-slice + <75ms latency
  const bgpUrl = 'https://bgp.he.net/AS13335';
  const bgpRows = Array.from({ length: 25 }, (_, i) => `<tr><td>1.1.${i}.0/24</td><td>Cloudflare, Inc.</td></tr>`).join('');
  const bgpHead =
    `<!doctype html><html><head><title>AS13335 Cloudflare, Inc. - bgp.he.net</title></head><body><main><h1>AS13335 Cloudflare, Inc.</h1><div id="asinfo">Origin AS13335 | Cloudflare, Inc. | RIR: ARIN</div><table><thead><tr><th>Prefix</th><th>Description</th></tr></thead><tbody>${bgpRows}</tbody></table>`;
  const bgpTail = '</main></body></html>';
  const bgp45Mb = bgpHead + '<!-- bgp-pad-0123456789 -->'.repeat(184_000) + bgpTail; // ~4.60 MB > 4 MiB
  const bgp33Mb = bgpHead + '<!-- bgp-pad-0123456789 -->'.repeat(138_000) + bgpTail; // ~3.45 MB (~3.29 MiB)
  assert.ok(bgp45Mb.length > 4_400_000);
  assert.ok(bgp33Mb.length > 3_300_000 && bgp33Mb.length < 4_194_304);

  const bgpApply45 = assertFastUnscaledSync('bgp.he.net 4.5MiB postExtractHtml', 75, () => {
    const out = postExtractHtml(bgp45Mb, bgpUrl, '');
    assert.ok(out && out.extractorId === 'bgp-asn' && out.markdown.includes('AS13335'));
    return out;
  });
  assert.ok(bgpApply45.markdown.includes('AS13335'));

  for (const [label, html] of [
    ['4.5MiB', bgp45Mb],
    ['3.29MiB', bgp33Mb],
  ] as const) {
    assertFastUnscaledSync(`bgp.he.net ${label} postExtractHtml`, 75, () => {
      const out = postExtractHtml(html, bgpUrl, '');
      assert.ok(out && out.extractorId === 'bgp-asn' && out.markdown.includes('AS13335'));
      return out;
    });
    const lastRes = await assertFastAsync(`bgp.he.net ${label} executeScrapeCall`, 75, () =>
      executeScrapeCall({
        payload: { url: bgpUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: makeMock(200, html, 'text/html', bgpUrl),
      }),
    );
    assert.equal(lastRes.status, 200);
    assert.equal(lastRes.body.extractorId, 'bgp-asn', `bgp.he.net ${label} must use bgp-asn`);
    assert.equal(lastRes.body.contentState, 'active');
    assert.ok(String(lastRes.body.markdown).includes('AS13335'));
  }

  const bgpEx45 = await executeExtractCall({
    payload: { urls: [bgpUrl], noCache: true },
    env: {},
    executeHubFetch: makeMock(200, bgp45Mb, 'text/html', bgpUrl),
  });
  const bgpExItem = ((bgpEx45.body as { results?: Array<{ extractorId?: string; contentState?: string }> }).results ?? [])[0];
  assert.equal(bgpExItem?.extractorId, 'bgp-asn');
  assert.equal(bgpExItem?.contentState, 'active');

  // 2b. [P1] #326 bgp.he.net Invalid AS soft-404 (180 B, 4.5 MiB, past-64KB) in both executeScrapeCall & executeExtractCall + unclosed <!-- trim
  const bgpInvalidUrl = 'https://bgp.he.net/AS9999999';
  const bgpInvalid180 =
    '<!doctype html><html><head><title>AS9999999 - bgp.he.net</title></head><body><h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p></body></html>';
  const bgpInvalid45 =
    `<!doctype html><html><head><title>AS9999999 - bgp.he.net</title></head><body><main><h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p>` +
    `${'<!-- bgp-pad-0123456789 -->'.repeat(184_000)}</main></body></html>`;
  const bgpInvalidPast64k =
    `<!doctype html><html><head><title>AS9999999 - bgp.he.net</title></head><body>` +
    `${'<!-- bgp-pad-0123456789 -->'.repeat(3_500)}<main><h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p></main>` +
    `${'<!-- bgp-pad-0123456789 -->'.repeat(180_000)}</body></html>`;
  for (const [label, invalidHtml] of [
    ['180B', bgpInvalid180],
    ['4.5MiB', bgpInvalid45],
    ['past64KB', bgpInvalidPast64k],
  ] as const) {
    const invScrape = await executeScrapeCall({
      payload: { url: bgpInvalidUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeMock(200, invalidHtml, 'text/html', bgpInvalidUrl),
    });
    assert.equal(invScrape.status, 200);
    assert.equal(invScrape.body.contentState, 'soft_404', `bgp.he.net ${label} Invalid AS scrape must be soft_404`);
    assert.equal(String(invScrape.body.markdown ?? '').includes('&lt;!--'), false, `bgp.he.net ${label} must trim trailing unclosed <!--`);

    const invExtract = await executeExtractCall({
      payload: { urls: [bgpInvalidUrl], noCache: true },
      env: {},
      executeHubFetch: makeMock(200, invalidHtml, 'text/html', bgpInvalidUrl),
    });
    const invExItem = ((invExtract.body as { results?: Array<{ contentState?: string; markdown?: string }> }).results ?? [])[0];
    assert.equal(invExItem?.contentState, 'soft_404', `bgp.he.net ${label} Invalid AS extract must be soft_404`);
    assert.equal(String(invExItem?.markdown ?? '').includes('&lt;!--'), false);
  }

  // 3. [P1] #334 CWS 1.63 MiB <50-word latency < 75ms + 12+ version noise + past-400KB Item-not-available rejection
  const cwsUrl = 'https://chromewebstore.google.com/detail/ublock-origin/cjpalhdlnbpafiamejdnhcphjbkeiagm';
  const cws163Html =
    `<!doctype html><html><head><meta charset="utf-8">${'<!-- cws-pad-0123456789abcdef -->'.repeat(48_000)}` +
    `<title>uBlock Origin - Chrome Web Store</title>` +
    `<meta property="og:title" content="uBlock Origin">` +
    `<meta property="og:description" content="An efficient wide-spectrum content blocker.">` +
    `</head><body><h1>uBlock Origin</h1><div>30,000,000+ users</div><div>Version</div><div>1.61.2</div>` +
    `<script>AF_initDataCallback({key: 'ds:0'});</script></body></html>`;
  assert.ok(cws163Html.length >= 1_550_000);
  let bestCwsApplyMs = Number.POSITIVE_INFINITY;
  for (let i = 0; i < 5; i++) {
    const t0 = performance.now();
    const out = postExtractHtml(cws163Html, cwsUrl, '');
    bestCwsApplyMs = Math.min(bestCwsApplyMs, performance.now() - t0);
    assert.ok(out && out.extractorId === 'browser-addons-amo-cws' && out.markdown.includes('1.61.2'));
  }
  assert.ok(bestCwsApplyMs < 75 * PERF_SCALE, `CWS 1.63 MiB postExtractHtml best-of-5=${bestCwsApplyMs.toFixed(1)}ms (>75ms)`);

  let bestCwsExtractDocMs = Number.POSITIVE_INFINITY;
  for (let i = 0; i < 5; i++) {
    const t0 = performance.now();
    const doc = extractHtmlDocument(cws163Html, { baseUrl: cwsUrl });
    bestCwsExtractDocMs = Math.min(bestCwsExtractDocMs, performance.now() - t0);
    assert.equal(doc.extractorId, 'browser-addons-amo-cws');
    assert.ok(doc.markdown.includes('1.61.2'));
  }
  assert.ok(bestCwsExtractDocMs < 75 * PERF_SCALE, `CWS 1.63 MiB extractHtmlDocument best-of-5=${bestCwsExtractDocMs.toFixed(1)}ms (>75ms)`);

  const cws163Res = await assertFastAsync('CWS 1.63 MiB <50-word executeScrapeCall', 75, () =>
    executeScrapeCall({
      payload: { url: cwsUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeMock(200, cws163Html, 'text/html', cwsUrl),
    }),
  );
  assert.equal(cws163Res.status, 200);
  assert.equal(cws163Res.body.extractorId, 'browser-addons-amo-cws');
  assert.equal(cws163Res.body.contentState, 'active');
  assert.ok(String(cws163Res.body.markdown).includes('1.61.2'));
  assert.equal((cws163Res.body.records as Array<Record<string, unknown>> | undefined)?.[0]?.version, '1.61.2');

  const cwsNoiseVersionHtml =
    `<!doctype html><html><head><meta charset="utf-8">${'<!-- version 0.0.1 -->'.repeat(12)}` +
    `${'<!-- cws-pad-0123456789abcdef -->'.repeat(48_000)}` +
    `<title>uBlock Origin - Chrome Web Store</title>` +
    `<meta property="og:title" content="uBlock Origin">` +
    `<meta property="og:description" content="An efficient wide-spectrum content blocker.">` +
    `</head><body><h1>uBlock Origin</h1><div>30,000,000+ users</div><div>Version</div><div>1.61.2</div>` +
    `<script>AF_initDataCallback({key: 'ds:0'});</script></body></html>`;
  const cwsNoiseRes = await assertFastAsync('CWS 1.63 MiB 12-version-noise executeScrapeCall', 75, () =>
    executeScrapeCall({
      payload: { url: cwsUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeMock(200, cwsNoiseVersionHtml, 'text/html', cwsUrl),
    }),
  );
  assert.equal(cwsNoiseRes.status, 200);
  assert.equal(cwsNoiseRes.body.extractorId, 'browser-addons-amo-cws');
  assert.equal(cwsNoiseRes.body.contentState, 'active');
  assert.equal((cwsNoiseRes.body.records as Array<Record<string, unknown>> | undefined)?.[0]?.version, '1.61.2');
  assert.ok(String(cwsNoiseRes.body.markdown).includes('1.61.2'));

  const cws900kSoft404 =
    `<!doctype html><html><head>${'<!-- pad -->'.repeat(80_000)}<title>Item not available - Chrome Web Store</title></head>` +
    `<body><p>This item is no longer available.</p><script>AF_initDataCallback({key: 'ds:0'});</script></body></html>`;
  const cwsSoft404Res = await executeScrapeCall({
    payload: { url: cwsUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeMock(200, cws900kSoft404, 'text/html', cwsUrl),
  });
  assert.equal(cwsSoft404Res.body.contentState, 'soft_404');

  // 4. [P1] #315 cisa-kev ?cve= miss must not leak raw catalog JSON as active
  const kevMissUrl = 'https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json?cve=CVE-9999-99999';
  const kevCatalogJson = JSON.stringify({
    title: 'CISA KEV Catalog',
    catalogVersion: '2026.11.28',
    count: 2,
    vulnerabilities: [
      { cveID: 'CVE-2024-3094', vendorProject: 'Tukaani', product: 'XZ Utils', vulnerabilityName: 'XZ Backdoor', dateAdded: '2024-04-01', dueDate: '2024-04-22' },
      { cveID: 'CVE-2024-21762', vendorProject: 'Fortinet', product: 'FortiOS', vulnerabilityName: 'SSL VPN', dateAdded: '2024-02-09', dueDate: '2024-02-16' },
    ],
  });
  const kevMissRes = await executeScrapeCall({
    payload: { url: kevMissUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeMock(200, kevCatalogJson, 'application/json', kevMissUrl),
  });
  assert.equal(kevMissRes.status, 200);
  assert.equal(kevMissRes.body.extractorId, 'cisa-kev');
  assert.notEqual(kevMissRes.body.contentState, 'active');
  assert.ok(String(kevMissRes.body.markdown).length < 512);
  assert.ok(String(kevMissRes.body.markdown).includes('No matching KEV entry found for CVE-9999-99999'));

  // 5. [P1] #337 apis-guru 0-complete-entry truncated list.json prefix must not return contentState=active
  const apisListUrl = 'https://api.apis.guru/v2/list.json';
  const apisZeroPrefix = '{"onlypartial.com":{"preferred":"1.0.0","versions":{"1.0.0":{"info":{"title":"TRUNCATED';
  const apisZeroRes = await executeScrapeCall({
    payload: { url: apisListUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeMock(200, apisZeroPrefix, 'application/json', apisListUrl),
  });
  assert.equal(apisZeroRes.status, 200);
  assert.equal(apisZeroRes.body.extractorId, 'apis-guru');
  assert.equal(apisZeroRes.body.contentState, 'empty_shell');

  // 6. [P1] #315 vs #320 bare cisa.gov routing
  assert.equal(resolveSiteExtractorTwin('https://cisa.gov/cybersecurity-advisories/ics-advisories.xml')?.id, 'cisa-advisories-ics');
  assert.equal(resolveSiteExtractorTwin('https://cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json')?.id, 'cisa-kev');
  assert.equal(resolveSiteExtractorTwin('https://cisa.gov/sites/default/files/csv/known_exploited_vulnerabilities.csv')?.id, 'cisa-kev');
  const bareIcsHtmlRes = postExtractHtml(
    '<!doctype html><html><head><title>ICSA-26-328-01 | CISA</title></head><body><main><h1>ICSA-26-328-01 PLC</h1><p>CVE-2026-41001 industrial advisory.</p></main></body></html>',
    'https://cisa.gov/news-events/ics-advisories/icsa-26-328-01',
    '',

  );
  assert.equal(bareIcsHtmlRes?.extractorId, 'cisa-advisories-ics');
  const bareKevHtmlRes = postExtractHtml(
    '<!doctype html><html><head><title>Known Exploited Vulnerabilities Catalog | CISA</title></head><body><main><h1>Known Exploited Vulnerabilities Catalog</h1><p>CVE-2024-3094.</p></main></body></html>',
    'https://cisa.gov/known-exploited-vulnerabilities-catalog',
    '',

  );
  assert.equal(bareKevHtmlRes?.extractorId, 'cisa-kev');

  // 7. [P2] #317 mitre-attack objects-before-bundle (> 4 KB) & #302 unpaywall uppercase ?EMAIL=
  const stixUrl = 'https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json';
  const stixObjectsFirst =
    `{"objects":[{"type":"x-mitre-collection","name":"Enterprise ATT&CK","x_mitre_version":"16.1"},{"type":"attack-pattern","name":"PowerShell","description":"${'B'.repeat(5000)}","external_references":[{"source_name":"mitre-attack","external_id":"T1059.001"}]}],"id":"bundle--1","type":"bundle"}`;
  const stixOfRes = await executeScrapeCall({
    payload: { url: stixUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeMock(200, stixObjectsFirst, 'application/json', stixUrl),
  });
  assert.equal(stixOfRes.status, 200);
  assert.equal(stixOfRes.body.extractorId, 'mitre-attack');
  assert.equal(stixOfRes.body.contentState, 'active');
  assert.ok(String(stixOfRes.body.markdown).includes('T1059.001'));

  const unpaywallUpper = resolveSiteExtractorTwin('https://api.unpaywall.org/v2/10.1038/s41586-021-03819-2?EMAIL=alice@example.com');
  assert.ok(unpaywallUpper && unpaywallUpper.id === 'unpaywall');
  assert.equal(unpaywallUpper.fetchUrl.toLowerCase().includes('alice'), false);
  assert.equal(unpaywallUpper.fetchUrl.includes('EMAIL='), false);
  assert.equal(new URL(unpaywallUpper.fetchUrl).searchParams.get('email'), 'bot@edgefetch.dev');
});

test('resale pages with a passive challenge script, unclosed markup or no content', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. Passive Cloudflare challenge-platform script on 200 OK full resale product pages
  const cfPassiveScript = '<script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script>';
  for (const tc of [
    {
      id: 'used-bikes-shopify',
      url: 'https://upway.co/products/specialized-turbo-vado-4',
      html: `<!doctype html><html><head><title>2023 Specialized Turbo Vado 4.0 | Upway</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Specialized Turbo Vado 4.0","brand":{"@type":"Brand","name":"Specialized"},"offers":{"@type":"Offer","price":"2499","priceCurrency":"USD"}}</script></head><body data-upway-hydrogen="1"><h1>2023 Specialized Turbo Vado 4.0</h1></body></html>`,
    },
    {
      id: 'back-market-swappa',
      url: 'https://swappa.com/buy/apple-iphone-14',
      html: `<!doctype html><html><head><title>Apple iPhone 14 | Swappa</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Apple iPhone 14","brand":{"@type":"Brand","name":"Apple"},"offers":{"@type":"AggregateOffer","lowPrice":"349","highPrice":"499","priceCurrency":"USD","offerCount":"12"}}</script></head><body><h1>Apple iPhone 14</h1></body></html>`,
    },
    {
      id: 'pinkbike-buysell',
      url: 'https://www.pinkbike.com/buysell/3910001/',
      html: `<!doctype html><html><head><title>2023 Santa Cruz Bronson | Pinkbike</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Santa Cruz Bronson","offers":{"@type":"Offer","price":"3800","priceCurrency":"USD"}}</script></head><body><h1>2023 Santa Cruz Bronson</h1></body></html>`,
    },
    {
      id: 'chairish-1stdibs',
      url: 'https://www.chairish.com/product/99887766/mid-century-chair',
      html: `<!doctype html><html><head><title>Mid-Century Lounge Chair | Chairish</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Mid-Century Lounge Chair","offers":{"@type":"Offer","price":"1250","priceCurrency":"USD"}}</script></head><body><h1>Mid-Century Lounge Chair</h1></body></html>`,
    },
  ]) {
    const res = await executeScrapeCall({
      payload: { url: tc.url, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeOverflowMock(200, tc.html, 'text/html'),
    });
    assert.equal(res.status, 200, `${tc.id} passive CF scrape failed`);
    assert.equal(res.body.extractorId, tc.id, `${tc.id} extractorId mismatch`);
    assert.equal(res.body.contentState, 'active', `${tc.id} contentState must be active`);
  }

  // 2. Hostile h1 + 100 KB unclosed <div class="x" across all 26 B5 HTML modes (< 75ms budget)
  const hostileHtml = `<!doctype html><html><head><title>Bike</title></head><body><h1>Bike</h1>${'<div class="x" '.repeat(6500)}</body></html>`;
  for (const id of ALL_B5_IDS) {
    if (id === 'reverb') continue; // twin-only manifest
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(id), 'utf8')) as B5Fixture;
    const testUrl = id === 'cpsc-ebike-incidents' ? 'https://www.saferproducts.gov/PublicSearch?Term=ebike' : fx.inputUrl;
    assertFastUnscaledSync(`h1+unclosed-div-100k:${id}`, 75, () =>
      callCoreWasm('manifest_extract_html', {
        adapterId: id,
        rawHtml: hostileHtml,
        baseUrl: testUrl,
        currentMd: '',
      }),
    );
  }

  // 3. 200 OK bare CSR / deleted / soft-block shells must never return contentState='active'
  for (const scCase of [
    {
      name: 'facebook-bare-mount_0_0',
      url: 'https://www.facebook.com/marketplace/item/123456',
      html: '<!doctype html><html><head><title>Facebook Marketplace</title></head><body><div id="mount_0_0"></div></body></html>',
    },
    {
      name: 'egain-loading_container',
      url: 'https://support.specialized.com/kb/sp_en-us/home',
      html: '<!doctype html><html><head><title></title><script>function parseLaunchParams(){}</script></head><body><p class="loading_container">Loading...</p></body></html>',
    },
    {
      name: 'craigslist-deleted-posting',
      url: 'https://sfbay.craigslist.org/sfc/bik/d/123.html',
      html: '<!doctype html><html><head><title>craigslist | deleted</title></head><body><h2>This posting has been deleted by its author.</h2></body></html>',
    },
    {
      name: 'craigslist-blocked-title',
      url: 'https://sfbay.craigslist.org/sfc/bik/d/123.html',
      html: '<!doctype html><html><head><title>blocked</title></head><body><p>Your request has been blocked.</p></body></html>',
    },
    {
      name: 'ul-prospector-warning-blocked',
      url: 'https://productiq.ulprospector.com/',
      html: '<!doctype html><html><head><title>Warning: Blocked - UL Prospector</title></head><body><h1>Access Denied</h1><p>Warning: Blocked - UL Prospector</p></body></html>',
    },
    {
      name: 'backmarket-bot-need-challenge-html',
      url: 'https://www.backmarket.com/en-us/p/item/123',
      html: '<!doctype html><html><head><title>Challenge</title></head><body><div>bot-need-challenge</div></body></html>',
    },
    {
      name: 'missing-auth-token-html',
      url: 'https://support.specialized.com/kb/sp_en-us/api',
      html: '<!doctype html><html><body><pre>{"message":"Missing Authentication Token"}</pre></body></html>',
    },
  ]) {
    const res = await executeScrapeCall({
      payload: { url: scCase.url, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeOverflowMock(200, scCase.html, 'text/html'),
    });
    assert.notEqual(
      (res.body as { contentState?: string }).contentState,
      'active',
      `${scCase.name} must never return contentState=active`,
    );
  }

  // 4. #358 cpsc-ebike-incidents %20 multi-word ProductType & ProductDescription parity
  const scooterUrl = 'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=Electric%20Scooter';
  assert.equal(
    checkUnboundedTwinEndpointGuard(new URL(scooterUrl), scooterUrl),
    null,
    'Electric%20Scooter must pass unbounded twin guard',
  );
  const scooterTwin = resolveSiteExtractorTwin(scooterUrl);
  assert.equal(scooterTwin?.id, 'cpsc-ebike-incidents');
  assert.equal(
    scooterTwin?.fetchUrl,
    'https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Electric%20Scooter',
  );

  const batteryUrl = 'https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=lithium%20battery';
  assert.equal(
    checkUnboundedTwinEndpointGuard(new URL(batteryUrl), batteryUrl),
    null,
    'lithium%20battery must pass unbounded twin guard',
  );
  const batteryTwin = resolveSiteExtractorTwin(batteryUrl);
  assert.equal(batteryTwin?.id, 'cpsc-ebike-incidents');
  assert.equal(
    batteryTwin?.fetchUrl,
    'https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductDescription=lithium%20battery',
  );

  for (const badCpscUrl of [
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=a',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=..',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=a..b',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%26bar',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%3Cscript%3E',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=bad%22quote',
  ]) {
    assert.notEqual(
      checkUnboundedTwinEndpointGuard(new URL(badCpscUrl), badCpscUrl),
      null,
      `guard must block ${badCpscUrl}`,
    );
    assert.equal(resolveSiteExtractorTwin(badCpscUrl), null, `twin must reject ${badCpscUrl}`);
  }

  // 5. lemmy.yaml Route 4 excludes offerup.com/post/... while preserving lemmy.world/post/...
  assert.equal(resolveSiteExtractorTwin('https://offerup.com/post/123456'), null);
  assert.equal(resolveSiteExtractorTwin('https://www.offerup.com/post/123456'), null);
  const lemmyTwin = resolveSiteExtractorTwin('https://lemmy.world/post/54926010');
  assert.equal(lemmyTwin?.id, 'lemmy');
  assert.equal(lemmyTwin?.fetchUrl, 'https://lemmy.world/api/v3/post?id=54926010');
});

test('gzipped IMDb files are unpacked up to a limit, also when cut', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #376 imdb-datasets: full gzip AND mid-stream truncated gzip base64 -> TSV + nonCommercialLicense: true
  const tsvText = [
    'tconst\taverageRating\tnumVotes',
    'tt0000001\t5.7\t2244',
    'tt0000002\t5.5\t308',
    'tt0000003\t6.5\t2286',
  ].join('\n');
  const fullGzB64 = gzipSync(Buffer.from(tsvText, 'utf8')).toString('base64');
  const decodedFull = await decodeBoundedGzipTsvFromBase64(fullGzB64);
  assert.ok(decodedFull && decodedFull.includes('tt0000001\t5.7\t2244'));

  // Large multi-row gzipped TSV sliced before trailer (simulating HTTP 206 Range chunk)
  const manyRows = ['tconst\taverageRating\tnumVotes'];
  for (let i = 1; i <= 500; i++) {
    manyRows.push(`tt${String(i).padStart(7, '0')}\t${((i % 9) + 1).toFixed(1)}\t${100 + i}`);
  }
  const fullManyGz = gzipSync(Buffer.from(`${manyRows.join('\n')}\n`, 'utf8'));
  const truncatedGzB64 = fullManyGz.subarray(0, Math.max(40, fullManyGz.byteLength - 16)).toString('base64');
  const decodedTrunc = await decodeBoundedGzipTsvFromBase64(truncatedGzB64);
  assert.ok(decodedTrunc && decodedTrunc.includes('tconst\taverageRating\tnumVotes'), 'Truncated gzip stream must yield decoded prefix rows');

  // Bounded <= 2 MiB decompression cap check
  const bigRow = 'tt0000001\t8.8\t123456\t' + 'abcdefghij'.repeat(20) + '\n';
  const over2MiBText = 'tconst\taverageRating\tnumVotes\textra\n' + bigRow.repeat(12_000);
  const over2MiBGzB64 = gzipSync(Buffer.from(over2MiBText, 'utf8')).toString('base64');
  const boundedDecoded = await decodeBoundedGzipTsvFromBase64(over2MiBGzB64);
  assert.ok(boundedDecoded);
  assert.ok(Buffer.byteLength(boundedDecoded, 'utf8') <= 2 * 1024 * 1024 + 512, 'Decompressed TSV must stay bounded to <= 2 MiB');

  const imdbScrape = await executeScrapeCall({
    payload: {
      url: 'https://datasets.imdbws.com/title.ratings.tsv.gz',
      formats: ['markdown', 'records'],
      discoverLlmsTxt: false,
      noCache: true,
    },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string; headers?: Record<string, string> }> }).requests[0]!;
      assert.equal(req.headers?.Range, 'bytes=0-262143');
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              outcome: 'ok',
              status: 206,
              contentType: 'binary/octet-stream',
              bodyEncoding: 'base64',
              body: fullGzB64,
            },
          ],
        }),
      };
    },
  });
  assert.equal(imdbScrape.status, 200);
  assert.equal(imdbScrape.body.extractorId, 'imdb-datasets');
  assert.equal(imdbScrape.body.contentState, 'active');
  assert.ok(String(imdbScrape.body.markdown).includes('IMDb Non-Commercial Datasets'));
  assert.ok(String(imdbScrape.body.markdown).includes('nonCommercialLicense: true'));
  const imdbRecs = imdbScrape.body.records as Array<Record<string, unknown>>;
  assert.ok(Array.isArray(imdbRecs) && imdbRecs.length >= 3);
  assert.equal(imdbRecs[0]?.nonCommercialLicense, true);

  // Also verify executeExtractCall decodes base64 gzip for #376
  const imdbExtract = await executeExtractCall({
    payload: { urls: ['https://datasets.imdbws.com/title.ratings.tsv.gz'], includeRawContent: true, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              outcome: 'ok',
              status: 206,
              contentType: 'binary/octet-stream',
              bodyEncoding: 'base64',
              body: fullGzB64,
            },
          ],
        }),
      };
    },
  });
  assert.equal(imdbExtract.status, 200);
  const imdbExRes = (imdbExtract.body as { results: Array<{ contentState?: string; rawContent?: string; chunks: Array<{ text: string }> }> }).results[0]!;
  assert.equal(imdbExRes.contentState, 'active');
  const imdbExText = imdbExRes.rawContent || imdbExRes.chunks.map((c) => c.text).join('\n');
  assert.ok(imdbExText.includes('tt0000001'));

  // 2. #378 MusicBrainz UA profile, rate limit policy, and /__meb_verify PoW prose shell rejection
  const mbPol = resolveAdapterPolicyForUrl('https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json');
  assert.equal(mbPol.adapterId, 'musicbrainz-coverart');
  assert.equal(mbPol.userAgentProfile, 'musicbrainz');
  assert.equal(mbPol.maxConcurrent, 1);
  assert.ok((mbPol.minIntervalMs ?? 0) >= 1000);
  assert.equal(resolveUserAgentProfile('musicbrainz'), 'EdgeFetch/2.7 (bot@edgefetch.dev; musicbrainz-client)');

  const mebProseHtml =
    '<!doctype html><html><head><title>Verifying your browser</title></head><body><form action="/__meb_verify" method="post"><p>Please wait while we verify your browser request.</p></form></body></html>';
  const mebScrape = await executeScrapeCall({
    payload: { url: 'https://musicbrainz.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeOverflowMock(200, mebProseHtml, 'text/html'),
  });
  assert.notEqual(mebScrape.body.contentState, 'active', 'MusicBrainz /__meb_verify PoW prose shell must never be active');

  // 3. #386 Real multi-site lyrics extraction across Genius, AZLyrics, Musixmatch, and SongMeanings (zero copyright refusal)
  const azHtml = `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | AZLyrics.com</title></head><body><div class="ringtone"></div><b>"Never Gonna Give You Up"</b><br><!-- Usage of azlyrics.com content by any third-party lyrics provider is prohibited by our licensing agreement. Sorry about that. --><div>A paper boat goes down the lane<br>It counts the windows in the rain</div></body></html>`;
  const azOut = postExtractHtml(azHtml, 'https://www.azlyrics.com/lyrics/rickastley/nevergonnagiveyouup.html', '');
  assert.equal(azOut?.extractorId, 'genius-lyrics');
  assert.ok(azOut?.markdown.includes("A paper boat goes down the lane\nIt counts the windows in the rain"));

  const mxmHtml = `<!doctype html><html><head><title>Never Gonna Give You Up Lyrics - Musixmatch</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"data":{"trackInfo":{"data":{"track":{"name":"Never Gonna Give You Up","artistName":"Rick Astley","albumName":"Whenever You Need Somebody"},"lyrics":{"body":"A paper boat goes down the lane\\nIt counts the windows in the rain"}}}}}}}</script></head><body><div id="__next"><div class="mxm-lyrics__content">A paper boat goes down the lane</div></div></body></html>`;
  const mxmOut = postExtractHtml(mxmHtml, 'https://www.musixmatch.com/lyrics/Rick-Astley/Never-Gonna-Give-You-Up', '');
  assert.equal(mxmOut?.extractorId, 'genius-lyrics');
  assert.ok(mxmOut?.markdown.includes("A paper boat goes down the lane"));

  const smHtml = `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | SongMeanings</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"MusicRecording","name":"Never Gonna Give You Up","byArtist":{"@type":"MusicGroup","name":"Rick Astley"}}</script></head><body><main><h1>Never Gonna Give You Up</h1><textarea name="editLyricsBody">A paper boat goes down the lane\nIt counts the windows in the rain</textarea><div class="meaning-body">Classic 1987 pop commitment anthem.</div></main></body></html>`;
  const smOut = postExtractHtml(smHtml, 'https://songmeanings.com/songs/view/3530822107858506064/', '');
  assert.equal(smOut?.extractorId, 'genius-lyrics');
  assert.ok(smOut?.markdown.includes("A paper boat goes down the lane"));
  assert.ok(smOut?.markdown.includes('Classic 1987 pop commitment anthem.'));
});

test('unclosed markup does not slow the media, finance and social adapters', async () => {
  resetIsolateBudgetForTests();
  const hostileHtml = `<!doctype html><html><head><title>B6 Hostile</title></head><body><h1>B6 Hostile</h1>${'<div class="x" '.repeat(6500)}</body></html>`;
  for (const id of ALL_B6_IDS) {
    const adapter = getDeclarativeSiteAdapters().find((a) => a.id === id);
    if (!adapter || typeof adapter.extractHtml !== 'function') continue;
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(id), 'utf8')) as B6Fixture;
    const testUrl = adapter.exampleUrls[0] ?? fx.inputUrl;
    assertFastUnscaledSync(`h1+unclosed-div-100k:${id}`, 75, () =>
      callCoreWasm('manifest_extract_html', {
        adapterId: id,
        rawHtml: hostileHtml,
        baseUrl: testUrl,
        currentMd: '',
      }),
    );
  }
  await assertFastAsync('noop', 75, async () => true);
});

test('HTML extraction runs as one engine call within its time limit', () => {
  const bigScript = '<script>window.__VENDOR_BUNDLE__ = "' + 'a'.repeat(145_000) + '";</script>';
  const paradoxHtml =
    '<!doctype html><html lang="en"><head><title>Account Manager II | FedEx Careers</title>' +
    '<script src="https://cdn.sites.fedex.paradox.ai/olivia.js"></script>' +
    bigScript +
    '<script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Account Manager II","hiringOrganization":{"@type":"Organization","name":"FedEx"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Memphis","addressRegion":"TN","addressCountry":"US"}},"employmentType":"FULL_TIME","datePosted":"2026-11-22","description":"<p>Manage enterprise freight accounts and logistics solutions across North America.</p>"}</script>' +
    '</head><body><h1>Account Manager II</h1><p>Powered by Paradox Olivia</p></body></html>';

  const paradoxUrl = 'https://careers.fedex.com/account-manager-ii/job/P25-397759-1';
  // Warm up reactor once, then measure best-of-5
  const warm = postExtractHtml(paradoxHtml, paradoxUrl, '');
  assert.ok(warm, 'expected paradox-olivia universal HTML extraction to match');
  assert.equal(warm.extractorId, 'paradox-olivia');
  assert.match(String(warm.title ?? ''), /Account Manager II/);
  assert.match(warm.markdown, /FedEx/);
  assert.match(warm.markdown, /Memphis, TN, US/);
  assert.match(warm.markdown, /enterprise freight accounts/);

  let bestMs = Infinity;
  for (let i = 0; i < 5; i++) {
    const t0 = performance.now();
    const res = postExtractHtml(paradoxHtml, paradoxUrl, '');
    const dt = performance.now() - t0;
    if (dt < bestMs) bestMs = dt;
    assert.equal(res?.extractorId, 'paradox-olivia');
  }
  assert.ok(bestMs < 25 * PERF_SCALE, `expected single-call universal extraction < 25ms, got ${bestMs.toFixed(2)}ms`);

  // Unhydrated CSR shell guard still short-circuits before universal scan
  const emptyNextShell =
    '<!doctype html><html><head><title>Loading</title><script src="https://cdn.sites.paradox.ai/olivia.js"></script></head><body><div id="__next"></div></body></html>';
  assert.equal(Boolean(extractHtmlDocument(emptyNextShell, paradoxUrl).unhydratedCsrShell), true);
  assert.equal(postExtractHtml(emptyNextShell, paradoxUrl, ''), null);

  // Non-matching arbitrary HTML returns null in a single call
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Plain</title></head><body><main><h1>Hello</h1><p>World</p></main></body></html>',
      'https://plain-unknown.example.com/article',
      '',
    ),
    null,
  );

  // Temporary test adapters still resolve via registerTemporarySiteAdapterForTests
  const unregister = registerTemporarySiteAdapterForTests({
    id: 'temp-universal-test',
    name: 'Temp Universal Test',
    category: 'developer',
    description: 'Temp test adapter',
    domains: [],
    universalEngine: true,
    exampleUrls: ['https://temp.example.com/'],
    resolveTwin: (ctx) =>
      ctx.path === '/temp-feed'
        ? {
            id: 'temp-universal-test',
            fetchUrl: ctx.url.toString(),
            kind: 'json',
            accept: 'application/json',
            formatTwin: () => ({ title: 'Temp', markdown: '# Temp Universal' }),
          }
        : null,
  });
  try {
    const tempTwin = resolveSiteExtractorTwin('https://any-custom-host.example.com/temp-feed');
    assert.equal(tempTwin?.id, 'temp-universal-test');
    assert.equal(tempTwin?.formatTwin('{}', 'https://any-custom-host.example.com/temp-feed', () => ({ markdown: '', links: [] }))?.markdown, '# Temp Universal');
  } finally {
    unregister();
  }
});

test('shell and challenge checks stay linear on hostile pages', () => {
  const hostileAngles = '<'.repeat(50_000);
  const hostileDivs = '<div '.repeat(20_000);
  const hostileDivsClosed = `${hostileDivs}>`;
  const bomJsonHostile = `\ufeff  \n\t{"title":"${hostileAngles}","summary":"${'<img src=x onerror=alert(1)>'.repeat(2_000)}"}`;
  const hostileStyles20k = '<style>'.repeat(20_000);
  const hostileStylesBounded = `</style>${'<style>'.repeat(2_000)}`;

  // Warm up WASM/WAF once outside measurement
  assert.equal(classifyWafAndChallenge({ status: 406, rawBody: '<style>'.repeat(1_000) }), null);
  assert.equal(postExtractHtml(hostileAngles, 'https://example.com/', ''), null);

  for (const [label, payload] of [
    ['50k <', hostileAngles],
    ['20k <div ', hostileDivs],
    ['20k <div >', hostileDivsClosed],
    ['BOM JSON + 50k <', bomJsonHostile],
  ] as const) {
    // Same 5ms budget (unscaled); best of up to 5 samples, like the WAF checks below, so one sample delayed by the
    // other test files sharing the runner's CPUs does not fail it, while a super-linear scan fails every sample.
    const out = assertFastUnscaledSync(`postExtractHtml(${label})`, 5, () =>
      postExtractHtml(payload, 'https://example.com/', ''),
    );
    assert.equal(out, null, `expected null for ${label}`);
  }

  const sramJsonOut = assertFastUnscaledSync('postExtractHtml(BOM JSON)', 5, () =>
    postExtractHtml(bomJsonHostile, 'https://docs.sram.com/en-US/publications/7E6x3h', ''),
  );
  assert.equal(sramJsonOut, null);

  for (const [label, body] of [
    ['20k <style>', hostileStyles20k],
    ['bounded </style> + 2k <style>', hostileStylesBounded],
  ] as const) {
    let bestWafMs = Infinity;
    for (let i = 0; i < 5; i++) {
      const tWaf0 = performance.now();
      const wafOut = classifyWafAndChallenge({ status: 406, rawBody: body });
      const dtWaf = performance.now() - tWaf0;
      assert.equal(wafOut, null, `expected null for ${label}`);
      if (dtWaf < bestWafMs) bestWafMs = dtWaf;
    }
    assert.ok(bestWafMs < 5 * PERF_SCALE, `classifyWafAndChallenge 406 (${label}) best-of-5 took ${bestWafMs.toFixed(2)}ms (>= 5ms)`);
  }
});
