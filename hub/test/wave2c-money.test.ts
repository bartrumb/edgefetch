import { fakeNodeFetch, resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { parseDocument } from 'yaml';
import { discoverManifestFiles, validateManifestSet } from '../scripts/compile-manifests.mjs';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createApiKeyVaultStore, type StoredUserApiKeyRow } from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import {
  validateCallRobotsPolicy,
} from '../src/overflow';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const CATEGORY_J_IDS = [
  'fec',
  'senate-lda',
  'sam-gov',
  'grants-gov',
  'fpds-sam-contract-awards',
  'treasury-fiscal-data',
  'propublica-nonprofits',
  'irs-teos',
  'fdic-bankfind',
  'ncua-credit-unions',
  'finra-brokercheck',
  'cfpb-complaints',
  'opencorporates',
  'state-sos-business',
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

test('Wave 2C Category J: All 14 manifests & fixtures pass schema validation and telemetry parity', () => {
  const entries = discoverManifestFiles(resolve('..'))
    .map((item) => {
      const doc = parseDocument(readFileSync(item.fullPath, 'utf8'), {
        maxAliasCount: 0,
        merge: false,
        uniqueKeys: true,
        schema: 'core',
      });
      assert.equal(doc.errors.length, 0, `${item.label} YAML syntax error`);
      const obj = doc.toJS({ maxAliasCount: 0 });
      return {
        obj,
        label: item.label,
        layout: item.layout,
        expectedCategory: item.expectedCategory,
        expectedId: item.expectedId,
      };
    })
    .sort((a, b) => `${String(a.obj?.id ?? a.label)}.yaml`.localeCompare(`${String(b.obj?.id ?? b.label)}.yaml`));
  validateManifestSet(entries);

  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of CATEGORY_J_IDS) {
    assert.ok(registered.has(id), `Missing compiled manifest: ${id}`);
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

    const fxPath = resolveAdapterFixturePath(id);
    assert.ok(existsSync(fxPath), `Missing adapter fixture: ${fxPath}`);
    const fx = JSON.parse(readFileSync(fxPath, 'utf8')) as {
      adapterId: string;
      negativeCases: Array<{ name: string }>;
    };
    assert.equal(fx.adapterId, id);
    assert.ok(Array.isArray(fx.negativeCases) && fx.negativeCases.length >= 4, `${id} fixture needs >= 4 negativeCases`);
  }
});

test('Wave 2C Category J: Collision-free #75 sam-gov vs #77 fpds-sam-contract-awards routing', () => {
  const samOpp = resolveSiteExtractorTwin('https://sam.gov/opp/sam-opp-75001/view');
  assert.equal(samOpp?.id, 'sam-gov');
  assert.equal(samOpp?.fetchUrl, 'https://api.sam.gov/opportunities/v2/search?noticeid=sam-opp-75001');

  const samDirect = resolveSiteExtractorTwin('https://api.sam.gov/opportunities/v2/search?limit=1');
  assert.equal(samDirect?.id, 'sam-gov');

  const samAwards = resolveSiteExtractorTwin('https://api.sam.gov/contract-awards/v1/search?limit=1');
  assert.equal(samAwards?.id, 'fpds-sam-contract-awards');
  assert.equal(samAwards?.authMode, 'key');

  const fpdsAtom = resolveSiteExtractorTwin('https://www.fpds.gov/ezsearch/FEEDS/ATOM?FEEDNAME=PUBLIC&q=LAST_MOD_DATE:[2026/06/25,2026/06/26]');
  assert.equal(fpdsAtom?.id, 'fpds-sam-contract-awards');
  assert.equal(fpdsAtom?.authMode, 'pub');
});

test('Wave 2C Category J: #83 finra-brokercheck pub twin API resolution & #82/#86 strict robots enforcement', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  assert.equal(classifyDetectOnly('https://brokercheck.finra.org/individual/summary/810315'), null);
  const finraTwin = resolveSiteExtractorTwin('https://brokercheck.finra.org/individual/summary/810315');
  assert.equal(finraTwin?.id, 'finra-brokercheck');
  assert.equal(finraTwin?.authMode, 'pub');
  assert.equal(finraTwin?.fetchUrl, 'https://api.brokercheck.finra.org/search/individual/810315');

  const finraFirmTwin = resolveSiteExtractorTwin('https://brokercheck.finra.org/firm/summary/79');
  assert.equal(finraFirmTwin?.id, 'finra-brokercheck');
  assert.equal(finraFirmTwin?.fetchUrl, 'https://api.brokercheck.finra.org/search/firm/79');

  const finraFx = JSON.parse(readFileSync(resolveAdapterFixturePath('finra-brokercheck'), 'utf8')) as {
    inputUrl: string;
    expectedFetchUrl: string;
    mockPayload: string;
    expectMarkdownIncludes: string[];
    negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
  };
  const finraRes = await executeScrapeCall({
    payload: { url: finraFx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      assert.equal(req.url, finraFx.expectedFetchUrl);
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'application/json', body: finraFx.mockPayload }],
        }),
      };
    },
  });
  assert.equal(finraRes.status, 200);
  assert.equal(finraRes.body.extractorId, 'finra-brokercheck');
  for (const needle of finraFx.expectMarkdownIncludes) {
    assert.ok(String(finraRes.body.markdown).includes(needle), `finra missing ${needle}`);
  }
  for (const nc of finraFx.negativeCases) {
    const negRes = await executeScrapeCall({
      payload: { url: finraFx.inputUrl, discoverLlmsTxt: false, noCache: true },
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
              contentType: nc.payload.trimStart().startsWith('<') ? 'text/html' : 'application/json',
              body: nc.payload,
            }],
          }),
        };
      },
    });
    assert.notEqual(negRes.body.contentState, 'active', `finra:${nc.name} must not return active`);
  }

  const ldaPol = resolveAdapterPolicyForUrl('https://lda.gov/api/v1/filings/1/');
  assert.equal(ldaPol.minIntervalMs, 4000);
  assert.equal(ldaPol.strictRobots, true);

  const sosPol = resolveAdapterPolicyForUrl('https://comptroller.texas.gov/taxes/franchise/account-status/search');
  assert.equal(sosPol.strictRobots, true);
  assert.equal(sosPol.minIntervalMs, 2000);
  assert.equal(sosPol.maxConcurrent, 1);

  const ncuaBypass = validateCallRobotsPolicy(
    JSON.stringify({
      options: { respectRobots: false },
      requests: [{ id: 'n1', url: 'https://mapping.ncua.gov/CreditUnionDetails/60006', kind: 'page' }],
    }),
    ['mapping.ncua.gov'],
  );
  assert.equal(ncuaBypass.ok, false);

  let ncuaOriginHits = 0;
  const ncuaBlocked = await fakeNodeFetch(
    JSON.stringify({
      maxSeconds: 5,
      requests: [{ id: 'n2', url: 'https://mapping.ncua.gov/CreditUnionDetails/60006', kind: 'page' }],
    }),
    'EdgeFetchTest/1.0',
    'hub.example',
    {
      fetchFn: async (u) => {
        if (String(u).endsWith('/robots.txt')) {
          return new Response('User-agent: *\nDisallow: /\n', { status: 200 });
        }
        ncuaOriginHits++;
        return new Response('<html></html>', { status: 200 });
      },
    },
  );
  assert.equal(ncuaBlocked.status, 200);
  const ncuaBody = (await ncuaBlocked.json()) as { results?: Array<{ outcome?: string }> };
  assert.equal(ncuaBody.results?.[0]?.outcome, 'skip');
  assert.equal(ncuaOriginHits, 0);
});

test('Wave 2C Category J: #73 fec & #85 opencorporates API key resolution, HTML fallback, and secret zero-leak', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2c_money_master_key_32_bytes_long';
  const vaultRows = new Map<string, StoredUserApiKeyRow>();
  const apiKeyVaultStore = createApiKeyVaultStore({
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
  await apiKeyVaultStore.setApiKey({
    userId: 'userA',
    provider: 'api-data-gov',
    apiKey: 'fec_vault_secret_8899',
    vaultMasterKey: masterKey,
  });

  // 1. OpenCorporates direct API without key -> 422 key_required
  const ocNoKey = await executeScrapeCall({
    payload: { url: 'https://api.opencorporates.com/v0.4/companies/us_de/3857729', discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket },
    userId: 'userB',
    executeHubFetch: async () => {
      throw new Error('must not fetch unauthenticated OpenCorporates API');
    },
  });
  assert.equal(ocNoKey.status, 422);
  assert.equal(ocNoKey.body.error, 'key_required');

  // 2. OpenCorporates web URL without key -> falls back cleanly to opencorporates_html
  const ocHtmlRes = await executeScrapeCall({
    payload: { url: 'https://opencorporates.com/companies/us_de/3857729', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket },
    userId: 'userB',
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'oc1',
            url: 'https://opencorporates.com/companies/us_de/3857729',
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: '<!doctype html><html><body><h1>DEMO CORPS HOLDINGS, LLC</h1><dl class="attributes"><dt>Company Number</dt><dd>3857729</dd><dt>Status</dt><dd>Active</dd><dt>Officers</dt><dd><a href="/users/sign_in">Please log in to see this data</a></dd></dl></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(ocHtmlRes.status, 200);
  assert.equal(ocHtmlRes.body.extractorId, 'opencorporates');
  assert.ok(String(ocHtmlRes.body.markdown).includes('3857729'));
  assert.equal(String(ocHtmlRes.body.markdown).includes('Please log in'), false);

  // 3. FEC with Vault key -> X-Api-Key injected, private cache, zero secret leaks
  const fecFetch: typeof fetch = async (input, init) => {
    const u = String(input);
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    const hdrs = new Headers(init?.headers);
    assert.equal(hdrs.get('x-api-key'), 'fec_vault_secret_8899');
    return new Response(
      JSON.stringify({
        results: [{ candidate_id: 'S8FL00216', name: 'BARTLETT, HAMILTON ALLEN SMITH', party_full: 'DEMOCRATIC PARTY', office_full: 'Senate', state: 'FL' }],
      }),
      { status: 200, headers: { 'content-type': 'application/json' } },
    );
  };
  const fecRes = await executeScrapeCall({
    payload: { url: 'https://www.fec.gov/data/candidate/S8FL00216/', discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: fecFetch } as never,
    userId: 'userA',
    apiKeyVaultStore,
    executeHubFetch: async () => {
      throw new Error('should use fetchWithOfficialApiKey');
    },
  });
  assert.equal(fecRes.status, 200);
  assert.equal(fecRes.body.visibility, 'private');
  assert.equal(fecRes.body.extractorId, 'fec');
  assert.equal(JSON.stringify(fecRes.body).includes('fec_vault_secret_8899'), false);

  // Verify Grants.gov POST twin & HTML negative rejection
  const grantsTwin = resolveSiteExtractorTwin('https://www.grants.gov/search-results-detail/357601');
  assert.equal(grantsTwin?.method, 'POST');
  assert.equal(grantsTwin?.requestBody, '{"opportunityId":357601}');

  const akamaiIrs = postExtractHtml(
    '<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>errors.edgesuite.net</p></body></html>',
    'https://apps.irs.gov/app/eos/',
    '',
  );
  assert.notEqual(akamaiIrs?.extractorId, 'irs-teos');
});

test('Wave 2C Category J: RequestTracer edgefetch.adapter_id on #83 finra-brokercheck, #76 grants-gov POST extract, and #73 fec HTML fallback vs keyed extract', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #83 finra-brokercheck pub twin emits edgefetch.adapter_id in both executeScrapeCall and executeExtractCall
  const finraFx = JSON.parse(readFileSync(resolveAdapterFixturePath('finra-brokercheck'), 'utf8')) as {
    inputUrl: string;
    expectedFetchUrl: string;
    mockPayload: string;
  };
  const finraScrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  await finraScrapeTracer.withSpan('edgefetch.scrape', async () => {
    const res = await executeScrapeCall({
      payload: { url: finraFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      tracer: finraScrapeTracer,
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: finraFx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: finraFx.mockPayload }],
          }),
        };
      },
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.extractorId, 'finra-brokercheck');
  });
  assert.equal(
    finraScrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'finra-brokercheck',
  );

  const finraExtractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  await finraExtractTracer.withSpan('edgefetch.extract', async () => {
    const res = await executeExtractCall({
      payload: { urls: [finraFx.inputUrl], noCache: true },
      env: {},
      tracer: finraExtractTracer,
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: finraFx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: finraFx.mockPayload }],
          }),
        };
      },
    });
    assert.equal(res.status, 200);
  });
  assert.equal(
    finraExtractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'finra-brokercheck',
  );

  // 2. #76 grants-gov in executeExtractCall forwards POST + contentType + requestBody and emits edgefetch.adapter_id = 'grants-gov'
  const grantsFx = JSON.parse(readFileSync(resolveAdapterFixturePath('grants-gov'), 'utf8'));
  const grantsExtractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let seenGrantsReq: Record<string, unknown> | undefined;
  let grantsExtractRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await grantsExtractTracer.withSpan('edgefetch.extract', async () => {
    grantsExtractRes = await executeExtractCall({
      payload: { urls: ['https://www.grants.gov/search-results-detail/357601'] },
      env: {},
      tracer: grantsExtractTracer,
      executeHubFetch: async (_target, body) => {
        const parsed = JSON.parse(body) as { requests?: Array<Record<string, unknown>> };
        seenGrantsReq = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: String(seenGrantsReq?.id ?? 'ext-1'),
                url: 'https://api.grants.gov/v1/api/fetchOpportunity',
                outcome: 'ok',
                status: 200,
                contentType: 'application/json',
                body: grantsFx.mockPayload,
              },
            ],
          }),
        };
      },
    });
  });
  assert.equal(grantsExtractRes.status, 200);
  assert.equal(seenGrantsReq?.url, 'https://api.grants.gov/v1/api/fetchOpportunity');
  assert.equal(seenGrantsReq?.method, 'POST');
  assert.equal(seenGrantsReq?.contentType, 'application/json');
  assert.equal(seenGrantsReq?.requestBody, '{"opportunityId":357601}');
  assert.equal(
    grantsExtractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'grants-gov',
  );

  // 3. #73 fec HTML->API twin falls back to HTML when unconfigured (not key_required), while direct api.open.fec.gov returns 422 key_required
  const fecDirectNoKeyTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  await fecDirectNoKeyTracer.withSpan('edgefetch.scrape', async () => {
    const res = await executeScrapeCall({
      payload: { url: 'https://api.open.fec.gov/v1/candidate/S8FL00216/', discoverLlmsTxt: false },
      env: {},
      tracer: fecDirectNoKeyTracer,
      executeHubFetch: async () => {
        throw new Error('unconfigured direct OpenFEC API must not call executeHubFetch');
      },
    });
    assert.equal(res.status, 422);
    assert.equal(res.body.error, 'key_required');
  });
  assert.equal(
    fecDirectNoKeyTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'fec',
  );

  const fecHtmlUrlsSeen: string[] = [];
  const fecHtmlFallbackRes = await executeExtractCall({
    payload: { urls: ['https://www.fec.gov/data/candidate/S8FL00216/'] },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      fecHtmlUrlsSeen.push(req.url);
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
              body: '<!doctype html><html><head><title>BARTLETT, HAMILTON ALLEN SMITH - FEC</title></head><body><main><h1>BARTLETT, HAMILTON ALLEN SMITH</h1><p>Candidate ID: S8FL00216 | Senate | FL</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(fecHtmlFallbackRes.status, 200);
  assert.deepEqual(fecHtmlUrlsSeen, ['https://www.fec.gov/data/candidate/S8FL00216/']);

  // 4. #73 fec with caller apiKeys in executeExtractCall injects X-Api-Key via fetchWithOfficialApiKey & emits zero secret leak
  const fecKeyedTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let fecKeyedRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await fecKeyedTracer.withSpan('edgefetch.extract', async () => {
    fecKeyedRes = await executeExtractCall({
      payload: {
        urls: ['https://www.fec.gov/data/candidate/S8FL00216/'],
        apiKeys: { 'api-data-gov': 'fec_extract_secret_7766' },
      },
      env: {
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          assert.equal(new Headers(init?.headers).get('x-api-key'), 'fec_extract_secret_7766');
          return new Response(
            JSON.stringify({
              results: [{ candidate_id: 'S8FL00216', name: 'BARTLETT, HAMILTON ALLEN SMITH', party_full: 'DEMOCRATIC PARTY', office_full: 'Senate', state: 'FL' }],
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      tracer: fecKeyedTracer,
      executeHubFetch: async () => {
        throw new Error('keyed fec extract must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(fecKeyedRes.status, 200);
  assert.equal(fecKeyedRes.body.visibility, 'private');
  assert.equal(JSON.stringify(fecKeyedRes.body).includes('fec_extract_secret_7766'), false);
  const fecSpans = fecKeyedTracer.getRecordedSpans();
  assert.equal(JSON.stringify(fecSpans).includes('fec_extract_secret_7766'), false);
  assert.equal(fecSpans.find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], 'fec');
});
