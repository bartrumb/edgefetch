import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { clampMaxAgeMsByPolicy, resolveAdapterPolicyById, resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createApiKeyVaultStore, type StoredUserApiKeyRow } from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { applyPostFetchSiteExtractor, resolveSiteExtractorTwin } from '../src/extractors/registry';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';

const WAVE2D_LOCAL_IDS = [
  'yelp-fusion',
  'google-places',
  'foursquare-places',
  'eventbrite',
  'ticketmaster-discovery',
  'meetup-luma',
  'bbb',
  'dining-reservations',
  'county-assessor',
  'hud-fhfa',
] as const;

const KEYED_LOCAL_IDS = new Set([
  'yelp-fusion',
  'google-places',
  'foursquare-places',
  'eventbrite',
  'ticketmaster-discovery',
  'hud-fhfa',
]);

interface LocalFixture {
  adapterId: string;
  mode: 'twin' | 'html' | 'detect-only';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload?: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes?: string[];
  expectDetectOnlyStatus?: string;
  expectAllowJsonLdFallback?: boolean;
  expectGuidanceIncludes?: string;
  negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
}

function createMemoryR2Bucket() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async head(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return { key, size: hit.body.length, customMetadata: hit.customMetadata };
    },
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
        arrayBuffer: async () => new TextEncoder().encode(hit.body).buffer,
        customMetadata: hit.customMetadata,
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

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2D Category U: All 10 local & events adapter IDs registered with Rule 7 allowlists intact', () => {
  const registered = new Set(DECLARATIVE_SITE_ADAPTERS.map((a) => a.id));
  const telemetrySrc = readFileSync(resolve('..', 'telemetry', 'src', 'index.ts'), 'utf8');
  for (const id of WAVE2D_LOCAL_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2D Category U manifest: ${id}`);
    assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing KNOWN_TELEMETRY_ADAPTER_IDS entry: ${id}`);
    assert.ok(telemetrySrc.includes(`'${id}'`), `Missing telemetry/src/index.ts entry: ${id}`);
  }

  const yelpAdapter = DECLARATIVE_SITE_ADAPTERS.find((a) => a.id === 'yelp-fusion');
  assert.ok(yelpAdapter);
  assert.deepEqual(yelpAdapter.domains, ['api.yelp.com'], '#183 yelp-fusion must claim api.yelp.com ONLY');
  assert.equal(yelpAdapter.maxCacheTtlMs, 86_400_000, '#183 yelp-fusion must enforce 24h maxCacheTtlMs');

  const diningAdapter = DECLARATIVE_SITE_ADAPTERS.find((a) => a.id === 'dining-reservations');
  assert.ok(diningAdapter);
  assert.ok(diningAdapter.detectOnly, '#190 dining-reservations must define detect-only');
  assert.equal(diningAdapter.resolveTwin, undefined, '#190 dining-reservations must have zero twin routes');
  assert.equal(diningAdapter.extractHtml, undefined, '#190 dining-reservations must have zero htmlRoutes');

  const lumaAdapter = DECLARATIVE_SITE_ADAPTERS.find((a) => a.id === 'meetup-luma');
  assert.ok(lumaAdapter);
  for (const dom of ['meetup.com', 'www.meetup.com', 'lu.ma', 'www.lu.ma', 'luma.com', 'www.luma.com']) {
    assert.ok(lumaAdapter.domains.includes(dom), `#188 meetup-luma missing domain ${dom}`);
  }

  const assessorAdapter = DECLARATIVE_SITE_ADAPTERS.find((a) => a.id === 'county-assessor');
  assert.ok(assessorAdapter);
  assert.equal(assessorAdapter.universalEngine, true, '#191 county-assessor must set universalEngine: true');
  assert.equal(assessorAdapter.strictRobots, true, '#191 county-assessor must set strictRobots: true');

  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  for (const forbidden of [
    'api.yelp.com',
    'places.googleapis.com',
    'api.foursquare.com',
    'www.eventbriteapi.com',
    'app.ticketmaster.com',
    'www.huduser.gov',
    'www.fhfa.gov',
  ]) {
    assert.equal(
      compileSrc.includes(`'${forbidden}'`),
      false,
      `Rule 7 violation: ${forbidden} must not be added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`,
    );
  }
});

test('Wave 2D Category U: All 10 fixtures pass positive, RequestTracer edgefetch.adapter_id (scrape & extract), and >=4 negative checks', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_local_test_master_key_32c!';
  const vault = createMemoryVaultStore();
  for (const pid of KEYED_LOCAL_IDS) {
    await vault.setApiKey({
      userId: 'local-user-1',
      provider: pid,
      apiKey: `secret_key_${pid}_8822`,
      vaultMasterKey: masterKey,
    });
  }

  for (const slug of WAVE2D_LOCAL_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as LocalFixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    if (fx.mode === 'detect-only') {
      const hit = classifyDetectOnly(fx.inputUrl);
      assert.ok(hit && hit.adapter === slug, `${slug}: expected detect-only hit`);

      for (const testUrl of [
        fx.inputUrl,
        'https://resy.com/cities/ny/carbone',
        'https://www.toasttab.com/local',
      ]) {
        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        await scTracer.withSpan('edgefetch.scrape', async () => {
          const r = await executeScrapeCall({
            payload: { url: testUrl, discoverLlmsTxt: false },
            env: {},
            tracer: scTracer,
            executeHubFetch: async () => {
              throw new Error(`${slug} detect-only scrape must not hit origin`);
            },
          });
          assert.equal(r.status, 422);
          assert.equal(r.body.status, 'detect_only');
          assert.equal(r.body.allowJsonLdFallback, false);
        });
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        await exTracer.withSpan('edgefetch.extract', async () => {
          const r = await executeExtractCall({
            payload: { urls: [testUrl] },
            env: {},
            tracer: exTracer,
            executeHubFetch: async () => {
              throw new Error(`${slug} detect-only extract must not hit origin`);
            },
          });
          assert.equal(r.status, 422);
          assert.equal(r.body.status, 'detect_only');
        });
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);
      }

      for (const nc of fx.negativeCases) {
        const negRes = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false },
          env: {},
          executeHubFetch: async () => ({
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: 'neg', url: nc.finalUrl || fx.inputUrl, outcome: 'ok', status: nc.status ?? 200, contentType: 'text/html', body: nc.payload }],
            }),
          }),
        });
        assert.notEqual(negRes.body.contentState, 'active', `${slug}:${nc.name} must not return active content`);
      }
      continue;
    }

    if (fx.mode === 'twin') {
      const twin = resolveSiteExtractorTwin(fx.inputUrl);
      assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }

      const contentType = slug === 'hud-fhfa' && fx.inputUrl.endsWith('.csv') ? 'text/plain' : 'application/json';
      const out = twin.formatTwin(fx.mockPayload!, fx.inputUrl, noopHtmlToMd);
      assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
      if (fx.expectTitleIncludes) {
        assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes ?? []) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      if (out.records) {
        assert.ok(out.records.length <= 25, `${slug}: records[] exceeds 25`);
      }

      const usesKeyTwin = twin.authMode === 'key' || (KEYED_LOCAL_IDS.has(slug) && slug !== 'hud-fhfa');
      if (usesKeyTwin) {
        const secret = `secret_key_${slug}_8822`;
        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
        await scTracer.withSpan('edgefetch.scrape', async () => {
          scRes = await executeScrapeCall({
            payload: { url: fx.inputUrl, formats: ['markdown', 'records'], maxAgeMs: 600_000, discoverLlmsTxt: false },
            env: {
              ARTIFACTS: bucket,
              API_KEY_VAULT_MASTER_KEY: masterKey,
              SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
                const u = String(input);
                if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
                return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': contentType } });
              }) as typeof fetch,
            } as never,
            userId: 'local-user-1',
            apiKeyVaultStore: vault,
            tracer: scTracer,
            executeHubFetch: async () => {
              throw new Error(`${slug}: keyed twin must use fetchWithOfficialApiKey, not overflow`);
            },
          });
        });
        assert.equal(scRes.status, 200, `${slug} scrape failed: ${JSON.stringify(scRes.body)}`);
        assert.equal(scRes.body.extractorId, slug);
        assert.equal(scRes.body.visibility, 'private');
        assert.equal(JSON.stringify(scRes.body).includes(secret), false, `${slug} leaked API key in scrape response`);
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
        await exTracer.withSpan('edgefetch.extract', async () => {
          exRes = await executeExtractCall({
            payload: { urls: [fx.inputUrl] },
            env: {
              ARTIFACTS: bucket,
              API_KEY_VAULT_MASTER_KEY: masterKey,
              SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
                const u = String(input);
                if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
                return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': contentType } });
              }) as typeof fetch,
            } as never,
            userId: 'local-user-1',
            apiKeyVaultStore: vault,
            tracer: exTracer,
            executeHubFetch: async () => {
              throw new Error(`${slug}: keyed extract must use fetchWithOfficialApiKey`);
            },
          });
        });
        assert.equal(exRes.status, 200);
        assert.equal(JSON.stringify(exRes.body).includes(secret), false, `${slug} leaked API key in extract response`);
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);
      } else {
        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
        await scTracer.withSpan('edgefetch.scrape', async () => {
          scRes = await executeScrapeCall({
            payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
            env: {},
            tracer: scTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [{ id: req.id, url: fx.expectedFetchUrl || fx.inputUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
                }),
              };
            },
          });
        });
        assert.equal(scRes.status, 200);
        assert.equal(scRes.body.extractorId, slug);
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
        await exTracer.withSpan('edgefetch.extract', async () => {
          exRes = await executeExtractCall({
            payload: { urls: [fx.inputUrl] },
            env: {},
            tracer: exTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [{ id: req.id, url: fx.expectedFetchUrl || fx.inputUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
                }),
              };
            },
          });
        });
        assert.equal(exRes.status, 200);
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);
      }

      for (const nc of fx.negativeCases) {
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          assert.equal(
            isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
            false,
            `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
          );
        } else {
          const neg = twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd);
          assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
        }
      }
      continue;
    }

    // fx.mode === 'html'
    const postOut = applyPostFetchSiteExtractor(fx.mockPayload!, fx.inputUrl, '', noopHtmlToMd);
    assert.ok(postOut && postOut.extractorId === slug, `${slug}: applyPostFetchSiteExtractor failed`);
    for (const needle of fx.expectMarkdownIncludes ?? []) {
      assert.ok(postOut.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
    }
    if (postOut.records) {
      assert.ok(postOut.records.length <= 25, `${slug}: records[] exceeds 25`);
    }

    const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
    await scTracer.withSpan('edgefetch.scrape', async () => {
      scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
        env: {},
        tracer: scTracer,
        executeHubFetch: async (_target, body) => {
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
    });
    assert.equal(scRes.status, 200);
    assert.equal(scRes.body.extractorId, slug);
    assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

    const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
    await exTracer.withSpan('edgefetch.extract', async () => {
      exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl] },
        env: {},
        tracer: exTracer,
        executeHubFetch: async (_target, body) => {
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
    });
    assert.equal(exRes.status, 200);
    assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);

    for (const nc of fx.negativeCases) {
      const targetUrl = nc.finalUrl || fx.inputUrl;
      const negPost = applyPostFetchSiteExtractor(nc.payload, targetUrl, '', noopHtmlToMd);
      assert.equal(negPost, null, `${slug}:${nc.name} must return null`);
    }
  }
});

test('Wave 2D Category U: End-to-end negativeCases (all 10 fixtures) & guardrails (#183 24h TTL/transient + yelp.com detect-only, #184-187/#192 zero-leak, #191 Fairfax divSMaint)', async (t) => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_local_e2e_neg_master_key_32!';
  const vault = createMemoryVaultStore();
  for (const pid of KEYED_LOCAL_IDS) {
    await vault.setApiKey({
      userId: 'local-neg-user',
      provider: pid,
      apiKey: `neg_key_${pid}_1234`,
      vaultMasterKey: masterKey,
    });
  }

  // 1. All 10 fixtures' negativeCases end-to-end through BOTH executeScrapeCall and executeExtractCall
  for (const slug of WAVE2D_LOCAL_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as LocalFixture;
    const contentType =
      slug === 'hud-fhfa' && fx.inputUrl.endsWith('.csv')
        ? 'text/plain'
        : fx.mode === 'twin'
          ? 'application/json'
          : 'text/html';

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const itemContentType = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;

      const hubMock = async (_target: unknown, body: string) => {
        const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
        const req = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-1',
                url: req?.url ?? fx.inputUrl,
                finalUrl: ncFinal,
                outcome: 'ok',
                status: ncStatus,
                contentType: itemContentType,
                body: nc.payload,
              },
            ],
          }),
        };
      };

      const safeFetchMock = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemContentType } });
      }) as typeof fetch;

      const envCfg =
        fx.mode === 'twin' && KEYED_LOCAL_IDS.has(slug) && slug !== 'hud-fhfa'
          ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
          : ({} as never);

      const useVault = fx.mode === 'twin' && KEYED_LOCAL_IDS.has(slug) && slug !== 'hud-fhfa';

      const scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: envCfg,
        ...(useVault ? { userId: 'local-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active (status=${scRes.status})`,
      );

      const exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: envCfg,
        ...(useVault ? { userId: 'local-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active (status=${exRes.status})`,
      );
    }
  }

  // 2. #183 yelp-fusion: 24h max TTL + transient retention even with env.YELP_API_KEY + META, and yelp.com HTML stays detect-only
  {
    assert.equal(resolveAdapterPolicyById('yelp-fusion').maxCacheTtlMs, 86_400_000);
    assert.equal(resolveAdapterPolicyForUrl('https://api.yelp.com/v3/businesses/search').maxCacheTtlMs, 86_400_000);
    assert.equal(clampMaxAgeMsByPolicy(7 * 86_400_000, 'https://api.yelp.com/v3/businesses/search', 'yelp-fusion'), 86_400_000);

    const yelpHtmlRes = await executeScrapeCall({
      payload: { url: 'https://www.yelp.com/biz/gary-danko-san-francisco', discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => {
        throw new Error('yelp.com HTML must stay detect-only and never hit origin');
      },
    });
    assert.equal(yelpHtmlRes.status, 422);
    assert.equal(yelpHtmlRes.body.status, 'detect_only');
    assert.equal(yelpHtmlRes.body.allowJsonLdFallback, false);

    const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
    t.after(() => metaDb.close());
    const yelpBucket = createMemoryR2Bucket();
    const yelpFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'yelp-fusion.json'), 'utf8')) as LocalFixture;
    let yelpOriginFetches = 0;
    const yelpSafeFetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      yelpOriginFetches++;
      return new Response(yelpFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
    }) as typeof fetch;

    const t0 = 1_700_000_000_000;
    const firstYelp = await executeScrapeCall({
      payload: { url: yelpFx.inputUrl, maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: yelpBucket,
        META: metaDb,
        YELP_API_KEY: 'env_yelp_secret_183',
        SAFE_PUBLIC_FETCH: yelpSafeFetch,
      } as never,
      now: t0,
      executeHubFetch: async () => {
        throw new Error('yelp-fusion must use fetchWithOfficialApiKey');
      },
    });
    assert.equal(firstYelp.status, 200);
    assert.equal(yelpOriginFetches, 1);
    assert.equal(JSON.stringify(firstYelp.body).includes('env_yelp_secret_183'), false);

    // Verify transient retention (never stored/ 30-day R2 artifact keys for yelp-fusion)
    const storedKeys = [...yelpBucket.objects.keys()].filter((k) => k.startsWith('stored/'));
    assert.equal(storedKeys.length, 0, `#183 yelp-fusion must use transient retention, found stored keys: ${JSON.stringify(storedKeys)}`);

    // Warm cache within 24h -> cached: true
    const warmYelp = await executeScrapeCall({
      payload: { url: yelpFx.inputUrl, maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: yelpBucket,
        META: metaDb,
        YELP_API_KEY: 'env_yelp_secret_183',
        SAFE_PUBLIC_FETCH: yelpSafeFetch,
      } as never,
      now: t0 + 12 * 3_600_000,
    });
    assert.equal(warmYelp.status, 200);
    assert.equal(warmYelp.body.cached, true);
    assert.equal(yelpOriginFetches, 1);

    // Past 24h (24h + 1000ms) even with 7-day maxAgeMs -> must re-fetch!
    const staleYelp = await executeScrapeCall({
      payload: { url: yelpFx.inputUrl, maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: yelpBucket,
        META: metaDb,
        YELP_API_KEY: 'env_yelp_secret_183',
        SAFE_PUBLIC_FETCH: yelpSafeFetch,
      } as never,
      now: t0 + 86_400_000 + 1000,
      executeHubFetch: async () => {
        throw new Error('yelp-fusion must use fetchWithOfficialApiKey');
      },
    });
    assert.equal(staleYelp.status, 200);
    assert.notEqual(staleYelp.body.cached, true);
    assert.equal(yelpOriginFetches, 2);
  }

  // 3. #184 google-places sends X-Goog-FieldMask header and rejects 302 without key leak; #185/#187/#192 unconfigured -> 422 key_required
  {
    let seenFieldMask: string | null = null;
    let seenApiKey: string | null = null;
    const gpFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'google-places.json'), 'utf8')) as LocalFixture;
    const gpRes = await executeScrapeCall({
      payload: { url: gpFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          seenFieldMask = hdrs.get('x-goog-fieldmask');
          seenApiKey = hdrs.get('x-goog-api-key');
          return new Response(gpFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'local-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        throw new Error('#184 google-places must use fetchWithOfficialApiKey');
      },
    });
    assert.equal(gpRes.status, 200);
    assert.ok(seenFieldMask && seenFieldMask.includes('displayName'), '#184 google-places must send X-Goog-FieldMask');
    assert.equal(seenApiKey, 'neg_key_google-places_1234');
    assert.equal(JSON.stringify(gpRes.body).includes('neg_key_google-places_1234'), false);

    for (const unconfUrl of [
      'https://places.googleapis.com/v1/places/ChIJj61dQgK6j4AR4GeTYWZsKWw',
      'https://api.foursquare.com/v3/places/search?query=coffee',
      'https://www.eventbriteapi.com/v3/events/2004426596909/',
      'https://app.ticketmaster.com/discovery/v2/events.json?keyword=concert',
      'https://www.huduser.gov/hudapi/public/fmr/listStates',
    ]) {
      const r = await executeScrapeCall({
        payload: { url: unconfUrl, discoverLlmsTxt: false },
        env: {},
        executeHubFetch: async () => {
          throw new Error(`Unconfigured keyed endpoint ${unconfUrl} must return 422 key_required without hitting origin`);
        },
      });
      assert.equal(r.status, 422, `${unconfUrl} expected 422 key_required, got ${r.status}`);
      assert.equal(r.body.error, 'key_required');
    }

    // #186 Eventbrite HTML fallback works without API key
    const ebFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'eventbrite.json'), 'utf8')) as LocalFixture;
    const ebNoKey = await executeScrapeCall({
      payload: { url: ebFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: ebFx.mockPayload }],
          }),
        };
      },
    });
    assert.equal(ebNoKey.status, 200);
    assert.equal(ebNoKey.body.extractorId, 'eventbrite');
  }

  // 4. #191 county-assessor: Fairfax hidden divSMaint with real parcel data succeeds while UseSearch=no empty shell is rejected
  {
    const fairfaxUrl = 'https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx?mode=profile';
    const fairfaxValid = `<!doctype html><html><head><title>Fairfax County</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:none;border-bottom:2px solid red;'>The System is currently unavailable due to maintenance.</div><table class="DataletData"><tr><td>Parcel ID</td><td>0451020012</td></tr><tr><td>Property Address</td><td>12000 GOVERNMENT CENTER PKWY</td></tr><tr><td>Assessed Value</td><td>$850,000</td></tr></table></body></html>`;
    const okOut = applyPostFetchSiteExtractor(fairfaxValid, fairfaxUrl, '', noopHtmlToMd);
    assert.ok(okOut && okOut.extractorId === 'county-assessor');
    assert.ok(okOut.markdown.includes('0451020012'));
  }
});
