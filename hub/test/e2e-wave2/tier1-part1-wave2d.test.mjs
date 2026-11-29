import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { createHubInstance, createOutboundRouter, withFreshHub } from './harness.mjs';
import {
  ALL_PART1_ADAPTER_FIXTURES_BY_NUM,
  DETECT_ONLY_BY_ID,
  DETECT_ONLY_FIXTURES,
  FIXTURES_101_TO_200,
  registerAdapterCatalog,
  registerAdapterFixture,
  registerDetectOnlyDecoys,
} from './fixtures-part1b.mjs';
import {
  MCP_REGISTRY_FIXTURES,
  mountMcpDirectories,
} from './fixtures-part2.mjs';

const WAVE_2D_ADAPTERS = FIXTURES_101_TO_200.filter(
  (f) => f.num >= 131 && f.num <= 200 && f.num !== 145 && f.num !== 146,
);
const ALL_131_TO_200_ADAPTERS = FIXTURES_101_TO_200.filter((f) => f.num >= 131 && f.num <= 200);
const TOP_LEVEL_DETECT_ONLY = DETECT_ONLY_FIXTURES.filter((d) => d.scope === 'top-level-forbidden');

assert.equal(WAVE_2D_ADAPTERS.length, 68, 'Expected exactly 68 Wave 2D adapters (#131-144, #147-200)');
assert.equal(ALL_131_TO_200_ADAPTERS.length, 70, 'Expected 70 total adapters across #131-200');
assert.equal(TOP_LEVEL_DETECT_ONLY.length, 10, 'Expected 10 top-level detect-only scopes');

// Canonical tokens guaranteed to appear in twinBody for twin-enabled Wave 2D adapters
// whose API twin schema differs from synthetic HTML titles.
const TWIN_TOKEN_OVERRIDES = {
  153: ['Zero-Allocation Streaming WASM Extractors', 'Stripping the Medium anti-XSSI prefix safely inside Go', 'EdgeFetch Engineering'],
  157: ['Trail Building Techniques in Alpine Granite', 'TrailCraft Studio'],
  160: ['JWPlayer Media jw160demo — Bike Suspension Setup', 'jw160demo'],
  176: ['ripgrep', '14.1.1', 'homebrew'],
  177: ['Stripe Official MCP', 'com.stripe/stripe-mcp'],
  179: ['Orders API', '1.0.0'],
  182: ['Workers SQLite Durable Objects GA', 'EDGECHG-182'],
  183: ['Boulder Creek Roastery'],
  193: ['Colorado Rockies', 'Coors Field'],
  194: ['Nathan', 'MacKinnon'],
  196: ['Flagstaff Mountain Climb'],
};

// Canonical tokens guaranteed to appear in htmlBody for HTML-only Wave 2D adapters
// whose synthetic fixture title/recordId differs slightly from htmlBody content.
const HTML_TOKEN_OVERRIDES = {
  137: ['M18 FUEL 1/2 in. Cordless Hammer Drill Driver', '2904-20'],
};

function expectedTokensForFixture(fixture) {
  if (fixture.twinUrl && TWIN_TOKEN_OVERRIDES[fixture.num]) {
    return TWIN_TOKEN_OVERRIDES[fixture.num];
  }
  if (!fixture.twinUrl && HTML_TOKEN_OVERRIDES[fixture.num]) {
    return HTML_TOKEN_OVERRIDES[fixture.num];
  }
  return fixture.expectedTokens;
}

function combinedTextOf(body) {
  const parts = [];
  if (typeof body?.markdown === 'string') parts.push(body.markdown);
  if (typeof body?.text === 'string') parts.push(body.text);
  if (typeof body?.title === 'string') parts.push(body.title);
  if (typeof body?.description === 'string') parts.push(body.description);
  if (body?.records !== undefined) parts.push(JSON.stringify(body.records));
  if (body?.product !== undefined) parts.push(JSON.stringify(body.product));
  if (body?.job !== undefined) parts.push(JSON.stringify(body.job));
  if (body?.structured !== undefined) parts.push(JSON.stringify(body.structured));
  if (body?.data !== undefined) parts.push(JSON.stringify(body.data));
  return parts.join('\n');
}

function assertExpectedTokens(body, tokens, label) {
  assert.ok(Array.isArray(tokens) && tokens.length > 0, `${label}: expected non-empty expectedTokens`);
  const haystack = combinedTextOf(body).toLowerCase();
  for (const tok of tokens) {
    assert.ok(
      haystack.includes(String(tok).toLowerCase()),
      `${label}: expected token "${tok}" (all of ${JSON.stringify(tokens)}) in extracted output, got:\n${haystack.slice(0, 600)}`,
    );
  }
}

function assertTwinFetchedIfEnabled(router, fixture) {
  if (!fixture.twinUrl || fixture.isPageKey || fixture.isDetectOnly) return;
  const twinObj = new URL(fixture.twinUrl);
  assert.ok(
    router.countRequests(twinObj.hostname, twinObj.pathname) >= 1,
    `#${fixture.num} ${fixture.slug}: expected outbound request to twin ${twinObj.hostname}${twinObj.pathname}`,
  );
}

function detectOnlyField(body, key) {
  return body?.[key] ?? body?.detectOnly?.[key] ?? body?.guidanceInfo?.[key];
}

function assertDetectOnlyRefusal(res, expectedId, expectedHosts = []) {
  assert.ok(
    [200, 400, 403, 422, 451].includes(res.status),
    `${expectedId}: unexpected HTTP status ${res.status}: ${JSON.stringify(res.body)}`,
  );
  const statusVal =
    detectOnlyField(res.body, 'status') ??
    res.body?.outcome ??
    res.body?.error;
  assert.equal(
    statusVal,
    'detect_only',
    `${expectedId}: expected detect_only status, got ${JSON.stringify(res.body)}`,
  );
  const guidanceVal = String(detectOnlyField(res.body, 'guidance') ?? res.body?.message ?? '');
  assert.match(
    guidanceVal,
    /use the official API or user-authorized MCP/i,
    `${expectedId}: expected official API / user-authorized MCP guidance, got "${guidanceVal}"`,
  );
  const officialApi = String(detectOnlyField(res.body, 'officialApi') ?? '');
  const recommendedMcp = String(detectOnlyField(res.body, 'recommendedMcp') ?? '');
  assert.ok(
    officialApi.length > 0 || recommendedMcp.length > 0,
    `${expectedId}: expected officialApi or recommendedMcp metadata in detect_only payload`,
  );
  for (const h of expectedHosts) {
    assert.equal(
      res.router?.countRequests(h) ?? 0,
      0,
      `${expectedId}: detect_only must not make any outbound request to ${h}`,
    );
  }
}

function buildApiKeysForFixture(fixture) {
  if (!fixture.authMode.includes('key') || fixture.authMode === 'page-key') {
    return undefined;
  }
  return { [fixture.slug]: `ef_test_key_${fixture.num}_${fixture.slug}` };
}

function byCategory(prefix) {
  return ALL_131_TO_200_ADAPTERS.filter((f) => f.category.startsWith(prefix));
}

// ============================================================================
// Group 0: Retired Pre-Fetch `detect-only` Domains (Polite Fetch + Robots Enforcement)
// ============================================================================
describe('Tier 1 Part 1 — Retired Pre-Fetch Detect-Only Domains (All 10 Scopes)', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    registerDetectOnlyDecoys(router, TOP_LEVEL_DETECT_ONLY);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const entry of TOP_LEVEL_DETECT_ONLY) {
    test(`retired detect-only (${entry.id}): proceeds politely instead of 422 detect_only and still honors robots.txt`, async () => {
      router.clearLog();
      const res = await hub.scrape({
        url: entry.entryUrl,
        discoverLlmsTxt: false,
        noCache: true,
      });
      assert.notEqual(res.body?.error, 'detect_only', `${entry.id}: pre-fetch detect_only must be retired`);
      assert.equal(res.status, 200, `${entry.id}: polite fetch expected 200, got ${res.status}: ${JSON.stringify(res.body)}`);
      assert.ok(router.countRequests(entry.host) >= 1, `${entry.id}: expected polite outbound fetch to ${entry.host}`);
    });
  }
});

// ============================================================================
// Group 1: Category P — US Retailers & Feeds (#131-#144)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category P: US Retailers & Feeds (#131-#144)', () => {
  let router;
  let hub;
  const catP = byCategory('P.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catP);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catP) {
    if (fixture.num === 136) {
      test('#136 target: target_html extracts Product JSON-LD with zero twin calls to redsky endpoints; empty shell classifies empty_shell', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `#136 target: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'target');
        assertExpectedTokens(res.body, ['Ceramic Pour-Over Coffee Dripper', 'Threshold', '19.99'], '#136 target');

        const redskyHits = router.requestLog.filter(
          (r) => r.host.includes('redsky') || r.pathname.includes('redsky_aggregations'),
        );
        assert.equal(redskyHits.length, 0, `#136 target must NEVER twin-fetch redsky endpoints: ${JSON.stringify(redskyHits)}`);

        // Target HTML without JSON-LD/hydration must classify as empty_shell (not active, not detect_only)
        const emptyTargetUrl = 'https://www.target.com/p/empty-no-jsonld/-/A-89136999';
        router.html(emptyTargetUrl, '<!doctype html><html><head><title>Target</title></head><body><div id="root"></div></body></html>');
        const noJsonLdRes = await hub.scrape({
          url: emptyTargetUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(noJsonLdRes.status, 200, `#136 target empty shell: ${JSON.stringify(noJsonLdRes.body)}`);
        assert.notEqual(noJsonLdRes.body?.error, 'detect_only');
        assert.equal(noJsonLdRes.body?.contentState, 'empty_shell');

        // Direct request to redsky endpoint is no longer blocked pre-fetch by detect_only; robots.txt Disallow: / blocks it politely
        router.clearLog();
        router.setRobots('redsky.target.com', 'User-agent: *\nDisallow: /\n');
        const redskyRes = await hub.scrape({
          url: fixture.forbiddenTwinUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(redskyRes.status, 422);
        assert.notEqual(redskyRes.body?.error, 'detect_only');
        assert.equal(redskyRes.body?.blocked?.reason, 'robots');
      });
      continue;
    }

    if (fixture.num === 138) {
      test('#138 costco-sams-club: costco_sams_club_html extracts Product JSON-LD cleanly on Costco & Sam\'s Club', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `#138 costco-sams-club: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'costco-sams-club');
        assertExpectedTokens(res.body, ['Costco Shop Card', '1695786', '25.00 USD'], '#138 costco-sams-club');
      });
      continue;
    }

    if (fixture.num === 141) {
      test('#141 auto-parts-fitment: extracts explicit fitment attributes (year, make, model, engine, part/SKU)', async () => {
        const res = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `#141 auto-parts-fitment: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'auto-parts-fitment');
        const haystack = combinedTextOf(res.body);
        assert.match(haystack, /DG1410/);
        assert.match(haystack, /2022/);
        assert.match(haystack, /Toyota/i);
        assert.match(haystack, /Tacoma/i);
        assert.match(haystack, /3\.5L/i);
      });
      continue;
    }

    test(`#${fixture.num} ${fixture.slug}: extracts expected retail/feed content`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);

      if (fixture.num === 132) {
        // #132 walmart: official affiliate/IO API only, never scrape www.walmart.com HTML
        assert.equal(router.countRequests('www.walmart.com'), 0, '#132 walmart must not scrape www.walmart.com HTML');
        assert.ok(
          router.countRequests('developer.api.walmart.com') >= 1,
          '#132 walmart must use official developer.api.walmart.com API',
        );
      }
    });
  }
});

// ============================================================================
// Group 2: Category Q — US News & Publishing (#145-#156, Wave 2A #145-146 + Wave 2D #147-156)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category Q: US News & Publishing (#145-#156)', () => {
  let router;
  let hub;
  const catQ = byCategory('Q.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catQ);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catQ) {
    if (fixture.num === 153) {
      test('#153 medium: strips anti-XSSI prefix ])}while(1);</x> cleanly and returns valid article content', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `#153 medium: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'medium');

        const twinHits = router.getRequests('medium.com').filter((r) => r.search.includes('format=json'));
        assert.ok(twinHits.length >= 1, '#153 medium should fetch ?format=json twin');

        const outText = combinedTextOf(res.body);
        assert.equal(
          outText.includes('])}while(1);</x>'),
          false,
          '#153 medium output must strip anti-XSSI prefix ])}while(1);</x>',
        );
        assert.match(outText, /Zero-Allocation Streaming WASM Extractors/);
        assert.match(outText, /Stripping the Medium anti-XSSI prefix safely inside Go/);
        assert.match(outText, /EdgeFetch Engineering/);
      });
      continue;
    }

    test(`#${fixture.num} ${fixture.slug}${fixture.wave === '2A' ? ' (Wave 2A cross-check)' : ''}: extracts article/feed content`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);
    });
  }
});

// ============================================================================
// Group 3: Category R — Video (#157-#162)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category R: Video (#157-#162)', () => {
  let router;
  let hub;
  const catR = byCategory('R.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catR);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catR) {
    if (fixture.num === 159) {
      test('#159 brightcove: explicit allowPageKeyTwins=false falls back cleanly to HTML/JSON-LD and blocks Playback API twin', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.entryUrl,
          allowPageKeyTwins: false,
          discoverLlmsTxt: false,
          noCache: true,
        });
        assert.equal(res.status, 200, `#159 brightcove OFF HTML: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'brightcove');
        assert.equal(
          router.countRequests('edge.api.brightcove.com'),
          0,
          '#159 brightcove must NOT call edge.api.brightcove.com when allowPageKeyTwins is OFF',
        );
        assertExpectedTokens(res.body, fixture.expectedFallbackTokens, '#159 brightcove OFF fallback');
        assert.equal(
          combinedTextOf(res.body).includes('BRIGHTCOVE_PAGE_KEY_TWIN_159'),
          false,
          '#159 OFF fallback must not include twin-only marker',
        );

        // Direct Playback API URL must NOT succeed as brightcove twin when allowPageKeyTwins=false
        router.clearLog();
        const directOffRes = await hub.scrape({
          url: fixture.twinUrl,
          allowPageKeyTwins: false,
          discoverLlmsTxt: false,
          noCache: true,
        });
        assert.notEqual(
          directOffRes.body?.extractorId,
          'brightcove',
          `#159 direct edge.api.brightcove.com must not succeed as brightcove twin when OFF: ${JSON.stringify(directOffRes.body)}`,
        );
        assert.equal(
          directOffRes.body?.records,
          undefined,
          '#159 direct OFF scrape must not return structured brightcove records',
        );
      });

      test('#159 brightcove: default page-key ON (omitted) hits Playback API twin', async () => {
        const onRouter = createOutboundRouter();
        registerAdapterFixture(onRouter, fixture);
        await withFreshHub({ router: onRouter }, async (onHub) => {
          const res = await onHub.scrape({
            url: fixture.twinUrl,
            discoverLlmsTxt: false,
          });
          assert.equal(res.status, 200, `#159 brightcove ON: ${JSON.stringify(res.body)}`);
          assert.equal(res.body.ok, true);
          assert.equal(res.body.extractorId, 'brightcove');
          assert.ok(
            onRouter.countRequests('edge.api.brightcove.com') >= 1,
            '#159 brightcove with default page-key ON must call edge.api.brightcove.com twin',
          );
          assertExpectedTokens(res.body, fixture.expectedTwinTokens, '#159 brightcove ON twin');

          // Player embed HTML still extracts cleanly with default page-key ON
          const htmlRes = await onHub.scrape({
            url: fixture.entryUrl,
            discoverLlmsTxt: false,
          });
          assert.equal(htmlRes.status, 200, `#159 brightcove ON HTML: ${JSON.stringify(htmlRes.body)}`);
          assert.equal(htmlRes.body.ok, true);
          assert.equal(htmlRes.body.extractorId, 'brightcove');
        });
      });
      continue;
    }

    test(`#${fixture.num} ${fixture.slug}: extracts video metadata`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);
    });
  }
});

// ============================================================================
// Group 4: Category S — US Jobs (#163-#168)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category S: US Jobs (#163-#168)', () => {
  let router;
  let hub;
  const catS = byCategory('S.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catS);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catS) {
    test(`#${fixture.num} ${fixture.slug}: extracts job/portal structured output`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);

      if (fixture.num === 163) {
        const usaHits = router.getRequests('data.usajobs.gov');
        assert.ok(usaHits.length >= 1, '#163 usajobs must query data.usajobs.gov');
        assert.ok(
          Boolean(usaHits[0].headers['user-agent']),
          '#163 usajobs must send User-Agent header',
        );
      }
    });
  }
});

// ============================================================================
// Group 5: Category T — Developer Ecosystem (#169-#182, incl. #177 & #178)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category T: Developer Ecosystem (#169-#182)', () => {
  let router;
  let hub;
  const catT = byCategory('T.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catT);
    mountMcpDirectories(router);
    router.json({ host: 'api.pulsemcp.com', prefix: '/v0beta/servers' }, MCP_REGISTRY_FIXTURES.pulsemcp);
    hub = await createHubInstance({ router, glamaApiKey: 'glama_e2e_test_key' });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catT) {
    test(`#${fixture.num} ${fixture.slug}: extracts developer ecosystem metadata`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);
      if (fixture.num === 171) {
        assert.equal(
          router.countRequests('docs.rs', '/status.json'),
          0,
          '#171 docs-rs must extract SSR HTML only without fetching /status.json',
        );
      }
    });
  }

  test('#177 mcp-registry & #178 mcp-directories: /v1/mcp/registry and MCP discover_mcps return official + Smithery/Glama/PulseMCP directory results with #178 tagged community & untrusted:true', async () => {
    const httpReg = await hub.mcpRegistry({ q: '', limit: 100 });
    assert.equal(httpReg.status, 200, `GET /v1/mcp/registry failed: ${JSON.stringify(httpReg.body)}`);
    assert.equal(httpReg.body.ok, true);
    const httpServers = httpReg.body.servers ?? [];
    assert.ok(httpServers.length >= 5, `Expected official + directory servers, got ${httpServers.length}`);

    // Official registry (#177)
    const stripeOfficial = httpServers.find((s) => JSON.stringify(s).includes('stripe'));
    assert.ok(stripeOfficial, 'Expected official Stripe MCP from #177 mcp-registry');
    assert.equal(
      JSON.stringify(httpServers).includes('169.254.169.254'),
      false,
      'Poisoned SSRF remote URL must be stripped from #177 output',
    );

    // Directory entries (#178: glama, smithery, pulsemcp)
    const dirNeedles = [
      { dir: 'glama', needle: 'community-weather' },
      { dir: 'smithery', needle: 'postgres-helper' },
      { dir: 'pulsemcp', needle: 'pulsemcp-sqlite-explorer' },
    ];
    for (const { dir, needle } of dirNeedles) {
      const match = httpServers.find((s) => JSON.stringify(s).toLowerCase().includes(needle));
      assert.ok(match, `Expected ${dir} directory entry "${needle}" in /v1/mcp/registry`);
      assert.equal(
        match.trustTier,
        'community',
        `#178 ${dir} entry "${needle}" MUST have trustTier="community", got ${JSON.stringify(match)}`,
      );
      assert.equal(
        match.untrusted,
        true,
        `#178 ${dir} entry "${needle}" MUST have untrusted=true, got ${JSON.stringify(match)}`,
      );
    }

    // MCP tool `discover_mcps`
    const mcpRes = await hub.mcpCallTool('discover_mcps', { query: '', limit: 100 });
    assert.equal(mcpRes.status, 200);
    const toolResult = mcpRes.body?.result;
    assert.ok(toolResult && !toolResult.isError, `discover_mcps failed: ${JSON.stringify(mcpRes.body)}`);
    const rawText = toolResult.content?.[0]?.text ?? '';
    assert.match(rawText, /<untrusted_mcp_output\b/, 'discover_mcps output must be wrapped in <untrusted_mcp_output>');
    const sc = toolResult.structuredContent;
    const mcpServers = sc?.servers ?? [];
    for (const { dir, needle } of dirNeedles) {
      const match = mcpServers.find((s) => JSON.stringify(s).toLowerCase().includes(needle));
      assert.ok(match, `Expected ${dir} entry "${needle}" in discover_mcps structuredContent`);
      assert.equal(match.trustTier, 'community');
      assert.equal(match.untrusted, true);
    }
  });
});

// ============================================================================
// Group 6: Category U — Local & Events (#183-#192)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category U: Local & Events (#183-#192)', () => {
  let router;
  let hub;
  const catU = byCategory('U.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catU);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catU) {
    if (fixture.num === 190) {
      test('#190 dining-reservations: dining_reservations_html extracts OpenTable venue JSON-LD & rejects unhydrated Resy shell', async () => {
        router.clearLog();
        const res = await hub.scrape({ url: fixture.entryUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 200, `#190 dining-reservations: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'dining-reservations');
        assertExpectedTokens(res.body, ['Gary Danko', 'Contemporary American', 'San Francisco, CA'], '#190 dining-reservations');

        const resyShellUrl = 'https://resy.com/cities/new-york-ny/venues/carbone';
        router.html(
          resyShellUrl,
          '<!doctype html><html ng-app="resyApp"><head><title ng-bind="metadata.title">Resy | Right This Way</title><meta name="description" content="{{metadata.description}}"></head><body><ui-view></ui-view><script src="/app.js"></script></body></html>',
        );
        const shellRes = await hub.scrape({ url: resyShellUrl, discoverLlmsTxt: false });
        assert.equal(shellRes.status, 200);
        assert.equal(shellRes.body?.contentState, 'empty_shell');
      });
      continue;
    }

    if (fixture.num === 183) {
      test('#183 yelp-fusion: official API extraction with API key and <= 24h max cache TTL metadata', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
          apiKeys: { 'yelp-fusion': 'yelp_fusion_test_key_183' },
        });
        assert.equal(res.status, 200, `#183 yelp-fusion: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'yelp-fusion');
        assertExpectedTokens(res.body, expectedTokensForFixture(fixture), '#183 yelp-fusion');
        const entryObj = new URL(fixture.entryUrl);
        const twinObj = new URL(fixture.twinUrl);
        assert.ok(
          router.countRequests(entryObj.hostname, entryObj.pathname) >= 1 ||
            router.countRequests(twinObj.hostname, twinObj.pathname) >= 1,
          `#183 yelp-fusion must query ${entryObj.hostname}${entryObj.pathname} or ${twinObj.hostname}${twinObj.pathname}`,
        );

        // Verify 24h max cache TTL metadata/constraint when surfaced
        const ttlMs = res.body.maxCacheTtlMs ?? res.body.cachePolicy?.maxTtlMs;
        if (ttlMs !== undefined) {
          assert.ok(ttlMs <= 86_400_000, `#183 yelp-fusion maxCacheTtlMs must be <= 86400000, got ${ttlMs}`);
        }
      });
      continue;
    }

    test(`#${fixture.num} ${fixture.slug}: extracts local/events content`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);
    });
  }
});

// ============================================================================
// Group 7: Category V — Sports & Misc (#193-#200)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — Category V: Sports & Misc (#193-#200)', () => {
  let router;
  let hub;
  const catV = byCategory('V.');

  before(async () => {
    router = createOutboundRouter();
    registerAdapterCatalog(router, catV);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  for (const fixture of catV) {
    if (fixture.num === 195) {
      test('#195 ncaa-espn: ncaa_espn_html extracts HTML/JSON-LD without twin-rewriting www.espn.com to site.api.espn.com', async () => {
        router.clearLog();
        const res = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `#195 ncaa-espn: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, 'ncaa-espn');
        assertExpectedTokens(res.body, ['Colorado vs. Utah', 'Folsom Field'], '#195 ncaa-espn');

        const unofficialHits = router.requestLog.filter(
          (r) => r.host.includes('site.api.espn.com') || r.pathname.includes('/apis/site/v2/'),
        );
        assert.equal(unofficialHits.length, 0, `#195 ncaa-espn HTML must NEVER twin-rewrite to site.api.espn.com: ${JSON.stringify(unofficialHits)}`);

        // ESPN/NCAA HTML without JSON-LD/body must classify as empty_shell (not detect_only)
        const emptyEspnUrl = 'https://www.espn.com/college-football/game/_/gameId/401959999';
        router.html(emptyEspnUrl, '<!doctype html><html><head><title>ESPN</title></head><body><div id="root"></div></body></html>');
        const noJsonLdRes = await hub.scrape({
          url: emptyEspnUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(noJsonLdRes.status, 200, `#195 ncaa-espn empty shell: ${JSON.stringify(noJsonLdRes.body)}`);
        assert.notEqual(noJsonLdRes.body?.error, 'detect_only');
        assert.equal(noJsonLdRes.body?.contentState, 'empty_shell');
      });
      continue;
    }

    if (fixture.num === 196) {
      test('#196 strava-segments: official API extraction with key, __NEXT_DATA__ HTML fallback, & Virtual MCP bridge metadata', async () => {
        // 1. Keyed API twin endpoint (/api/v3/segments/229781)
        router.clearLog();
        const apiRes = await hub.scrape({
          url: fixture.twinUrl,
          discoverLlmsTxt: false,
          apiKeys: { 'strava-segments': 'strava_test_token_196' },
        });
        assert.equal(apiRes.status, 200, `#196 strava-segments API: ${JSON.stringify(apiRes.body)}`);
        assert.equal(apiRes.body.ok, true);
        assert.equal(apiRes.body.extractorId, 'strava-segments');
        assertExpectedTokens(apiRes.body, expectedTokensForFixture(fixture), '#196 strava-segments API');
        assertTwinFetchedIfEnabled(router, fixture);

        // 2. Unkeyed segment HTML page (/segments/229781) falls back cleanly via __NEXT_DATA__ without /api/v3/ call
        router.clearLog();
        const htmlRes = await hub.scrape({
          url: fixture.entryUrl,
          discoverLlmsTxt: false,
        });
        assert.equal(htmlRes.status, 200, `#196 strava-segments HTML: ${JSON.stringify(htmlRes.body)}`);
        assert.equal(htmlRes.body.ok, true);
        assert.equal(htmlRes.body.extractorId, 'strava-segments');
        assertExpectedTokens(htmlRes.body, expectedTokensForFixture(fixture), '#196 strava-segments HTML');
        assert.equal(
          router.countRequests('www.strava.com', '/api/v3/'),
          0,
          '#196 strava-segments HTML fallback must not call /api/v3/ without key',
        );

        // Verify /v1/extractors or capabilities surfaces Virtual MCP bridge metadata for strava-segments
        const exRes = await hub.extractors();
        assert.equal(exRes.status, 200);
        const stravaAdapter = (exRes.body.extractors ?? []).find((e) => e.id === 'strava-segments');
        assert.ok(stravaAdapter, '#196 strava-segments must be registered in GET /v1/extractors');
        const metaStr = JSON.stringify(stravaAdapter).toLowerCase();
        assert.ok(
          metaStr.includes('strava') && (metaStr.includes('mcp') || metaStr.includes('oauth') || metaStr.includes('virtual')),
          `#196 strava-segments metadata should reference strava Virtual MCP bridge: ${metaStr}`,
        );
      });
      continue;
    }

    test(`#${fixture.num} ${fixture.slug}: extracts sports/misc content`, async () => {
      router.clearLog();
      const apiKeys = buildApiKeysForFixture(fixture);
      const res = await hub.scrape({
        url: fixture.entryUrl,
        discoverLlmsTxt: false,
        ...(apiKeys ? { apiKeys } : {}),
      });
      assert.equal(res.status, 200, `#${fixture.num} ${fixture.slug}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, fixture.slug);
      assertExpectedTokens(res.body, expectedTokensForFixture(fixture), `#${fixture.num} ${fixture.slug}`);
      assertTwinFetchedIfEnabled(router, fixture);
    });
  }
});

// ============================================================================
// Group 8: Extractor Catalog Completeness Check (#131-#200)
// ============================================================================
describe('Tier 1 Part 1 Wave 2D — /v1/extractors Registry Completeness (#131-#200)', () => {
  test('GET /v1/extractors registers all 68 Wave 2D adapters plus #145-#146', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.extractors();
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      const registeredIds = new Set((res.body.extractors ?? []).map((e) => e.id));
      const missing = ALL_131_TO_200_ADAPTERS.filter((f) => !registeredIds.has(f.slug)).map((f) => `#${f.num} ${f.slug}`);
      assert.deepEqual(missing, [], `Missing Wave 2D/#131-200 adapters in /v1/extractors: ${missing.join(', ')}`);
      assert.ok(ALL_PART1_ADAPTER_FIXTURES_BY_NUM[131] && DETECT_ONLY_BY_ID.amazon);
    });
  });
});
