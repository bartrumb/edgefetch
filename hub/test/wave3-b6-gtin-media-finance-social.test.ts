import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterFixturePath, resolveManifestPath } from './helpers/adapter-layout';
import { gzipSync } from 'node:zlib';
import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';
import {
  fetchWithOfficialApiKey,
  redactSecretsInBody,
  resolveOfficialApiExtraHeadersAsync,
  resolveOfficialApiExtraSecrets,
  resolveOfficialApiProviderSpec,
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
import { RequestTracer } from '../src/otel';

import {
  decodeBoundedGzipTsvFromBase64,
  executeScrapeCall,
  fetchNostrRelayNip01Events,
  isTrustedTwinRedirectUrl,
  isTwinRedirectedToErrorPage,
} from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { callCoreWasm, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { assertFastAsync, assertFastUnscaledSync } from './perf-budget';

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

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

const EXPECTED_CATEGORY_BY_ID: Record<(typeof ALL_B6_IDS)[number], string> = {
  'gs1-us-datahub': 'commerce-social',
  'open-icecat': 'commerce-social',
  'upcitemdb-barcodelookup': 'commerce-social',
  'open-product-wikidata-gtin': 'commerce-social',
  'energy-star': 'public-records',
  'fcc-test-report': 'public-records',
  'prop65-warnings': 'public-records',
  tmdb: 'commerce-social',
  'imdb-datasets': 'commerce-social',
  tvmaze: 'commerce-social',
  'musicbrainz-coverart': 'commerce-social',
  discogs: 'commerce-social',
  'podcast-index': 'commerce-social',
  'spotify-web-api': 'commerce-social',
  'setlist-lastfm': 'commerce-social',
  'steam-store': 'commerce-social',
  igdb: 'commerce-social',
  bandcamp: 'commerce-social',
  'genius-lyrics': 'commerce-social',
  'fed-h15-datadownload': 'finance',
  'nasdaq-data-link': 'finance',
  'market-quotes-pack': 'finance',
  'sec-xbrl-frames': 'finance',
  'msrb-emma': 'finance',
  'ffiec-cdr': 'finance',
  'youtube-data-api': 'commerce-social',
  'threads-api': 'commerce-social',
  tumblr: 'commerce-social',
  'farcaster-hub': 'commerce-social',
  'nostr-relays': 'commerce-social',
  'product-hunt': 'commerce-social',
  'substack-notes-beehiiv': 'commerce-social',
  'patreon-public': 'commerce-social',
};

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

function makeKeyFetchEnv(statusCode: number, bodyStr: string, ct: string) {
  return {
    SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
      const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
      if (u.pathname === '/robots.txt') {
        return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
      }
      return new Response(bodyStr, { status: statusCode, headers: { 'content-type': ct } });
    }) as typeof fetch,
  };
}

function reqUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

class MockNostrWebSocket {
  static instances: MockNostrWebSocket[] = [];
  readonly url: string;
  readonly sentMessages: string[] = [];
  closedWith?: { code?: number; reason?: string };
  readyState = 0;
  private listeners = new Map<string, Array<(ev: unknown) => void>>();

  constructor(url: string) {
    this.url = url;
    MockNostrWebSocket.instances.push(this);
  }

  addEventListener(type: string, fn: (ev: unknown) => void): void {
    const arr = this.listeners.get(type) ?? [];
    arr.push(fn);
    this.listeners.set(type, arr);
  }

  emit(type: string, ev: unknown): void {
    for (const fn of this.listeners.get(type) ?? []) {
      fn(ev);
    }
  }

  send(data: string): void {
    this.sentMessages.push(data);
  }

  close(code?: number, reason?: string): void {
    this.closedWith = { code, reason };
    this.readyState = 3;
    this.emit('close', {});
  }
}

test('Wave 3 B6 Integration: All 33 adapter IDs registered, telemetry aligned, zero Rule 7 additions & Rule 9 clean', () => {
  assert.equal(ALL_B6_IDS.length, 33, 'Batch B6 must cover all 33 adapters (#368-#400)');
  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

  for (const id of ALL_B6_IDS) {
    const adapter = registered.get(id);
    assert.ok(adapter, `Missing getDeclarativeSiteAdapters() entry: ${id}`);
    assert.notEqual(adapter.authMode, 'detect-only', `${id} must never be detect-only`);
    assert.equal(adapter.category, EXPECTED_CATEGORY_BY_ID[id], `${id} category mismatch`);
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

  // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS (TS or Go)
  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  const crossBlock = compileSrc.slice(
    compileSrc.indexOf('APPROVED_CROSS_DOMAIN_TWIN_HOSTS'),
    compileSrc.indexOf('APPROVED_WILDCARD_DOMAIN_PATTERNS'),
  );
  for (const id of ALL_B6_IDS) {
    assert.equal(crossBlock.includes(`'${id}'`), false, `Rule 7 violation: ${id} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }
  for (const forbiddenHost of ['coverartarchive.org', 'api.barcodelookup.com', 'api.igdb.com']) {
    assert.equal(crossBlock.includes(forbiddenHost), false, `Rule 7 violation: ${forbiddenHost} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }

  const declGoSrc = readFileSync(resolve('..', 'internal', 'extract', 'declarative.go'), 'utf8');
  const goCrossMatch = /var approvedCrossDomainTwinHostsGo = map\[string\]map\[string\]bool\{([\s\S]*?)\n\}/.exec(declGoSrc);
  assert.ok(goCrossMatch);
  for (const id of ALL_B6_IDS) {
    assert.equal(goCrossMatch[1]!.includes(`"${id}"`), false, `Rule 7 Go violation: ${id} in approvedCrossDomainTwinHostsGo`);
  }

  // Rule 9: Zero private / internal names across all 33 B6 manifests, fixtures, and Go sources/tests
  const privateBrandRe = new RegExp(Buffer.from('c2hlcGhlcmR8c2hvcGRhd2d8anVpY2VkLj93aGVlbHM=', 'base64').toString('utf8'), 'i');
  for (const id of ALL_B6_IDS) {
    const yamlText = readFileSync(resolveManifestPath(id), 'utf8');
    assert.equal(privateBrandRe.test(yamlText), false, `Rule 9 violation in ${id}.yaml`);
    const fxText = readFileSync(resolveAdapterFixturePath(id), 'utf8');
    assert.equal(privateBrandRe.test(fxText), false, `Rule 9 violation in ${id}.json`);
  }
  for (const goRel of [
    'wave3_gtin_identity.go',
    'wave3_gtin_identity_test.go',
    'wave3_media_lyrics.go',
    'wave3_media_lyrics_test.go',
    'wave3_finance.go',
    'wave3_finance_test.go',
    'wave3_social_creator.go',
    'wave3_social_creator_test.go',
  ]) {
    const goText = readFileSync(resolve('..', 'internal', 'extract', goRel), 'utf8');
    assert.equal(privateBrandRe.test(goText), false, `Rule 9 violation in ${goRel}`);
  }
});

test('Wave 3 B6 Fixtures: All 33 golden + >=4 negative cases pass via formatTwin/HTML, executeScrapeCall, executeExtractCall & RequestTracer', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const b6ApiKeys = {
    'gs1-us-datahub': 'gs1-us-test-key-0123456789abcdef',
    'upcitemdb-barcodelookup': 'upc-barcodelookup-key-0123456789abcdef',
    tmdb: 'tmdb-test-api-key-0123456789abcdef',
    'podcast-index': 'podcast-index-key-0123456789abcdef',
    PODCASTINDEX_API_SECRET: 'podcast-index-secret-0123456789abcdef',
    'spotify-web-api': 'spotify-access-token-0123456789abcdef',
    'setlist-lastfm': 'setlist-lastfm-key-0123456789abcdef',
    igdb: 'igdb-twitch-token-0123456789abcdef',
    TWITCH_CLIENT_ID: 'twitch-client-id-0123456789abcdef',
    'nasdaq-data-link': 'nasdaq-data-link-key-0123456789abcdef',
    'market-quotes-pack': 'market-quotes-key-0123456789abcdef',
    'ffiec-cdr': 'ffiec-cdr-token-0123456789abcdef',
    'youtube-data-api': 'youtube-data-api-key-0123456789abcdef',
    'threads-api': 'threads-access-token-0123456789abcdef',
    tumblr: 'tumblr-api-key-0123456789abcdef',
    'farcaster-hub': 'neynar-api-key-0123456789abcdef',
    'product-hunt': 'producthunt-token-0123456789abcdef',
    'substack-notes-beehiiv': 'beehiiv-api-key-0123456789abcdef',
  };

  for (const slug of ALL_B6_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as B6Fixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    const resolvedTwin = fx.mode === 'twin' ? resolveSiteExtractorTwin(fx.inputUrl) : null;
    const isKeyTwin = Boolean(resolvedTwin && resolvedTwin.authMode === 'key');
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const trimmedMock = fx.mockPayload.trimStart();
    const contentType =
      fx.mode === 'html'
        ? 'text/html'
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
          ...(isKeyTwin ? { apiKeys: b6ApiKeys } : {}),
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
          ...(isKeyTwin ? { apiKeys: b6ApiKeys } : {}),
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
        if (fx.mode === 'twin' && ncTwin && ncTwin.id === slug) {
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
          ...(useKeyFetch ? { apiKeys: b6ApiKeys } : {}),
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
          ...(useKeyFetch ? { apiKeys: b6ApiKeys } : {}),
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

test('Wave 3 B6 Cat Q: Strict 8/12/13/14-digit GTIN validation (#368-#371), fcc-id exhibit mode & Incapsula/SPA rejections', () => {
  resetIsolateBudgetForTests();

  // Valid 8, 12, 13, 14-digit GTINs resolve on #369 & #370
  for (const goodUrl of [
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=12345670',
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=012000161155',
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=8710103792772',
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=00871010379277',
    'https://api.upcitemdb.com/prod/trial/lookup?upc=012000161155',
    'https://api.barcodelookup.com/v3/products?barcode=0012000161155',
  ]) {
    assert.ok(resolveSiteExtractorTwin(goodUrl), `Expected valid GTIN route to match: ${goodUrl}`);
  }

  // Invalid 9/10/11-digit codes, ASINs, SKUs, hex strings MUST be rejected by route matchers
  for (const badUrl of [
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=B08N5WRWNW',
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=1234567890',
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=12345678901',
    'https://api.upcitemdb.com/prod/trial/lookup?upc=SKU-12345',
    'https://api.upcitemdb.com/prod/trial/lookup?upc=123456789',
    'https://api.barcodelookup.com/v3/products?barcode=deadbeef1234',
  ]) {
    assert.equal(resolveSiteExtractorTwin(badUrl), null, `Expected invalid GTIN route to be rejected: ${badUrl}`);
  }

  // OpenGTINdb invalid EAN (10-digit) rejected at route match time; invalid GTIN codes in payload omitted from records[]
  assert.equal(resolveSiteExtractorTwin('https://opengtindb.org/?ean=1234567890&cmd=query&queryid=400000000'), null);
  const openGtinTwin = resolveSiteExtractorTwin('https://opengtindb.org/?ean=4006381333931&cmd=query&queryid=400000000');
  assert.ok(openGtinTwin && openGtinTwin.id === 'open-product-wikidata-gtin');
  const icecatTwin = resolveSiteExtractorTwin('https://live.icecat.biz/api?shopname=openicecat-live&lang=en&icecat_id=32928991');
  assert.ok(icecatTwin && icecatTwin.id === 'open-icecat');
  const icecatBadGtinOut = icecatTwin.formatTwin(
    JSON.stringify({
      msg: 'OK',
      data: {
        GeneralInfo: {
          IcecatId: 32928991,
          Title: 'Widget',
          Brand: 'Acme',
          GTIN: ['1234567890', 'B08N5WRWNW'],
        },
      },
    }),
    'https://live.icecat.biz/api?shopname=openicecat-live&lang=en&icecat_id=32928991',
    noopHtmlToMd,
  );
  assert.ok(icecatBadGtinOut);
  assert.equal(icecatBadGtinOut.records?.[0]?.gtin, undefined, 'Invalid 10-digit/ASIN codes must NOT appear as GTIN');

  // Upgraded fcc-id exhibit link extraction on fccid.io/<grantee>
  const fccIdHtml = `<!doctype html><html><head><title>FCC ID BCG-E3542A by Apple Inc.</title></head><body><main>
    <h1>FCC ID BCG-E3542A</h1>
    <p>Grantee: Apple Inc. Equipment Class: DTS Digital Transmission System.</p>
    <a href="/BCG-E3542A/Test-Report/Test-Report-pdf-4905084">Test Report PDF</a>
    <a href="/BCG-E3542A/RF-Exposure-Info/RF-Exposure-pdf-4905085">RF Exposure Info</a>
  </main></body></html>`;
  const fccIdOut = postExtractHtml(fccIdHtml, 'https://fccid.io/BCG-E3542A', '');
  assert.equal(fccIdOut?.extractorId, 'fcc-id');
  assert.ok(fccIdOut?.markdown.includes('Test Report'));
});

test('Wave 3 B6 Cat R: #376 IMDb bounded gzip + nonCommercialLicense, #378 MusicBrainz UA/rate & PoW, #386 multi-site lyrics', async () => {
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

test('Wave 3 B6 Cat T: #397 Nostr NIP-11 + bounded read-only WS NIP-01 REQ + SSRF guards + njump.me', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();
  MockNostrWebSocket.instances = [];

  assert.equal(callCoreWasm<{ enabled: boolean }>('nostr_prepare_nip01', { url: 'https://nos.lol/' }).enabled, false);
  assert.equal(callCoreWasm<{ enabled: boolean }>('nostr_prepare_nip01', { url: 'https://nos.lol/?nip01=1&kinds=1&limit=5' }).enabled, true);
  assert.equal(callCoreWasm<{ enabled: boolean }>('nostr_prepare_nip01', { url: 'https://nos.lol/?kinds=1,30023' }).enabled, true);

  // SSRF / port / credential / private-IP guards fail closed BEFORE opening WS
  let factoryCalled = false;
  for (const badUrl of [
    'http://nos.lol/?nip01=1',
    'https://nos.lol:8443/?nip01=1',
    'https://user:pass@nos.lol/?nip01=1',
    'https://127.0.0.1/?nip01=1',
    'https://169.254.169.254/?nip01=1',
    'https://hub.example.com/?nip01=1',
  ]) {
    const res = await fetchNostrRelayNip01Events({
      url: badUrl,
      selfHost: 'hub.example.com',
      webSocketFactory: () => {
        factoryCalled = true;
        return new MockNostrWebSocket('wss://bad/') as unknown as WebSocket;
      },
    });
    assert.equal(res.ok, false, `Expected Nostr WS SSRF rejection for ${badUrl}`);
  }
  assert.equal(factoryCalled, false, 'WebSocket factory must NEVER be called for unsafe Nostr URLs');

  // robots_disallowed on NIP-11 precheck also blocks WS
  const robotsBlocked = await executeScrapeCall({
    payload: { url: 'https://nos.lol/?nip01=1&kinds=1', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, outcome: 'robots_disallowed', status: 422, problem: 'Disallowed by robots.txt' }],
        }),
      };
    },
    webSocketFactory: () => {
      factoryCalled = true;
      return new MockNostrWebSocket('wss://nos.lol/') as unknown as WebSocket;
    },
  });
  assert.equal(factoryCalled, false, 'WebSocket must NOT open when robots.txt disallows NIP-11 origin');
  assert.notEqual(robotsBlocked.body.contentState, 'active');

  // Mocked bounded read-only WS NIP-01 REQ -> sends ONLY REQ & CLOSE (ZERO EVENT/AUTH/COUNT), collects events & stops on EOSE
  const nip11Json = JSON.stringify({
    name: 'nos.lol',
    description: 'Public Nostr relay',
    supported_nips: [1, 11],
    software: 'https://github.com/hoytech/strfry',
    version: '1.0.0',
  });
  const wsScrape = await executeScrapeCall({
    payload: {
      url: 'https://nos.lol/?nip01=1&kinds=1&limit=99',
      formats: ['markdown', 'records'],
      discoverLlmsTxt: false,
      noCache: true,
    },
    env: {},
    executeHubFetch: makeOverflowMock(200, nip11Json, 'application/nostr+json', 'https://nos.lol/'),
    webSocketFactory: (wssUrl: string) => {
      assert.equal(wssUrl, 'wss://nos.lol/');
      const sock = new MockNostrWebSocket(wssUrl);
      queueMicrotask(() => {
        sock.readyState = 1;
        sock.emit('open', {});
        const reqFrame = JSON.parse(sock.sentMessages[0]!) as [string, string, { kinds: number[]; limit: number }];
        assert.equal(reqFrame[0], 'REQ');
        assert.deepEqual(reqFrame[2].kinds, [1]);
        assert.equal(reqFrame[2].limit, 20, 'limit=99 must clamp to <= 20');
        const subId = reqFrame[1];
        sock.emit('message', {
          data: JSON.stringify([
            'EVENT',
            subId,
            {
              id: 'a'.repeat(64),
              pubkey: 'b'.repeat(64),
              created_at: 1732838400,
              kind: 1,
              tags: [['t', 'nostr']],
              content: 'Live WS note <script>alert(1)</script> clean text.',
              sig: 'c'.repeat(128),
            },
          ]),
        });
        sock.emit('message', { data: JSON.stringify(['EOSE', subId]) });
      });
      return sock as unknown as WebSocket;
    },
  });
  assert.equal(wsScrape.status, 200);
  assert.equal(wsScrape.body.extractorId, 'nostr-relays');
  assert.equal(wsScrape.body.contentState, 'active');
  assert.ok(String(wsScrape.body.markdown).includes('Live WS note'));
  assert.equal(String(wsScrape.body.markdown).includes('<script>'), false);

  const usedSock = MockNostrWebSocket.instances[0]!;
  assert.ok(usedSock);
  const frameVerbs = usedSock.sentMessages.map((m) => (JSON.parse(m) as [string])[0]);
  assert.deepEqual(frameVerbs, ['REQ', 'CLOSE'], 'Nostr WS must send ONLY REQ and CLOSE (zero EVENT/AUTH/COUNT writes)');
  assert.equal(usedSock.closedWith?.code, 1000);

  // njump.me SSR HTML fallback
  const njumpHtml = `<!doctype html><html><head><title>Nostr Note | njump</title><meta property="og:title" content="Nostr Note"><meta property="og:description" content="Decentralized social note"></head><body><main><article itemprop="articleBody"><p>Hello from njump.me gateway!</p></article></main></body></html>`;
  const njumpOut = postExtractHtml(
    njumpHtml,
    'https://njump.me/nevent1qqsyt343xphyh8txwnqyh7jgynl345f35uh5mqnmuedm7uaszclkh7svenvty',
    '',

  );
  assert.equal(njumpOut?.extractorId, 'nostr-relays');
  assert.ok(njumpOut?.markdown.includes('Hello from njump.me gateway!'));
});

test('Wave 3 B6 Keyed APIs: provider dispatch, PodcastIndex SHA-1, IGDB Client-ID, secret redaction & makeKeyHint', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. Multi-host dispatch checks
  assert.equal(resolveOfficialApiProviderSpecForUrl('upcitemdb-barcodelookup', 'https://api.upcitemdb.com/prod/v1/lookup?upc=012000161155').envKeyName, 'UPCITEMDB_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('upcitemdb-barcodelookup', 'https://api.barcodelookup.com/v3/products?barcode=012000161155').defaultInjection, {
    kind: 'query',
    name: 'key',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('setlist-lastfm', 'https://api.setlist.fm/rest/1.0/setlist/3ba45068').envKeyName, 'SETLISTFM_API_KEY');
  assert.equal(resolveOfficialApiProviderSpecForUrl('setlist-lastfm', 'https://ws.audioscrobbler.com/2.0/?method=artist.getinfo').envKeyName, 'LASTFM_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://www.alphavantage.co/query?function=GLOBAL_QUOTE').defaultInjection, {
    kind: 'query',
    name: 'apikey',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.polygon.io/v2/aggs/ticker/AAPL/prev').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.massive.com/v2/aggs/ticker/AAPL/prev').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.tiingo.com/tiingo/daily/aapl/prices').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Token ',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('substack-notes-beehiiv', 'https://api.beehiiv.com/v2/publications/pub_1/posts').envKeyName, 'BEEHIIV_API_KEY');
  assert.equal(resolveOfficialApiProviderSpec('open-icecat').envKeyName, 'ICECAT_API_TOKEN');
  assert.equal(resolveOfficialApiProviderSpec('discogs').defaultInjection?.prefix, 'Discogs token=');

  // 2. Podcast Index async SHA-1 header calculation & secret scrubbing
  const piKey = 'pi-key-secret-0123456789';
  const piSecret = 'pi-api-secret-xyz+987 654';
  const fixedNowMs = 1_732_860_000_000;
  const expectedSha1 = createHash('sha1')
    .update(`${piKey}${piSecret}1732860000`)
    .digest('hex');
  const piHeaders = await resolveOfficialApiExtraHeadersAsync({
    provider: 'podcast-index',
    apiKey: piKey,
    targetUrl: 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666',
    env: { PODCASTINDEX_API_SECRET: piSecret },
    nowMs: fixedNowMs,
  });
  assert.equal(piHeaders?.['X-Auth-Key'], piKey);
  assert.equal(piHeaders?.['X-Auth-Date'], '1732860000');
  assert.equal(piHeaders?.Authorization, expectedSha1);

  // 3. IGDB Client-ID sync header + secret scrubbing
  const igdbSecret = 'igdb-bearer-secret-1234567890';
  const igdbClientId = 'igdb-client-id-secret-abcdef';
  const igdbHeaders = resolveOfficialApiExtraHeaders({
    provider: 'igdb',
    targetUrl: 'https://api.igdb.com/v4/games',
    env: { TWITCH_CLIENT_ID: igdbClientId },
  });
  assert.equal(igdbHeaders?.['Client-ID'], igdbClientId);
  const igdbExtraSecrets = resolveOfficialApiExtraSecrets({
    provider: 'igdb',
    env: { TWITCH_CLIENT_ID: igdbClientId },
    extraHeaders: igdbHeaders,
  });
  assert.ok(igdbExtraSecrets.includes(igdbClientId));

  let capturedAuth = '';
  let capturedClientId = '';
  const igdbScrape = await executeScrapeCall({
    payload: { url: 'https://www.igdb.com/games/portal-2', formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {
      TWITCH_API_TOKEN: igdbSecret,
      TWITCH_CLIENT_ID: igdbClientId,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const h = new Headers(init?.headers);
        capturedAuth = h.get('authorization') ?? '';
        capturedClientId = h.get('client-id') ?? '';
        return new Response(
          JSON.stringify([
            {
              id: 72,
              name: 'Portal 2',
              slug: 'portal-2',
              summary: `Echo bearer=${igdbSecret} client=${igdbClientId} enc=${encodeURIComponent(igdbClientId)}`,
              rating: 91.8,
            },
          ]),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('igdb keyed twin must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(igdbScrape.status, 200);
  assert.equal(capturedAuth, `Bearer ${igdbSecret}`);
  assert.equal(capturedClientId, igdbClientId);
  const serializedIgdb = JSON.stringify(igdbScrape.body);
  assert.equal(serializedIgdb.includes(igdbSecret), false);
  assert.equal(serializedIgdb.includes(igdbClientId), false);

  // 4. Unconfigured direct keyed endpoint -> 422 key_required
  const tmdb422 = await executeScrapeCall({
    payload: { url: 'https://api.themoviedb.org/3/movie/550', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async () => {
      throw new Error('tmdb without key must return 422 key_required');
    },
  });
  assert.equal(tmdb422.status, 422);
  assert.equal(tmdb422.body.error, 'key_required');

  // 4b. Podcast Index key without PODCASTINDEX_API_SECRET -> 422 key_required on API URL (0 fetches), HTML fallback on podcastindex.org
  let piMissingSecretApiFetches = 0;
  const piMissingSecret422 = await executeScrapeCall({
    payload: { url: 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666', discoverLlmsTxt: false, noCache: true },
    env: {
      PODCASTINDEX_API_KEY: piKey,
      SAFE_PUBLIC_FETCH: (async () => {
        piMissingSecretApiFetches++;
        throw new Error('podcast-index without PODCASTINDEX_API_SECRET must fail fast before upstream fetch');
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      piMissingSecretApiFetches++;
      throw new Error('podcast-index without PODCASTINDEX_API_SECRET must not call executeHubFetch');
    },
  });
  assert.equal(piMissingSecret422.status, 422);
  assert.equal(piMissingSecret422.body.error, 'key_required');
  assert.equal(piMissingSecret422.body.envKeyName, 'PODCASTINDEX_API_SECRET');
  assert.equal(piMissingSecretApiFetches, 0);

  let piFallbackFetchedApi = false;
  const piFallbackHtmlBody =
    '<!doctype html><html><head><title>Podcasting 2.0 | Podcast Index</title></head><body><main><h1>Podcasting 2.0</h1><p>Keeping podcasting open and independent with Adam Curry and Dave Jones.</p></main></body></html>';
  const piFallbackHtmlRes = await executeScrapeCall({
    payload: { url: 'https://podcastindex.org/podcast/920666', formats: ['markdown'], discoverLlmsTxt: false, noCache: true },
    env: {
      PODCASTINDEX_API_KEY: piKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.hostname === 'api.podcastindex.org') {
          piFallbackFetchedApi = true;
        }
        if (u.pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        return new Response(piFallbackHtmlBody, { status: 200, headers: { 'content-type': 'text/html' } });
      }) as typeof fetch,
    } as never,
    executeHubFetch: makeOverflowMock(200, piFallbackHtmlBody, 'text/html'),
  });
  assert.equal(piFallbackFetchedApi, false);
  assert.equal(piFallbackHtmlRes.status, 200);

  // 5. makeKeyHint (< 16 -> ****) & redactSecretsInBody (raw, URL-encoded, + form-encoded)
  const masterKey = 'vault-master-key-wave3-b6-integration-0123456789';
  const shortKey = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'tmdb', apiKey: 'short-15-chars!' });
  assert.equal(shortKey.ok, true);
  if (shortKey.ok) assert.equal(shortKey.keyHint, '****');
  const longKey = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'youtube-data-api', apiKey: 'long-enough-16ch' });
  assert.equal(longKey.ok, true);
  if (longKey.ok) assert.equal(longKey.keyHint, '...16ch');

  const plusSecret = 'sec+ret with=b6&99';
  const fetchCheck = await fetchWithOfficialApiKey({
    url: 'https://api.themoviedb.org/3/movie/550',
    apiKey: plusSecret,
    injection: { kind: 'query', name: 'api_key' },
    extraSecrets: [piSecret],
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(
        JSON.stringify({
          raw: plusSecret,
          enc: encodeURIComponent(plusSecret),
          plus: encodeURIComponent(plusSecret).replace(/%20/g, '+'),
          aux: encodeURIComponent(piSecret),
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    },
  });
  assert.equal(fetchCheck.ok, true);
  if (fetchCheck.ok) {
    assert.equal(fetchCheck.body.includes(plusSecret), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(plusSecret)), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(plusSecret).replace(/%20/g, '+')), false);
    assert.equal(fetchCheck.body.includes(piSecret), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(piSecret)), false);
  }
  assert.equal(redactSecretsInBody(`k=${encodeURIComponent('a b+c')}`, ['a b+c']), 'k=[redacted]');
  assert.equal(scrubSecretFromText(`err=${encodeURIComponent('a b+c')}`, ['a b+c']), 'err=[redacted]');
});

test('Wave 3 B6 Perf Budget: Hostile h1 + 100 KB unclosed <div across all B6 HTML modes stays < 75ms', async () => {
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
