import { fakeNodeFetch, resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createApiKeyVaultStore, type StoredUserApiKeyRow } from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';

import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

const WAVE2C_LAW_IDS = [
  'congress-gov',
  'regulations-gov',
  'courtlistener',
  'pacer-case-locator',
  'supremecourt-gov',
  'uscode-house',
  'ecfr',
  'state-legislatures',
  'municode',
  'ecode360-general-code',
  'american-legal-publishing',
  'state-court-portals',
];

function createMemoryR2Bucket() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        body: new ReadableStream({
          start(c) {
            c.enqueue(new TextEncoder().encode(hit.body));
            c.close();
          },
        }),
        text: async () => hit.body,
        json: async () => JSON.parse(hit.body),
      };
    },
    async put(key: string, value: string | ArrayBuffer | ArrayBufferView, opts?: { customMetadata?: Record<string, string> }) {
      const body =
        typeof value === 'string'
          ? value
          : new TextDecoder().decode(value instanceof ArrayBuffer ? value : value.buffer);
      objects.set(key, { body, customMetadata: opts?.customMetadata });
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket & { objects: Map<string, { body: string; customMetadata?: Record<string, string> }> };
}

function createMemoryVaultStore() {
  const vaultRows = new Map<string, StoredUserApiKeyRow>();
  return createApiKeyVaultStore({
    getEncryptedRow(userId, provider) {
      return vaultRows.get(`${userId}:${provider}`) ?? null;
    },
    putEncryptedRow(row) {
      vaultRows.set(`${row.userId}:${row.provider}`, row);
    },
    listUserKeys(userId) {
      return [...vaultRows.values()]
        .filter((r) => r.userId === userId)
        .map((r) => ({
          provider: r.provider,
          keyHint: r.keyHint,
          secretVersion: r.secretVersion,
          createdAt: r.createdAt,
          updatedAt: r.updatedAt,
        }));
    },
    deleteUserKey(userId, provider) {
      return vaultRows.delete(`${userId}:${provider}`);
    },
  });
}

test('Wave 2C Category I: All 12 Federal Law & Courts adapters registered with Rule 7 allowlists intact', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2C_LAW_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2C Category I manifest: ${id}`);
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
      `Missing telemetry/src/index.ts entry: ${id}`,
    );
  }

  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  for (const forbidden of [
    'ecf.*.uscourts.gov',
    '*.tylerhost.net',
    '*.tylertech.cloud',
    'odysseyportal.*',
    'publicaccess.courts.*',
    'pluralpolicy.com',
    'unblock.federalregister.gov',
  ]) {
    assert.equal(compileSrc.includes(`'${forbidden}'`), false, `Rule 7 violation: ${forbidden} must not be added to allowlists`);
  }
});

test('Wave 2C Category I: #64 PACER & #72 State Court Portals upgraded to auth_mode=html with login_wall & WAF detection', async () => {
  resetIsolateBudgetForTests();

  const pacerPol = resolveAdapterPolicyForUrl('https://pacer.uscourts.gov/find-case');
  assert.equal(pacerPol.strictRobots, true);
  assert.ok((pacerPol.minIntervalMs ?? 0) >= 1500);

  const scPol = resolveAdapterPolicyForUrl('https://www.txcourts.gov/supreme/orders-opinions/');
  assert.equal(scPol.strictRobots, true);
  assert.ok((scPol.minIntervalMs ?? 0) >= 2000);
  assert.equal(scPol.maxConcurrent, 1);

  for (const u of [
    'https://pcl.uscourts.gov/pcl/index.jsf',
    'https://pacer.uscourts.gov/',
    'https://ecf.nysd.uscourts.gov/cgi-bin/login.pl',
    'https://research.txcourts.gov/CourtRecordsSearch/#!/home',
  ]) {
    assert.equal(classifyDetectOnly(u), null, `Retired classifyDetectOnly must return null for ${u}`);
  }

  for (const slug of ['pacer-case-locator', 'state-court-portals'] as const) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
      inputUrl: string;
      mockPayload: string;
      expectMarkdownIncludes: string[];
      negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
    };
    const res = await executeScrapeCall({
      payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
          }),
        };
      },
    });
    assert.equal(res.status, 200, `${slug} public scrape failed`);
    assert.equal(res.body.extractorId, slug);
    assert.equal(res.body.contentState, 'active');
    for (const needle of fx.expectMarkdownIncludes) {
      assert.ok(String(res.body.markdown).includes(needle), `${slug} missing ${needle}`);
    }

    for (const nc of fx.negativeCases) {
      const negRes = await executeScrapeCall({
        payload: { url: nc.finalUrl || fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{
                id: req.id,
                url: req.url,
                finalUrl: nc.finalUrl || req.url,
                outcome: 'ok',
                status: nc.status ?? 200,
                contentType: 'text/html',
                body: nc.payload,
              }],
            }),
          };
        },
      });
      assert.notEqual(negRes.body.contentState, 'active', `${slug}:${nc.name} must not return active`);
      if (nc.name === 'pacer-login-wall') {
        assert.equal(negRes.body.contentState, 'login_wall', 'PACER login gate must classify as login_wall');
      }
    }
  }
});

test('Wave 2C Category I: #67 eCFR enforces robots.txt disallow on /full/* & /content/*, rejects cross-origin redirect, and extracts allowed routes', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const ecfrPol = resolveAdapterPolicyForUrl('https://www.ecfr.gov/api/versioner/v1/titles.json');
  assert.equal(ecfrPol.strictRobots, true);

  assert.equal(
    resolveSiteExtractorTwin('https://www.ecfr.gov/api/versioner/v1/full/2025-01-01/title-16.xml'),
    null,
    'disallowed /api/versioner/v1/full/* must never resolve a twin',
  );
  const currentTwin = resolveSiteExtractorTwin('https://www.ecfr.gov/current/title-16/chapter-II/subchapter-C/part-1512');
  assert.ok(currentTwin);
  assert.equal(currentTwin.fetchUrl, 'https://www.ecfr.gov/api/search/v1/results?hierarchy%5Btitle%5D=16&hierarchy%5Bpart%5D=1512&date=current&order=hierarchy&per_page=100');
  assert.equal(
    isTrustedTwinRedirectUrl('ecfr', 'https://www.ecfr.gov/api/versioner/v1/titles.json', {
      finalUrl: 'https://unblock.federalregister.gov/',
    }),
    false,
    'cross-origin redirect to unblock.federalregister.gov must be rejected',
  );

  let originHits = 0;
  const robotsBody = [
    'User-agent: *',
    'Disallow: /api/versioner/v1/full/',
    'Disallow: /api/renderer/v1/content/',
  ].join('\n');

  const blockedRes = await fakeNodeFetch(
    JSON.stringify({
      maxSeconds: 5,
      requests: [{ id: 'full-1', url: 'https://www.ecfr.gov/api/versioner/v1/full/2025-01-01/title-16.xml', kind: 'page' }],
    }),
    'EdgeFetchTest/1.0',
    'hub.example',
    {
      fetchFn: async (u) => {
        if (String(u).endsWith('/robots.txt')) {
          return new Response(robotsBody, { status: 200 });
        }
        originHits++;
        return new Response('<xml/>', { status: 200 });
      },
    },
  );
  assert.equal(blockedRes.status, 200);
  const blockedJson = (await blockedRes.json()) as { results?: Array<{ outcome?: string }> };
  assert.equal(blockedJson.results?.[0]?.outcome, 'skip');
  assert.equal(originHits, 0);

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('ecfr'), 'utf8'));
  const scrapeRes = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'ecfr-1', url: fx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
      }),
    }),
  });
  assert.equal(scrapeRes.status, 200);
  assert.equal(scrapeRes.body.extractorId, 'ecfr');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(String(scrapeRes.body.markdown).includes(needle), `ecfr missing ${needle}`);
  }
});

test('Wave 2C Category I: #61 Congress, #62 Regulations, #63 CourtListener, #68 State Legislatures key isolation, LegiScan ?key= vs OpenStates X-API-KEY & zero-leak', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const congPol = resolveAdapterPolicyForUrl('https://api.congress.gov/v3/bill/118/hr/815?format=json');
  assert.ok(congPol.minIntervalMs >= 2000, 'congress-gov must enforce min_interval_ms >= 2000');

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2c_law_test_master_key_32_chars!';
  const vault = createMemoryVaultStore();

  await vault.setApiKey({ userId: 'userA', provider: 'congress-gov', apiKey: 'datagov_secret_A_1111', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'courtlistener', apiKey: 'cl_secret_A_2222', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'state-legislatures', apiKey: 'os_secret_A_3333', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'legiscan', apiKey: 'ls_secret_A_4444', vaultMasterKey: masterKey });

  // 1. Unconfigured userB hits direct APIs -> 422 key_required
  for (const apiUrl of [
    'https://api.congress.gov/v3/bill/118/hr/815?format=json',
    'https://api.regulations.gov/v4/documents/FTC-2023-0007-0001',
    'https://www.courtlistener.com/api/rest/v4/clusters/108713/',
    'https://v3.openstates.org/bills/tx/89/HB%201',
    'https://api.legiscan.com/?op=getBill&id=1167968',
  ]) {
    const unconf = await executeScrapeCall({
      payload: { url: apiUrl, discoverLlmsTxt: false },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey },
      userId: 'userB',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        throw new Error(`should not hit origin for unconfigured ${apiUrl}`);
      },
    });
    assert.equal(unconf.status, 422, `Expected 422 key_required for ${apiUrl}`);
    assert.equal(unconf.body.error, 'key_required');
  }

  // 2. User A Congress.gov twin -> X-Api-Key header, private cache, zero secret leaks
  const congFx = JSON.parse(readFileSync(resolveAdapterFixturePath('congress-gov'), 'utf8'));
  const congRes = await executeScrapeCall({
    payload: { url: congFx.inputUrl, maxAgeMs: 600_000, discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      API_KEY_VAULT_MASTER_KEY: masterKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const headers = new Headers(init?.headers);
        assert.equal(headers.get('X-Api-Key'), 'datagov_secret_A_1111');
        return new Response(congFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch,
    } as never,
    userId: 'userA',
    apiKeyVaultStore: vault,
  });
  assert.equal(congRes.status, 200);
  assert.equal(congRes.body.visibility, 'private');
  assert.equal(congRes.body.extractorId, 'congress-gov');
  assert.equal(JSON.stringify(congRes.body).includes('datagov_secret_A_1111'), false);

  // User B misses User A's private cache
  const congMissB = await executeScrapeCall({
    payload: { url: 'https://api.congress.gov/v3/bill/118/hr/815?format=json', maxAgeMs: 600_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey },
    userId: 'userB',
    apiKeyVaultStore: vault,
    executeHubFetch: async () => {
      throw new Error('userB must not hit userA private cache');
    },
  });
  assert.equal(congMissB.status, 422);

  // 3. #68 OpenStates uses X-API-KEY header while LegiScan uses ?key= query parameter
  const osRes = await executeScrapeCall({
    payload: { url: 'https://v3.openstates.org/bills/tx/89/HB%201', discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      API_KEY_VAULT_MASTER_KEY: masterKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('', { status: 404 });
        const headers = new Headers(init?.headers);
        assert.equal(headers.get('X-API-KEY'), 'os_secret_A_3333');
        assert.equal(u.includes('key='), false);
        return new Response(
          JSON.stringify({ id: 'ocd-bill/1', session: '89', jurisdiction: { name: 'Texas' }, identifier: 'HB 1', title: 'Appropriations' }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    userId: 'userA',
    apiKeyVaultStore: vault,
  });
  assert.equal(osRes.status, 200);
  assert.equal(JSON.stringify(osRes.body).includes('os_secret_A_3333'), false);

  const lsRes = await executeScrapeCall({
    payload: { url: 'https://api.legiscan.com/?op=getBill&id=1167968', discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      API_KEY_VAULT_MASTER_KEY: masterKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('', { status: 404 });
        const headers = new Headers(init?.headers);
        assert.equal(headers.get('X-API-KEY'), null);
        assert.ok(u.includes('key=ls_secret_A_4444'), `Expected ?key= on LegiScan URL, got ${u}`);
        return new Response(
          JSON.stringify({ status: 'OK', bill: { bill_id: 1167968, bill_number: 'HB1', state: 'TX', title: 'State Finance Bill' } }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    userId: 'userA',
    apiKeyVaultStore: vault,
  });
  assert.equal(lsRes.status, 200);
  assert.equal(lsRes.body.extractorId, 'state-legislatures');
  assert.equal(JSON.stringify(lsRes.body).includes('ls_secret_A_4444'), false);

  assert.equal(
    isTrustedTwinRedirectUrl('state-legislatures', 'https://openstates.org/tx/bills/89/HB1/', {
      finalUrl: 'https://pluralpolicy.com/app/legislative-tracking/bill/details/1',
    }),
    false,
    'cross-origin redirect to pluralpolicy.com must be rejected',
  );
});

test('Wave 2C Category I: #65 Supreme Court, #66 US Code, #69 Municode, #70 eCode360, #71 AmLegal HTML extraction & negative shells', async () => {
  resetIsolateBudgetForTests();

  const scPol = resolveAdapterPolicyForUrl('https://www.supremecourt.gov/opinions/slipopinion/24');
  assert.ok(scPol.minIntervalMs >= 1000);
  assert.equal(scPol.strictRobots, true);

  for (const slug of ['supremecourt-gov', 'uscode-house', 'municode', 'ecode360-general-code', 'american-legal-publishing']) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8'));
    const targetUrl = fx.expectedFetchUrl || fx.inputUrl;
    const cType = fx.mode === 'twin' ? 'application/json' : 'text/html';
    const res = await executeScrapeCall({
      payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: slug, url: targetUrl, outcome: 'ok', status: 200, contentType: cType, body: fx.mockPayload }],
        }),
      }),
    });
    assert.equal(res.status, 200, `${slug} failed`);
    assert.equal(res.body.extractorId, slug);
    for (const needle of fx.expectMarkdownIncludes as string[]) {
      assert.ok(String(res.body.markdown).includes(needle), `${slug} missing ${needle}`);
    }
  }

  // Negative shells must return null
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Page Not Found - US Code</title></head><body><div id="content"></div></body></html>',
      'https://uscode.house.gov/view.xhtml?req=missing',
      '',
    ),
    null,
  );
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Just a moment...</title></head><body><div class="cf-browser-verification">Checking browser</div></body></html>',
      'https://ecode360.com/NY0101',
      '',
    ),
    null,
  );
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Just a moment...</title></head><body><div class="cf-browser-verification">Checking browser</div></body></html>',
      'https://codelibrary.amlegal.com/codes/san_francisco/latest/overview',
      '',
    ),
    null,
  );
});

test('Wave 2C Category I: RequestTracer edgefetch.adapter_id on #64, #72, key_required (#61), LegiScan extract & zero secret leak', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #64 pacer-case-locator & #72 state-court-portals emit edgefetch.adapter_id in scrape & extract
  for (const slug of ['pacer-case-locator', 'state-court-portals'] as const) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
      inputUrl: string;
      mockPayload: string;
    };
    const scrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await scrapeTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: {},
        tracer: scrapeTracer,
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.extractorId, slug);
    });
    const scrapeSpan = scrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape');
    assert.equal(scrapeSpan?.attributes?.['edgefetch.adapter_id'], slug);

    const extractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await extractTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: {},
        tracer: extractTracer,
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200);
    });
    const extractSpan = extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract');
    assert.equal(extractSpan?.attributes?.['edgefetch.adapter_id'], slug);
  }

  // 2. #67 eCFR scrape & extract emit edgefetch.adapter_id = 'ecfr'
  const ecfrFx = JSON.parse(readFileSync(resolveAdapterFixturePath('ecfr'), 'utf8'));
  const ecfrTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  await ecfrTracer.withSpan('edgefetch.scrape', async () => {
    const res = await executeScrapeCall({
      payload: { url: ecfrFx.inputUrl, discoverLlmsTxt: false },
      env: {},
      tracer: ecfrTracer,
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'ecfr-trace', url: ecfrFx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: ecfrFx.mockPayload }],
        }),
      }),
    });
    assert.equal(res.status, 200);
  });
  assert.equal(ecfrTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], 'ecfr');

  // 3. #61 congress-gov unconfigured emits 422 key_required + edgefetch.adapter_id in both scrape & extract
  const congNoKeyTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  await congNoKeyTracer.withSpan('edgefetch.extract', async () => {
    const res = await executeExtractCall({
      payload: { urls: ['https://api.congress.gov/v3/bill/118/hr/815?format=json'] },
      env: {},
      tracer: congNoKeyTracer,
      executeHubFetch: async () => {
        throw new Error('unconfigured congress-gov extract must not call executeHubFetch');
      },
    });
    assert.equal(res.status, 422);
    assert.equal(res.body.error, 'key_required');
  });
  assert.equal(
    congNoKeyTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'congress-gov',
  );

  // 4. #68 state-legislatures (LegiScan) in executeExtractCall injects ?key= via Vault & emits zero secret leak in spans/body
  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2c_law_trace_master_key_32_ch!';
  const vault = createMemoryVaultStore();
  await vault.setApiKey({ userId: 'alice-law', provider: 'legiscan', apiKey: 'ls_trace_secret_9988', vaultMasterKey: masterKey });

  const lsExtractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let lsExtractRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await lsExtractTracer.withSpan('edgefetch.extract', async () => {
    lsExtractRes = await executeExtractCall({
      payload: { urls: ['https://api.legiscan.com/?op=getBill&id=1167968'] },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          assert.ok(u.includes('key=ls_trace_secret_9988'));
          return new Response(
            JSON.stringify({ status: 'OK', bill: { bill_id: 1167968, bill_number: 'HB1', state: 'TX', title: 'State Finance Bill' } }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'alice-law',
      apiKeyVaultStore: vault,
      tracer: lsExtractTracer,
      executeHubFetch: async () => {
        throw new Error('keyed legiscan extract must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(lsExtractRes.status, 200);
  assert.equal(lsExtractRes.body.visibility, 'private');
  assert.equal(JSON.stringify(lsExtractRes.body).includes('ls_trace_secret_9988'), false);
  const lsSpans = lsExtractTracer.getRecordedSpans();
  assert.equal(JSON.stringify(lsSpans).includes('ls_trace_secret_9988'), false);
  assert.equal(lsSpans.find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], 'state-legislatures');
});
