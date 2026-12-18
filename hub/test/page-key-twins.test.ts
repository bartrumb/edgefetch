// API keys that a page publishes for its own use: used only for the same site, only when allowed, and never returned.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { registerTemporarySiteAdapterForTests, resolveSiteExtractorTwin } from '../src/extractors/registry';
import { discoverPlatformCompanionTwin, scrubTwinUrlSecrets } from '../src/extractors/twin-companions';
import { RequestTracer } from '../src/otel';
import { deriveMarkdownDocument, executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { r2ArtifactKey, resolveAllowPageKeyTwins } from '../src/storage';
import { callCoreWasmRaw, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { compileDeclarativeAdapter } from './support/extractors/declarative';

const PAGE_KEY_IDS = new Set(['algolia', 'bazaarvoice', 'powerreviews', 'yext-locator']);

const PAGE_KEY_SRL_IDS = new Set([
  'constructor-io',
  'bloomreach-discovery',
  'klevu',
  'coveo',
  'small-search',
  'dealer-locator-pack',
]);

interface AdapterFixture {
  adapterId: string;
  mode: 'twin' | 'html';
  requiresPageKeyOptIn?: boolean;
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    finalUrl?: string;
    payload: string;
  }>;
}

test('page keys are used by default; the request wins over the environment setting', () => {
  assert.equal(resolveAllowPageKeyTwins({}, {}), true);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '' }), true);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'FALSE' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '0' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: ' 0 ' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' }), true);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '1' }), true);
  assert.equal(resolveAllowPageKeyTwins({ allowPageKeyTwins: false }, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' }), false);
  assert.equal(resolveAllowPageKeyTwins({ allowPageKeyTwins: true }, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' }), true);
  assert.equal(resolveAllowPageKeyTwins({ allowPageKeyTwins: true }, {}), true);
});

test('page-key requests respect the setting in scrape and extract, and skip the public cache', async (t) => {
  const pageKeyManifest = {
    id: 'synthetic-pagekey-e2e',
    name: 'Synthetic PageKey E2E',
    category: 'commerce-social' as const,
    description: 'Verifies manifest_format_twin raw RPC + scrape/extract E2E + public cache guard.',
    domains: ['pagekey-e2e.example.com'],
    exampleUrls: ['https://pagekey-e2e.example.com/item/42'],
    auth_mode: 'page-key' as const,
    requires_page_key_opt_in: true,
    match: { pathPrefix: '/item/' },
    twin: {
      fetchUrl: 'https://pagekey-e2e.example.com/api/item/42.json',
      kind: 'json' as const,
      accept: 'application/json',
      requires_page_key_opt_in: true,
      auth_mode: 'page-key' as const,
    },
    extract: {
      titleTemplate: '{title}',
      vars: {
        title: { paths: ['name'] },
        summary: { paths: ['summary'] },
      },
      bodyVar: 'summary',
    },
  };

  const twinPayload = JSON.stringify({ name: 'Opted-In PageKey Item', summary: 'Formatted via WASM manifest_format_twin.' });
  const pageUrl = 'https://pagekey-e2e.example.com/item/42';

  // 1. Direct callCoreWasmRaw('manifest_format_twin', ...) defaults ON when allowPageKeyTwins omitted, rejects when false
  const rawDefault = callCoreWasmRaw<{ ok: boolean; doc?: { title?: string; markdown?: string } }>(
    'manifest_format_twin',
    { manifest: pageKeyManifest, url: pageUrl, origUrl: pageUrl },
    twinPayload,
  );
  assert.equal(rawDefault.ok, true, 'manifest_format_twin must default ON for page-key manifest when allowPageKeyTwins is omitted');
  assert.equal(rawDefault.doc?.title, 'Opted-In PageKey Item');

  const rawOff = callCoreWasmRaw<{ ok: boolean; doc?: { title?: string; markdown?: string } }>(
    'manifest_format_twin',
    { manifest: pageKeyManifest, url: pageUrl, origUrl: pageUrl, allowPageKeyTwins: false },
    twinPayload,
  );
  assert.equal(rawOff.ok, false, 'manifest_format_twin must reject page-key manifest when allowPageKeyTwins=false');

  const rawOn = callCoreWasmRaw<{ ok: boolean; doc?: { title?: string; markdown?: string } }>(
    'manifest_format_twin',
    { manifest: pageKeyManifest, url: pageUrl, origUrl: pageUrl, allowPageKeyTwins: true },
    twinPayload,
  );
  assert.equal(rawOn.ok, true, 'manifest_format_twin must format page-key manifest when allowPageKeyTwins=true');
  assert.equal(rawOn.doc?.title, 'Opted-In PageKey Item');
  assert.match(rawOn.doc?.markdown ?? '', /Formatted via WASM manifest_format_twin/);

  const compiled = compileDeclarativeAdapter(
    pageKeyManifest as unknown as Parameters<typeof compileDeclarativeAdapter>[0],
  );
  const unregister = registerTemporarySiteAdapterForTests(compiled);
  t.after(unregister);

  const makeMockHubFetch = (seenUrls: string[]) => {
    return async (_target: 'auto' | 'agent' | 'container', bodyJson: string) => {
      const parsed = JSON.parse(bodyJson) as {
        requests: Array<{ id?: string; url: string; kind?: string }>;
      };
      const results = parsed.requests.map((r) => {
        seenUrls.push(r.url);
        if (r.url.endsWith('/api/item/42.json')) {
          return {
            id: r.id ?? '1',
            url: r.url,
            finalUrl: r.url,
            status: 200,
            outcome: 'ok',
            robotsDecision: 'allowed',
            contentType: 'application/json',
            body: twinPayload,
          };
        }
        return {
          id: r.id ?? '1',
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          robotsDecision: 'allowed',
          contentType: 'text/html; charset=utf-8',
          body: '<!doctype html><html><head><title>HTML Fallback Page</title></head><body><main><h1>HTML Fallback Page</h1><p>Standard static HTML body.</p></main></body></html>',
        };
      });
      return { status: 200, via: 'container', bodyText: JSON.stringify({ results }) };
    };
  };

  // 2. executeScrapeCall: allowPageKeyTwins=false or EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false"/"0" falls back to HTML; omitted/true formats twin
  const scrapeOffSeen: string[] = [];
  const scrapeOff = await executeScrapeCall({
    payload: { url: pageUrl, allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: makeMockHubFetch(scrapeOffSeen),
  });
  assert.equal(scrapeOff.status, 200);
  assert.equal(scrapeOffSeen.some((u) => u.includes('/api/item/42.json')), false);
  assert.match(String(scrapeOff.body.markdown), /Standard static HTML body/);

  for (const envOptOut of ['false', '0']) {
    const scrapeEnvOffSeen: string[] = [];
    const scrapeEnvOff = await executeScrapeCall({
      payload: { url: pageUrl, discoverLlmsTxt: false },
      env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: envOptOut },
      executeHubFetch: makeMockHubFetch(scrapeEnvOffSeen),
    });
    assert.equal(scrapeEnvOff.status, 200);
    assert.equal(scrapeEnvOffSeen.some((u) => u.includes('/api/item/42.json')), false);
    assert.match(String(scrapeEnvOff.body.markdown), /Standard static HTML body/);
  }

  const scrapeDefaultSeen: string[] = [];
  const scrapeDefault = await executeScrapeCall({
    payload: { url: pageUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: makeMockHubFetch(scrapeDefaultSeen),
  });
  assert.equal(scrapeDefault.status, 200);
  assert.equal(scrapeDefault.body.extractorId, 'synthetic-pagekey-e2e');
  assert.ok(scrapeDefaultSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(String(scrapeDefault.body.markdown), /Formatted via WASM manifest_format_twin/);

  const scrapeOnSeen: string[] = [];
  const scrapeOn = await executeScrapeCall({
    payload: { url: pageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: makeMockHubFetch(scrapeOnSeen),
  });
  assert.equal(scrapeOn.status, 200);
  assert.equal(scrapeOn.body.extractorId, 'synthetic-pagekey-e2e');
  assert.ok(scrapeOnSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(String(scrapeOn.body.markdown), /Formatted via WASM manifest_format_twin/);

  // 3. executeExtractCall: allowPageKeyTwins=false falls back to HTML; omitted/true formats twin
  const extractOffSeen: string[] = [];
  const extractOff = await executeExtractCall({
    payload: { urls: [pageUrl], allowPageKeyTwins: false },
    env: {},
    executeHubFetch: makeMockHubFetch(extractOffSeen),
  });
  assert.equal(extractOff.status, 200);
  assert.equal(extractOffSeen.some((u) => u.includes('/api/item/42.json')), false);

  const extractDefaultSeen: string[] = [];
  const extractDefault = await executeExtractCall({
    payload: { urls: [pageUrl] },
    env: {},
    executeHubFetch: makeMockHubFetch(extractDefaultSeen),
  });
  assert.equal(extractDefault.status, 200);
  assert.ok(extractDefaultSeen.some((u) => u.includes('/api/item/42.json')));

  const extractOnSeen: string[] = [];
  const extractOn = await executeExtractCall({
    payload: { urls: [pageUrl], allowPageKeyTwins: true },
    env: {},
    executeHubFetch: makeMockHubFetch(extractOnSeen),
  });
  assert.equal(extractOn.status, 200);
  assert.ok(extractOnSeen.some((u) => u.includes('/api/item/42.json')));
  const onResults = extractOn.body.results as Array<{ chunks?: Array<{ text: string }> }>;
  assert.match(onResults[0]?.chunks?.[0]?.text ?? '', /Formatted via WASM manifest_format_twin/);

  // 4. Fix 6: executeExtractCall public cache guard for allowPageKeyTwins + private apiKeys isolation
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-ext-cache-'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  t.after(() => {
    metaDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const nowMs = 1_700_000_100_000;
  const staleHtml = '<!doctype html><html><head><title>Cached Public HTML</title></head><body><main><p>Cached stale HTML content without twin.</p></main></body></html>';
  const rawHash = createHash('sha256').update(staleHtml).digest('hex');
  const gz = gzipSync(new TextEncoder().encode(staleHtml));
  const blobHash = createHash('sha256').update(gz).digest('hex');
  await bucket.put(r2ArtifactKey('stored', blobHash), gz);
  await metaDb
    .prepare(
      'INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
    )
    .bind(
      blobHash,
      rawHash,
      r2ArtifactKey('stored', blobHash),
      'stored',
      'gzip',
      gz.byteLength,
      Buffer.byteLength(staleHtml),
      'text/html',
      nowMs,
      nowMs,
      nowMs,
    )
    .run();
  await deriveMarkdownDocument({
    bucket: bucket as unknown as R2Bucket,
    metaDb: metaDb as unknown as D1Database,
    blobSha256: blobHash,
    contentSha256: rawHash,
    contentType: 'text/html; charset=utf-8',
    baseUrl: pageUrl,
    preloadedBytes: new TextEncoder().encode(staleHtml),
    alreadyVerified: true,
    includeMarkdown: true,
  });
  await metaDb
    .prepare(
      'INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
    )
    .bind('pg-pk-1', pageUrl, 'pagekey-e2e.example.com', 'fetch-pk-1', 200, 'ok', rawHash, '"e1"', 'Mon, 01 Jan 2026', nowMs, nowMs, nowMs)
    .run();
  await metaDb
    .prepare(
      'INSERT INTO fetches (id, job_id, request_id, page_id, site_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
    )
    .bind('fetch-pk-1', 'job-pk-1', 'req-pk-1', 'pg-pk-1', 's1', 'agent', 'pagekey-e2e.example.com', 200, 'ok', 'allowed', 1, 5, rawHash, blobHash, nowMs)
    .run();

  // Explicit allowPageKeyTwins=false hits public cache without fetching
  const extCachedOptOut = await executeExtractCall({
    payload: { urls: [pageUrl], maxAgeMs: 60_000, allowPageKeyTwins: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: async () => {
      throw new Error('Expected allowPageKeyTwins=false executeExtractCall to hit public cache');
    },
  });
  assert.equal(extCachedOptOut.status, 200);
  assert.equal((extCachedOptOut.body.results as Array<{ cached?: boolean }>)[0]?.cached, true);

  // Default (omitted allowPageKeyTwins) MUST bypass stale public HTML cache on page-key URL and fetch+format twin
  const extBypassDefaultSeen: string[] = [];
  const extBypassDefault = await executeExtractCall({
    payload: { urls: [pageUrl], maxAgeMs: 60_000 },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: makeMockHubFetch(extBypassDefaultSeen),
  });
  assert.equal(extBypassDefault.status, 200);
  const bypassDefaultRes = (extBypassDefault.body.results as Array<{ cached?: boolean; chunks?: Array<{ text: string }> }>)[0];
  assert.equal(bypassDefaultRes?.cached, false);
  assert.ok(extBypassDefaultSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(bypassDefaultRes?.chunks?.[0]?.text ?? '', /Formatted via WASM manifest_format_twin/);

  // executeScrapeCall default ON MUST also bypass stale public HTML cache on page-key URL
  const scrapeBypassDefaultSeen: string[] = [];
  const scrapeBypassDefault = await executeScrapeCall({
    payload: { url: pageUrl, maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: makeMockHubFetch(scrapeBypassDefaultSeen),
  });
  assert.equal(scrapeBypassDefault.status, 200);
  assert.equal(scrapeBypassDefault.body.cached, false);
  assert.ok(scrapeBypassDefaultSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(String(scrapeBypassDefault.body.markdown ?? ''), /Formatted via WASM manifest_format_twin/);

  // allowPageKeyTwins=true MUST bypass public HTML cache and fetch+format the page-key twin
  const extBypassSeen: string[] = [];
  const extBypass = await executeExtractCall({
    payload: { urls: [pageUrl], maxAgeMs: 60_000, allowPageKeyTwins: true },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: makeMockHubFetch(extBypassSeen),
  });
  assert.equal(extBypass.status, 200);
  const bypassRes = (extBypass.body.results as Array<{ cached?: boolean; chunks?: Array<{ text: string }> }>)[0];
  assert.equal(bypassRes?.cached, false);
  assert.ok(extBypassSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(bypassRes?.chunks?.[0]?.text ?? '', /Formatted via WASM manifest_format_twin/);

  // executeExtractCall with apiKeys forces private visibility and isolates per-user private R2 cache
  const privUrl = 'https://docs.example.com/private-api-extract';
  let userAFetchCount = 0;
  const userAFirst = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-secret-key-111' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_alice',
    now: nowMs,
    executeHubFetch: async () => {
      userAFetchCount++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: privUrl,
              finalUrl: privUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><body><main><h1>Alice Private Key Data</h1></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(userAFirst.status, 200);
  assert.equal(userAFirst.body.visibility, 'private');
  assert.equal(userAFetchCount, 1);

  // Same user + same apiKeys hits private R2 cache
  const userAHit = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-secret-key-111' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_alice',
    now: nowMs + 5000,
    executeHubFetch: async () => {
      throw new Error('Expected user_alice with same apiKeys to hit private R2 cache');
    },
  });
  assert.equal((userAHit.body.results as Array<{ cached?: boolean }>)[0]?.cached, true);

  // Different user (user_bob) even with same apiKeys MUST NOT hit user_alice's private R2 cache
  let userBFetchCount = 0;
  const userBMiss = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-secret-key-111' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_bob',
    now: nowMs + 5000,
    executeHubFetch: async () => {
      userBFetchCount++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: privUrl,
              finalUrl: privUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><body><main><h1>Bob Fresh Data</h1></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(userBFetchCount, 1);
  assert.equal((userBMiss.body.results as Array<{ cached?: boolean }>)[0]?.cached, false);

  // Same user with DIFFERENT apiKey value MUST NOT hit prior keyScope cache
  let userADiffKeyCount = 0;
  const userADiffKey = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-rotated-key-222' } }, // gitleaks:allow
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_alice',
    now: nowMs + 5000,
    executeHubFetch: async () => {
      userADiffKeyCount++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: privUrl,
              finalUrl: privUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><body><main><h1>Alice Rotated Key Data</h1></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(userADiffKeyCount, 1);
  assert.equal((userADiffKey.body.results as Array<{ cached?: boolean }>)[0]?.cached, false);
});

test('a cached page is not reused when a page key is found in it, and bot challenges are recognized', async (t) => {
  resetIsolateBudgetForTests();
  const { classifyWafAndChallenge, classifyContentState } = await import('../src/waf.ts');

  // 1. Post-HTML companion page-key URL seeded in pages/fetches/artifacts/documents MUST bypass stale HTML cache & 304 revalidation
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-m0-rem-cache-'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  t.after(() => {
    metaDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const nowMs = 1_700_000_200_000;
  const companionPageUrl = 'https://shop.example.com/search?q=gravel';
  const companionHtml =
    '<!doctype html><html><head><title>Search Gravel</title>' +
    '<script id="page-key-config" type="application/json">{"provider":"algolia","endpoint":"https://shop.example.com/api/algolia","appId":"TESTAPP","apiKey":"public-search-key","indexName":"products"}</script>' +
    '</head><body><main><p>Stale HTML search shell without products.</p></main></body></html>';
  const normalUrl = 'https://docs.example.com/guide/getting-started';
  const normalHtml =
    '<!doctype html><html><head><title>Getting Started</title></head><body><main><h1>Getting Started</h1><p>Normal documentation page without companion twin.</p></main></body></html>';

  const seedPage = async (urlStr: string, host: string, htmlStr: string, idx: number) => {
    const rawHash = createHash('sha256').update(htmlStr).digest('hex');
    const gz = gzipSync(new TextEncoder().encode(htmlStr));
    const blobHash = createHash('sha256').update(gz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', blobHash), gz);
    await metaDb
      .prepare(
        'INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
      )
      .bind(
        blobHash,
        rawHash,
        r2ArtifactKey('stored', blobHash),
        'stored',
        'gzip',
        gz.byteLength,
        Buffer.byteLength(htmlStr),
        'text/html',
        nowMs,
        nowMs,
        nowMs,
      )
      .run();
    await deriveMarkdownDocument({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: blobHash,
      contentSha256: rawHash,
      contentType: 'text/html; charset=utf-8',
      baseUrl: urlStr,
      preloadedBytes: new TextEncoder().encode(htmlStr),
      alreadyVerified: true,
      includeMarkdown: true,
    });
    await metaDb
      .prepare(
        'INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
      )
      .bind(`pg-rem-${idx}`, urlStr, host, `fetch-rem-${idx}`, 200, 'ok', rawHash, `"etag-rem-${idx}"`, 'Mon, 01 Jan 2026', nowMs, nowMs, nowMs)
      .run();
    await metaDb
      .prepare(
        'INSERT INTO fetches (id, job_id, request_id, page_id, site_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
      )
      .bind(`fetch-rem-${idx}`, `job-rem-${idx}`, `req-rem-${idx}`, `pg-rem-${idx}`, 's1', 'agent', host, 200, 'ok', 'allowed', 1, 5, rawHash, blobHash, nowMs)
      .run();
  };

  await seedPage(companionPageUrl, 'shop.example.com', companionHtml, 1);
  await seedPage(normalUrl, 'docs.example.com', normalHtml, 2);

  // Normal non-twin URL MUST still hit cache:r2-d1
  const normalHit = await executeScrapeCall({
    payload: { url: normalUrl, maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: async () => {
      throw new Error('Normal non-twin URL must hit cache:r2-d1 without fetching');
    },
  });
  assert.equal(normalHit.status, 200);
  assert.equal(normalHit.body.cached, true);
  assert.equal(normalHit.via, 'cache:r2-d1');

  // Post-HTML companion page-key URL MUST bypass stale HTML cache and 304 revalidation, fetch & resolve algolia companion
  const seenCompanionReqs: Array<{ url: string; ifNoneMatch?: string }> = [];
  const companionFetch = async (_t: 'auto' | 'agent' | 'container', rawBody: string) => {
    const parsed = JSON.parse(rawBody) as { requests: Array<{ id?: string; url: string; ifNoneMatch?: string }> };
    const results = parsed.requests.map((r) => {
      seenCompanionReqs.push({ url: r.url, ifNoneMatch: r.ifNoneMatch });
      if (r.url.includes('/api/algolia')) {
        return {
          id: r.id ?? '1',
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: JSON.stringify({
            hits: [{ objectID: 'gravel-1', name: 'Gravel Bike Pro', price: 2499, url: 'https://shop.example.com/p/gravel-bike-pro' }],
            nbHits: 1,
          }),
        };
      }
      return {
        id: r.id ?? '1',
        url: r.url,
        finalUrl: r.url,
        status: 200,
        outcome: 'ok',
        contentType: 'text/html; charset=utf-8',
        body: companionHtml,
      };
    });
    return { status: 200, via: 'container', bodyText: JSON.stringify({ results }) };
  };

  const scrapeComp = await executeScrapeCall({
    payload: { url: companionPageUrl, maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: companionFetch,
  });
  assert.equal(scrapeComp.status, 200);
  assert.equal(scrapeComp.body.cached, false);
  assert.equal(scrapeComp.body.extractorId, 'algolia');
  assert.ok(seenCompanionReqs.some((r) => r.url.includes('/api/algolia')));
  assert.equal(seenCompanionReqs.some((r) => Boolean(r.ifNoneMatch)), false, 'Must not send If-None-Match for bypassed page-key companion');
  assert.match(String(scrapeComp.body.markdown ?? ''), /Gravel Bike Pro/);

  // executeExtractCall with allowPageKeyTwins=false hits cached HTML, while default ON bypasses stale HTML and resolves algolia
  const extractCompOff = await executeExtractCall({
    payload: { urls: [companionPageUrl], maxAgeMs: 60_000, allowPageKeyTwins: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: async () => {
      throw new Error('allowPageKeyTwins=false executeExtractCall must hit cached HTML');
    },
  });
  assert.equal(extractCompOff.status, 200);
  assert.equal((extractCompOff.body.results as Array<{ cached?: boolean }>)[0]?.cached, true);

  seenCompanionReqs.length = 0;
  const extractCompOn = await executeExtractCall({
    payload: { urls: [companionPageUrl], maxAgeMs: 60_000 },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: companionFetch,
  });
  assert.equal(extractCompOn.status, 200);
  const extCompRes = (extractCompOn.body.results as Array<{ cached?: boolean; chunks?: Array<{ text: string }> }>)[0];
  assert.equal(extCompRes?.cached, false);
  assert.ok(seenCompanionReqs.some((r) => r.url.includes('/api/algolia')));
  assert.match(extCompRes?.chunks?.map((c) => c.text).join('\n') ?? '', /Gravel Bike Pro/);

  // 2. Kasada 403/429 (without x-kpsdk-ct) & Cloudflare Turnstile 403 (without "403"/"forbidden") never classify active
  const kasada403Html = '<html><head><title>Costco Wholesale</title><script>window.KPSDK={};</script><script src="/149e9513/ips.js?KP_UIDz=xyz"></script></head><body></body></html>';
  const kasada429Html =
    '<html><head><title>Storefront</title><script>window.KPSDK={};</script><script src="/149e9513/ips.js?KP_UIDz=xyz"></script></head><body><p>' +
    'Please wait while your browser request is verified automatically. '.repeat(6) +
    '</p></body></html>';
  const cfTurnstile403Html =
    '<html><head><title>Just a moment...</title><script>window._cf_chl_opt={};</script><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1"></script></head><body><div class="cf-turnstile"></div></body></html>';

  assert.equal(classifyWafAndChallenge({ status: 403, rawBody: kasada403Html })?.vendor, 'kasada');
  assert.equal(classifyWafAndChallenge({ status: 429, rawBody: kasada429Html })?.vendor, 'kasada');
  assert.equal(classifyContentState({ status: 403, rawHtml: kasada403Html, markdown: '' }).state, 'temporarily_unavailable');
  assert.equal(classifyContentState({ status: 403, rawHtml: cfTurnstile403Html, markdown: '' }).state, 'temporarily_unavailable');

  for (const [label, statusCode, htmlBody] of [
    ['kasada-403', 403, kasada403Html],
    ['kasada-429-45w', 429, kasada429Html],
    ['cf-turnstile-403', 403, cfTurnstile403Html],
  ] as const) {
    const out = await executeScrapeCall({
      payload: { url: 'https://www.costco.com/p/-/test-item/12345', discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, reqJson) => {
        const req0 = (JSON.parse(reqJson) as { requests: Array<{ id?: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req0.id ?? '1', url: req0.url, finalUrl: req0.url, status: statusCode, outcome: 'ok', contentType: 'text/html', body: htmlBody }],
          }),
        };
      },
    });
    assert.notEqual(out.body.contentState, 'active', `${label}: executeScrapeCall must NEVER return contentState: "active"`);
    assert.equal(out.status, 403, `${label}: expected challenge HTTP 403`);
    assert.equal(out.body.outcome, 'challenge', `${label}: expected outcome: "challenge"`);
  }
});

test('a page key is never used for another site, and never appears in the reply', async () => {
  resetIsolateBudgetForTests();

  const cases = [
    {
      id: 'algolia',
      pageUrl: 'https://shop-alg.example.com/search?q=gravel+tires',
      twinHost: 'algdemo16-dsn.algolia.net',
      twinUrl: 'https://algdemo16-dsn.algolia.net/1/indexes/products/query?x-algolia-application-id=ALGDEMO16&x-algolia-api-key=secret_alg_key_16', // gitleaks:allow
      secret: 'secret_alg_key_16', // gitleaks:allow
      html: `<!doctype html><html><head><title>Search: gravel tires</title>
        <script id="page-key-config" type="application/json">{"provider":"algolia","appId":"ALGDEMO16","apiKey":"secret_alg_key_16","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script> <!-- gitleaks:allow -->
        <script type="application/ld+json">{"@context":"https://schema.org","@type":"SearchResultsPage","name":"Gravel Tires Fallback"}</script>
      </head><body><main><h1>Gravel Tires Fallback</h1><p>Fallback search hit Pathfinder Pro.</p></main></body></html>`,
      twinBody: JSON.stringify({
        query: 'gravel tires',
        nbHits: 1,
        hits: [{ objectID: 'ALG-1601', title: 'Pathfinder Pro 700x42', sku: 'ALG-1601', price: 55 }],
      }),
      expectFallback: 'Gravel Tires Fallback',
      expectTwin: 'ALG-1601',
    },
    {
      id: 'bazaarvoice',
      pageUrl: 'https://shop-bv.example.com/p/cooler',
      twinHost: 'api.bazaarvoice.com',
      twinUrl: 'https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=bv_secret_pass_23&Filter=ProductId:BV-2301',
      secret: 'bv_secret_pass_23',
      html: `<!doctype html><html><head><title>Cooler Reviews</title>
        <script id="page-key-config" type="application/json">{"provider":"bazaarvoice","appId":"BV-2301","apiKey":"bv_secret_pass_23","endpoint":"https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=bv_secret_pass_23&Filter=ProductId:BV-2301"}</script>
        <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Expedition Cooler 45QT","aggregateRating":{"@type":"AggregateRating","ratingValue":"4.9","reviewCount":"1"}}</script>
      </head><body><main><h1>Expedition Cooler 45QT</h1><p>Held ice five days.</p></main></body></html>`,
      twinBody: JSON.stringify({
        TotalResults: 1,
        Includes: { Products: { 'BV-2301': { Name: 'Expedition Cooler 45QT', ReviewStatistics: { AverageOverallRating: 4.9 } } } },
        Results: [{ Id: 'r1', Title: 'Awesome', ReviewText: 'BV_TWIN_REVIEW_TEXT', Rating: 5, UserNickname: 'Maya' }],
      }),
      expectFallback: 'Expedition Cooler 45QT',
      expectTwin: 'BV_TWIN_REVIEW_TEXT',
    },
    {
      id: 'powerreviews',
      pageUrl: 'https://shop-pr.example.com/p/poles',
      twinHost: 'readservices-b2c.powerreviews.com',
      twinUrl: 'https://readservices-b2c.powerreviews.com/m/2424/l/en_US/product/PR-2401/reviews?apikey=pr_secret_24',
      secret: 'pr_secret_24',
      html: `<!doctype html><html><head><title>Trekking Poles</title>
        <script id="page-key-config" type="application/json">{"provider":"powerreviews","appId":"2424","pageId":"PR-2401","apiKey":"pr_secret_24","endpoint":"https://readservices-b2c.powerreviews.com/m/2424/l/en_US/product/PR-2401/reviews?apikey=pr_secret_24"}</script>
      </head><body><main><h1>Carbon Lock Poles</h1><p>Fallback HTML review text.</p></main></body></html>`,
      twinBody: JSON.stringify({
        productName: 'Carbon Lock Poles',
        results: [{ rollup: { average_rating: 4.8, review_count: 2 }, reviews: [{ ugc_id: 'u1', details: { headline: 'PR_TWIN_HEADLINE', comments: 'Zero rattle', nickname: 'Devon' }, metrics: { rating: 5 } }] }],
      }),
      expectFallback: 'Carbon Lock Poles',
      expectTwin: 'PR_TWIN_HEADLINE',
    },
    {
      id: 'yext-locator',
      pageUrl: 'https://shop-yext.example.com/locations',
      twinHost: 'liveapi.yext.com',
      twinUrl: 'https://liveapi.yext.com/v2/accounts/me/entities?api_key=yext_secret_33&v=20261101',
      secret: 'yext_secret_33',
      html: `<!doctype html><html><head><title>Store Locator</title>
        <script id="page-key-config" type="application/json">{"provider":"yext-locator","apiKey":"yext_secret_33","endpoint":"https://liveapi.yext.com/v2/accounts/me/entities?api_key=yext_secret_33&v=20261101"}</script>
      </head><body><main><h1>Denver Store</h1><p>Fallback HTML locator.</p></main></body></html>`,
      twinBody: JSON.stringify({
        response: { count: 1, entities: [{ meta: { id: 'y1' }, name: 'YEXT_TWIN_STORE', address: { line1: '1600 Blake', city: 'Denver', region: 'CO', postalCode: '80202' } }] },
      }),
      expectFallback: 'Denver Store',
      expectTwin: 'YEXT_TWIN_STORE',
    },
  ];

  for (const c of cases) {
    const sameOriginPageUrl = `https://${c.twinHost}/store-page`;

    // Direct discovery check: third-party storefronts MUST return matched=false even with allowPageKeyTwins=true (Rule 7)
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: c.pageUrl, allowPageKeyTwins: false }).matched, false);
    assert.equal(
      discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: c.pageUrl, allowPageKeyTwins: true }).matched,
      false,
      `${c.id} must not emit cross-domain companion egress from ${c.pageUrl}`,
    );

    // Same-origin page-key gate check (omitted defaults ON, explicit false opts out)
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: sameOriginPageUrl, allowPageKeyTwins: false }).matched, false);
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: sameOriginPageUrl }).adapterId, c.id);
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: sameOriginPageUrl, allowPageKeyTwins: true }).adapterId, c.id);

    // 1. Explicit allowPageKeyTwins=false opt-out: 0 requests to twinHost, clean HTML fallback
    let twinCallsOff = 0;
    const offRes = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, allowPageKeyTwins: false, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        for (const r of parsed.requests) {
          if (r.url === c.twinUrl) twinCallsOff++;
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: parsed.requests[0]!.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(offRes.status, 200);
    assert.equal(twinCallsOff, 0, `${c.id} MUST NOT call twin when allowPageKeyTwins is OFF`);
    assert.ok(String(offRes.body.markdown).includes(c.expectFallback));

    // 1a. Env-level EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false" / "0" opt-out: 0 requests to twinHost, clean HTML fallback
    for (const envVal of ['false', '0']) {
      let twinCallsEnvOff = 0;
      const envOffRes = await executeScrapeCall({
        payload: { url: sameOriginPageUrl, discoverLlmsTxt: false },
        env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: envVal },
        executeHubFetch: async (_t, bodyJson) => {
          const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
          for (const r of parsed.requests) {
            if (r.url === c.twinUrl) twinCallsEnvOff++;
          }
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: parsed.requests[0]!.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
            }),
          };
        },
      });
      assert.equal(envOffRes.status, 200);
      assert.equal(twinCallsEnvOff, 0, `${c.id} MUST NOT call twin when EDGEFETCH_ALLOW_PAGE_KEY_TWINS=${envVal}`);
      assert.ok(String(envOffRes.body.markdown).includes(c.expectFallback));
    }

    // 1b. Cross-domain storefront with allowPageKeyTwins=true MUST ALSO make 0 requests to c.twinHost
    let crossCalls = 0;
    const crossRes = await executeScrapeCall({
      payload: { url: c.pageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        for (const r of parsed.requests) {
          if (new URL(r.url).hostname === c.twinHost) crossCalls++;
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: parsed.requests[0]!.id, url: c.pageUrl, finalUrl: c.pageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(crossRes.status, 200);
    assert.equal(crossCalls, 0, `${c.id} MUST NOT call cross-domain twin from storefront`);
    assert.ok(String(crossRes.body.markdown).includes(c.expectFallback));

    // 2. Same-origin default ON (omitted allowPageKeyTwins): calls twin, formats twin payload, scrubs query secret
    let twinCallsDefaultOn = 0;
    const defaultOnRes = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        const req = parsed.requests[0]!;
        if (req.url === c.twinUrl || req.url.includes(c.secret)) {
          twinCallsDefaultOn++;
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'application/json', body: c.twinBody }],
            }),
          };
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(defaultOnRes.status, 200);
    assert.equal(twinCallsDefaultOn, 1, `${c.id} expected 1 same-origin twin call by default when allowPageKeyTwins is omitted`);
    assert.equal(defaultOnRes.body.extractorId, c.id);
    assert.ok(String(defaultOnRes.body.markdown).includes(c.expectTwin));
    assert.equal(JSON.stringify(defaultOnRes.body).includes(c.secret), false, `${c.id} secret leaked on default ON!`);

    // 2b. Same-origin explicit opt-in ON: calls twin, formats twin payload, scrubs query secret from metadata/alternateMarkdownUrl
    let twinCallsOn = 0;
    const onRes = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        const req = parsed.requests[0]!;
        if (req.url === c.twinUrl || req.url.includes(c.secret)) {
          twinCallsOn++;
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'application/json', body: c.twinBody }],
            }),
          };
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(onRes.status, 200);
    assert.equal(twinCallsOn, 1, `${c.id} expected 1 same-origin twin call when allowPageKeyTwins=true`);
    assert.equal(onRes.body.extractorId, c.id);
    assert.ok(String(onRes.body.markdown).includes(c.expectTwin));
    const rawOut = JSON.stringify(onRes.body);
    assert.equal(rawOut.includes(c.secret), false, `${c.id} secret leaked in response metadata/alternateMarkdownUrl!`);

    // 3. robots.txt disallow on same-origin twin endpoint -> clean HTML fallback
    const robDisallowed = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        const req = parsed.requests[0]!;
        if (req.url === c.twinUrl || req.url.includes(c.secret)) {
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, status: 0, outcome: 'robots_disallow', problem: 'Disallowed by robots.txt' }],
            }),
          };
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(robDisallowed.status, 200);
    assert.ok(String(robDisallowed.body.markdown).includes(c.expectFallback));
  }

  // Verify pre-fetch page-key gating on all 4 page-key adapters via resolveSiteExtractorTwin on canonical API URLs
  const canonicalPageKeyUrls: Record<string, string> = {
    algolia: 'https://latency-dsn.algolia.net/1/indexes/instant_search?query=apple',
    bazaarvoice: 'https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4',
    powerreviews: 'https://readservices-b2c.powerreviews.com/m/8162/l/en_US/product/177197/reviews',
    'yext-locator': 'https://liveapi.yext.com/v2/accounts/me/entities',
  };
  for (const id of PAGE_KEY_IDS) {
    const apiUrl = canonicalPageKeyUrls[id]!;
    assert.equal(resolveSiteExtractorTwin(apiUrl, { allowPageKeyTwins: false }), null);
    assert.ok(resolveSiteExtractorTwin(apiUrl), `${id} should resolve by default when opts omitted`);
    assert.ok(resolveSiteExtractorTwin(apiUrl, { allowPageKeyTwins: true }));
  }

  // Verify scrubTwinUrlSecrets removes all secret query params while keeping safe params
  const scrubbed = scrubTwinUrlSecrets('https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=sec123&Filter=ProductId:1');
  assert.equal(scrubbed.includes('sec123'), false);
  assert.ok(scrubbed.includes('apiversion=5.4'));
});

test('Ecwid and Medusa stores use the page\'s key only for the same site', async () => {
  resetIsolateBudgetForTests();

  // 1. Ecwid third-party storefront MUST NOT emit cross-origin app.ecwid.com twin even when allowPageKeyTwins=true
  const ecwidThirdPartyHtml = `<!doctype html><html><head><title>Art Store</title>
    <script id="page-key-config" type="application/json">{"provider":"ecwid","appId":"1003","apiKey":"public_secret_tok","endpoint":"https://app.ecwid.com/api/v3/1003/products?token=public_secret_tok"}</script>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Stoneware Vase","sku":"EC-1","offers":{"@type":"Offer","price":"48.00","priceCurrency":"USD"}}</script>
  </head><body><h1>Stoneware Vase</h1></body></html>`;
  assert.equal(
    discoverPlatformCompanionTwin({
      rawHtml: ecwidThirdPartyHtml,
      pageUrl: 'https://merchant.example.com/store',
      allowPageKeyTwins: true,
    }).matched,
    false,
  );

  // Same-origin app.ecwid.com with allowPageKeyTwins=true resolves and scrubs token from metadata
  let ecwidTwinCalled = 0;
  const ecwidSameOriginUrl = 'https://app.ecwid.com/store/1003';
  const ecwidOn = await executeScrapeCall({
    payload: { url: ecwidSameOriginUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      if (req.url.includes('/api/v3/1003/products')) {
        ecwidTwinCalled++;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  total: 1,
                  items: [{ id: 1, sku: 'ECW-1', name: 'Ecwid Twin Item', price: 29.5, inStock: true }],
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: ecwidSameOriginUrl,
              finalUrl: ecwidSameOriginUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: ecwidThirdPartyHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(ecwidOn.status, 200);
  assert.equal(ecwidTwinCalled, 1);
  assert.ok(String(ecwidOn.body.markdown).includes('Ecwid Twin Item'));
  assert.equal(JSON.stringify(ecwidOn.body).includes('public_secret_tok'), false);

  // 2. Medusa: OFF falls back to Next.js RSC HTML; ON forwards x-publishable-api-key header
  const medusaHtml = `<!doctype html><html><head><title>Medusa Hoodie</title></head><body>
    <h1 data-testid="product-title">Medusa Zip Hoodie</h1>
    <div data-testid="product-description">Warm organic cotton zip hoodie.</div>
    <script>window.__MEDUSA_ENV = {"_medusa_":true,"publishableKey":"pk_01JABCDEF1234567890ABCDEF"};</script> <!-- gitleaks:allow -->
    <script>self.__next_f.push([1,"{\\"handle\\":\\"hoodie\\",\\"sku\\":\\"MED-1\\",\\"currency_code\\":\\"eur\\",\\"amount\\":6230}"])</script>
  </body></html>`;

  let medusaTwinCallsOff = 0;
  const medOff = await executeScrapeCall({
    payload: { url: 'https://shop-med.example.com/dk/products/hoodie', allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      if (req.url.includes('/store/products')) medusaTwinCallsOff++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: medusaHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(medOff.status, 200);
  assert.equal(medusaTwinCallsOff, 0);
  assert.equal(medOff.body.extractorId, 'medusa');
  assert.ok(String(medOff.body.markdown).includes('Medusa Zip Hoodie'));
  assert.ok(String(medOff.body.markdown).includes('EUR 62.30'));

  // Medusa default ON (omitted allowPageKeyTwins) discovers & fetches companion twin; EDGEFETCH_ALLOW_PAGE_KEY_TWINS="0" opts out
  assert.equal(
    discoverPlatformCompanionTwin({ rawHtml: medusaHtml, pageUrl: 'https://shop-med.example.com/dk/products/hoodie' }).adapterId,
    'medusa',
  );
  let medusaTwinCallsEnvOff = 0;
  const medEnvOff = await executeScrapeCall({
    payload: { url: 'https://shop-med.example.com/dk/products/hoodie', discoverLlmsTxt: false },
    env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '0' },
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      if (req.url.includes('/store/products')) medusaTwinCallsEnvOff++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: medusaHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(medEnvOff.status, 200);
  assert.equal(medusaTwinCallsEnvOff, 0);

  let capturedMedusaKey: string | undefined;
  const medOn = await executeScrapeCall({
    payload: { url: 'https://shop-med.example.com/dk/products/hoodie', allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as {
        requests: Array<{ id: string; url: string; headers?: Record<string, string> }>;
      };
      const req = parsed.requests[0]!;
      if (req.url.includes('/store/products')) {
        capturedMedusaKey = req.headers?.['x-publishable-api-key'];
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  products: [
                    {
                      id: 'prod_01',
                      title: 'Medusa Twin Hoodie',
                      handle: 'hoodie',
                      variants: [
                        {
                          id: 'var_01',
                          title: 'L',
                          sku: 'MED-L',
                          calculated_price: { calculated_amount: 79.99, currency_code: 'USD' },
                        },
                      ],
                    },
                  ],
                  count: 1,
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: medusaHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(medOn.status, 200);
  assert.equal(capturedMedusaKey, 'pk_01JABCDEF1234567890ABCDEF'); // gitleaks:allow
  assert.ok(String(medOn.body.markdown).includes('Medusa Twin Hoodie'));
});

test('search, review and dealer services use the page\'s key only for the same site', async () => {
  resetIsolateBudgetForTests();

  const pageKeyUrls: Record<string, string> = {
    'constructor-io': 'https://ac.cnstrc.com/search/shirt?key=secret_cio_key&num_results_per_page=10',
    'bloomreach-discovery': 'https://core.dxpapi.com/api/v1/core/?account_id=6276&auth_key=secret_br_key&q=shoes&fl=pid,title,price,url',
    klevu: 'https://eucs15v2.ksearchnet.com/cs/v2/search',
    coveo: 'https://platform.cloud.coveo.com/rest/search/v2?organizationId=org1&access_token=secret_cov_tok&q=coveo',
    'small-search': 'https://searchserverapi1.com/getresults?apiKey=secret_sa_key&q=brew&output=json',
    'dealer-locator-pack': 'https://ws.bullseyelocations.com/RestSearch.svc/DoSearch2?ClientId=1001&ApiKey=secret_be_key',
  };

  for (const id of PAGE_KEY_SRL_IDS) {
    const u = pageKeyUrls[id]!;
    assert.equal(resolveSiteExtractorTwin(u, { allowPageKeyTwins: false }), null, `${id} must stay OFF when allowPageKeyTwins=false`);
    const resolvedDefault = resolveSiteExtractorTwin(u);
    assert.ok(resolvedDefault, `${id} should resolve by default when opts omitted`);
    assert.equal(resolvedDefault.id, id);
    const resolved = resolveSiteExtractorTwin(u, { allowPageKeyTwins: true });
    assert.ok(resolved, `${id} should resolve when allowPageKeyTwins=true`);
    assert.equal(resolved.id, id);

    // Cross-domain companion discovery from a third-party storefront MUST always return matched=false (Rule 7)
    const crossHtml = `<!doctype html><html><head><script id="page-key-config" type="application/json">${JSON.stringify({ provider: id, apiKey: 'k1', endpoint: u })}</script></head><body></body></html>`;
    assert.equal(
      discoverPlatformCompanionTwin({ rawHtml: crossHtml, pageUrl: 'https://merchant.example.com/search', allowPageKeyTwins: true }).matched,
      false,
      `Rule 7 violation: ${id} emitted cross-origin companion twin`,
    );
  }

  // Klevu POST twin + secret scrubbing on Constructor.io
  let sawKlevuMethod: string | undefined;
  let sawKlevuBody: string | undefined;
  const klevuRes = await executeScrapeCall({
    payload: { url: 'https://eucs15v2.ksearchnet.com/cs/v2/search', allowPageKeyTwins: true, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string; method?: string; requestBody?: string }> }).requests[0]!;
      sawKlevuMethod = req.method;
      sawKlevuBody = req.requestBody;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({
              meta: { responseCode: 200 },
              queryResults: [{
                id: 'productList',
                meta: { totalResultsFound: 1, searchedTerm: 'bag' },
                records: [{ id: 'KV-1', sku: 'BAG-1', salePrice: '45.00', currency: 'USD', url: 'https://shopify-demo.klevu.com/products/canvas-duffel-bag' }],
              }],
            }),
          }],
        }),
      };
    },
  });
  assert.equal(klevuRes.status, 200);
  assert.equal(sawKlevuMethod, 'POST');
  assert.ok(sawKlevuBody && sawKlevuBody.includes('recordQueries'));
  assert.ok(String(klevuRes.body.markdown).includes('canvas duffel bag'));
  assert.ok(String(klevuRes.body.markdown).includes('USD 45.00'));

  const cioScrape = await executeScrapeCall({
    payload: { url: pageKeyUrls['constructor-io']!, allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({
              request: { term: 'shirt' },
              response: { total_num_results: 1, results: [{ value: 'Linen Camp Shirt', data: { id: 'S-1', price: 54 } }] },
            }),
          }],
        }),
      };
    },
  });
  assert.equal(cioScrape.status, 200);
  const altMd = String((cioScrape.body.metadata as { alternateMarkdownUrl?: string } | undefined)?.alternateMarkdownUrl ?? '');
  assert.equal(altMd.includes('secret_cio_key'), false, 'key query param must be scrubbed from alternateMarkdownUrl');

  const scrubbedW2gi = scrubTwinUrlSecrets('https://hosted.where2getit.com/demo/responsive/ajax?appkey=secret-w2gi-guid&x-key=secret-xk&q=bike');
  assert.equal(scrubbedW2gi.includes('secret-w2gi-guid'), false);
  assert.equal(scrubbedW2gi.includes('secret-xk'), false);
  assert.ok(scrubbedW2gi.includes('q=bike'));

  // Regression: Judge.me api_token must be scrubbed by scrubTwinUrlSecrets and executeScrapeCall alternateMarkdownUrl
  const scrubbedJdm = scrubTwinUrlSecrets('https://api.judge.me/api/v1/widgets/product_review?shop_domain=x.myshopify.com&api_token=JDM_SECRET_999&external_id=123');
  assert.equal(scrubbedJdm.includes('JDM_SECRET_999'), false);
  assert.equal(scrubbedJdm.includes('api_token'), false);
  assert.ok(scrubbedJdm.includes('shop_domain=x.myshopify.com'));

  const jdmScrape = await executeScrapeCall({
    payload: { url: 'https://api.judge.me/api/v1/widgets/product_review?shop_domain=x.myshopify.com&api_token=JDM_SECRET_999&external_id=123', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({ product: { title: 'Widget Pro', average_rating: 4.7, review_count: 12 }, reviews: [{ id: 1, rating: 5, title: 'Great', body: 'Works nicely.', reviewer_name: 'Lee' }] }),
          }],
        }),
      };
    },
  });
  assert.equal(jdmScrape.status, 200);
  const jdmAltMd = String((jdmScrape.body.metadata as { alternateMarkdownUrl?: string } | undefined)?.alternateMarkdownUrl ?? '');
  assert.equal(jdmAltMd.includes('JDM_SECRET_999'), false, 'api_token must be scrubbed from alternateMarkdownUrl');
});

test('headless CMS keys read one document, never a list', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('headless-cms-delivery'), 'utf8'));

  // 1. Explicit opt-out (allowPageKeyTwins=false or EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false"): MUST NOT resolve twin; falls back cleanly to HTML/JSON-LD without leaking keys
  assert.equal(resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: false }), null);
  assert.equal(resolveSiteExtractorTwin(fx.inputUrl)?.id, 'headless-cms-delivery');
  const offDocUrl = 'https://www.sanity.io/docs/content-lake';
  const offHtml = '<!doctype html><html><head><title>Content Lake | Sanity</title><script id="page-key-config" type="application/json">{"provider":"sanity","apiKey":"sk_secret_59","endpoint":"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*[slug.current==%22content-lake%22][0]"}</script><script type="application/ld+json">{"@type":"TechArticle","headline":"Content Lake","articleBody":"<p>Sanity Content Lake HTML fallback.</p>"}</script></head><body><main><h1>Content Lake</h1><p>Sanity Content Lake HTML fallback.</p></main></body></html>';
  let offTwinCalls = 0;
  const offScrape = await executeScrapeCall({
    payload: { url: offDocUrl, formats: ['markdown'], allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, rawReq) => {
      const req = JSON.parse(rawReq);
      if (String(req.requests[0].url).includes('apicdn.sanity.io')) offTwinCalls++;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'san-off', url: offDocUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: offHtml }],
        }),
      };
    },
  });
  assert.equal(offTwinCalls, 0);
  assert.equal(offScrape.status, 200);
  assert.ok(String(offScrape.body.markdown).includes('Sanity Content Lake HTML fallback.'));
  assert.equal(String(offScrape.body.markdown).includes('sk_secret_59'), false);

  let envOffTwinCalls = 0;
  const envOffScrape = await executeScrapeCall({
    payload: { url: offDocUrl, formats: ['markdown'], discoverLlmsTxt: false },
    env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' },
    executeHubFetch: async (_t, rawReq) => {
      const req = JSON.parse(rawReq);
      if (String(req.requests[0].url).includes('apicdn.sanity.io')) envOffTwinCalls++;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'san-env-off', url: offDocUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: offHtml }],
        }),
      };
    },
  });
  assert.equal(envOffTwinCalls, 0);
  assert.equal(envOffScrape.status, 200);
  assert.ok(String(envOffScrape.body.markdown).includes('Sanity Content Lake HTML fallback.'));

  // 2. Opted in (allowPageKeyTwins=true): single-page doc resolves, bulk lists rejected, Rule 7 cross-origin blocked
  const onTwin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: true });
  assert.ok(onTwin);
  assert.equal(onTwin.id, 'headless-cms-delivery');
  assert.equal(onTwin.requiresPageKeyOptIn, true);

  for (const bulkUrl of [
    'https://cdn.contentful.com/spaces/s1/environments/master/entries?access_token=tok',
    'https://api.storyblok.com/v2/cdn/stories?token=tok',
    'https://cdn.builder.io/api/v3/content/docs?apiKey=tok',
    'https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D',
    'https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%20%26%26%20tags%5B0%5D%3D%3D%22news%22%5D',
    'https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D%5B0..50%5D%7Btitle%2Cbody%5B0%5D%7D',
    'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D',
    'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D&pageSize=10',
    'https://cms.example.com/api/articles',
    'https://shop.example.com/api/2024-01/graphql.json',
    'https://api.example.com/api/v5/users',
  ]) {
    assert.equal(resolveSiteExtractorTwin(bulkUrl, { allowPageKeyTwins: true }), null, `Bulk/non-CMS URL must be rejected: ${bulkUrl}`);
  }

  // Prismic UID / pageSize=1 and Strapi single-doc routes still resolve when allowPageKeyTwins=true
  assert.equal(
    resolveSiteExtractorTwin(
      'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.uid%2C%22hello%22)%5D%5D',
      { allowPageKeyTwins: true },
    )?.id,
    'headless-cms-delivery',
  );
  assert.equal(
    resolveSiteExtractorTwin(
      'https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D&pageSize=1',
      { allowPageKeyTwins: true },
    )?.id,
    'headless-cms-delivery',
  );
  assert.equal(
    resolveSiteExtractorTwin('https://cms.example.com/api/articles/42', { allowPageKeyTwins: true })?.id,
    'headless-cms-delivery',
  );

  // Non-CMS GraphQL endpoint + {"data":{"shop":...}} payload MUST NOT be hijacked or mislabeled as Strapi
  const gqlScrape = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/api/2024-01/graphql.json', formats: ['markdown'], discoverLlmsTxt: false, allowPageKeyTwins: true },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{
          id: 'gql',
          url: 'https://shop.example.com/api/2024-01/graphql.json',
          outcome: 'ok',
          status: 200,
          contentType: 'application/json',
          body: '{"data":{"shop":{"name":"MyShop","description":"Storefront GraphQL"}}}',
        }],
      }),
    }),
  });
  assert.notEqual(gqlScrape.body.extractorId, 'headless-cms-delivery');

  // Cross-domain companion MUST be blocked under Rule 7 even with allowPageKeyTwins=true
  assert.equal(discoverPlatformCompanionTwin({ rawHtml: offHtml, pageUrl: offDocUrl, allowPageKeyTwins: true }).matched, false);
  // Secret query parameter scrubbed cleanly
  assert.equal(scrubTwinUrlSecrets('https://cdn.builder.io/api/v3/content/docs/123?apiKey=secret123').includes('secret123'), false);
});

test('Brightcove videos use the player\'s key only when allowed', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('brightcove'), 'utf8')) as AdapterFixture;
  const playerUrl = 'https://players.brightcove.net/1752604059001/default_default/index.html?videoId=4093643993001';

  // Explicit opt-out (allowPageKeyTwins=false): edge.api.brightcove.com twin is disabled, players.brightcove.net falls back cleanly to brightcove_html
  assert.equal(resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: false }), null);
  const defaultTwin = resolveSiteExtractorTwin(fx.inputUrl);
  assert.equal(defaultTwin?.id, 'brightcove');
  assert.equal(defaultTwin?.requiresPageKeyOptIn, true);
  const offRes = await executeScrapeCall({
    payload: { url: playerUrl, allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'bc-html',
            url: playerUrl,
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>Tiger Clip</title><meta property="og:title" content="Tiger Clip"><meta property="og:description" content="Player HTML fallback description."></head><body><video-js data-account="1752604059001" data-video-id="4093643993001"></video-js></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(offRes.status, 200);
  assert.equal(offRes.body.extractorId, 'brightcove');
  assert.ok(String(offRes.body.markdown).includes('4093643993001'));

  // Opted-in ON: Playback API resolves and extracts with RequestTracer edgefetch.adapter_id
  const onTwin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: true });
  assert.equal(onTwin?.id, 'brightcove');
  assert.equal(onTwin?.requiresPageKeyOptIn, true);

  const onTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let onRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await onTracer.withSpan('edgefetch.scrape', async () => {
    onRes = await executeScrapeCall({
      payload: { url: fx.inputUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      tracer: onTracer,
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'bc-api', url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
        }),
      }),
    });
  });
  assert.equal(onRes.status, 200);
  assert.equal(onRes.body.extractorId, 'brightcove');
  assert.ok(String(onRes.body.markdown).includes('Tiger Conservation Clip'));
  assert.equal(
    onTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'brightcove',
  );
});
