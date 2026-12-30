import assert from 'node:assert/strict';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import {
  buildHubFetchPayload,
  computeNextStreaks,
  formatRotStateComment,
  parseRotStateComment,
  promoteWorkingExampleUrl,
  quarantineAdapter,
  repairBrokenAdapterWithLLM,
  runAutoHeal,
  upgradeAdapterToKeyMode,
  validateCandidateAdapterYaml,
} from './adapter-auto-heal.mjs';

function makeTempRepo() {
  const root = mkdtempSync(join(tmpdir(), 'edgefetch-autoheal-test-'));
  mkdirSync(join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api', 'fixtures'), { recursive: true });
  mkdirSync(join(root, 'internal', 'extract', 'adapters', 'developer', 'beta-site', 'fixtures'), { recursive: true });
  mkdirSync(join(root, 'internal', 'extract', 'testdata', 'adapter_goldens'), { recursive: true });
  mkdirSync(join(root, 'docs', 'adapters'), { recursive: true });

  writeFileSync(
    join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api', 'adapter.yaml'),
    [
      'id: alpha-api',
      'name: Alpha API',
      'category: developer',
      'dsl: 2',
      'auth_mode: pub',
      'domains:',
      '  - alpha.example.com',
      '  - shared.example.com',
      'exampleUrls:',
      '  - https://alpha.example.com/old',
      '  - https://alpha.example.com/fresh',
      '',
    ].join('\n'),
  );
  writeFileSync(
    join(root, 'internal', 'extract', 'testdata', 'adapter_goldens', 'alpha-api.golden.json'),
    '{"markdown":"Alpha extracted content with enough characters to be valid golden output for verification."}\n',
  );

  writeFileSync(
    join(root, 'internal', 'extract', 'adapters', 'developer', 'beta-site', 'adapter.yaml'),
    [
      'id: beta-site',
      'name: Beta Site',
      'category: developer',
      'dsl: 2',
      'auth_mode: pub',
      'domains:',
      '  - beta.example.com',
      '  - shared.example.com',
      'exampleUrls:',
      '  - https://beta.example.com/item/1',
      '',
    ].join('\n'),
  );
  writeFileSync(
    join(root, 'internal', 'extract', 'testdata', 'adapter_goldens', 'beta-site.golden.json'),
    '{"markdown":"Beta extracted content with enough characters to be valid golden output."}\n',
  );

  writeFileSync(
    join(root, 'docs', 'adapters', 'removed-adapters.json'),
    `${JSON.stringify(
      {
        updatedAt: '2026-12-27',
        policy: 'test',
        sharedDomainsExempt: [],
        removed: [
          {
            id: 'old-blocked',
            reason: 'blocked_by_site',
            removedAt: '2026-12-27',
            domains: ['blocked.example.com'],
          },
        ],
      },
      null,
      2,
    )}\n`,
  );

  writeFileSync(
    join(root, 'docs', 'adapters', 'live-status.json'),
    `${JSON.stringify(
      {
        checkedAt: '2026-12-27',
        total: 2,
        methodology: { runner: 'test', authModeReconciliation: '' },
        summary: { works: 2, needs_key: 0, blocked_by_site: 0, robots: 0, broken: 0 },
        adapters: {
          'alpha-api': { status: 'works', checkedAt: '2026-12-27', liveTested: true },
          'beta-site': { status: 'works', checkedAt: '2026-12-27', liveTested: true },
        },
      },
      null,
      2,
    )}\n`,
  );

  writeFileSync(
    join(root, 'README.md'),
    [
      '2/2 site adapters verified keyless',
      'In the 2026-12-27 sweep (`docs/adapters/live-status.json`), **2 of 2** declarative YAML adapters fired directly keyless out of the box (**0** required a user-supplied API key).',
      '',
    ].join('\n'),
  );

  return root;
}

test('rot state comment round-trip and streak calculation', () => {
  const prev = computeNextStreaks(null, {
    checkedAt: '2026-12-28',
    adapters: {
      a: { status: 'blocked_by_site' },
      b: { status: 'broken', detail: { upstreamOutage: true } },
      c: { status: 'robots' },
      d: { status: 'works' },
    },
  });
  assert.equal(prev.streaks.a.count, 1);
  assert.equal(prev.streaks.b.status, 'upstream_outage');
  assert.equal(prev.streaks.c.count, 1);
  assert.equal(prev.streaks.d, undefined);

  const comment = formatRotStateComment(prev);
  const parsed = parseRotStateComment(`Report body\n\n${comment}\n`);
  assert.deepEqual(parsed, prev);

  const next = computeNextStreaks(parsed, {
    checkedAt: '2026-12-29',
    adapters: {
      a: { status: 'blocked_by_site' },
      b: { status: 'broken', detail: { upstreamOutage: true } },
      c: { status: 'works' },
    },
  });
  assert.equal(next.streaks.a.count, 2);
  assert.equal(next.streaks.a.since, '2026-12-28');
  assert.equal(next.streaks.b.status, 'upstream_outage');
  assert.equal(next.streaks.b.count, 2);
  assert.equal(next.streaks.c, undefined);
});

test('promoteWorkingExampleUrl reorders exampleUrls preserving surrounding YAML', () => {
  const yaml = [
    'id: demo',
    'exampleUrls:',
    '  - https://example.com/dead',
    '  - https://example.com/alive # keep comment',
    '  - https://example.com/third',
    'dslV2:',
    '  source: {}',
  ].join('\n');
  const res = promoteWorkingExampleUrl(yaml, 'https://example.com/alive');
  assert.equal(res.changed, true);
  assert.match(
    res.yaml,
    /exampleUrls:\n  - https:\/\/example\.com\/alive # keep comment\n  - https:\/\/example\.com\/dead\n  - https:\/\/example\.com\/third\ndslV2:/,
  );
  assert.equal(promoteWorkingExampleUrl(res.yaml, 'https://example.com/alive').changed, false);
});

test('upgradeAdapterToKeyMode updates adapter.yaml, live-status.json, and README.md in lockstep', async () => {
  const root = makeTempRepo();
  try {
    const adapter = {
      id: 'alpha-api',
      authMode: 'pub',
      yamlPath: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api', 'adapter.yaml'),
    };
    const res = await upgradeAdapterToKeyMode(root, adapter, {
      compileAdapters: async () => {},
      runGoTest: async () => {},
    });
    assert.equal(res.applied, true);
    assert.match(readFileSync(adapter.yamlPath, 'utf8'), /^auth_mode:\s*key$/m);

    const live = JSON.parse(readFileSync(join(root, 'docs', 'adapters', 'live-status.json'), 'utf8'));
    assert.equal(live.summary.works, 1);
    assert.equal(live.summary.needs_key, 1);
    assert.equal(live.adapters['alpha-api'].status, 'needs_key');

    const readme = readFileSync(join(root, 'README.md'), 'utf8');
    assert.ok(readme.includes('1/2 site adapters verified keyless'));
    assert.ok(readme.includes('**1 of 2**'));
    assert.ok(readme.includes('**1** required a user-supplied API key'));
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('quarantineAdapter populates sharedDomainsExempt and rolls back atomically on test failure', async () => {
  const root = makeTempRepo();
  try {
    const adapter = {
      id: 'alpha-api',
      authMode: 'pub',
      domains: ['alpha.example.com', 'shared.example.com'],
      dir: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api'),
      yamlPath: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api', 'adapter.yaml'),
      goldenPath: join(root, 'internal', 'extract', 'testdata', 'adapter_goldens', 'alpha-api.golden.json'),
    };

    // First verify rollback on failing Go test
    const rolled = await quarantineAdapter(
      root,
      adapter,
      { reason: 'robots_disallowed', checkedAt: '2026-12-29' },
      {
        compileAdapters: async () => {},
        runGoTest: async () => {
          throw new Error('TestAlphaApiSpecial failed');
        },
      },
    );
    assert.equal(rolled.applied, false);
    assert.equal(rolled.action, 'quarantine_rolled_back');
    assert.equal(existsSync(adapter.yamlPath), true);
    assert.equal(existsSync(adapter.goldenPath), true);
    assert.equal(JSON.parse(readFileSync(join(root, 'docs', 'adapters', 'live-status.json'), 'utf8')).total, 2);

    // Now verify clean quarantine with sharedDomainsExempt protection
    const ok = await quarantineAdapter(
      root,
      adapter,
      { reason: 'blocked_by_site', checkedAt: '2026-12-29' },
      {
        compileAdapters: async () => {},
        runGoTest: async () => {},
      },
    );
    assert.equal(ok.applied, true);
    assert.equal(existsSync(adapter.dir), false);
    assert.equal(existsSync(adapter.goldenPath), false);

    const reg = JSON.parse(readFileSync(join(root, 'docs', 'adapters', 'removed-adapters.json'), 'utf8'));
    assert.ok(reg.sharedDomainsExempt.includes('shared.example.com'));
    assert.ok(!reg.sharedDomainsExempt.includes('alpha.example.com'));
    assert.ok(reg.removed.some((r) => r.id === 'alpha-api' && r.reason === 'blocked_by_site'));

    const live = JSON.parse(readFileSync(join(root, 'docs', 'adapters', 'live-status.json'), 'utf8'));
    assert.equal(live.total, 1);
    assert.equal(live.summary.works, 1);
    assert.equal(live.adapters['alpha-api'], undefined);

    const readme = readFileSync(join(root, 'README.md'), 'utf8');
    assert.ok(readme.includes('1/1 site adapters verified keyless'));
    assert.ok(readme.includes('**1 of 1**'));
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('validateCandidateAdapterYaml enforces strict jail constraints', () => {
  const removedRegistry = {
    sharedDomainsExempt: [],
    removed: [{ id: 'old-blocked', domains: ['blocked.example.com'] }],
  };
  const valid = [
    'id: demo',
    'category: developer',
    'dsl: 2',
    'auth_mode: pub',
    'domains:',
    '  - demo.example.com',
    'exampleUrls:',
    '  - https://demo.example.com/1',
  ].join('\n');

  assert.equal(validateCandidateAdapterYaml(valid, { id: 'demo', category: 'developer', removedRegistry }).ok, true);
  assert.equal(validateCandidateAdapterYaml(valid.replace('id: demo', 'id: other'), { id: 'demo', category: 'developer', removedRegistry }).ok, false);
  assert.equal(validateCandidateAdapterYaml(valid.replace('category: developer', 'category: news'), { id: 'demo', category: 'developer', removedRegistry }).ok, false);
  assert.equal(validateCandidateAdapterYaml(valid.replace('dsl: 2', 'dsl: 1'), { id: 'demo', category: 'developer', removedRegistry }).ok, false);
  assert.equal(validateCandidateAdapterYaml(valid.replace('demo.example.com', 'blocked.example.com'), { id: 'demo', category: 'developer', removedRegistry }).ok, false);
});

test('LLM adapter repair scrubs secrets before prompt & disk write and verifies 4 gates', async () => {
  const root = makeTempRepo();
  try {
    const adapter = {
      id: 'alpha-api',
      category: 'developer',
      authMode: 'pub',
      domains: ['alpha.example.com', 'shared.example.com'],
      exampleUrls: ['https://alpha.example.com/old'],
      dir: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api'),
      yamlPath: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api', 'adapter.yaml'),
      goldenPath: join(root, 'internal', 'extract', 'testdata', 'adapter_goldens', 'alpha-api.golden.json'),
    };
    const fakeGoogleKey = `AIza${'A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r'}`;
    const fakeSkKey = `sk-live-${'1234567890abcdefghij1234'}`;
    let capturedPrompt = '';

    const fixedYaml = [
      'id: alpha-api',
      'name: Alpha API',
      'category: developer',
      'dsl: 2',
      'auth_mode: pub',
      'domains:',
      '  - alpha.example.com',
      '  - shared.example.com',
      'exampleUrls:',
      '  - https://alpha.example.com/old',
    ].join('\n');

    const res = await repairBrokenAdapterWithLLM(
      root,
      adapter,
      { status: 'broken', detail: { status: 200, extractorId: 'generic', problem: 'empty' } },
      {
        fetchPayload: async () => ({
          body: `<html><head><title>Alpha</title></head><body>key=${fakeGoogleKey} tok=${fakeSkKey}</body></html>`,
          title: `Alpha ${fakeGoogleKey}`,
        }),
        llmCall: async ({ user }) => {
          capturedPrompt = user;
          return JSON.stringify({
            adapterYaml: fixedYaml,
            witnessFixtureName: 'autoheal-witness.json',
            witnessFixture: {
              adapterId: 'alpha-api',
              mode: 'html',
              inputUrl: 'https://alpha.example.com/old',
              mockPayload: `<html><body>token=${fakeGoogleKey}</body></html>`,
            },
            explanation: 'Updated selector for new DOM',
          });
        },
        compileAdapters: async () => {},
        updateGolden: async () => {},
        runGoTest: async () => {},
        checkSecretRedactor: async () => {},
        verifyLive: async () => ({ ok: true, mode: 'cli_live' }),
      },
    );

    assert.equal(res.applied, true);
    assert.equal(res.action, 'llm_repaired');
    assert.ok(!capturedPrompt.includes(fakeGoogleKey), 'raw Google key must never reach LLM prompt');
    assert.ok(!capturedPrompt.includes(fakeSkKey), 'raw sk- key must never reach LLM prompt');
    assert.ok(capturedPrompt.includes('AIzaREDACTED'));
    assert.ok(capturedPrompt.includes('sk-REDACTED-'));

    const writtenFixture = readFileSync(join(adapter.dir, 'fixtures', 'autoheal-witness.json'), 'utf8');
    assert.ok(!writtenFixture.includes(fakeGoogleKey), 'raw key must never be written to fixture on disk');
    assert.ok(writtenFixture.includes('AIzaREDACTED'));
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('runAutoHeal skips upstreamOutage and respects blocked_by_site streak threshold', async () => {
  const root = makeTempRepo();
  try {
    const report = await runAutoHeal({
      repoRoot: root,
      sweep: {
        checkedAt: '2026-12-29',
        adapters: {
          'alpha-api': { status: 'broken', detail: { status: 502, upstreamOutage: true, problem: 'HTTP 502' } },
          'beta-site': { status: 'blocked_by_site', detail: { status: 403, problem: 'Cloudflare challenge' } },
        },
      },
      prevState: { version: 1, updatedAt: '2026-12-28', streaks: {} },
      blockedThreshold: 2,
      deps: { hasLlm: false },
    });
    assert.equal(report.changedCount, 0);
    assert.ok(report.skipped.some((s) => s.id === 'alpha-api' && s.reason === 'upstream_outage'));
    assert.ok(report.skipped.some((s) => s.id === 'beta-site' && s.reason === 'blocked_streak_1_of_2'));
    assert.equal(report.nextState.streaks['beta-site'].count, 1);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('buildHubFetchPayload builds valid /fetch and /v1/scrape bodies', () => {
  const fetchReq = buildHubFetchPayload('/fetch', 'https://example.com/a');
  assert.deepEqual(fetchReq, {
    requests: [{ id: 'heal', url: 'https://example.com/a', kind: 'page' }],
    options: { includeBody: true, respectRobots: true },
  });
  assert.equal('includeBody' in fetchReq.requests[0], false);

  const scrapeReq = buildHubFetchPayload('/v1/scrape', 'https://example.com/a');
  assert.deepEqual(scrapeReq, {
    url: 'https://example.com/a',
    formats: ['rawHtml', 'markdown'],
    respectRobots: true,
    noCache: true,
  });
});

test('runAutoHeal alt-URL promotion on blocked_by_site verifies live and syncs live-status.json + README.md', async () => {
  const root = makeTempRepo();
  try {
    // Seed alpha-api as blocked_by_site so promotion must transition it to works.
    const livePath = join(root, 'docs', 'adapters', 'live-status.json');
    const liveBefore = JSON.parse(readFileSync(livePath, 'utf8'));
    liveBefore.adapters['alpha-api'] = { status: 'blocked_by_site', checkedAt: '2026-12-28', liveTested: false };
    liveBefore.summary.works = 1;
    liveBefore.summary.blocked_by_site = 1;
    writeFileSync(livePath, `${JSON.stringify(liveBefore, null, 2)}\n`);

    let verifiedLive = false;
    const report = await runAutoHeal({
      repoRoot: root,
      sweep: {
        checkedAt: '2026-12-30',
        adapters: {
          'alpha-api': { status: 'blocked_by_site', detail: { status: 403, problem: 'WAF' } },
        },
      },
      prevState: {
        version: 1,
        updatedAt: '2026-12-29',
        streaks: { 'alpha-api': { status: 'blocked_by_site', count: 1, since: '2026-12-29' } },
      },
      blockedThreshold: 2,
      deps: {
        hasLlm: false,
        findWorkingAlternateUrl: async () => 'https://alpha.example.com/fresh',
        compileAdapters: async () => {},
        runGoTest: async () => {},
        verifyLive: async (_meta, urls) => {
          verifiedLive = urls[0] === 'https://alpha.example.com/fresh';
          return { ok: verifiedLive, mode: 'cli_live' };
        },
      },
    });
    assert.equal(verifiedLive, true);
    assert.equal(report.changedCount, 1);
    assert.equal(report.actions[0].action, 'promoted_example_url');

    const liveAfter = JSON.parse(readFileSync(livePath, 'utf8'));
    assert.equal(liveAfter.adapters['alpha-api'].status, 'works');
    assert.equal(liveAfter.summary.works, 2);
    assert.equal(liveAfter.summary.blocked_by_site, 0);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('auto-heal Go test -run patterns split subtests from top-level invariant tests (no | after /)', async () => {
  const assertNoPipeAfterSlash = (calls) => {
    const runPatterns = [];
    for (const args of calls) {
      const idx = args.indexOf('-run');
      if (idx === -1) continue;
      const pattern = String(args[idx + 1] ?? '');
      runPatterns.push(pattern);
      const slashIdx = pattern.indexOf('/');
      if (slashIdx !== -1) {
        assert.equal(
          pattern.slice(slashIdx).includes('|'),
          false,
          `Go -run pattern must not contain "|" after "/": ${pattern}`,
        );
      }
    }
    return runPatterns;
  };

  const root = makeTempRepo();
  try {
    // 1. LLM repair path runs subtest golden separately from top-level hostile/invariant tests.
    const adapter = {
      id: 'alpha-api',
      category: 'developer',
      authMode: 'pub',
      domains: ['alpha.example.com', 'shared.example.com'],
      exampleUrls: ['https://alpha.example.com/old'],
      dir: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api'),
      yamlPath: join(root, 'internal', 'extract', 'adapters', 'developer', 'alpha-api', 'adapter.yaml'),
      goldenPath: join(root, 'internal', 'extract', 'testdata', 'adapter_goldens', 'alpha-api.golden.json'),
    };
    const llmGoCalls = [];
    const llmRes = await repairBrokenAdapterWithLLM(
      root,
      adapter,
      { status: 'broken', detail: { status: 200, extractorId: 'generic', problem: 'empty' } },
      {
        fetchPayload: async () => ({ body: '<html><body>ok</body></html>', title: 'Alpha' }),
        llmCall: async () =>
          JSON.stringify({
            adapterYaml: readFileSync(adapter.yamlPath, 'utf8'),
            explanation: 'Refreshed selectors',
          }),
        compileAdapters: async () => {},
        updateGolden: async () => {},
        runGoTest: async (args) => {
          llmGoCalls.push(args);
        },
        checkSecretRedactor: async () => {},
        verifyLive: async () => ({ ok: true, mode: 'cli_live' }),
      },
    );
    assert.equal(llmRes.applied, true);
    const llmPatterns = assertNoPipeAfterSlash(llmGoCalls);
    assert.equal(llmPatterns.length, 2);
    assert.equal(llmPatterns[0], '^TestAdapterGoldens$/^alpha-api$');
    assert.equal(llmPatterns[1].includes('/'), false);
    for (const topLevel of [
      'TestAdaptersPassOnNothingHostile',
      'TestAdapterLiveStatus',
      'TestAdaptersDeclareAuthMode',
      'TestNoRemovedAdaptersOrDomainsReintroduced',
    ]) {
      assert.ok(llmPatterns[1].includes(topLevel), `expected ${topLevel} in top-level test pattern`);
    }

    // 2. Fallback exampleUrl promotion path (broken -> workingFallbackUrl) splits golden & hostile tests.
    const promoteGoCalls = [];
    const promoteReport = await runAutoHeal({
      repoRoot: root,
      sweep: {
        checkedAt: '2026-12-30',
        adapters: {
          'alpha-api': {
            status: 'broken',
            detail: { status: 404, workingFallbackUrl: 'https://alpha.example.com/fresh' },
          },
        },
      },
      prevState: { version: 1, updatedAt: '2026-12-29', streaks: {} },
      deps: {
        hasLlm: false,
        compileAdapters: async () => {},
        runGoTest: async (args) => {
          promoteGoCalls.push(args);
        },
        verifyLive: async () => ({ ok: true, mode: 'cli_live' }),
      },
    });
    assert.equal(promoteReport.changedCount, 1);
    const promotePatterns = assertNoPipeAfterSlash(promoteGoCalls);
    assert.deepEqual(promotePatterns, ['^TestAdapterGoldens$/^alpha-api$', '^TestAdaptersPassOnNothingHostile$']);

    // 3. Alt-URL promotion on persistent blocked_by_site also splits golden & hostile tests.
    const altGoCalls = [];
    const altReport = await runAutoHeal({
      repoRoot: root,
      sweep: {
        checkedAt: '2026-12-30',
        adapters: {
          'alpha-api': { status: 'blocked_by_site', detail: { status: 403, problem: 'WAF' } },
        },
      },
      prevState: {
        version: 1,
        updatedAt: '2026-12-29',
        streaks: { 'alpha-api': { status: 'blocked_by_site', count: 1, since: '2026-12-29' } },
      },
      blockedThreshold: 2,
      deps: {
        hasLlm: false,
        findWorkingAlternateUrl: async () => 'https://alpha.example.com/old',
        compileAdapters: async () => {},
        runGoTest: async (args) => {
          altGoCalls.push(args);
        },
        verifyLive: async () => ({ ok: true, mode: 'cli_live' }),
      },
    });
    assert.equal(altReport.changedCount, 1);
    const altPatterns = assertNoPipeAfterSlash(altGoCalls);
    assert.deepEqual(altPatterns, ['^TestAdapterGoldens$/^alpha-api$', '^TestAdaptersPassOnNothingHostile$']);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
