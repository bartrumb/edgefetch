import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import {
  DATA_GOV_ADAPTER_IDS,
  extractSensitiveHeaderSecrets,
  fetchWithOfficialApiKey,
  redactSecretsInBody,
  resolveOfficialApiProviderSpecForUrl,
  scrubSecretFromText,
  sealUserApiKey,
} from '../src/api-keys';
import { resolveOfficialApiExtraHeaders } from './support/api-keys.ts';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer, sanitizeErrorMessageForSpan, sanitizeSpanAttributes } from '../src/otel';

import {
  executeScrapeCall,
  isTrustedTwinRedirectUrl,
  isTwinRedirectedToErrorPage,
} from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE3_B3_CAT_J_IDS = [
  'usitc-hts',
  'cbp-cross-rulings',
  'census-foreign-trade',
  'ustr-301',
  'trade-gov-csl',
  'ofac-sdn',
  'bis-entity-list',
  'import-alerts-aphis-fda',
] as const;

const WAVE3_B3_CAT_K1_IDS = [
  'dol-enforcement',
  'osha-establishment',
  'nlrb-cases',
  'eeoc-litigation',
  'ftc-cases',
  'fcc-ecfs',
  'fcc-uls',
  'ferc-nrc-dockets',
  'financial-regulators-enforcement',
  'oversight-gov',
] as const;

const WAVE3_B3_CAT_K2_IDS = [
  'gao-reports',
  'cbo',
  'everycrsreport',
  'gov-wordpress-newsrooms',
  'gsa-site-scanning',
  'va-lighthouse-facilities',
  'healthcare-gov-marketplace',
  'cms-price-transparency',
  'medicaid-nadac',
  'usps-addresses',
  'carrier-tracking-official',
  'sba-dsbs-loans',
] as const;

const ALL_B3_IDS = [
  ...WAVE3_B3_CAT_J_IDS,
  ...WAVE3_B3_CAT_K1_IDS,
  ...WAVE3_B3_CAT_K2_IDS,
] as const;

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

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

function reqUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

test('Wave 3 B3 Integration: All 30 adapter IDs registered, telemetry aligned, zero Rule 7 additions', () => {
  assert.equal(ALL_B3_IDS.length, 30, 'Batch B3 must cover all 30 adapters (#271-#300)');
  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

  for (const id of ALL_B3_IDS) {
    const adapter = registered.get(id);
    assert.ok(adapter, `Missing getDeclarativeSiteAdapters() entry: ${id}`);
    assert.notEqual(adapter.authMode, 'detect-only', `${id} must never be detect-only`);
    assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing getKnownTelemetryAdapterIds() entry: ${id}`);
    assert.equal(
      validateSingleErrorEvent({
        schemaVersion: 1,
        version: '2.8.32',
        runtime: 'workers',
        os: 'cloudflare',
        arch: 'v8',
        mode: 'hub',
        spanName: 'edgefetch.scrape',
        adapterId: id,
        wafVendor: '',
        httpStatus: 500,
        errorClass: 'timeout',
      }).ok,
      true,
      `Missing telemetry/src/index.ts VALID_ADAPTER_IDS entry: ${id}`,
    );
    assert.ok(adapter.exampleUrls.length >= 1, `${id} missing exampleUrls`);
  }

  for (const id of WAVE3_B3_CAT_J_IDS) {
    assert.equal(registered.get(id)?.category, 'public-records', `${id} must have category public-records`);
  }

  // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS
  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  const crossBlock = compileSrc.slice(
    compileSrc.indexOf('APPROVED_CROSS_DOMAIN_TWIN_HOSTS'),
    compileSrc.indexOf('APPROVED_WILDCARD_DOMAIN_PATTERNS'),
  );
  for (const id of ALL_B3_IDS) {
    assert.equal(crossBlock.includes(`'${id}'`), false, `Rule 7 violation: ${id} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }
  assert.equal(crossBlock.includes('s3.us-gov-west-1.amazonaws.com'), false);

  const declGoSrc = readFileSync(resolve('..', 'internal', 'extract', 'declarative.go'), 'utf8');
  const goCrossMatch = /var approvedCrossDomainTwinHostsGo = map\[string\]map\[string\]bool\{([\s\S]*?)\n\}/.exec(declGoSrc);
  assert.ok(goCrossMatch);
  for (const id of ALL_B3_IDS) {
    assert.equal(goCrossMatch[1]!.includes(`"${id}"`), false, `Rule 7 Go violation: ${id} in approvedCrossDomainTwinHostsGo`);
  }
});

test('Wave 3 B3 Fixtures: All 30 golden + >=4 negative cases pass via formatTwin/HTML, executeScrapeCall, executeExtractCall & RequestTracer', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const keyedSecrets: Record<string, string> = {
    'trade-gov-csl': 'secret_trade_gov_csl_9988776655',
    'dol-enforcement': 'secret_dol_key_9988776655',
    'fcc-ecfs': 'secret_datagov_fcc_9988776655',
    'gsa-site-scanning': 'secret_datagov_gsa_9988776655',
    'va-lighthouse-facilities': 'secret_va_lighthouse_9988776655',
    'healthcare-gov-marketplace': 'secret_hcgov_market_9988776655',
    'usps-addresses': 'secret_usps_oauth_jwt_token_9988776655',
    'carrier-tracking-official': 'secret_usps_track_jwt_9988776655',
  };

  for (const slug of ALL_B3_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as B3Fixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    const resolvedTwin = fx.mode === 'twin' ? resolveSiteExtractorTwin(fx.inputUrl) : null;
    const isKeyTwin = Boolean(resolvedTwin && resolvedTwin.authMode === 'key');
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const trimmedMock = fx.mockPayload.trimStart();
    const contentType =
      fx.mode === 'html'
        ? 'text/html'
        : trimmedMock.startsWith('<?xml') || trimmedMock.startsWith('<rss') || trimmedMock.startsWith('<sdn')
          ? 'application/xml'
          : trimmedMock.startsWith('{') || trimmedMock.startsWith('[')
            ? 'application/json'
            : 'text/plain';

    if (fx.mode === 'twin') {
      assert.ok(resolvedTwin && resolvedTwin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(resolvedTwin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }
      const out = resolvedTwin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
      assert.ok(out && out.markdown.trim().length > 0, `${slug}: formatTwin returned null/empty`);
      if (fx.expectTitleIncludes) {
        assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      if (out.records) {
        assert.ok(out.records.length <= 25, `${slug}: records[] exceeds 25`);
      }
    } else {
      const postOut = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
      assert.ok(postOut && postOut.extractorId === slug && postOut.markdown.trim().length > 0, `${slug}: HTML extraction failed`);
      if (fx.expectTitleIncludes && postOut.title) {
        assert.ok(postOut.title.includes(fx.expectTitleIncludes), `${slug}: title "${postOut.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(postOut.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      if (postOut.records) {
        assert.ok(postOut.records.length <= 25, `${slug}: records[] exceeds 25`);
      }
    }

    const apiKeyVal = isKeyTwin ? keyedSecrets[slug] : undefined;
    const makeKeyFetchEnv = (statusCode: number, bodyStr: string, ct: string) => ({
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        return new Response(bodyStr, { status: statusCode, headers: { 'content-type': ct } });
      }) as typeof fetch,
    });
    const makeOverflowMock = (statusCode: number, bodyStr: string, ct: string, finalUrl?: string) => async (_t: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      const outcome =
        statusCode >= 200 && statusCode < 300 ? 'ok' : statusCode === 404 ? 'not_found' : statusCode === 410 ? 'gone' : 'error';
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

    // Golden scrape + RequestTracer
    const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
    await scTracer.withSpan('edgefetch.scrape', async () => {
      scRes = await executeScrapeCall({
        payload: {
          url: fx.inputUrl,
          formats: ['markdown', 'records'],
          discoverLlmsTxt: false,
          noCache: true,
          ...(apiKeyVal ? { apiKeys: { [slug]: apiKeyVal } } : {}),
        },
        env: (isKeyTwin ? makeKeyFetchEnv(200, fx.mockPayload, contentType) : {}) as never,
        tracer: scTracer,
        executeHubFetch: isKeyTwin
          ? async () => {
              throw new Error(`${slug}: keyed twin must use fetchWithOfficialApiKey`);
            }
          : makeOverflowMock(200, fx.mockPayload, contentType, fx.mode === 'twin' ? fetchUrl : undefined),
      });
    });
    assert.equal(scRes.status, 200, `${slug} scrape failed: ${JSON.stringify(scRes.body)}`);
    assert.equal(scRes.body.extractorId, slug, `${slug} scrape extractorId mismatch`);
    assert.equal(scRes.body.contentState, 'active', `${slug} scrape contentState must be active`);
    assert.equal(
      scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      slug,
      `${slug} scrape span missing edgefetch.adapter_id`,
    );

    // Golden extract + RequestTracer
    const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
    await exTracer.withSpan('edgefetch.extract', async () => {
      exRes = await executeExtractCall({
        payload: {
          urls: [fx.inputUrl],
          noCache: true,
          ...(apiKeyVal ? { apiKeys: { [slug]: apiKeyVal } } : {}),
        },
        env: (isKeyTwin ? makeKeyFetchEnv(200, fx.mockPayload, contentType) : {}) as never,
        tracer: exTracer,
        executeHubFetch: isKeyTwin
          ? async () => {
              throw new Error(`${slug}: keyed extract must use fetchWithOfficialApiKey`);
            }
          : makeOverflowMock(200, fx.mockPayload, contentType, fx.mode === 'twin' ? fetchUrl : undefined),
      });
    });
    assert.equal(exRes.status, 200, `${slug} extract failed`);
    assert.equal(
      exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      slug,
      `${slug} extract span missing edgefetch.adapter_id`,
    );

    // >= 4 negative cases
    for (const nc of fx.negativeCases) {
      const ncUrl = nc.inputUrl || fx.inputUrl;
      const ncStatus = nc.status ?? 200;
      const ncTrim = nc.payload.trimStart();
      const ncCt = ncTrim.startsWith('<') ? 'text/html' : ncTrim.startsWith('{') || ncTrim.startsWith('[') ? 'application/json' : 'text/plain';
      const ncTwin = resolveSiteExtractorTwin(ncUrl);

      if (nc.finalUrl && nc.finalUrl !== ncUrl) {
        if (fx.mode === 'twin') {
          assert.equal(
            isTrustedTwinRedirectUrl(slug, fetchUrl, { finalUrl: nc.finalUrl }),
            false,
            `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
          );
        } else {
          const isErrRedir = isTwinRedirectedToErrorPage(ncUrl, { finalUrl: nc.finalUrl });
          const negHtml = postExtractHtml(nc.payload, nc.finalUrl, '');
          assert.ok(isErrRedir || negHtml === null, `${slug}:${nc.name} error redirect must not extract`);
        }
      } else if (ncTwin && ncTwin.id === slug) {
        const negTwin = ncTwin.formatTwin(nc.payload, ncUrl, noopHtmlToMd);
        assert.equal(Boolean(negTwin && negTwin.markdown.trim()), false, `${slug}:${nc.name} formatTwin must return null/empty`);
      } else {
        const negHtml = postExtractHtml(nc.payload, ncUrl, '');
        assert.equal(negHtml, null, `${slug}:${nc.name} HTML extractor must return null`);
      }

      const useKeyFetch = Boolean(ncTwin && ncTwin.id === slug && ncTwin.authMode === 'key' && !nc.finalUrl);
      const scNeg = await executeScrapeCall({
        payload: {
          url: ncUrl,
          discoverLlmsTxt: false,
          noCache: true,
          ...(useKeyFetch && apiKeyVal ? { apiKeys: { [slug]: apiKeyVal } } : {}),
        },
        env: (useKeyFetch ? makeKeyFetchEnv(ncStatus, nc.payload, ncCt) : {}) as never,
        executeHubFetch: makeOverflowMock(ncStatus, nc.payload, ncCt, nc.finalUrl),
      });
      assert.notEqual(
        (scNeg.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must NEVER return contentState=active`,
      );

      const exNeg = await executeExtractCall({
        payload: {
          urls: [ncUrl],
          noCache: true,
          ...(useKeyFetch && apiKeyVal ? { apiKeys: { [slug]: apiKeyVal } } : {}),
        },
        env: (useKeyFetch ? makeKeyFetchEnv(ncStatus, nc.payload, ncCt) : {}) as never,
        executeHubFetch: makeOverflowMock(ncStatus, nc.payload, ncCt, nc.finalUrl),
      });
      const exFirst = ((exNeg.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must NEVER return contentState=active`,
      );
    }
  }
});

test('Wave 3 B3 Cat J: #276 OFAC SDN S3 redirect exemption, #275 trade-gov-csl fallback, #273 census intltrade', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // #276 ofac-sdn: case-insensitive SDN.XML / sdn.xml Range + maxBytes
  for (const sdnUrl of [
    'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML',
    'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/sdn.xml',
  ]) {
    const twin = resolveSiteExtractorTwin(sdnUrl);
    assert.ok(twin && twin.id === 'ofac-sdn');
    assert.equal(twin.headers?.Range, 'bytes=0-2097151');
    assert.equal(twin.maxBytes, 2097152);
  }

  // Trusted S3 redirect allowed ONLY for ofac-sdn from official OFAC source URLs, never arbitrary hosts or /error
  const s3Url = 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/SDN.XML?X-Amz-Algorithm=AWS4-HMAC-SHA256';
  assert.equal(
    resolveSiteExtractorTwin('https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML')
      ?.allowCrossOriginRedirects,
    true,
  );
  assert.equal(
    resolveSiteExtractorTwin('https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/CONS_PRIM.XML')
      ?.allowCrossOriginRedirects,
    true,
  );
  assert.equal(
    Boolean(resolveSiteExtractorTwin('https://hts.usitc.gov/reststop/search?keyword=bike')?.allowCrossOriginRedirects),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl(
      'ofac-sdn',
      'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML',
      { finalUrl: s3Url },
    ),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('ofac-sdn', 'https://www.treasury.gov/ofac/downloads/sdn.xml', { finalUrl: s3Url }),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl(
      'ofac-sdn',
      'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML',
      { finalUrl: 'https://evil.example.net/SDN.XML' },
    ),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl(
      'ofac-sdn',
      'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML',
      { finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/error' },
    ),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('usitc-hts', 'https://hts.usitc.gov/reststop/search?keyword=bike', { finalUrl: s3Url }),
    false,
  );

  // End-to-end OFAC SDN S3 redirect through executeScrapeCall
  const ofacFx = JSON.parse(readFileSync(resolveAdapterFixturePath('ofac-sdn'), 'utf8')) as B3Fixture;
  let capturedBlockCrossOrigin: boolean | undefined;
  const ofacScrape = await executeScrapeCall({
    payload: { url: ofacFx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; blockCrossOriginRedirects?: boolean }> }).requests[0]!;
      capturedBlockCrossOrigin = req.blockCrossOriginRedirects;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: ofacFx.inputUrl, finalUrl: s3Url, outcome: 'ok', status: 200, contentType: 'application/xml', body: ofacFx.mockPayload }],
        }),
      };
    },
  });
  assert.equal(capturedBlockCrossOrigin, undefined, 'ofac-sdn must omit blockCrossOriginRedirects so trusted S3 redirect succeeds');
  assert.equal(ofacScrape.status, 200);
  assert.equal(ofacScrape.body.extractorId, 'ofac-sdn');
  assert.equal(ofacScrape.body.contentState, 'active');
  assert.equal(String(ofacScrape.body.markdown).includes('TRUNCATED_AT_RANGE_BOUNDARY'), false);

  // #275 trade-gov-csl: 422 key_required, subscription-key header + redaction, HTML fallback
  const cslUnconf = await executeScrapeCall({
    payload: { url: 'https://data.trade.gov/consolidated_screening_list/v1/search?q=example', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async () => {
      throw new Error('should return 422 key_required');
    },
  });
  assert.equal(cslUnconf.status, 422);
  assert.equal(cslUnconf.body.error, 'key_required');

  const cslSecret = 'sub_key_trade_gov_secret_1234567890';
  const cslRes = await executeScrapeCall({
    payload: {
      url: 'https://data.trade.gov/consolidated_screening_list/v1/search?q=example',
      discoverLlmsTxt: false,
      noCache: true,
    },
    env: {
      TRADE_GOV_CSL_API_KEY: cslSecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const hdrs = new Headers(init?.headers);
        assert.equal(hdrs.get('subscription-key'), cslSecret);
        return new Response(
          JSON.stringify({
            total: 1,
            echo: cslSecret,
            results: [{ id: 'el-1', name: 'ACME TRADE CORP', type: 'Entity', source: 'Entity List (EL)', programs: ['EAR'] }],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(cslRes.status, 200);
  assert.equal(JSON.stringify(cslRes.body).includes(cslSecret), false, 'subscription-key must be redacted');
  assert.ok(String(cslRes.body.markdown).includes('ACME TRADE CORP'));

  const cslHtmlRes = await executeScrapeCall({
    payload: { url: 'https://www.trade.gov/consolidated-screening-list', discoverLlmsTxt: false, noCache: true },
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
              status: 200,
              contentType: 'text/html',
              body: '<!doctype html><html><head><title>Consolidated Screening List | Trade.gov</title></head><body><main><h1>Consolidated Screening List</h1><p>The CSL consolidates eleven export screening lists.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(cslHtmlRes.status, 200);
  assert.equal(cslHtmlRes.body.extractorId, 'trade-gov-csl');

  // #273 census intltrade enrichment via census adapter
  const censusFx = resolveSiteExtractorTwin('https://api.census.gov/data/timeseries/intltrade/imports/hs?get=CTY_NAME,I_COMMODITY,GEN_VAL_MO&time=2026-01');
  assert.ok(censusFx && censusFx.id === 'census' && censusFx.authMode === 'key');
  const censusOut = censusFx.formatTwin(
    JSON.stringify([
      ['CTY_NAME', 'I_COMMODITY', 'GEN_VAL_MO', 'time'],
      ['TAIWAN', '871200', '42500000', '2026-01'],
    ]),
    'https://api.census.gov/data/timeseries/intltrade/imports/hs?get=CTY_NAME,I_COMMODITY,GEN_VAL_MO&time=2026-01',
    noopHtmlToMd,
  );
  assert.ok(censusOut && censusOut.markdown.includes('TAIWAN') && censusOut.markdown.includes('871200'));
});

test('Wave 3 B3 Cat K1: Politeness, domain exclusions, keyed DOL/FCC-ECFS, and OCC RSS', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

  const ftcPol = resolveAdapterPolicyForUrl('https://www.ftc.gov/legal-library/browse/cases-proceedings');
  assert.equal(ftcPol.strictRobots, true);
  assert.equal(ftcPol.minIntervalMs, 5000);
  assert.equal(ftcPol.maxConcurrent, 1);

  const oshaPol = resolveAdapterPolicyForUrl('https://www.osha.gov/pls/imis/establishment.html');
  assert.equal(oshaPol.strictRobots, true);
  assert.equal(oshaPol.minIntervalMs, 1500);

  const fercPol = resolveAdapterPolicyForUrl('https://www.nrc.gov/reading-rm/adams.html');
  assert.equal(fercPol.strictRobots, true);

  const fccEcfs = registered.get('fcc-ecfs')!;
  assert.equal(fccEcfs.domains.includes('apps.fcc.gov'), false);
  assert.equal(fccEcfs.authMode, 'key');
  assert.ok(DATA_GOV_ADAPTER_IDS.has('fcc-ecfs'));

  const fccUls = registered.get('fcc-uls')!;
  assert.equal(fccUls.domains.includes('apps.fcc.gov'), false);
  assert.equal(fccUls.domains.includes('www.fcc.gov'), false);
  assert.equal(fccUls.minIntervalMs, 1000);

  // DOL 422 key_required + X-API-KEY injection + data.dol.gov empty <title></title> shell rejected
  const dol422 = await executeScrapeCall({
    payload: { url: 'https://apiprod.dol.gov/v4/get/WHD/whd_enforcement/json?limit=2', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async () => {
      throw new Error('must return 422');
    },
  });
  assert.equal(dol422.status, 422);
  assert.equal(dol422.body.error, 'key_required');

  const dolKey = 'dol_secret_token_9876543210';
  const dolRes = await executeScrapeCall({
    payload: { url: 'https://apiprod.dol.gov/v4/get/WHD/whd_enforcement/json?limit=2', discoverLlmsTxt: false, noCache: true },
    env: {
      DOL_API_KEY: dolKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(new Headers(init?.headers).get('X-API-KEY'), dolKey);
        return new Response(
          JSON.stringify({ data: [{ case_id: '1984321', trade_nm: 'Acme Logistics', city_nm: 'Chicago', st_cd: 'IL', bw_atp_amt: 48250.5 }] }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(dolRes.status, 200);
  assert.equal(dolRes.body.extractorId, 'dol-enforcement');
  assert.equal(JSON.stringify(dolRes.body).includes(dolKey), false);

  assert.equal(
    postExtractHtml('<!doctype html><html><head><title></title></head><body><div id="root"></div></body></html>', 'https://data.dol.gov/agencies/whd', ''),
    null,
    'Empty data.dol.gov React shell must return null',
  );

  // FCC ECFS X-Api-Key via DATA_GOV_API_KEY
  const fccKey = 'datagov_fcc_key_0123456789abcdef';
  const fccRes = await executeExtractCall({
    payload: { urls: ['https://publicapi.fcc.gov/ecfs/filings?limit=2'], noCache: true },
    env: {
      DATA_GOV_API_KEY: fccKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(new Headers(init?.headers).get('X-Api-Key'), fccKey);
        return new Response(
          JSON.stringify({
            filing: [{ id_submission: '26110085495', submissiontype: { short: 'COMMENT' }, filers: [{ name: 'A. Voter' }], proceedings: [{ name: '26-252' }] }],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(fccRes.status, 200);
  assert.equal((fccRes.body.results as Array<{ extractorId?: string }>)[0]?.extractorId, 'fcc-ecfs');

  // OCC RSS XML items_table
  const occRssUrl = 'https://www.occ.gov/rss/occ_news.xml';
  const occTwin = resolveSiteExtractorTwin(occRssUrl);
  assert.ok(occTwin && occTwin.id === 'financial-regulators-enforcement');
  const occScrape = await executeScrapeCall({
    payload: { url: occRssUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: occRssUrl,
              outcome: 'ok',
              status: 200,
              contentType: 'application/xml',
              body: '<?xml version="1.0"?><rss version="2.0"><channel><title>OCC News</title><item><title>OCC Bulletin 2026-10</title><link>https://www.occ.gov/news-issuances/bulletins/2026/bulletin-2026-10.html</link><pubDate>2026-11-20</pubDate></item></channel></rss>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(occScrape.status, 200);
  assert.equal(occScrape.body.extractorId, 'financial-regulators-enforcement');
  assert.ok(String(occScrape.body.markdown).includes('OCC Bulletin 2026-10'));
});

test('Wave 3 B3 Cat K2: #298 vs #299 routing precedence, carrier POST/UPS headers, Marketplace POST, CMS base64 archives & SEC-W2-1..3', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #298 vs #299 routing precedence in TS + WASM
  const uspsAddrUrl = 'https://apis.usps.com/addresses/v3/address?streetAddress=475%20LEnfant%20Plz&city=Washington&state=DC';
  const uspsTrackUrl = 'https://apis.usps.com/tracking/v3/tracking/9400111899223344556677';
  assert.equal(resolveSiteExtractorTwin(uspsAddrUrl)?.id, 'usps-addresses');
  assert.equal(resolveSiteExtractorTwin(uspsTrackUrl)?.id, 'carrier-tracking-official');

  // 2. Per-host provider resolution & UPS extra headers
  assert.equal(resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', uspsTrackUrl).envKeyName, 'USPS_ACCESS_TOKEN');
  assert.equal(
    resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', 'https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784').envKeyName,
    'UPS_ACCESS_TOKEN',
  );
  assert.equal(
    resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', 'https://apis.fedex.com/track/v1/trackingnumbers').envKeyName,
    'FEDEX_ACCESS_TOKEN',
  );
  assert.ok(DATA_GOV_ADAPTER_IDS.has('gsa-site-scanning'));
  assert.equal(resolveOfficialApiProviderSpecForUrl('va-lighthouse-facilities').defaultInjection?.name, 'apikey');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('healthcare-gov-marketplace').defaultInjection, { kind: 'query', name: 'apikey' });

  const upsTwin = resolveSiteExtractorTwin('https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784');
  assert.ok(upsTwin && upsTwin.headers?.transactionSrc === 'edgefetch');
  const upsExtra = resolveOfficialApiExtraHeaders({
    provider: 'carrier-tracking-official',
    targetUrl: upsTwin.fetchUrl,
    baseHeaders: upsTwin.headers,
  });
  assert.ok(upsExtra?.transId?.startsWith('edgefetch-'));
  assert.equal(upsExtra?.transactionSrc, 'edgefetch');

  // End-to-end UPS GET with Bearer + transId + transactionSrc
  const upsToken = 'ups_bearer_jwt_secret_token_12345';
  const upsScrape = await executeScrapeCall({
    payload: { url: 'https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784', discoverLlmsTxt: false, noCache: true },
    env: {
      UPS_ACCESS_TOKEN: upsToken,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const hdrs = new Headers(init?.headers);
        assert.equal(hdrs.get('authorization'), `Bearer ${upsToken}`);
        assert.equal(hdrs.get('transactionSrc'), 'edgefetch');
        assert.ok(hdrs.get('transId')?.startsWith('edgefetch-'));
        return new Response(
          JSON.stringify({
            trackResponse: {
              shipment: [{
                package: [{
                  trackingNumber: '1Z999AA10123456784',
                  currentStatus: { description: 'Delivered' },
                  deliveryDate: [{ date: '20261126' }],
                  activity: [{ date: '20261126', time: '141500', status: { description: 'Delivered' }, location: { address: { city: 'ATLANTA', stateProvince: 'GA', countryCode: 'US' } } }],
                }],
              }],
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(upsScrape.status, 200);
  assert.equal(upsScrape.body.extractorId, 'carrier-tracking-official');
  assert.equal(JSON.stringify(upsScrape.body).includes(upsToken), false);

  // End-to-end FedEx POST + requestBody + FEDEX_ACCESS_TOKEN
  const fedexTwin = resolveSiteExtractorTwin('https://apis.fedex.com/track/v1/trackingnumbers?trackingNumber=784592018372');
  assert.ok(fedexTwin && fedexTwin.method === 'POST' && fedexTwin.requestBody?.includes('784592018372'));
  const fedexToken = 'fedex_oauth_secret_token_998877';
  const fedexScrape = await executeScrapeCall({
    payload: { url: 'https://apis.fedex.com/track/v1/trackingnumbers?trackingNumber=784592018372', discoverLlmsTxt: false, noCache: true },
    env: {
      FEDEX_ACCESS_TOKEN: fedexToken,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(init?.method, 'POST');
        assert.equal(new Headers(init?.headers).get('authorization'), `Bearer ${fedexToken}`);
        assert.equal(new Headers(init?.headers).get('content-type'), 'application/json');
        assert.ok(String(init?.body).includes('784592018372'));
        return new Response(
          JSON.stringify({
            output: {
              completeTrackResults: [{
                trackResults: [{
                  trackingNumberInfo: { trackingNumber: '784592018372' },
                  latestStatusDetail: { statusByLocale: 'Delivered' },
                  scanEvents: [{ date: '2026-11-26T10:00:00-06:00', eventDescription: 'Delivered', scanLocation: { city: 'MEMPHIS', stateOrProvinceCode: 'TN', countryCode: 'US' } }],
                }],
              }],
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(fedexScrape.status, 200);
  assert.equal(fedexScrape.body.extractorId, 'carrier-tracking-official');
  assert.equal(JSON.stringify(fedexScrape.body).includes(fedexToken), false);

  // End-to-end HealthCare.gov Marketplace POST + ?apikey= query injection & redaction
  const hcKey = 'hc_api+key/secret value=42';
  const hcRes = await executeExtractCall({
    payload: { urls: ['https://marketplace.api.healthcare.gov/api/v1/plans/search'], noCache: true },
    env: {
      HEALTHCARE_GOV_API_KEY: hcKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(init?.method, 'POST');
        assert.equal(u.searchParams.get('apikey'), hcKey);
        assert.ok(String(init?.body).includes('"market":"Individual"'));
        return new Response(
          JSON.stringify({
            next: `https://marketplace.api.healthcare.gov/api/v1/plans/search?apikey=${encodeURIComponent(hcKey)}`,
            form: `apikey=${encodeURIComponent(hcKey).replace(/%20/g, '+')}`,
            plans: [{ id: '11512NC0100020', name: 'Blue Silver 3500', metal_level: 'Silver', type: 'EPO', premium: 412.5 }],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(hcRes.status, 200);
  const hcSerialized = JSON.stringify(hcRes.body);
  assert.equal(hcSerialized.includes(hcKey), false);
  assert.equal(hcSerialized.includes(encodeURIComponent(hcKey)), false);
  assert.equal(hcSerialized.includes(encodeURIComponent(hcKey).replace(/%20/g, '+')), false);

  // #296 CMS Price Transparency: Range + base64 ZIP (PK\x03\x04) & base64 GZIP (\x1f\x8b) end-to-end
  const cmsJsonUrl = 'https://stanfordhealthcare.org/946174066_standardcharges.json';
  const cmsCsvUrl = 'https://nyulangone.org/nyu_standardcharges.csv';
  const cmsTwin = resolveSiteExtractorTwin(cmsJsonUrl);
  assert.ok(cmsTwin && cmsTwin.headers?.Range === 'bytes=0-2097151' && cmsTwin.maxBytes === 2097152);

  const zipB64 = Buffer.from([0x50, 0x4b, 0x03, 0x04, 0x14, 0x00, 0x00, 0x00, 0xff, 0xfe, 0xaa, 0xbb]).toString('base64');
  const gzipB64 = Buffer.from([0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0xff, 0xab, 0xcd]).toString('base64');

  const cmsZipScrape = await executeScrapeCall({
    payload: { url: cmsJsonUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: cmsJsonUrl, outcome: 'ok', status: 200, contentType: 'application/zip', bodyEncoding: 'base64', body: zipB64 }],
        }),
      };
    },
  });
  assert.equal(cmsZipScrape.status, 200);
  assert.equal(cmsZipScrape.body.extractorId, 'cms-price-transparency');
  assert.equal(cmsZipScrape.body.contentState, 'active');
  assert.ok(String(cmsZipScrape.body.markdown).includes('ZIP'));

  const cmsGzipExtract = await executeExtractCall({
    payload: { urls: [cmsCsvUrl], noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: cmsCsvUrl, outcome: 'ok', status: 200, contentType: 'application/gzip', bodyEncoding: 'base64', body: gzipB64 }],
        }),
      };
    },
  });
  assert.equal(cmsGzipExtract.status, 200);
  const cmsExItem = (cmsGzipExtract.body.results as Array<{ extractorId?: string; chunks?: Array<{ text: string }> }>)[0]!;
  assert.equal(cmsExItem.extractorId, 'cms-price-transparency');
  assert.ok((cmsExItem.chunks ?? []).some((c) => c.text.includes('GZIP')));

  // SEC-W2-1..3: redactSecretsInBody (raw, URL-encoded, + form-encoded) + makeKeyHint (< 16 -> ****)
  const bearerJwt = 'eyJhbGciOiJSUzI1NiJ9.payload_part.sig+slash/space value=99';
  const fetchCheck = await fetchWithOfficialApiKey({
    url: 'https://api.va.gov/services/va_facilities/v1/facilities?state=TX',
    apiKey: bearerJwt,
    injection: { kind: 'header', name: 'apikey' },
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(
        JSON.stringify({
          raw: bearerJwt,
          enc: encodeURIComponent(bearerJwt),
          form: encodeURIComponent(bearerJwt).replace(/%20/g, '+'),
          ok: true,
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    },
  });
  assert.equal(fetchCheck.ok, true);
  if (fetchCheck.ok) {
    assert.equal(fetchCheck.body.includes(bearerJwt), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(bearerJwt)), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(bearerJwt).replace(/%20/g, '+')), false);
  }
  assert.equal(redactSecretsInBody(`k=${encodeURIComponent('a b+c')}`, ['a b+c']), 'k=[redacted]');

  const masterKey = 'vault-master-key-wave3-b3-integration-0123456789';
  const shortSealed = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'dol-enforcement', apiKey: 'short-15-chars!' });
  assert.equal(shortSealed.ok, true);
  if (shortSealed.ok) assert.equal(shortSealed.keyHint, '****');
  const longSealed = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'dol-enforcement', apiKey: 'long-enough-16ch' });
  assert.equal(longSealed.ok, true);
  if (longSealed.ok) assert.equal(longSealed.keyHint, '...16ch');
});

test('Wave 3 B3 Remediations: scrubSecretFromText encoded HTTP 502 leak, CMS text/plain gzip, OFAC S3 error redirects, CSR shell latency & >8KiB empty sdnList', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. P1: scrubSecretFromText redacts raw, encodeURIComponent, and + form-encoded forms + HTTP 502 error message + subscription-key OTel scrubbing
  const trickySecret = 'sec+ret/with space=99&token';
  const encSecret = encodeURIComponent(trickySecret);
  const formSecret = encSecret.replace(/%20/g, '+');
  const scrubbed = scrubSecretFromText(
    `Upstream error raw=${trickySecret} key=${encSecret} form=${formSecret}`,
    [trickySecret],
  );
  assert.equal(scrubbed.includes(trickySecret), false);
  assert.equal(scrubbed.includes(encSecret), false);
  assert.equal(scrubbed.includes(formSecret), false);

  const longPrefixed = `${'x'.repeat(245)}${trickySecret}`;
  const scrubbedLong = scrubSecretFromText(longPrefixed, [trickySecret]);
  assert.equal(scrubbedLong.includes('sec+ret'), false);

  const err502Res = await executeScrapeCall({
    payload: { url: 'https://marketplace.api.healthcare.gov/api/v1/plans/search', discoverLlmsTxt: false, noCache: true },
    env: {
      HEALTHCARE_GOV_API_KEY: trickySecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        throw new Error(`Upstream network error echoing key=${encSecret} and form=${formSecret}`);
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(err502Res.status, 502);
  const err502Serialized = JSON.stringify(err502Res.body);
  assert.equal(err502Serialized.includes(trickySecret), false);
  assert.equal(err502Serialized.includes(encSecret), false);
  assert.equal(err502Serialized.includes(formSecret), false);

  const spanAttrs = sanitizeSpanAttributes({
    'subscription-key': 'secret_sub_attr_1234',
    detail: 'subscription-key=secret_sub_inline_5678',
  });
  assert.equal(spanAttrs['subscription-key'], '[redacted]');
  assert.equal(String(spanAttrs.detail).includes('secret_sub_inline_5678'), false);
  assert.equal(
    sanitizeErrorMessageForSpan('header subscription-key: secret_sub_hdr_9999').includes('secret_sub_hdr_9999'),
    false,
  );

  // 2. P1: executeExtractCall detects mislabeled text/plain base64 GZIP archive on cms-price-transparency
  const mislabeledGzipBytes = new Uint8Array([0x1f, 0x8b, 0x08, 0x08, ...Buffer.from('A'.repeat(632), 'ascii')]);
  const mislabeledGzipB64 = Buffer.from(mislabeledGzipBytes).toString('base64');
  const cmsTextPlainGzip = await executeExtractCall({
    payload: { urls: ['https://nyulangone.org/content/nyu_standardcharges.csv'], noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: 'https://nyulangone.org/content/nyu_standardcharges.csv',
              outcome: 'ok',
              status: 200,
              contentType: 'text/plain',
              bodyEncoding: 'base64',
              body: mislabeledGzipB64,
            },
          ],
        }),
      };
    },
  });
  assert.equal(cmsTextPlainGzip.status, 200);
  const cmsTextPlainItem = (cmsTextPlainGzip.body.results as Array<{ extractorId?: string; chunks?: Array<{ text: string }> }>)[0]!;
  assert.equal(cmsTextPlainItem.extractorId, 'cms-price-transparency');
  assert.ok((cmsTextPlainItem.chunks ?? []).some((c) => c.text.includes('GZIP')));

  // 3. P1: ofac-sdn S3 redirect rejects /exports/error, /error.xml, /Error.aspx while allowing /Published/Current/SDN.XML
  const ofacSourceUrl = 'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML';
  for (const goodS3 of [
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/Current/SDN.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/SDN.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/CONS_PRIM.XML',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/SDN_ENHANCED.XML',
  ]) {
    assert.equal(isTrustedTwinRedirectUrl('ofac-sdn', ofacSourceUrl, { finalUrl: goodS3 }), true, `Expected trusted S3 URL: ${goodS3}`);
    assert.equal(isTwinRedirectedToErrorPage(ofacSourceUrl, { finalUrl: goodS3 }), false);
  }
  for (const badS3 of [
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/error.xml',
    'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Error.aspx',
  ]) {
    assert.equal(isTrustedTwinRedirectUrl('ofac-sdn', ofacSourceUrl, { finalUrl: badS3 }), false, `Must reject S3 error URL: ${badS3}`);
    assert.equal(isTwinRedirectedToErrorPage(ofacSourceUrl, { finalUrl: badS3 }), true, `Must detect error redirect: ${badS3}`);
  }
  const ofacErrRedirectScrape = await executeScrapeCall({
    payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: ofacSourceUrl,
              finalUrl: 'https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error',
              outcome: 'ok',
              status: 200,
              contentType: 'text/html',
              body: `<!doctype html><html><head><title>Notice</title></head><body><p>${'Service error details '.repeat(120)}</p></body></html>`,
            },
          ],
        }),
      };
    },
  });
  assert.notEqual(ofacErrRedirectScrape.body.contentState, 'active');

  // 4. P2: Empty <sdnList> > 8192 bytes (10 KB) classifies empty_shell, not active
  const emptyLargeSdnList = `<?xml version="1.0" encoding="utf-8"?><sdnList><publshInformation><Publish_Date>11/28/2026</Publish_Date><Record_Count>0</Record_Count></publshInformation><!-- ${'padding '.repeat(1300)} --></sdnList>`;
  assert.ok(emptyLargeSdnList.length > 8192);
  const emptySdnScrape = await executeScrapeCall({
    payload: { url: ofacSourceUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: ofacSourceUrl,
              outcome: 'ok',
              status: 200,
              contentType: 'application/xml',
              body: emptyLargeSdnList,
            },
          ],
        }),
      };
    },
  });
  assert.equal(emptySdnScrape.body.contentState, 'empty_shell');

  // 5. P2: 78 KB unhydrated CSR shells return null quickly without universal-engine fanout lag
  const csrPayloads = [
    {
      url: 'https://rulings.cbp.gov/search?term=bicycle',
      html: `<!doctype html><html><head><title>CBP CROSS</title><style>${'.a{color:#000}'.repeat(5500)}</style></head><body><app-root></app-root></body></html>`,
    },
    {
      url: 'https://hts.usitc.gov/search?query=8712',
      html: `<!doctype html><html><head><title>HTS</title><style>${'.b{color:#111}'.repeat(5500)}</style></head><body><hts-root></hts-root></body></html>`,
    },
    {
      url: 'https://search.certifications.sba.gov/profile/123',
      html: `<!doctype html><html><head><title>SBA</title><style>${'.c{color:#222}'.repeat(5500)}</style></head><body><div id="root"></div></body></html>`,
    },
  ];
  for (const tc of csrPayloads) {
    const t0 = performance.now();
    const out = postExtractHtml(tc.html, tc.url, '');
    const dt = performance.now() - t0;
    assert.equal(out, null, `78 KB CSR shell for ${tc.url} must return null`);
    assert.ok(dt < 75, `78 KB CSR shell for ${tc.url} exceeded 75ms budget: ${dt.toFixed(2)}ms`);
  }
  assert.deepEqual(
    extractSensitiveHeaderSecrets({ transactionSrc: 'edgefetch', transId: 'edgefetch-123', 'subscription-key': 'sub_secret_1234' }),
    ['sub_secret_1234'],
  );
});

test('Wave 3 B3 Round 2 Remediations: ofac-sdn untrusted S3 cross-origin redirect fail-closed, URLSearchParams/%2b scrubbing, attr-first CSR shell, BOM sdnList', async () => {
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
