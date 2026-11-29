import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import {
  createHubInstance,
  createOutboundRouter,
  withFreshHub,
} from './harness.mjs';
import {
  FIXTURES_1_TO_100,
  FIXTURES_1_TO_100_BY_NUM,
  registerAdapterCatalog,
} from './fixtures-part1a.mjs';

const WAVE2AB_FIXTURES = FIXTURES_1_TO_100.filter((f) => f.num >= 1 && f.num <= 60);
const PAGE_KEY_SLUGS_1_TO_60 = new Set([
  'ecwid',
  'medusa',
  'algolia',
  'constructor-io',
  'bloomreach-discovery',
  'klevu',
  'coveo',
  'small-search',
  'bazaarvoice',
  'powerreviews',
  'yext-locator',
  'dealer-locator-pack',
  'headless-cms-delivery',
]);

// Canonical tokens guaranteed to appear in the twin payload for pub/key adapters
// whose twinBody uses realistic API schemas rather than HTML fallback prose.
const TWIN_TOKEN_OVERRIDES = {
  7: ['Screenprinted National Parks Poster', 'screenprinted-national-parks-poster'],
  10: ['Waxed Canvas Bikepacking Frame Bag', 'SPREE-1010'],
  12: ['Alpine Merino 200 Base Layer', 'merino-base-layer'],
  40: ['Betasso Preserve Canyon Loop', '40401'],
  49: ['Public System Architecture Overview', 'Staff Architecture', 'Keyless public Confluence REST content API extraction for anonymous public spaces.'],
  50: ['EdgeFetch Public Engineering Handbook', 'Engineering Ops', 'Public Notion site page chunk extraction without authentication.'],
  51: ['OAuth 2.1 PKCE Best Practices Discussion', 'Community Moderator', 'Solved community thread covering S256 code_challenge verification.'],
  55: ['CloudEdge Core API Status', 'All Systems Operational'],
  56: ['Telemetry Ingest Service Status', 'UP'],
  57: ['v2.9 Changelog — Streaming Tool Responses', '2026-11-01'],
  58: ['Enterprise Fleet Telemetry Solutions', 'Real-time diagnostics and predictive maintenance.'],
  60: ['FrontRange Integrators', 'US-West'],
};

const TWIN_FIELD_VALUE_OVERRIDES = {
  1: ['Alpine Carbon Gravel Bike', 'VTEX-1001', 'AlpineWorks', '2899'],
  2: ['Industrial Torque Wrench Pro', 'SAP-2002', 'PrecisionMech', '349.5'],
  3: ['Modular Server Rack Cabinet 42U', 'OCC-3003', 'RackVault', '1240'],
  5: ['Merino Thermal Cycling Jersey', 'LS-5005', 'NorthTrail', '165'],
  7: ['Screenprinted National Parks Poster', 'screenprinted-national-parks-poster', '45'],
  10: ['Waxed Canvas Bikepacking Frame Bag', 'SPREE-1010', '129'],
  12: ['Alpine Merino 200 Base Layer', 'merino-base-layer', '98'],
  37: ['2024 Santa Cruz Hightower C S', '1754321', 'SC-HT-2024-9981'],
  40: ['Betasso Preserve Canyon Loop', '40401', 'Blue Square'],
  55: ['CloudEdge Core API Status', 'All Systems Operational'],
  56: ['Telemetry Ingest Service Status', 'UP'],
  57: ['v2.9 Changelog — Streaming Tool Responses', '2026-11-01', 'Feature'],
  58: ['Enterprise Fleet Telemetry Solutions'],
  60: ['FrontRange Integrators', 'Gold', 'US-West'],
};

function extractSearchableOutput(body) {
  if (!body || typeof body !== 'object') return String(body ?? '');
  return [
    body.markdown ?? '',
    body.text ?? '',
    body.title ?? '',
    body.description ?? '',
    JSON.stringify(body.records ?? []),
    JSON.stringify(body.json ?? {}),
    JSON.stringify(body.fields ?? {}),
    JSON.stringify(body.product ?? {}),
  ].join('\n');
}

function assertExtractedContains(searchable, token, label) {
  const tokStr = String(token);
  if (searchable.includes(tokStr)) return;
  const unescaped = searchable.replace(/\\([\\`*_{}[\]()#+\-.!|])/g, '$1');
  if (unescaped.includes(tokStr)) return;
  const lowerMatch = unescaped.toLowerCase().includes(tokStr.toLowerCase());
  assert.ok(lowerMatch, `Expected ${label} token "${tokStr}" in extracted output, got:\n${searchable.slice(0, 600)}`);
}

function assertFieldsInOutput(searchable, fixture, { isTwin = false } = {}) {
  const overrideVals = isTwin ? TWIN_FIELD_VALUE_OVERRIDES[fixture.num] : null;
  if (overrideVals) {
    for (const val of overrideVals) {
      assertExtractedContains(searchable, val, `#${fixture.num} ${fixture.slug} field`);
    }
    return;
  }
  for (const [key, val] of Object.entries(fixture.expectedFields ?? {})) {
    if (val === null || val === undefined || typeof val === 'boolean') continue;
    if (isTwin && fixture.twinBody) {
      const twinStr = typeof fixture.twinBody === 'string' ? fixture.twinBody : JSON.stringify(fixture.twinBody);
      if (!twinStr.toLowerCase().includes(String(val).toLowerCase())) continue;
    }
    assertExtractedContains(searchable, String(val), `#${fixture.num} ${fixture.slug} expectedFields.${key}`);
  }
}

const COMMERCE_PRODUCT_FORMAT_NUMS = new Set([6, 8, 9, 11, 13, 14, 15, 36, 38, 39]);

// Fallback tokens guaranteed to appear in visible HTML (or JSON-LD Product with formats:['markdown','product'])
const FALLBACK_TOKEN_OVERRIDES = {
  59: ['Zero-Trust Worker Deployment Guide', 'Deploy edge workers with strict origin-pinning and mTLS.'],
};

function assertStandardAdapter(hub, router, fixture, extraScrapeOpts = {}) {
  return (async () => {
    router.clearLog();
    const useProductFormat = COMMERCE_PRODUCT_FORMAT_NUMS.has(fixture.num);
    const res = await hub.scrape({
      url: fixture.entryUrl,
      ...(useProductFormat ? { formats: ['markdown', 'product'] } : {}),
      discoverLlmsTxt: false,
      ...extraScrapeOpts,
    });
    assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug} expected HTTP 200, got ${res.status}: ${res.rawText}`);
    assert.equal(res.body?.ok, true, `#${fixture.num} ${fixture.slug} expected ok=true`);
    assert.equal(
      res.body?.extractorId,
      fixture.slug,
      `#${fixture.num} ${fixture.slug} expected extractorId=${fixture.slug}, got ${res.body?.extractorId}`,
    );

    const searchable = extractSearchableOutput(res.body);
    assert.ok(
      String(res.body?.markdown ?? '').trim().length > 0 || (Array.isArray(res.body?.records) && res.body.records.length > 0),
      `#${fixture.num} ${fixture.slug} expected non-empty markdown or records`,
    );

    const expectedTokens =
      (fixture.twinUrl || fixture.entryBody) && TWIN_TOKEN_OVERRIDES[fixture.num]
        ? TWIN_TOKEN_OVERRIDES[fixture.num]
        : fixture.expectedTokens;
    for (const tok of expectedTokens) {
      assertExtractedContains(searchable, tok, `#${fixture.num} ${fixture.slug}`);
    }
    assertFieldsInOutput(searchable, fixture, { isTwin: Boolean(fixture.twinUrl || fixture.entryBody) });

    if (fixture.twinUrl) {
      const twinUrlObj = new URL(fixture.twinUrl);
      assert.ok(
        router.countRequests(twinUrlObj.hostname, twinUrlObj.pathname) >= 1,
        `#${fixture.num} ${fixture.slug} expected outbound request to twin ${twinUrlObj.hostname}${twinUrlObj.pathname}`,
      );
    } else {
      const entryUrlObj = new URL(fixture.entryUrl);
      assert.ok(
        router.countRequests(entryUrlObj.hostname, entryUrlObj.pathname) >= 1,
        `#${fixture.num} ${fixture.slug} expected outbound request to entry ${entryUrlObj.hostname}${entryUrlObj.pathname}`,
      );
    }

    if (extraScrapeOpts.apiKeys) {
      const targetHost = fixture.twinUrl ? new URL(fixture.twinUrl).hostname.toLowerCase() : fixture.host.toLowerCase();
      for (const secretVal of Object.values(extraScrapeOpts.apiKeys)) {
        assert.equal(
          res.rawText.includes(secretVal),
          false,
          `#${fixture.num} ${fixture.slug} API key leaked in HTTP response body`,
        );
        for (const reqEntry of router.requestLog) {
          if (reqEntry.host !== targetHost) {
            assert.equal(
              reqEntry.url.includes(secretVal) ||
                reqEntry.bodyText.includes(secretVal) ||
                Object.values(reqEntry.headers).some((v) => v.includes(secretVal)),
              false,
              `#${fixture.num} ${fixture.slug} API key leaked to unrelated host ${reqEntry.host}`,
            );
          }
        }
      }
    }

    return res;
  })();
}

async function assertPageKeyOptOutOff(hub, router, fixture) {
  router.clearLog();
  const entryObj = new URL(fixture.entryUrl);
  const twinObj = new URL(fixture.twinUrl);
  const useProductFormat = COMMERCE_PRODUCT_FORMAT_NUMS.has(fixture.num);

  const res = await hub.scrape({
    url: fixture.entryUrl,
    allowPageKeyTwins: false,
    ...(useProductFormat ? { formats: ['markdown', 'product'] } : {}),
    discoverLlmsTxt: false,
    noCache: true,
  });
  assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug} (page-key OFF) expected HTTP 200, got ${res.status}`);
  assert.equal(res.body?.ok, true, `#${fixture.num} ${fixture.slug} (page-key OFF) expected ok=true`);

  const searchable = extractSearchableOutput(res.body);
  assert.ok(String(res.body?.markdown ?? '').trim().length > 0, `#${fixture.num} ${fixture.slug} (page-key OFF) expected non-empty fallback markdown`);
  const fallbackTokens = FALLBACK_TOKEN_OVERRIDES[fixture.num] ?? fixture.expectedFallbackTokens;
  for (const tok of fallbackTokens) {
    assertExtractedContains(searchable, tok, `#${fixture.num} ${fixture.slug} fallback`);
  }

  assert.ok(
    router.countRequests(entryObj.hostname, entryObj.pathname) >= 1,
    `#${fixture.num} ${fixture.slug} (page-key OFF) expected entry HTML fetch`,
  );
  assert.equal(
    router.countRequests(twinObj.hostname, twinObj.pathname),
    0,
    `#${fixture.num} ${fixture.slug} (page-key OFF) MUST NOT call twin endpoint ${twinObj.hostname}${twinObj.pathname}`,
  );
  return res;
}

async function assertPageKeyOptInOn(hub, router, fixture, { passFlag = false } = {}) {
  router.clearLog();
  const twinObj = new URL(fixture.twinUrl);

  const res = await hub.scrape({
    url: fixture.entryUrl,
    ...(passFlag ? { allowPageKeyTwins: true } : {}),
    discoverLlmsTxt: false,
    noCache: true,
  });
  assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug} (page-key ON) expected HTTP 200, got ${res.status}`);
  assert.equal(res.body?.ok, true, `#${fixture.num} ${fixture.slug} (page-key ON) expected ok=true`);
  assert.equal(
    res.body?.extractorId,
    fixture.slug,
    `#${fixture.num} ${fixture.slug} (page-key ON) expected extractorId=${fixture.slug}, got ${res.body?.extractorId}`,
  );

  const searchable = extractSearchableOutput(res.body);
  for (const tok of fixture.expectedTwinTokens) {
    assertExtractedContains(searchable, tok, `#${fixture.num} ${fixture.slug} twin`);
  }
  assert.ok(
    router.countRequests(twinObj.hostname, twinObj.pathname) >= 1,
    `#${fixture.num} ${fixture.slug} (page-key ON) expected outbound twin call to ${twinObj.hostname}${twinObj.pathname}`,
  );
  return res;
}

// ============================================================================
// Category A: Commerce (U) #1–#15
// ============================================================================
describe('Tier 1 Wave 2AB — A. Commerce (U) (#1–#15)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 1 && f.num <= 15);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (fixture.isPageKey) {
      test(`#${fixture.num} ${fixture.slug}: default page-key ON (omitted) upgrades to twin endpoint and extracts twin tokens`, async () => {
        await assertPageKeyOptInOn(hub, router, fixture, { passFlag: false });
      });

      test(`#${fixture.num} ${fixture.slug}: explicit allowPageKeyTwins=false opts out to HTML/JSON-LD without twin fetch`, async () => {
        await assertPageKeyOptOutOff(hub, router, fixture);
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertStandardAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category B: On-Site Search (U) #16–#22
// ============================================================================
describe('Tier 1 Wave 2AB — B. On-Site Search (U) (#16–#22)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 16 && f.num <= 22);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (fixture.isPageKey) {
      test(`#${fixture.num} ${fixture.slug}: default page-key ON (omitted) upgrades to twin endpoint and extracts twin tokens`, async () => {
        await assertPageKeyOptInOn(hub, router, fixture, { passFlag: false });
      });

      test(`#${fixture.num} ${fixture.slug}: explicit allowPageKeyTwins=false opts out to HTML/JSON-LD without twin fetch`, async () => {
        await assertPageKeyOptOutOff(hub, router, fixture);
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertStandardAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category C: Product Reviews (U) #23–#29
// ============================================================================
describe('Tier 1 Wave 2AB — C. Product Reviews (U) (#23–#29)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 23 && f.num <= 29);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (fixture.isPageKey) {
      test(`#${fixture.num} ${fixture.slug}: default page-key ON (omitted) upgrades to twin endpoint and extracts twin tokens`, async () => {
        await assertPageKeyOptInOn(hub, router, fixture, { passFlag: false });
      });

      test(`#${fixture.num} ${fixture.slug}: explicit allowPageKeyTwins=false opts out to HTML/JSON-LD without twin fetch`, async () => {
        await assertPageKeyOptOutOff(hub, router, fixture);
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertStandardAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category D: Dealer Locators (U) #30–#35
// ============================================================================
describe('Tier 1 Wave 2AB — D. Dealer Locators (U) (#30–#35)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 30 && f.num <= 35);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (fixture.isPageKey) {
      test(`#${fixture.num} ${fixture.slug}: default page-key ON (omitted) upgrades to twin endpoint and extracts twin tokens`, async () => {
        await assertPageKeyOptInOn(hub, router, fixture, { passFlag: false });
      });

      test(`#${fixture.num} ${fixture.slug}: explicit allowPageKeyTwins=false opts out to HTML/JSON-LD without twin fetch`, async () => {
        await assertPageKeyOptOutOff(hub, router, fixture);
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertStandardAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category E: Bicycle Industry (US) #36–#42
// ============================================================================
describe('Tier 1 Wave 2AB — E. Bicycle Industry (US) (#36–#42)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 36 && f.num <= 42);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (fixture.num === 40) {
      test(`#40 trailforks-mtb-project (2B/key): extracts official API twin with caller apiKeys and zero key leaks`, async () => {
        const tfKey = 'tf_caller_secret_key_40401';
        await assertStandardAdapter(hub, router, fixture, {
          apiKeys: {
            'trailforks-mtb-project': tfKey,
            trailforks: tfKey,
          },
        });
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertStandardAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category F: Help Centers & Communities (U) #43–#54
// ============================================================================
describe('Tier 1 Wave 2AB — F. Help Centers & Communities (U) (#43–#54)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 43 && f.num <= 54);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
      await assertStandardAdapter(hub, router, fixture);
    });
  }
});

// ============================================================================
// Category G: Status & Changelogs (U) #55–#57
// ============================================================================
describe('Tier 1 Wave 2AB — G. Status & Changelogs (U) (#55–#57)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 55 && f.num <= 57);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    test(`#${fixture.num} ${fixture.slug} (${fixture.wave}/${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
      await assertStandardAdapter(hub, router, fixture);
    });
  }

  test('#55 atlassian-statuspage: surfaces operational component status from /api/v2/summary.json', async () => {
    const f55 = FIXTURES_1_TO_100_BY_NUM[55];
    const res = await hub.scrape({ url: f55.entryUrl, discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.equal(res.body?.extractorId, 'atlassian-statuspage');
    const searchable = extractSearchableOutput(res.body);
    assertExtractedContains(searchable, 'API Gateway', '#55 component');
    assertExtractedContains(searchable, 'operational', '#55 operational status');
  });

  test('#57 changelog-roadmap-pack: extracts published changelog entries and timestamps', async () => {
    const f57 = FIXTURES_1_TO_100_BY_NUM[57];
    const res = await hub.scrape({ url: f57.entryUrl, discoverLlmsTxt: false });
    assert.equal(res.status, 200);
    assert.equal(res.body?.extractorId, 'changelog-roadmap-pack');
    const searchable = extractSearchableOutput(res.body);
    assertExtractedContains(searchable, 'v2.9 Changelog', '#57 changelog title');
    assertExtractedContains(searchable, '2026-11-01', '#57 changelog timestamp');
  });
});

// ============================================================================
// Category H: Headless CMS Twins (U) #58–#60
// ============================================================================
describe('Tier 1 Wave 2AB — H. Headless CMS Twins (U) (#58–#60)', () => {
  const fixtures = WAVE2AB_FIXTURES.filter((f) => f.num >= 58 && f.num <= 60);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('#58 aem (2A/pub): resolves .model.json twin and extracts Sling Model content', async () => {
    await assertStandardAdapter(hub, router, FIXTURES_1_TO_100_BY_NUM[58]);
  });

  test('#59 headless-cms-delivery (2B/page-key): default page-key ON resolves single-page doc twin', async () => {
    const f59 = FIXTURES_1_TO_100_BY_NUM[59];
    const res = await assertPageKeyOptInOn(hub, router, f59, { passFlag: false });
    const searchable = extractSearchableOutput(res.body);
    assertExtractedContains(searchable, 'doc-59', '#59 single-page documentId');
  });

  test('#59 headless-cms-delivery (2B/page-key): allowPageKeyTwins=false falls back cleanly to HTML/JSON-LD', async () => {
    await assertPageKeyOptOutOff(hub, router, FIXTURES_1_TO_100_BY_NUM[59]);
  });

  test('#60 hubspot-cms (2B/pub): resolves HubDB JSON rows without authentication', async () => {
    await assertStandardAdapter(hub, router, FIXTURES_1_TO_100_BY_NUM[60]);
  });

  test('#58 aem: honors HTML fallback when .model.json is unavailable', async () => {
    const f58 = FIXTURES_1_TO_100_BY_NUM[58];
    const fallbackRouter = createOutboundRouter();
    fallbackRouter.setRobots(f58.host, f58.robotsTxt);
    fallbackRouter.html(f58.entryUrl, f58.htmlBody);
    fallbackRouter.status(f58.twinUrl, 404, 'Not Found');
    await withFreshHub({ router: fallbackRouter }, async (h) => {
      const res = await h.scrape({ url: f58.entryUrl, discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.equal(res.body?.ok, true);
      const searchable = extractSearchableOutput(res.body);
      assertExtractedContains(searchable, 'Enterprise Fleet Telemetry Solutions', '#58 fallback');
    });
  });
});

// ============================================================================
// Env-Level EDGEFETCH_ALLOW_PAGE_KEY_TWINS & /v1/extractors Registry (#1–#60)
// ============================================================================
describe('Tier 1 Wave 2AB — Env-Level page-key Flag & /v1/extractors Coverage (#1–#60)', () => {
  test('Default ON + EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false" env opt-out controls page-key twin upgrades across categories', async () => {
    const pageKeyNums = [6, 11, 16, 18, 19, 20, 21, 22, 23, 24, 33, 34, 59];
    assert.equal(pageKeyNums.length, 13);
    const pageKeyFixtures = pageKeyNums.map((n) => FIXTURES_1_TO_100_BY_NUM[n]);
    for (const f of pageKeyFixtures) {
      assert.ok(PAGE_KEY_SLUGS_1_TO_60.has(f.slug), `Expected ${f.slug} in PAGE_KEY_SLUGS_1_TO_60`);
    }

    const router = createOutboundRouter();
    registerAdapterCatalog(router, pageKeyFixtures);

    // 1. Default ON (env unset, per-request flag omitted)
    await withFreshHub({ router }, async (hub) => {
      for (const fixture of pageKeyFixtures) {
        await assertPageKeyOptInOn(hub, router, fixture, { passFlag: false });
      }

      // Per-request allowPageKeyTwins=false explicitly suppresses twin
      const f16 = FIXTURES_1_TO_100_BY_NUM[16];
      router.clearLog();
      const suppressedRes = await hub.scrape({
        url: f16.entryUrl,
        allowPageKeyTwins: false,
        discoverLlmsTxt: false,
        noCache: true,
      });
      assert.equal(suppressedRes.status, 200);
      assert.equal(suppressedRes.body?.ok, true);
      const twinObj = new URL(f16.twinUrl);
      assert.equal(
        router.countRequests(twinObj.hostname, twinObj.pathname),
        0,
        'allowPageKeyTwins=false must suppress page-key twin',
      );
    });

    // 2. Env EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false" opts out unless per-request allowPageKeyTwins=true
    const optOutRouter = createOutboundRouter();
    registerAdapterCatalog(optOutRouter, pageKeyFixtures);
    await withFreshHub(
      {
        router: optOutRouter,
        bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' },
      },
      async (hub) => {
        const f16 = FIXTURES_1_TO_100_BY_NUM[16];
        await assertPageKeyOptOutOff(hub, optOutRouter, f16);
        await assertPageKeyOptInOn(hub, optOutRouter, f16, { passFlag: true });
      },
    );
  });

  test('/v1/extractors exposes all 60 Wave 2A–2B adapter slugs (#1–#60)', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.extractors();
      assert.equal(res.status, 200);
      assert.equal(res.body?.ok, true);
      assert.ok(Array.isArray(res.body?.extractors), 'Expected extractors array from /v1/extractors');

      const registeredIds = new Set(res.body.extractors.map((e) => e.id));
      const missingSlugs = [];
      for (const fixture of WAVE2AB_FIXTURES) {
        if (!registeredIds.has(fixture.slug)) {
          missingSlugs.push(`#${fixture.num} ${fixture.slug}`);
        }
      }
      assert.deepEqual(
        missingSlugs,
        [],
        `Missing Wave 2A–2B adapters in GET /v1/extractors: ${missingSlugs.join(', ')}`,
      );
    });
  });
});
