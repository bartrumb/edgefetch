import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import {
  createHubInstance,
  createOutboundRouter,
  withFreshHub,
} from './harness.mjs';
import {
  FIXTURES_1_TO_100,
  registerAdapterCatalog,
} from './fixtures-part1a.mjs';
import {
  FIXTURES_101_TO_200,
} from './fixtures-part1b.mjs';

const WAVE2C_FIXTURES = [
  ...FIXTURES_1_TO_100.filter((f) => f.num >= 61 && f.num <= 100),
  ...FIXTURES_101_TO_200.filter((f) => f.num >= 101 && f.num <= 130),
];
const WAVE2C_BY_NUM = Object.fromEntries(WAVE2C_FIXTURES.map((f) => [f.num, f]));

const DATA_GOV_TEST_KEY = 'datagov_e2e_w2c_secret_998877';

const API_DATA_GOV_NUMS = new Set([61, 62, 73, 93, 111, 129]);
const KEYED_NUMS = new Set([
  63, 68, 75, 77, 85, 87, 89, 91, 92,
  103, 107, 109, 112, 115, 118, 121, 122, 127, 128,
]);
const PUB_KEY_NUMS = new Set([74, 88, 90]);
const DETECT_ONLY_NUMS = new Set([64, 72, 83]);

const COORDINATED_EXTRACTOR_IDS = {
  100: new Set(['cdc-wonder-healthdata', 'socrata']),
  113: new Set(['usfs-blm-trails', 'arcgis']),
  117: new Set(['bts-transtats', 'socrata']),
};

// Canonical tokens verified present in each fixture's twinBody (or htmlBody for #120)
// when the API twin schema uses shorter/official identifiers than the synthetic HTML title.
const TWIN_TOKEN_OVERRIDES = {
  61: ['Clean Energy Grid Modernization Act', '119'],
  63: ['United States v. Acme Telemetry Corp.', '1:26-cv-00630'],
  65: ['Supreme Court Slip Opinion — Docket No. 25-101', 'SCOTUS-25-101'],
  66: ['107', 'Limitations on exclusive rights: Fair use'],
  67: ['16 CFR Part 312', 'Part 312'],
  68: ['HB26-1042', 'Right to Repair Electronics'],
  70: ['eCode360 Zoning Code Section 120-14 — Solar Access', 'Municipal zoning regulation HTML extracted from eCode360.'],
  71: ['San Francisco Transportation Code Art. 7 — Micromobility', 'American Legal Publishing municipal code HTML section.'],
  73: ['H0CO02123', 'DOE, JANE'],
  78: ['2026-10-30', '36123456789012.34'],
  79: ['521693387', 'Demo Open Civic Foundation'],
  80: ['80-0010001', 'IRS Tax Exempt Organization Search — 501(c)(3) Status'],
  81: ['3511', 'First Civic National Bank'],
  87: ['CPIAUCSL', '316.42'],
  88: ['LNS14000000', '4.1'],
  89: ['BEA NIPA Table T10101 — Real GDP Growth', '2026Q3'],
  90: ['Colorado', '5914181'],
  91: ['EIA-ELEC-91 Retail Electricity Sales', '4850'],
  92: ['USDA FoodData Central #171077 — Oats, Raw', '171077'],
  93: ['126614', 'University of Colorado Boulder'],
  94: ['University of Colorado Boulder', '126614'],
  95: ['1234567893', 'RIVERA'],
  98: ['198440', 'Acetaminophen 500 MG Oral Tablet'],
  99: ['MedlinePlus Health Topic — High Blood Pressure', 'MPLUS-9901'],
  100: ['2026-10-24', '2.1'],
  101: ['HRSA-101001', 'Front Range Clinic'],
  102: ['BOU', 'Boulder'],
  104: ['9414290', 'San Francisco'],
  105: ['BOULDER CREEK AT NORTH 75TH ST', '68.4'],
  106: ['us7000demo106', '18 km W of Stanley, Idaho'],
  107: ['Veil Nebula Filament Mosaic', '2026-11-01'],
  109: ['Boulder', '28'],
  110: ['4801', 'Severe Flooding'],
  111: ['NPS-ROMO', 'Rocky Mountain National Park'],
  114: ['Boulder', '132456'],
  119: ['46119', 'Tacoma 4WD'],
  120: ['2023 Toyota Tacoma TRD Off-Road 4WD', '3TMCZ5AN0PM120001'],
};

const TWIN_FIELD_VALUE_OVERRIDES = {
  61: ['Clean Energy Grid Modernization Act', '119', 'HR'],
  63: ['United States v. Acme Telemetry Corp.', '1:26-cv-00630', '63001'],
  65: ['Supreme Court Slip Opinion — Docket No. 25-101', '25-101', 'October Term 2025'],
  66: ['107', 'Fair use'],
  67: ['16', '312'],
  68: ['HB26-1042', 'Right to Repair Electronics', 'Colorado'],
  70: ['eCode360 Zoning Code Section 120-14 — Solar Access', 'Municipal zoning regulation HTML extracted from eCode360.'],
  71: ['San Francisco Transportation Code Art. 7 — Micromobility', 'American Legal Publishing municipal code HTML section.'],
  73: ['H0CO02123', 'DOE, JANE', 'CO'],
  78: ['2026-10-30', '36123456789012.34'],
  79: ['521693387', 'Demo Open Civic Foundation'],
  80: ['80-0010001', 'Denver', 'CO'],
  81: ['3511', 'First Civic National Bank'],
  87: ['CPIAUCSL', '316.42'],
  88: ['LNS14000000', '4.1'],
  89: ['T10101', '2.8', 'Percent change'],
  90: ['Colorado', '5914181'],
  91: ['2026-09', 'Colorado', '4850'],
  92: ['171077', 'Protein', '16.9'],
  93: ['126614', 'University of Colorado Boulder'],
  94: ['126614', 'University of Colorado Boulder', 'Boulder', 'CO'],
  95: ['1234567893', 'ALEX', 'RIVERA'],
  98: ['198440', 'Acetaminophen 500 MG Oral Tablet'],
  99: ['MedlinePlus Health Topic — High Blood Pressure', 'National Library of Medicine'],
  100: ['2026-10-24', 'United States'],
  101: ['HRSA-101001', 'Front Range Clinic', 'Denver'],
  102: ['BOU', 'Boulder', 'CO'],
  104: ['9414290', 'San Francisco', 'SFOC1'],
  105: ['BOULDER CREEK AT NORTH 75TH ST', '68.4'],
  106: ['us7000demo106', '4.6', '18 km W of Stanley, Idaho'],
  107: ['Veil Nebula Filament Mosaic', '2026-11-01'],
  109: ['Boulder', 'PM2.5', '28'],
  110: ['4801', 'Flood', 'Severe Flooding'],
  111: ['NPS-ROMO', 'Rocky Mountain National Park', 'romo'],
  114: ['Boulder', '132456'],
  119: ['46119', 'Toyota', 'Tacoma 4WD'],
  120: ['2023 Toyota Tacoma TRD Off-Road 4WD', '3TMCZ5AN0PM120001'],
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
  ].join('\n');
}

function assertExtractedContains(searchable, token, label) {
  const tokStr = String(token);
  if (searchable.includes(tokStr) || searchable.toLowerCase().includes(tokStr.toLowerCase())) {
    return;
  }
  assert.ok(false, `Expected ${label} token "${tokStr}" in extracted output, got:\n${searchable.slice(0, 600)}`);
}

function assertFieldsInOutput(searchable, fixture, { isTwin = false } = {}) {
  const overrideVals = TWIN_FIELD_VALUE_OVERRIDES[fixture.num];
  if (overrideVals) {
    for (const val of overrideVals) {
      assertExtractedContains(searchable, val, `#${fixture.num} ${fixture.slug} field`);
    }
    return;
  }
  for (const [key, val] of Object.entries(fixture.expectedFields ?? {})) {
    if (val === null || val === undefined || typeof val === 'boolean') continue;
    const apiPayload = fixture.twinBody ?? fixture.entryBody;
    if (isTwin && apiPayload) {
      const twinStr = typeof apiPayload === 'string' ? apiPayload : JSON.stringify(apiPayload);
      if (!twinStr.toLowerCase().includes(String(val).toLowerCase())) continue;
    }
    assertExtractedContains(searchable, String(val), `#${fixture.num} ${fixture.slug} expectedFields.${key}`);
  }
}

function assertNoSecretLeak(res, router, allowedHost, secrets) {
  for (const secret of secrets) {
    if (!secret) continue;
    assert.equal(
      res.rawText.includes(secret),
      false,
      `Secret key leaked into Hub HTTP response body (host=${allowedHost})`,
    );
    for (const entry of router.requestLog) {
      if (entry.host !== allowedHost.toLowerCase()) {
        assert.equal(
          entry.url.includes(secret) ||
            entry.bodyText.includes(secret) ||
            Object.values(entry.headers).some((v) => v.includes(secret)),
          false,
          `Secret key leaked to unrelated outbound host ${entry.host}`,
        );
      }
    }
  }
}

async function assertWave2CAdapter(hub, router, fixture) {
  router.clearLog();
  const isDataGov = API_DATA_GOV_NUMS.has(fixture.num);
  const isKeyed = KEYED_NUMS.has(fixture.num) || PUB_KEY_NUMS.has(fixture.num);
  const callerSecret = isKeyed ? `caller_secret_${fixture.slug}_${fixture.num}_xyz` : null;

  const scrapePayload = {
    url: fixture.entryUrl,
    discoverLlmsTxt: false,
    ...(callerSecret ? { apiKeys: { [fixture.slug]: callerSecret } } : {}),
  };

  const res = await hub.scrape(scrapePayload);
  assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug} expected HTTP 200, got ${res.status}: ${res.rawText}`);
  assert.equal(res.body?.ok, true, `#${fixture.num} ${fixture.slug} expected ok=true`);

  const allowedExtractors = COORDINATED_EXTRACTOR_IDS[fixture.num];
  if (allowedExtractors) {
    assert.ok(
      allowedExtractors.has(res.body?.extractorId),
      `#${fixture.num} ${fixture.slug} expected extractorId in ${[...allowedExtractors].join('|')}, got ${res.body?.extractorId}`,
    );
  } else {
    assert.equal(
      res.body?.extractorId,
      fixture.slug,
      `#${fixture.num} ${fixture.slug} expected extractorId=${fixture.slug}, got ${res.body?.extractorId}`,
    );
  }

  const searchable = extractSearchableOutput(res.body);
  assert.ok(
    String(res.body?.markdown ?? '').trim().length > 0 || (Array.isArray(res.body?.records) && res.body.records.length > 0),
    `#${fixture.num} ${fixture.slug} expected non-empty markdown or records`,
  );

  const tokens = TWIN_TOKEN_OVERRIDES[fixture.num] ?? fixture.expectedTokens;
  for (const tok of tokens) {
    assertExtractedContains(searchable, tok, `#${fixture.num} ${fixture.slug}`);
  }
  assertFieldsInOutput(searchable, fixture, { isTwin: Boolean(fixture.twinUrl || fixture.entryBody) });

  if (fixture.twinUrl) {
    const twinObj = new URL(fixture.twinUrl);
    assert.ok(
      router.countRequests(twinObj.hostname, twinObj.pathname) >= 1,
      `#${fixture.num} ${fixture.slug} expected outbound request to twin ${twinObj.hostname}${twinObj.pathname}`,
    );
  } else {
    const entryObj = new URL(fixture.entryUrl);
    assert.ok(
      router.countRequests(entryObj.hostname, entryObj.pathname) >= 1,
      `#${fixture.num} ${fixture.slug} expected outbound request to entry ${entryObj.hostname}${entryObj.pathname}`,
    );
  }

  if (isDataGov || callerSecret) {
    const targetHost = fixture.twinUrl ? new URL(fixture.twinUrl).hostname : fixture.host;
    assertNoSecretLeak(res, router, targetHost, [
      ...(isDataGov ? [DATA_GOV_TEST_KEY] : []),
      ...(callerSecret ? [callerSecret] : []),
    ]);
  }

  return res;
}

async function assertDetectOnlyAdapter(hub, router, fixture, { expectHandoff = null } = {}) {
  router.clearLog();
  const entryObj = new URL(fixture.entryUrl);
  const res = await hub.scrape({
    url: fixture.entryUrl,
    discoverLlmsTxt: false,
  });

  assert.ok(
    res.status === 200 || res.status === 403 || res.status === 422,
    `#${fixture.num} ${fixture.slug} detect-only expected structured 200/403/422 status, got ${res.status}`,
  );
  const detectedStatus = res.body?.status ?? res.body?.outcome ?? res.body?.detectOnly?.status;
  assert.equal(
    detectedStatus,
    'detect_only',
    `#${fixture.num} ${fixture.slug} expected status="detect_only", got ${JSON.stringify(res.body)}`,
  );
  assert.match(
    String(res.body?.guidance ?? res.body?.message ?? res.rawText),
    /official API|user-authorized MCP/i,
    `#${fixture.num} ${fixture.slug} expected official API / user-authorized MCP guidance`,
  );
  if (expectHandoff) {
    const handoff = res.body?.handoffAdapter ?? res.body?.detectOnly?.handoffAdapter;
    assert.ok(
      handoff === expectHandoff || new RegExp(expectHandoff, 'i').test(res.rawText),
      `#${fixture.num} ${fixture.slug} expected handoff to ${expectHandoff}, got ${JSON.stringify(res.body)}`,
    );
  }

  assert.equal(
    router.countRequests(entryObj.hostname, entryObj.pathname),
    0,
    `#${fixture.num} ${fixture.slug} detect-only MUST NOT issue origin scrape request to ${entryObj.hostname}${entryObj.pathname}`,
  );
  return res;
}

// ============================================================================
// Category I: Federal Law & Courts (#61–#72)
// ============================================================================
describe('Tier 1 Wave 2C — I. Federal Law & Courts (#61–#72)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 61 && f.num <= 72);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);

    const ecfr = WAVE2C_BY_NUM[67];
    router.json(
      (u) => u.hostname === 'www.ecfr.gov' && u.pathname === '/api/search/v1/results',
      {
        results: [
          {
            headings: { title: 'Title 16', part: 'Part 312' },
            full_text_excerpt: 'Children’s Online Privacy Protection Rule (COPPA)',
            hierarchy: { title: '16', part: '312' },
          },
        ],
        meta: { current_page: 1, total_count: 1 },
      },
    );
    if (ecfr?.disallowedTwinUrl) {
      router.status(ecfr.disallowedTwinUrl, 403, 'Disallowed by robots.txt');
    }

    hub = await createHubInstance({ router, dataGovApiKey: DATA_GOV_TEST_KEY });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (DETECT_ONLY_NUMS.has(fixture.num)) {
      test(`#${fixture.num} ${fixture.slug} (detect-only): returns structured guidance${fixture.num === 64 ? ' + courtlistener handoff' : ''} with zero origin calls`, async () => {
        await assertDetectOnlyAdapter(hub, router, fixture, {
          expectHandoff: fixture.num === 64 ? 'courtlistener' : null,
        });
      });
    } else if (fixture.num === 67) {
      test('#67 ecfr (pub): allowed structure route succeeds and never requests /api/versioner/v1/full/*', async () => {
        await assertWave2CAdapter(hub, router, fixture);
        assert.equal(
          router.countRequests('www.ecfr.gov', '/api/versioner/v1/full/'),
          0,
          'eCFR MUST NOT request disallowed /api/versioner/v1/full/* path',
        );
      });

      test('#67 ecfr (pub): allowed /api/search/v1/ route succeeds cleanly', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.allowedSearchUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200);
        assert.equal(res.body?.ok, true);
        assert.equal(res.body?.extractorId, 'ecfr');
        const searchable = extractSearchableOutput(res.body);
        assertExtractedContains(searchable, '312', '#67 ecfr search');
        assert.ok(router.countRequests('www.ecfr.gov', '/api/search/v1/results') >= 1);
        assert.equal(router.countRequests('www.ecfr.gov', '/api/versioner/v1/full/'), 0);
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts official payload cleanly${API_DATA_GOV_NUMS.has(fixture.num) || KEYED_NUMS.has(fixture.num) ? ' without key leaks' : ''}`, async () => {
        await assertWave2CAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category J: Money, Elections & Contracts (#73–#86)
// ============================================================================
describe('Tier 1 Wave 2C — J. Money, Elections & Contracts (#73–#86)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 73 && f.num <= 86);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router, dataGovApiKey: DATA_GOV_TEST_KEY });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (DETECT_ONLY_NUMS.has(fixture.num)) {
      test(`#${fixture.num} ${fixture.slug} (detect-only): refuses scraping with official API/MCP guidance and zero origin calls`, async () => {
        await assertDetectOnlyAdapter(hub, router, fixture);
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertWave2CAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category K: Economy & Statistics (#87–#94)
// ============================================================================
describe('Tier 1 Wave 2C — K. Economy & Statistics (#87–#94)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 87 && f.num <= 94);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router, dataGovApiKey: DATA_GOV_TEST_KEY });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts expected tokens, fields, and routes outbound without key leaks`, async () => {
      await assertWave2CAdapter(hub, router, fixture);
    });
  }
});

// ============================================================================
// Category L: Health & Healthcare (#95–#101)
// ============================================================================
describe('Tier 1 Wave 2C — L. Health & Healthcare (#95–#101)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 95 && f.num <= 101);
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
    test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
      await assertWave2CAdapter(hub, router, fixture);
    });
  }
});

// ============================================================================
// Category M: Science, Weather & Places (#102–#114)
// ============================================================================
describe('Tier 1 Wave 2C — M. Science, Weather & Places (#102–#114)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 102 && f.num <= 114);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);

    const osm = WAVE2C_BY_NUM[114];
    if (osm?.overpassUrl) {
      router.setRobots('overpass-api.de', osm.robotsTxt);
      router.json(osm.overpassUrl, {
        version: 0.6,
        elements: [
          {
            type: 'relation',
            id: 132456,
            tags: { name: 'Boulder', boundary: 'administrative', admin_level: '8' },
          },
        ],
      });
    }

    hub = await createHubInstance({ router, dataGovApiKey: DATA_GOV_TEST_KEY });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    if (fixture.num === 102) {
      test('#102 weather-gov (pub): extracts NWS forecast point and sends identifying User-Agent header', async () => {
        await assertWave2CAdapter(hub, router, fixture);
        const weatherReqs = router.getRequests('api.weather.gov');
        assert.ok(weatherReqs.length >= 1, 'Expected at least 1 outbound request to api.weather.gov');
        for (const req of weatherReqs) {
          const ua = req.headers['user-agent'] ?? '';
          assert.ok(
            ua.trim().length >= 5,
            `Expected identifying User-Agent header on api.weather.gov request, got "${ua}"`,
          );
        }
      });
    } else if (fixture.num === 114) {
      test('#114 openstreetmap (pub): Nominatim happy-path extraction sends identifying User-Agent header', async () => {
        await assertWave2CAdapter(hub, router, fixture);
        const nominatimReqs = router.getRequests('nominatim.openstreetmap.org');
        assert.ok(nominatimReqs.length >= 1, 'Expected outbound request to nominatim.openstreetmap.org');
        for (const req of nominatimReqs) {
          const ua = req.headers['user-agent'] ?? '';
          assert.ok(
            ua.trim().length >= 5,
            `Expected identifying User-Agent header on nominatim.openstreetmap.org, got "${ua}"`,
          );
        }
      });

      test('#114 openstreetmap (pub): Overpass happy-path extraction sends identifying User-Agent header', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: `${fixture.overpassUrl}?data=${encodeURIComponent('[out:json];relation(132456);out;')}`,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200);
        assert.equal(res.body?.ok, true);
        assert.equal(res.body?.extractorId, 'openstreetmap');
        const searchable = extractSearchableOutput(res.body);
        assertExtractedContains(searchable, 'Boulder', '#114 overpass Boulder');
        const overpassReqs = router.getRequests('overpass-api.de', '/api/interpreter');
        assert.ok(overpassReqs.length >= 1, 'Expected outbound request to overpass-api.de/api/interpreter');
        for (const req of overpassReqs) {
          const ua = req.headers['user-agent'] ?? '';
          assert.ok(ua.trim().length >= 5, `Expected identifying User-Agent on Overpass request, got "${ua}"`);
        }
      });
    } else {
      test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
        await assertWave2CAdapter(hub, router, fixture);
      });
    }
  }
});

// ============================================================================
// Category N: Transport & Vehicles (#115–#120)
// ============================================================================
describe('Tier 1 Wave 2C — N. Transport & Vehicles (#115–#120)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 115 && f.num <= 120);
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
    test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
      await assertWave2CAdapter(hub, router, fixture);
    });
  }
});

// ============================================================================
// Category O: IP, Archives & Culture (#121–#130)
// ============================================================================
describe('Tier 1 Wave 2C — O. IP, Archives & Culture (#121–#130)', () => {
  const fixtures = WAVE2C_FIXTURES.filter((f) => f.num >= 121 && f.num <= 130);
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, fixtures);
    hub = await createHubInstance({ router, dataGovApiKey: DATA_GOV_TEST_KEY });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of fixtures) {
    test(`#${fixture.num} ${fixture.slug} (${fixture.authMode}): extracts expected tokens, fields, and routes outbound`, async () => {
      await assertWave2CAdapter(hub, router, fixture);
    });
  }
});

// ============================================================================
// Wave 2C /v1/extractors Registry Coverage (#61–#130)
// ============================================================================
describe('Tier 1 Wave 2C — /v1/extractors Registry Coverage (#61–#130)', () => {
  test('/v1/extractors exposes all 67 active Wave 2C adapter slugs (#61–#130 minus detect-only #64/#72/#83)', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.extractors();
      assert.equal(res.status, 200);
      assert.equal(res.body?.ok, true);
      assert.ok(Array.isArray(res.body?.extractors), 'Expected extractors array from /v1/extractors');

      const registeredIds = new Set(res.body.extractors.map((e) => e.id));
      const activeWave2C = WAVE2C_FIXTURES.filter((f) => !DETECT_ONLY_NUMS.has(f.num));
      assert.equal(activeWave2C.length, 67);

      const missingSlugs = [];
      for (const fixture of activeWave2C) {
        if (!registeredIds.has(fixture.slug)) {
          missingSlugs.push(`#${fixture.num} ${fixture.slug}`);
        }
      }
      assert.deepEqual(
        missingSlugs,
        [],
        `Missing Wave 2C adapters in GET /v1/extractors: ${missingSlugs.join(', ')}`,
      );
    });
  });
});
