import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createInMemoryApiKeyVaultStore } from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { applyPostFetchSiteExtractor, resolveSiteExtractorTwin } from '../src/extractors/registry';
import { RequestTracer } from '../src/otel';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2D_SPORTS_MISC_IDS = [
  'mlb-statsapi',
  'nhl-api',
  'ncaa-espn',
  'strava-segments',
  'slide-decks',
  'public-share-links',
  'public-forms',
  'public-booking',
] as const;

interface SportsMiscFixture {
  adapterId: string;
  mode: 'twin' | 'html' | 'detect-only';
  inputUrl: string;
  expectedFetchUrl?: string;
  bannedUrl?: string;
  mockPayload?: string;
  mockJsonLdHtml?: string;
  apiUrl?: string;
  mockApiPayload?: string;
  slideshareUrl?: string;
  mockSlideshareHtml?: string;
  jotformUrl?: string;
  mockJotformHtml?: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes?: string[];
  negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
}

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
  return createInMemoryApiKeyVaultStore();
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2D Category V: All 8 Sports & Misc adapter IDs registered in manifests and telemetry allowlists, and Rule 7 allowlists untouched', () => {
  const registered = new Map(DECLARATIVE_SITE_ADAPTERS.map((a) => [a.id, a]));
  const telemetrySrc = readFileSync(resolve('..', 'telemetry', 'src', 'index.ts'), 'utf8');
  for (const id of WAVE2D_SPORTS_MISC_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2D Category V manifest: ${id}`);
    assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing KNOWN_TELEMETRY_ADAPTER_IDS entry: ${id}`);
    assert.ok(telemetrySrc.includes(`'${id}'`), `Missing telemetry/src/index.ts entry: ${id}`);
  }

  // Rule 7: Zero additions to APPROVED_WILDCARD_DOMAIN_PATTERNS / APPROVED_CROSS_DOMAIN_TWIN_HOSTS
  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  for (const forbidden of ['*.typeform.com', '*.jotform.com', '*.googleusercontent.com', '*.dl.dropboxusercontent.com']) {
    assert.equal(compileSrc.includes(`'${forbidden}'`), false, `Rule 7 violation: ${forbidden}`);
  }

  for (const id of WAVE2D_SPORTS_MISC_IDS) {
    const adapter = registered.get(id)!;
    for (const d of adapter.domains) {
      assert.equal(d.includes('*'), false, `${id} must not claim wildcard domain ${d}`);
    }
  }

  // Policy checks: #198 public-share-links strict_robots & 1s interval, #199 public-forms universalEngine
  const sharePolicy = resolveAdapterPolicyForUrl('https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/edit');
  assert.equal(sharePolicy.strictRobots, true);
  assert.equal(sharePolicy.minIntervalMs, 1000);

  const formsAdapter = registered.get('public-forms');
  assert.equal(formsAdapter?.universalEngine, true);

  const espnAdapter = registered.get('ncaa-espn');
  assert.ok(espnAdapter?.detectOnly?.allow_json_ld_fallback, '#195 ncaa-espn must define detectOnly with allow_json_ld_fallback');
  assert.equal(espnAdapter?.resolveTwin, undefined);
  assert.equal(espnAdapter?.extractHtml, undefined);
});

test('Wave 2D Category V: All 8 golden fixtures pass positive & >=4 negative checks', () => {
  for (const slug of WAVE2D_SPORTS_MISC_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as SportsMiscFixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    if (fx.mode === 'detect-only') {
      const hit = classifyDetectOnly(fx.inputUrl);
      assert.ok(hit && hit.adapter === slug && hit.allowJsonLdFallback, `${slug}: expected detect-only with JSON-LD fallback`);
      if (fx.bannedUrl) {
        const bannedHit = classifyDetectOnly(fx.bannedUrl);
        assert.ok(bannedHit && bannedHit.adapter === slug && bannedHit.allowJsonLdFallback === false, `${slug}: banned unofficial JSON URL must disallow fallback`);
      }
      continue;
    }

    if (fx.mode === 'twin') {
      const twin = resolveSiteExtractorTwin(fx.inputUrl);
      assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }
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
    } else {
      const out = applyPostFetchSiteExtractor(fx.mockPayload!, fx.inputUrl, '', noopHtmlToMd);
      assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
      if (fx.expectTitleIncludes) {
        assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes ?? []) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      for (const nc of fx.negativeCases) {
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          const isErrRedirect = isTwinRedirectedToErrorPage(fx.inputUrl, { finalUrl: nc.finalUrl });
          const negOut = applyPostFetchSiteExtractor(nc.payload, nc.finalUrl, '', noopHtmlToMd);
          assert.ok(isErrRedirect || negOut === null, `${slug}:${nc.name} redirect/negative HTML must not be active`);
        } else {
          const negOut = applyPostFetchSiteExtractor(nc.payload, fx.inputUrl, '', noopHtmlToMd);
          assert.equal(negOut, null, `${slug}:${nc.name} must return null`);
        }
      }
    }

    if (fx.slideshareUrl && fx.mockSlideshareHtml) {
      assert.equal(resolveSiteExtractorTwin(fx.slideshareUrl), null, 'SlideShare must NOT define /api/ twin');
      const ssOut = applyPostFetchSiteExtractor(fx.mockSlideshareHtml, fx.slideshareUrl, '', noopHtmlToMd);
      assert.ok(ssOut && ssOut.extractorId === 'slide-decks' && ssOut.markdown.includes('SlideShare Rebrand'));
    }
    if (fx.jotformUrl && fx.mockJotformHtml) {
      const jfOut = applyPostFetchSiteExtractor(fx.mockJotformHtml, fx.jotformUrl, '', noopHtmlToMd);
      assert.ok(jfOut && jfOut.extractorId === 'public-forms' && jfOut.markdown.includes('Contact Us Form'));
    }
  }
});

test('Wave 2D Category V: #195 ncaa-espn JSON-LD-only & unofficial JSON ban in executeScrapeCall & executeExtractCall', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'ncaa-espn.json'), 'utf8')) as SportsMiscFixture;

  // 1. Unofficial JSON endpoints hard-blocked (422 detect_only, zero origin fetch, adapter_id = ncaa-espn)
  for (const bannedUrl of [
    'https://site.api.espn.com/apis/site/v2/sports/baseball/mlb/scoreboard',
    'https://sports.core.api.espn.com/v2/sports/football/leagues/nfl/events',
    'https://data.ncaa.com/casablanca/scoreboard/basketball-men/d1/2026/11/25/scoreboard.json',
    'https://www.espn.com/apis/site/v2/sports/basketball/nba/news',
  ]) {
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await tracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: bannedUrl, discoverLlmsTxt: false },
        env: {},
        tracer,
        executeHubFetch: async () => {
          throw new Error(`#195 ncaa-espn banned URL ${bannedUrl} must not hit origin`);
        },
      });
      assert.equal(res.status, 422);
      assert.equal(res.body.status, 'detect_only');
      assert.equal(res.body.allowJsonLdFallback, false);
    });
    assert.equal(
      tracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      'ncaa-espn',
    );
  }

  // 2. Public ESPN/NCAA HTML with NewsArticle JSON-LD succeeds in both scrape & extract
  for (const mode of ['scrape', 'extract'] as const) {
    const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com/v1/${mode}`));
    let res!: { status: number; body: Record<string, unknown> };
    await tracer.withSpan(`edgefetch.${mode}`, async () => {
      const mockFetch = async (_t: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        assert.equal(req.url.includes('site.api.espn.com'), false);
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockJsonLdHtml }],
          }),
        };
      };
      res =
        mode === 'scrape'
          ? await executeScrapeCall({ payload: { url: fx.inputUrl, discoverLlmsTxt: false }, env: {}, tracer, executeHubFetch: mockFetch })
          : await executeExtractCall({ payload: { urls: [fx.inputUrl] }, env: {}, tracer, executeHubFetch: mockFetch });
    });
    assert.equal(res.status, 200);
    if (mode === 'scrape') {
      assert.equal(res.body.extractorId, 'ncaa-espn');
      assert.equal(res.body.rendered, false);
      assert.ok(String(res.body.markdown).includes('Free agency tracker'));
    }
    assert.equal(
      tracer.getRecordedSpans().find((s) => s.name === `edgefetch.${mode}`)?.attributes?.['edgefetch.adapter_id'],
      'ncaa-espn',
    );
  }
});

test('Wave 2D Category V: #196 strava-segments key handling, zero secret leak, HTML fallback & /register/free rejection', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'strava-segments.json'), 'utf8')) as SportsMiscFixture;
  const apiUrl = fx.apiUrl!;
  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_sports_strava_master_key_32!!';
  const vault = createMemoryVaultStore();
  await vault.setApiKey({
    userId: 'strava-user-1',
    provider: 'strava',
    apiKey: 'strava_vault_token_secret_196',
    vaultMasterKey: masterKey,
  });

  // 1. Unconfigured API route -> 422 key_required without hitting origin
  {
    let hubCalls = 0;
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await tracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: apiUrl, discoverLlmsTxt: false },
        env: {},
        tracer,
        executeHubFetch: async () => {
          hubCalls++;
          throw new Error('unconfigured strava API route must not hit origin');
        },
      });
      assert.equal(res.status, 422);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubCalls, 0);
    assert.equal(tracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], 'strava-segments');
  }

  // 2. Configured STRAVA_ACCESS_TOKEN & STRAVA_API_KEY -> Bearer sent, private visibility, zero secret leak
  for (const [label, envSecret] of [
    ['STRAVA_ACCESS_TOKEN', { STRAVA_ACCESS_TOKEN: 'strava_access_token_secret_196' }],
    ['STRAVA_API_KEY', { STRAVA_API_KEY: 'strava_api_key_alias_secret_196' }],
  ] as const) {
    const secretVal = Object.values(envSecret)[0]!;
    let seenAuth = '';
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    let res!: Awaited<ReturnType<typeof executeScrapeCall>>;
    await tracer.withSpan('edgefetch.scrape', async () => {
      res = await executeScrapeCall({
        payload: { url: apiUrl, discoverLlmsTxt: false, noCache: true },
        env: {
          ARTIFACTS: bucket,
          ...envSecret,
          SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
            const u = String(input);
            if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
            seenAuth = new Headers(init?.headers).get('Authorization') ?? '';
            return new Response(fx.mockApiPayload, { status: 200, headers: { 'content-type': 'application/json' } });
          }) as typeof fetch,
        } as never,
        userId: `user-${label}`,
        tracer,
        executeHubFetch: async () => {
          throw new Error('keyed strava twin must use fetchWithOfficialApiKey');
        },
      });
    });
    assert.equal(res.status, 200, `${label} scrape failed`);
    assert.equal(seenAuth, `Bearer ${secretVal}`);
    assert.equal(JSON.stringify(res.body).includes(secretVal), false, `${label} leaked in response body`);
    assert.equal(JSON.stringify(tracer.getRecordedSpans()).includes(secretVal), false, `${label} leaked in spans`);
    assert.equal(tracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], 'strava-segments');
  }

  // 3. Vault key + cross-origin redirect blocked without leaking token
  let evilFetched = false;
  const redirRes = await executeScrapeCall({
    payload: { url: apiUrl, discoverLlmsTxt: false, noCache: true },
    env: {
      ARTIFACTS: bucket,
      API_KEY_VAULT_MASTER_KEY: masterKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (u.includes('evil.example.com')) {
          evilFetched = true;
          return new Response('leaked', { status: 200 });
        }
        return new Response(null, { status: 302, headers: { location: 'https://evil.example.com/steal' } });
      }) as typeof fetch,
    } as never,
    userId: 'strava-user-1',
    apiKeyVaultStore: vault,
    executeHubFetch: async () => {
      throw new Error('keyed strava redirect must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(evilFetched, false);
  assert.notEqual(redirRes.status, 200);
  assert.equal(JSON.stringify(redirRes.body).includes('strava_vault_token_secret_196'), false);

  // 4. Public /segments/229781 HTML fallback succeeds without key; /register/free redirect rejected
  const htmlTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let htmlRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await htmlTracer.withSpan('edgefetch.scrape', async () => {
    htmlRes = await executeScrapeCall({
      payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      tracer: htmlTracer,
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
  });
  assert.equal(htmlRes.status, 200);
  assert.equal(htmlRes.body.extractorId, 'strava-segments');
  assert.ok(String(htmlRes.body.markdown).includes('Hawk Hill'));
  assert.equal(htmlTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], 'strava-segments');
});

test('Wave 2D Category V: End-to-end RequestTracer, negativeCases (all 8 fixtures), #199 typeform-incorrectURL & #200 queryless Calendly', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // #199 Typeform hostSubdomain & #200 queryless Calendly twin resolution
  const tfTwin = resolveSiteExtractorTwin('https://tfsales.typeform.com/to/PxcVKQGb');
  assert.equal(tfTwin?.id, 'public-forms');
  assert.equal(tfTwin?.fetchUrl, 'https://api.typeform.com/forms/PxcVKQGb');

  const calTwin = resolveSiteExtractorTwin('https://calendly.com/demo');
  assert.equal(calTwin?.id, 'public-booking');
  assert.equal(calTwin?.fetchUrl, 'https://calendly.com/api/booking/profiles/demo/event_types');
  assert.equal(calTwin?.fetchUrl.includes('?'), false, 'Calendly twin must be queryless per robots.txt Disallow: /*?*');

  // End-to-end positive + negative checks through executeScrapeCall & executeExtractCall for remaining 6 fixtures
  const remainingSlugs = [
    'mlb-statsapi',
    'nhl-api',
    'slide-decks',
    'public-share-links',
    'public-forms',
    'public-booking',
  ] as const;

  for (const slug of remainingSlugs) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as SportsMiscFixture;
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const contentType = slug === 'public-share-links' ? 'text/plain' : fx.mode === 'twin' ? 'application/json' : 'text/html';

    // Positive scrape + RequestTracer
    const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await sTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: {},
        tracer: sTracer,
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200, `${slug} scrape failed`);
      assert.equal(res.body.extractorId, slug, `${slug} extractorId mismatch`);
      for (const needle of fx.expectMarkdownIncludes ?? []) {
        assert.ok(String(res.body.markdown).includes(needle), `${slug} scrape markdown missing "${needle}"`);
      }
    });
    assert.equal(sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

    // Positive extract + RequestTracer
    const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await eTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: {},
        tracer: eTracer,
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200, `${slug} extract failed`);
    });
    assert.equal(eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);

    // All >=4 negative cases through both executeScrapeCall & executeExtractCall
    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fetchUrl;
      const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;
      const negMock = async (_t: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: ncFinal, outcome: 'ok', status: ncStatus, contentType: itemCt, body: nc.payload }],
          }),
        };
      };

      const scNeg = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: negMock,
      });
      assert.notEqual(
        (scNeg.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active`,
      );

      const exNeg = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: {},
        executeHubFetch: negMock,
      });
      const exFirst = ((exNeg.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active`,
      );
    }
  }

  // Also verify strava-segments & ncaa-espn negativeCases end-to-end
  for (const slug of ['strava-segments', 'ncaa-espn'] as const) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as SportsMiscFixture;
    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.inputUrl;
      const negMock = async (_t: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: ncFinal, outcome: 'ok', status: ncStatus, contentType: 'text/html', body: nc.payload }],
          }),
        };
      };
      const scNeg = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: negMock,
      });
      assert.notEqual(
        (scNeg.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active`,
      );
    }
  }
});
