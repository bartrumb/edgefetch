import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import {
  fetchWithOfficialApiKey,
  redactSecretsInBody,
  resolveOfficialApiProviderSpec,
  resolveOfficialApiProviderSpecForUrl,
  scrubSecretFromText,
  sealUserApiKey,
} from '../src/api-keys';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer } from '../src/otel';

import {
  executeScrapeCall,
  extractHtmlDocument,
  isTrustedTwinRedirectUrl,
  isTwinRedirectedToErrorPage,
} from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { assertFastAsync, assertFastUnscaledSync, PERF_SCALE } from './perf-budget';

const WAVE3_B4_CAT_L_IDS = [
  'semantic-scholar',
  'unpaywall',
  'core-ac',
  'orcid',
  'ror',
  'dblp',
  'biorxiv-medrxiv',
  'nasa-ads',
  'nih-reporter',
  'nsf-awards',
  'doe-osti',
  'research-repo-pack',
  'datacite',
  'ssrn-nber',
] as const;

const WAVE3_B4_CAT_M_IDS = [
  'cisa-kev',
  'first-epss',
  'mitre-attack',
  'mitre-cwe-capec',
  'cve-org',
  'cisa-advisories-ics',
  'vendor-csaf',
  'security-txt',
  'exploit-db',
  'certificate-transparency',
  'rdap',
  'bgp-asn',
] as const;

const WAVE3_B4_CAT_N_IDS = [
  'bitbucket-cloud',
  'sourceforge-launchpad',
  'gerrit',
  'bugzilla',
  'jira-public',
  'wordpress-org-plugins',
  'vscode-open-vsx',
  'browser-addons-amo-cws',
  'artifact-hub',
  'ansible-puppet-forge',
  'apis-guru',
  'endoflife-date',
  'web-compat-data',
  'bundlephobia-packagephobia',
] as const;

const ALL_B4_IDS = [
  ...WAVE3_B4_CAT_L_IDS,
  ...WAVE3_B4_CAT_M_IDS,
  ...WAVE3_B4_CAT_N_IDS,
] as const;

interface B4Fixture {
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

test('Wave 3 B4 Integration: All 40 adapter IDs registered, telemetry aligned, zero Rule 7 additions', () => {
  assert.equal(ALL_B4_IDS.length, 40, 'Batch B4 must cover all 40 adapters (#301-#340)');
  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

  for (const id of ALL_B4_IDS) {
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

  for (const id of WAVE3_B4_CAT_L_IDS) {
    assert.equal(registered.get(id)?.category, 'research-health', `${id} must have category research-health`);
  }
  for (const id of [...WAVE3_B4_CAT_M_IDS, ...WAVE3_B4_CAT_N_IDS]) {
    assert.equal(registered.get(id)?.category, 'developer', `${id} must have category developer`);
  }

  // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS
  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  const crossBlock = compileSrc.slice(
    compileSrc.indexOf('APPROVED_CROSS_DOMAIN_TWIN_HOSTS'),
    compileSrc.indexOf('APPROVED_WILDCARD_DOMAIN_PATTERNS'),
  );
  for (const id of ALL_B4_IDS) {
    assert.equal(crossBlock.includes(`'${id}'`), false, `Rule 7 violation: ${id} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }
  for (const forbiddenHost of ['api.biorxiv.org', 'cveawg.mitre.org', 'api.osf.io']) {
    assert.equal(crossBlock.includes(forbiddenHost), false, `Rule 7 violation: ${forbiddenHost} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }

  const declGoSrc = readFileSync(resolve('..', 'internal', 'extract', 'declarative.go'), 'utf8');
  const goCrossMatch = /var approvedCrossDomainTwinHostsGo = map\[string\]map\[string\]bool\{([\s\S]*?)\n\}/.exec(declGoSrc);
  assert.ok(goCrossMatch);
  for (const id of ALL_B4_IDS) {
    assert.equal(goCrossMatch[1]!.includes(`"${id}"`), false, `Rule 7 Go violation: ${id} in approvedCrossDomainTwinHostsGo`);
  }
});

test('Wave 3 B4 Fixtures: All 40 golden + >=4 negative cases pass via formatTwin/HTML, executeScrapeCall, executeExtractCall & RequestTracer', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const keyedSecrets: Record<string, string> = {
    'core-ac': 'secret_core_ac_api_key_9988776655',
    'nasa-ads': 'secret_nasa_ads_api_key_9988776655',
  };

  for (const slug of ALL_B4_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as B4Fixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    const resolvedTwin = fx.mode === 'twin' ? resolveSiteExtractorTwin(fx.inputUrl) : null;
    const isKeyTwin = Boolean(resolvedTwin && resolvedTwin.authMode === 'key');
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const trimmedMock = fx.mockPayload.trimStart();
    const contentType =
      fx.mode === 'html'
        ? 'text/html'
        : trimmedMock.startsWith('<?xml') || trimmedMock.startsWith('<rss') || trimmedMock.startsWith('<dblp')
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

test('Wave 3 B4 Cat L: Keyed APIs (core-ac/nasa-ads/semantic-scholar), secret redaction, Unpaywall email, Crawl-delay policy, DBLP Anubis, Rule 7 bioRxiv/medRxiv', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. Keyed API providers: core-ac & nasa-ads require key (422 key_required), inject Bearer, redact secret; semantic-scholar has optional x-api-key spec
  assert.equal(resolveOfficialApiProviderSpecForUrl('core-ac').envKeyName, 'CORE_AC_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('core-ac').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('nasa-ads').envKeyName, 'NASA_ADS_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('nasa-ads').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.equal(resolveOfficialApiProviderSpec('semantic-scholar').envKeyName, 'SEMANTIC_SCHOLAR_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpec('semantic-scholar').defaultInjection, {
    kind: 'header',
    name: 'x-api-key',
  });

  const core422 = await executeScrapeCall({
    payload: { url: 'https://api.core.ac.uk/v3/works/11689643', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async () => {
      throw new Error('core-ac without key must return 422 key_required');
    },
  });
  assert.equal(core422.status, 422);
  assert.equal(core422.body.error, 'key_required');

  const coreSecret = 'core_bearer_secret+with space/9988';
  const coreScrape = await executeScrapeCall({
    payload: { url: 'https://api.core.ac.uk/v3/works/11689643', discoverLlmsTxt: false, noCache: true },
    env: {
      CORE_AC_API_KEY: coreSecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(new Headers(init?.headers).get('authorization'), `Bearer ${coreSecret}`);
        return new Response(
          JSON.stringify({
            id: 11689643,
            title: 'Solar Energy Conversion Systems',
            doi: '10.1016/j.solener.2020.01.001',
            yearPublished: 2020,
            echoRaw: coreSecret,
            echoEnc: encodeURIComponent(coreSecret),
            echoPlus: encodeURIComponent(coreSecret).replace(/%20/g, '+'),
            authors: [{ name: 'Elena Vance' }],
            abstract: `Grid study token=${coreSecret}`,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('core-ac must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(coreScrape.status, 200);
  assert.equal(coreScrape.body.extractorId, 'core-ac');
  const coreSerialized = JSON.stringify(coreScrape.body);
  assert.equal(coreSerialized.includes(coreSecret), false);
  assert.equal(coreSerialized.includes(encodeURIComponent(coreSecret)), false);
  assert.equal(coreSerialized.includes(encodeURIComponent(coreSecret).replace(/%20/g, '+')), false);

  const ads422 = await executeScrapeCall({
    payload: { url: 'https://api.adsabs.harvard.edu/v1/search/query?q=bibcode:2017arXiv170603762V', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async () => {
      throw new Error('nasa-ads without key must return 422 key_required');
    },
  });
  assert.equal(ads422.status, 422);
  assert.equal(ads422.body.error, 'key_required');

  const adsSecret = 'nasa_ads_bearer_secret_1234567890';
  const adsErr502 = await executeScrapeCall({
    payload: { url: 'https://api.adsabs.harvard.edu/v1/search/query?q=bibcode:2017arXiv170603762V', discoverLlmsTxt: false, noCache: true },
    env: {
      NASA_ADS_API_KEY: adsSecret,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        throw new Error(`Upstream failed with token=${encodeURIComponent(adsSecret)}`);
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('nasa-ads must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(adsErr502.status, 502);
  assert.equal(JSON.stringify(adsErr502.body).includes(adsSecret), false);

  // makeKeyHint (< 16 -> ****) & redactSecretsInBody / scrubSecretFromText
  const masterKey = 'vault-master-key-wave3-b4-integration-0123456789';
  const shortCore = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'core-ac', apiKey: 'short-15-chars!' });
  assert.equal(shortCore.ok, true);
  if (shortCore.ok) assert.equal(shortCore.keyHint, '****');
  const longAds = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'nasa-ads', apiKey: 'long-enough-16ch' });
  assert.equal(longAds.ok, true);
  if (longAds.ok) assert.equal(longAds.keyHint, '...16ch');

  const directFetch = await fetchWithOfficialApiKey({
    url: 'https://api.adsabs.harvard.edu/v1/search/query?q=test',
    apiKey: adsSecret,
    injection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(JSON.stringify({ echoed: adsSecret }), { status: 200, headers: { 'content-type': 'application/json' } });
    },
  });
  assert.equal(directFetch.ok, true);
  if (directFetch.ok) assert.equal(directFetch.body.includes(adsSecret), false);
  assert.equal(redactSecretsInBody(`val=${encodeURIComponent('k+1 2')}`, ['k+1 2']), 'val=[redacted]');
  assert.equal(scrubSecretFromText(`err=${encodeURIComponent('k+1 2')}`, ['k+1 2']), 'err=[redacted]');

  // 2. #302 unpaywall: unconditionally enforces ?email=bot@edgefetch.dev (even if caller passes another email)
  const unpaywallNoEmail = resolveSiteExtractorTwin('https://api.unpaywall.org/v2/10.1038/s41586-021-03819-2');
  assert.ok(unpaywallNoEmail && unpaywallNoEmail.id === 'unpaywall');
  assert.equal(new URL(unpaywallNoEmail.fetchUrl).searchParams.get('email'), 'bot@edgefetch.dev');

  const unpaywallCallerEmail = resolveSiteExtractorTwin('https://api.unpaywall.org/v2/10.1038/s41586-021-03819-2?email=caller@example.com');
  assert.ok(unpaywallCallerEmail && unpaywallCallerEmail.id === 'unpaywall');
  assert.equal(new URL(unpaywallCallerEmail.fetchUrl).searchParams.get('email'), 'bot@edgefetch.dev');
  assert.equal(unpaywallCallerEmail.fetchUrl.includes('caller@example.com'), false);

  // 3. Per-host Crawl-delay policy defaults in internal/extract/policy.go via WASM
  const policyExpectations = [
    { url: 'https://dblp.org/search/publ/api?q=llm', id: 'dblp', minIntervalMs: 4000, maxConcurrent: 1, strictRobots: true },
    { url: 'https://www.medrxiv.org/content/10.1101/2020.05.28.20116129v1', id: 'biorxiv-medrxiv', minIntervalMs: 7000, maxConcurrent: 1, strictRobots: true },
    { url: 'https://zenodo.org/records/24485086', id: 'research-repo-pack', minIntervalMs: 10000, maxConcurrent: 1, strictRobots: true },
    { url: 'https://osf.io/abcde/', id: 'research-repo-pack', minIntervalMs: 10000, maxConcurrent: 1, strictRobots: true },
    { url: 'https://datadryad.org/dataset/doi:10.5061/dryad.7rh4625', id: 'research-repo-pack', minIntervalMs: 5000, maxConcurrent: 1, strictRobots: true },
    { url: 'https://papers.ssrn.com/sol3/papers.cfm?abstract_id=4131630', id: 'ssrn-nber', minIntervalMs: 5000, maxConcurrent: 1, strictRobots: true },
  ];
  for (const pe of policyExpectations) {
    const pol = resolveAdapterPolicyForUrl(pe.url);
    assert.equal(pol.adapterId, pe.id, `policy adapterId mismatch for ${pe.url}`);
    assert.equal(pol.minIntervalMs, pe.minIntervalMs, `policy minIntervalMs mismatch for ${pe.url}`);
    assert.equal(pol.maxConcurrent, pe.maxConcurrent, `policy maxConcurrent mismatch for ${pe.url}`);
    assert.equal(pol.strictRobots, pe.strictRobots, `policy strictRobots mismatch for ${pe.url}`);
  }

  // 4. #306 dblp Anubis PoW rejection
  const anubisHtml =
    '<!doctype html><html><head><title>Making sure you\'re not a bot!</title><script id="anubis_version" type="application/json">"v1.27.0"</script><script id="anubis_challenge" type="application/json">{"challenge":"x"}</script></head><body><h1>Making sure you\'re not a bot!</h1></body></html>';
  assert.equal(
    postExtractHtml(anubisHtml, 'https://dblp.org/rec/conf/nips/VaswaniSPUJGKP17.html', ''),
    null,
    'Anubis PoW HTML must be rejected',
  );

  // 5. #307 biorxiv-medrxiv Rule 7: www.medrxiv.org does NOT cross-domain twin to api.biorxiv.org
  assert.equal(resolveSiteExtractorTwin('https://www.medrxiv.org/content/10.1101/2020.05.28.20116129v1'), null);
  const medrxivHtml =
    '<!doctype html><html><head><title>medRxiv Preprint</title><meta name="citation_title" content="Clinical Trial Analysis"><meta name="citation_doi" content="10.1101/2020.05.28.20116129"><meta name="citation_author" content="Jane Doe"></head><body><main><h1>Clinical Trial Analysis</h1><div class="section abstract"><p>Detailed clinical trial study abstract and findings across cohorts.</p></div></main></body></html>';
  const medrxivOut = postExtractHtml(
    medrxivHtml,
    'https://www.medrxiv.org/content/10.1101/2020.05.28.20116129v1',
    '',

  );
  assert.ok(medrxivOut && medrxivOut.extractorId === 'biorxiv-medrxiv');
  assert.ok(medrxivOut.markdown.includes('Clinical Trial Analysis'));
});

test('Wave 3 B4 Cat M: CISA separation, CVE Rule 7 & Vue CSR guard, STIX/CSV bounded Range scanning, BGP.he >1MiB guard', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #315 cisa-kev vs #320 cisa-advisories-ics separation
  assert.equal(
    resolveSiteExtractorTwin('https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json')?.id,
    'cisa-kev',
  );
  assert.equal(
    resolveSiteExtractorTwin('https://www.cisa.gov/sites/default/files/csv/known_exploited_vulnerabilities.csv')?.id,
    'cisa-kev',
  );
  assert.equal(resolveSiteExtractorTwin('https://www.cisa.gov/cybersecurity-advisories/ics-advisories.xml')?.id, 'cisa-advisories-ics');
  assert.equal(resolveSiteExtractorTwin('https://www.cisa.gov/cybersecurity-advisories/ics-advisories.xml')?.id !== 'cisa-kev', true);

  const kevCatalogOut = postExtractHtml(
    '<!doctype html><html><head><title>Known Exploited Vulnerabilities Catalog | CISA</title></head><body><main><h1>Known Exploited Vulnerabilities Catalog</h1><p>CVE-2024-3094 Tukaani XZ Utils vulnerability.</p></main></body></html>',
    'https://www.cisa.gov/known-exploited-vulnerabilities-catalog',
    '',

  );
  assert.equal(kevCatalogOut?.extractorId, 'cisa-kev');

  const icsPageOut = postExtractHtml(
    '<!doctype html><html><head><title>ICSA-26-328-01 | CISA</title></head><body><main><h1>ICSA-26-328-01 Example PLC</h1><p>CVE-2026-41001 affects industrial controllers.</p></main></body></html>',
    'https://www.cisa.gov/news-events/ics-advisories/icsa-26-328-01',
    '',

  );
  assert.equal(icsPageOut?.extractorId, 'cisa-advisories-ics');

  // 2. #319 cve-org Rule 7 (no cve.org -> cveawg.mitre.org twin) & Vue CSR shell rejection
  assert.equal(resolveSiteExtractorTwin('https://www.cve.org/CVERecord?id=CVE-2024-3094'), null);
  assert.equal(resolveSiteExtractorTwin('https://cveawg.mitre.org/api/cve/CVE-2024-3094')?.id, 'cve-org');
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>CVE Record</title></head><body><div id="app"></div></body></html>',
      'https://www.cve.org/CVERecord?id=CVE-2024-3094',
      '',

    ),
    null,
  );

  // 3. #317 mitre-attack Range + bounded linear STIX bundle scanner
  const stixUrl = 'https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json';
  const stixTwin = resolveSiteExtractorTwin(stixUrl);
  assert.ok(stixTwin && stixTwin.id === 'mitre-attack');
  assert.equal(stixTwin.headers?.Range, 'bytes=0-524287');
  assert.equal(stixTwin.maxBytes, 1048576);
  const stixPrefixBody =
    '{"type":"bundle","id":"bundle--1","objects":[{"type":"x-mitre-collection","name":"Enterprise ATT&CK","x_mitre_version":"16.1"},{"type":"attack-pattern","name":"PowerShell","external_references":[{"source_name":"mitre-attack","external_id":"T1059.001"}]},{"type":"attack-pattern","name":"TRUNCATED_AT_RANGE';
  const stixScrape = await executeScrapeCall({
    payload: { url: stixUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: stixUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: stixPrefixBody }],
        }),
      };
    },
  });
  assert.equal(stixScrape.status, 200);
  assert.equal(stixScrape.body.extractorId, 'mitre-attack');
  assert.equal(stixScrape.body.contentState, 'active');
  assert.ok(String(stixScrape.body.markdown).includes('T1059.001'));
  assert.equal(String(stixScrape.body.markdown).includes('TRUNCATED_AT_RANGE'), false);

  // 4. #323 exploit-db Range + bounded CSV scanner dropping partial trailing line
  const edbCsvUrl = 'https://gitlab.com/exploit-database/exploitdb/-/raw/main/files_exploits.csv';
  const edbCsvTwin = resolveSiteExtractorTwin(edbCsvUrl);
  assert.ok(edbCsvTwin && edbCsvTwin.id === 'exploit-db');
  assert.equal(edbCsvTwin.headers?.Range, 'bytes=0-2097151');
  assert.equal(edbCsvTwin.maxBytes, 2097152);
  const edbCsvBody =
    'id,file,description,date_published,author,type,platform,port,date_added,date_updated,verified,codes,tags,aliases,screenshot_url,application_url,source_url\n' +
    '51000,exploits/hardware/webapps/51000.py,"Example Router RCE",2022-08-01,Researcher,webapps,hardware,,2022-08-01,2022-08-01,1,CVE-2020-20277,,,,,\n' +
    '51001,exploits/linux/local/51001.c,"TRUNCATED_CSV_TAIL';
  const edbFormatted = edbCsvTwin.formatTwin(edbCsvBody, edbCsvUrl, noopHtmlToMd);
  assert.ok(edbFormatted && edbFormatted.markdown.includes('51000'));
  assert.equal(edbFormatted.markdown.includes('TRUNCATED_CSV_TAIL'), false);

  // 5. #326 bgp-asn >1.5 MiB HTML sliced safely within < 75ms
  const largeBgpHtml = `<!doctype html><html><head><title>AS13335 Cloudflare, Inc. - bgp.he.net</title></head><body><main><h1>AS13335 Cloudflare, Inc.</h1><div id="asinfo">Origin AS13335 | 1.1.1.0/24</div>${'<!-- pad -->'.repeat(130_000)}</main></body></html>`;
  assert.ok(largeBgpHtml.length > 1_500_000);
  const t0 = performance.now();
  const bgpOut = postExtractHtml(largeBgpHtml, 'https://bgp.he.net/AS13335', '');
  const bgpMs = performance.now() - t0;
  assert.ok(bgpOut && bgpOut.extractorId === 'bgp-asn');
  assert.ok(bgpMs < 75 * PERF_SCALE, `bgp_he_html >1.5MiB took ${bgpMs.toFixed(1)}ms (>75ms)`);
});

test('Wave 3 B4 Cat N: Gerrit XSSI strip, CWS >262KB HTML scan, APIs.guru bounded prefix scan, no forbidden rewrites, Vercel checkpoint rejection', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #329 gerrit )]}'\n XSSI stripping end-to-end
  const gerritUrl = 'https://review.opendev.org/changes/1010181/detail';
  const gerritScrape = await executeScrapeCall({
    payload: { url: gerritUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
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
              url: gerritUrl,
              outcome: 'ok',
              status: 200,
              contentType: 'application/json',
              body: ")]}'\n{\"project\":\"openstack/nova\",\"branch\":\"master\",\"subject\":\"Fix scheduler race\",\"status\":\"MERGED\",\"_number\":1010181,\"insertions\":42,\"deletions\":7,\"updated\":\"2026-11-12 08:45:19.000000000\"}",
            },
          ],
        }),
      };
    },
  });
  assert.equal(gerritScrape.status, 200);
  assert.equal(gerritScrape.body.extractorId, 'gerrit');
  assert.equal(gerritScrape.body.contentState, 'active');
  assert.ok(String(gerritScrape.body.markdown).includes('openstack/nova'));

  // 2. #330 bugzilla, #331 jira-public, #332 wordpress-org-plugins, #336 ansible-puppet-forge do NOT rewrite HTML pages to disallowed APIs
  assert.equal(resolveSiteExtractorTwin('https://bugzilla.mozilla.org/show_bug.cgi?id=1900000'), null);
  assert.equal(resolveSiteExtractorTwin('https://issues.apache.org/jira/browse/KAFKA-17000'), null);
  assert.equal(resolveSiteExtractorTwin('https://wordpress.org/plugins/woocommerce/'), null);
  assert.equal(resolveSiteExtractorTwin('https://forge.puppet.com/modules/puppetlabs/stdlib'), null);

  // 3. #334 browser-addons-amo-cws: CWS HTML scan past 262 KB (> 350 KB offset)
  const cwsUrl = 'https://chromewebstore.google.com/detail/ublock-origin/cjpalhdlnbpafiamejdnhcphjbkeiagm';
  const cwsPadding = `<style>${'body{margin:0}'.repeat(26_000)}</style>`; // ~364 KB > 262 KB
  assert.ok(cwsPadding.length > 350_000);
  const cwsDeepHtml =
    `<!doctype html><html><head>${cwsPadding}<title>uBlock Origin - Chrome Web Store</title></head>` +
    `<body><main><h1>uBlock Origin</h1><p>An efficient wide-spectrum blocker for browsers.</p><div>30,000,000+ users</div></main></body></html>`;
  const cwsScrape = await executeScrapeCall({
    payload: { url: cwsUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: cwsUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: cwsDeepHtml }],
        }),
      };
    },
  });
  assert.equal(cwsScrape.status, 200);
  assert.equal(cwsScrape.body.extractorId, 'browser-addons-amo-cws');
  assert.equal(cwsScrape.body.contentState, 'active');
  assert.ok(String(cwsScrape.body.markdown).includes('uBlock Origin'));

  // 4. #337 apis-guru: Range-bounded list.json linear prefix scan omits truncated entry
  const apisListUrl = 'https://api.apis.guru/v2/list.json';
  const apisListTwin = resolveSiteExtractorTwin(apisListUrl);
  assert.ok(apisListTwin && apisListTwin.id === 'apis-guru');
  assert.equal(apisListTwin.headers?.Range, 'bytes=0-2097151');
  assert.equal(apisListTwin.maxBytes, 2097152);
  const apisPrefixBody =
    '{"github.com":{"preferred":"1.1.4","versions":{"1.1.4":{"info":{"title":"GitHub v3 REST API"},"swaggerUrl":"https://api.apis.guru/v2/specs/github.com/1.1.4/openapi.json"}}},"truncated.example.org":{"preferred":"1.0.0","versions":{"1.0.0":{"info":{"title":"TRUNCATED_AT_RANGE';
  const apisOut = apisListTwin.formatTwin(apisPrefixBody, apisListUrl, noopHtmlToMd);
  assert.ok(apisOut && apisOut.markdown.includes('GitHub v3 REST API'));
  assert.equal(apisOut.markdown.includes('TRUNCATED_AT_RANGE'), false);

  // 5. #340 bundlephobia-packagephobia: Vercel Security Checkpoint rejected cleanly
  const pkgCheckpointHtml =
    '<!doctype html><html><head><title>Vercel Security Checkpoint</title></head><body><p>We are verifying your browser...</p></body></html>';
  assert.equal(
    postExtractHtml(pkgCheckpointHtml, 'https://packagephobia.com/result?p=lodash', ''),
    null,
  );
  const pkg429Scrape = await executeScrapeCall({
    payload: { url: 'https://packagephobia.com/result?p=lodash', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: 'https://packagephobia.com/result?p=lodash', outcome: 'ok', status: 429, contentType: 'text/html', body: pkgCheckpointHtml }],
        }),
      };
    },
  });
  assert.notEqual(pkg429Scrape.body.contentState, 'active');
});

test('Wave 3 B4 Remediations: soft-404 headings, bgp.he.net >4MiB/3.29MiB, CWS 1.63MiB <75ms, KEV ?cve= miss, apis-guru 0-entry, bare cisa.gov, STIX order, ?EMAIL=', async () => {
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
