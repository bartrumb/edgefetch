import assert from 'node:assert/strict';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, unlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { performance } from 'node:perf_hooks';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { gzipSync } from 'node:zlib';
import { discoverManifestFiles, PURE_DATA_HTML_MODES } from '../scripts/adapter-schema-and-docs.mjs';
import { manifestSharesRouteDslV2, routeInheritsSharedDslV2 } from '../scripts/compile-manifests.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const repoRoot = resolve(hubRoot, '..');
const coreWasmPath = resolve(process.env.EDGEFETCH_WASM_PATH || join(hubRoot, 'src', 'edgefetch-core.wasm'));

function sha256Hex(buf: Buffer | string): string {
  return createHash('sha256').update(buf).digest('hex');
}

function isPureDataTwinManifestRoute(m: Record<string, any>, r: Record<string, any>): boolean {
  if (r.uses) return false;
  if (r.dslV2) return true;
  // PRIMITIVES-RFC P35: a route without extract / dslV2 / uses inherits the manifest's shared top-level dslV2.
  if (manifestSharesRouteDslV2(m) && routeInheritsSharedDslV2(r)) return true;
  const ext = r.extract;
  if (!ext) return false;
  if (ext.commerceMode || ext.jsonMode || ext.textMode || ext.icimsPortal) return false;
  return true;
}

function isPureDataHtmlManifestRoute(hr: Record<string, any>): boolean {
  if (hr.uses) return false;
  if (typeof hr.mode !== 'string' || !PURE_DATA_HTML_MODES.has(hr.mode)) return false;
  if (hr.mode === 'embedded_json' && hr.extract) {
    const ext = hr.extract;
    if (ext.commerceMode || ext.jsonMode || ext.textMode || ext.icimsPortal) return false;
  }
  return true;
}

test('Part C.1: twice-clean npm run adapter:compile produces byte-identical compiled.json, hub/src/generated/compiled.json, and adapter.schema.json', () => {
  const canonicalPath = join(repoRoot, 'internal', 'extract', 'manifests', 'compiled.json');
  const hubGenPath = join(hubRoot, 'src', 'generated', 'compiled.json');
  const schemaPath = join(repoRoot, 'docs', 'adapters', 'adapter.schema.json');

  // Remove hub/src/generated/compiled.json before Run 1 to simulate a clean git checkout.
  if (existsSync(hubGenPath)) {
    unlinkSync(hubGenPath);
  }

  execFileSync(process.execPath, [join(hubRoot, 'scripts', 'compile-manifests.mjs')], {
    cwd: hubRoot,
    env: { ...process.env, EDGEFETCH_HUB_ROOT: hubRoot },
    stdio: 'pipe',
  });
  const run1Canonical = readFileSync(canonicalPath);
  const run1HubGen = readFileSync(hubGenPath);
  const run1Schema = readFileSync(schemaPath);

  // Remove hub/src/generated/compiled.json again before Run 2 and re-compile.
  unlinkSync(hubGenPath);
  execFileSync(process.execPath, [join(hubRoot, 'scripts', 'compile-manifests.mjs')], {
    cwd: hubRoot,
    env: { ...process.env, EDGEFETCH_HUB_ROOT: hubRoot },
    stdio: 'pipe',
  });
  const run2Canonical = readFileSync(canonicalPath);
  const run2HubGen = readFileSync(hubGenPath);
  const run2Schema = readFileSync(schemaPath);

  assert.equal(sha256Hex(run1Canonical), sha256Hex(run2Canonical), 'compiled.json must be byte-identical across clean compile runs');
  assert.equal(sha256Hex(run1HubGen), sha256Hex(run2HubGen), 'hub/src/generated/compiled.json must be byte-identical across clean compile runs');
  assert.equal(
    run1Canonical.toString('utf8').replace(/\r\n/g, '\n'),
    run1HubGen.toString('utf8').replace(/\r\n/g, '\n'),
    'internal/extract/manifests/compiled.json and hub/src/generated/compiled.json must match byte-for-byte',
  );
  assert.equal(sha256Hex(run1Schema), sha256Hex(run2Schema), 'adapter.schema.json must be byte-identical across runs');
});

test('Part C.3: all 491 generated adapter READMEs exist, Go #Lstart-Lend links contain named functions, fixture links resolve, and --check rejects stale READMEs', () => {
  const entries = discoverManifestFiles(repoRoot);
  assert.equal(entries.length, 491, `expected 491 adapters, found ${entries.length}`);

  const goFileCache = new Map<string, string[]>();
  const readGoLines = (absFile: string): string[] => {
    let lines = goFileCache.get(absFile);
    if (!lines) {
      lines = readFileSync(absFile, 'utf8').replace(/\r\n/g, '\n').split('\n');
      goFileCache.set(absFile, lines);
    }
    return lines;
  };

  let verifiedGoLinks = 0;
  let verifiedFixtureLinks = 0;
  const markdownLinkRe = /\[([^\]]+)\]\(([^)]+)\)/g;

  for (const entry of entries) {
    assert.ok(entry.readmePath && existsSync(entry.readmePath), `missing README.md for adapter ${entry.expectedId || entry.label}`);
    const readmeDir = dirname(entry.readmePath);
    const content = readFileSync(entry.readmePath, 'utf8');

    let m: RegExpExecArray | null;
    markdownLinkRe.lastIndex = 0;
    while ((m = markdownLinkRe.exec(content)) !== null) {
      const rawLabel = m[1].replace(/^`|`$/g, '').trim();
      const rawHref = m[2].trim();
      if (rawHref.startsWith('http://') || rawHref.startsWith('https://')) continue;

      const [relFilePart, hashPart] = rawHref.split('#', 2);
      const targetAbs = resolve(readmeDir, relFilePart);
      assert.ok(existsSync(targetAbs), `${entry.label} README link target does not exist: ${rawHref} -> ${targetAbs}`);

      if (relFilePart.endsWith('.go')) {
        assert.ok(hashPart, `Go link in ${entry.label} README must include #Lstart-Lend: ${rawHref}`);
        const lm = /^L(\d+)(?:-L(\d+))?$/.exec(hashPart);
        assert.ok(lm, `Invalid Go line anchor in ${entry.label} README: #${hashPart}`);
        const startLine = Number(lm[1]);
        const endLine = lm[2] ? Number(lm[2]) : startLine;
        const goLines = readGoLines(targetAbs);
        assert.ok(
          startLine >= 1 && endLine >= startLine && endLine <= goLines.length,
          `${entry.label} Go link #${hashPart} out of bounds (file has ${goLines.length} lines): ${targetAbs}`,
        );
        const sliceText = goLines.slice(Math.max(0, startLine - 2), Math.min(goLines.length, endLine + 1)).join('\n');
        const funcName = rawLabel.includes('.') ? rawLabel.split('.').pop()! : rawLabel;
        assert.ok(
          sliceText.includes(`func ${funcName}(`) ||
            sliceText.includes(`) ${funcName}(`) ||
            sliceText.includes(funcName),
          `${entry.label} Go link [${rawLabel}](${rawHref}) lines ${startLine}-${endLine} did not contain "${funcName}"`,
        );
        verifiedGoLinks++;
      } else if (relFilePart.endsWith('.json')) {
        verifiedFixtureLinks++;
      }
    }
  }

  // Floor, not target: DSL v2 migrations intentionally replace Go-backed routes with pure-data dslV2 specs and
  // shrink this count (DSL v2 batch 47 reached 1,014 pure-data routes: 120 -> 108 Go README #L links; batch 48 reached 1,031: 108 -> 91;
  // batch 49 reached 1,041: 91 -> 81; batch 50 reached 1,052: 81 -> 70;
  // batch 51 reached 1,066: 70 -> 57; batch 52 reached 1,081: 57 -> 42;
  // batch 53 reached 1,096: 42 -> 27; batch 54 reached 1,106: 27 -> 18; batch 55 reached 1,108: 18 -> 17).
  assert.ok(verifiedGoLinks >= 17, `expected >= 17 verified Go #Lstart-Lend links across READMEs, got ${verifiedGoLinks}`);
  assert.ok(verifiedFixtureLinks >= 400, `expected >= 400 verified fixture links across READMEs, got ${verifiedFixtureLinks}`);

  // Verify `compile-manifests.mjs --check` fails in an isolated copy when any README.md is stale.
  const tmpRepo = mkdtempSync(join(tmpdir(), 'ef-partc-stale-readme-'));
  try {
    mkdirSync(join(tmpRepo, 'internal', 'extract', 'manifests'), { recursive: true });
    mkdirSync(join(tmpRepo, 'docs', 'adapters'), { recursive: true });
    mkdirSync(join(tmpRepo, 'hub'), { recursive: true });
    cpSync(
      join(repoRoot, 'internal', 'extract', 'manifests', 'public_suffix_list.dat'),
      join(tmpRepo, 'internal', 'extract', 'manifests', 'public_suffix_list.dat'),
    );
    cpSync(
      join(repoRoot, 'internal', 'extract', 'adapters', 'developer', 'rubygems'),
      join(tmpRepo, 'internal', 'extract', 'adapters', 'developer', 'rubygems'),
      { recursive: true },
    );
    const tmpHubRoot = join(tmpRepo, 'hub');
    execFileSync(process.execPath, [join(hubRoot, 'scripts', 'compile-manifests.mjs')], {
      env: { ...process.env, EDGEFETCH_HUB_ROOT: tmpHubRoot },
      stdio: 'pipe',
    });
    // Mutate the generated README.md and prove `--check` exits non-zero.
    const tmpReadme = join(tmpRepo, 'internal', 'extract', 'adapters', 'developer', 'rubygems', 'README.md');
    writeFileSync(tmpReadme, `${readFileSync(tmpReadme, 'utf8')}\n<!-- stale manual edit -->\n`, 'utf8');
    const staleRes = spawnSync(process.execPath, [join(hubRoot, 'scripts', 'compile-manifests.mjs'), '--check'], {
      env: { ...process.env, EDGEFETCH_HUB_ROOT: tmpHubRoot },
      encoding: 'utf8',
    });
    assert.notEqual(staleRes.status, 0, 'compile-manifests.mjs --check must fail when a generated README.md is stale');
    assert.match(staleRes.stderr, /README\.md is out of date/);
  } finally {
    rmSync(tmpRepo, { recursive: true, force: true });
  }
});

test('Part C.4a: adapter:new scaffolds working JSON twin and HTML DSL v2 adapters that compile and pass scaffold tests', () => {
  const coreWasm = coreWasmPath;
  const tmpRepo = mkdtempSync(join(tmpdir(), 'ef-partc-adapter-new-'));
  try {
    mkdirSync(join(tmpRepo, 'internal', 'extract', 'manifests'), { recursive: true });
    mkdirSync(join(tmpRepo, 'docs', 'adapters'), { recursive: true });
    mkdirSync(join(tmpRepo, 'hub'), { recursive: true });
    cpSync(
      join(repoRoot, 'internal', 'extract', 'manifests', 'public_suffix_list.dat'),
      join(tmpRepo, 'internal', 'extract', 'manifests', 'public_suffix_list.dat'),
    );
    const tmpHubRoot = join(tmpRepo, 'hub');
    const env = {
      ...process.env,
      EDGEFETCH_HUB_ROOT: tmpHubRoot,
      EDGEFETCH_REPO_ROOT: tmpRepo,
      EDGEFETCH_WASM_PATH: coreWasm,
    };

    // 1. Default JSON twin scaffold
    execFileSync(process.execPath, [join(hubRoot, 'scripts', 'new-adapter.mjs'), 'developer/scaffold-twin-demo'], {
      env,
      stdio: 'pipe',
    });
    const twinEval = execFileSync(
      process.execPath,
      [join(hubRoot, 'scripts', 'dev-adapter.mjs'), 'scaffold-twin-demo', '--repo-root', tmpRepo, '--once', '--no-color'],
      { env, encoding: 'utf8' },
    );
    assert.match(twinEval, /All 1\/1 case\(s\) passed/);

    // 2. HTML scaffold (`--html` on a distinct domain so both coexist in `compiled.json`)
    const tmpRepoHtml = join(tmpRepo, 'html-ws');
    mkdirSync(join(tmpRepoHtml, 'internal', 'extract', 'manifests'), { recursive: true });
    mkdirSync(join(tmpRepoHtml, 'docs', 'adapters'), { recursive: true });
    mkdirSync(join(tmpRepoHtml, 'hub'), { recursive: true });
    cpSync(
      join(repoRoot, 'internal', 'extract', 'manifests', 'public_suffix_list.dat'),
      join(tmpRepoHtml, 'internal', 'extract', 'manifests', 'public_suffix_list.dat'),
    );
    const envHtml = {
      ...process.env,
      EDGEFETCH_HUB_ROOT: join(tmpRepoHtml, 'hub'),
      EDGEFETCH_REPO_ROOT: tmpRepoHtml,
      EDGEFETCH_WASM_PATH: coreWasm,
    };
    execFileSync(process.execPath, [join(hubRoot, 'scripts', 'new-adapter.mjs'), 'commerce-social/scaffold-html-demo', '--html'], {
      env: envHtml,
      stdio: 'pipe',
    });
    const htmlEval = execFileSync(
      process.execPath,
      [join(hubRoot, 'scripts', 'dev-adapter.mjs'), 'scaffold-html-demo', '--repo-root', tmpRepoHtml, '--once', '--no-color'],
      { env: envHtml, encoding: 'utf8' },
    );
    assert.match(htmlEval, /All 1\/1 case\(s\) passed/);
  } finally {
    rmSync(tmpRepo, { recursive: true, force: true });
  }
});

test('Part C.4b: adapter-where resolves 20 example URLs across all 7 categories and explains non-matches', async () => {
  const { runAdapterWhereWasm } = await import(pathToFileURL(join(hubRoot, 'scripts', 'where-adapter.mjs')).href);
  const TWENTY_URLS: ReadonlyArray<{
    url: string;
    category: string;
    expectedAdapter: string;
  }> = [
    // developer (3)
    { url: 'https://rubygems.org/gems/rails', category: 'developer', expectedAdapter: 'rubygems' },
    { url: 'https://crates.io/crates/serde', category: 'developer', expectedAdapter: 'crates-io' },
    { url: 'https://www.npmjs.com/package/@cfworker/json-schema', category: 'developer', expectedAdapter: 'npm-registry' },
    // genai (3)
    { url: 'https://huggingface.co/Qwen/Qwen2.5-Coder-32B-Instruct', category: 'genai', expectedAdapter: 'huggingface' },
    { url: 'https://openrouter.ai/anthropic/claude-sonnet-5.5', category: 'genai', expectedAdapter: 'openrouter' },
    { url: 'https://replicate.com/meta/meta-llama-3-8b-instruct', category: 'genai', expectedAdapter: 'model-hub-pack' },
    // jobs (3)
    { url: 'https://posthog.bamboohr.com/careers', category: 'jobs', expectedAdapter: 'bamboohr-breezy-recruitee' },
    { url: 'https://jobs.smartrecruiters.com/Canva/6000000001554828-enterprise-security-manager-', category: 'jobs', expectedAdapter: 'enterprise-ats' },
    { url: 'https://data.usajobs.gov/api/search?Keyword=software', category: 'jobs', expectedAdapter: 'usajobs' },
    // finance (3)
    { url: 'https://apps.bea.gov/api/data?method=GetDataSetList&ResultFormat=JSON', category: 'finance', expectedAdapter: 'bea' },
    { url: 'https://www.consumerfinance.gov/data-research/consumer-complaints/search/detail/3204968', category: 'finance', expectedAdapter: 'cfpb-complaints' },
    { url: 'https://polymarket.com/event/fed-decision-in-december', category: 'finance', expectedAdapter: 'polymarket' },
    // public-records (3)
    { url: 'https://www.federalregister.gov/documents/2024/05/07/2024-09171/non-compete-clause-rule', category: 'public-records', expectedAdapter: 'federal-register' },
    { url: 'https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123', category: 'public-records', expectedAdapter: 'cpsc-recalls' },
    { url: 'https://bikeindex.org/api/v3/search?page=1&per_page=5', category: 'public-records', expectedAdapter: 'bike-index' },
    // research-health (3)
    { url: 'https://arxiv.org/abs/1706.03762', category: 'research-health', expectedAdapter: 'arxiv' },
    { url: 'https://api.ror.org/v2/organizations/03yrm5c26', category: 'research-health', expectedAdapter: 'ror' },
    { url: 'https://api.biorxiv.org/details/biorxiv/10.1101/2020.09.02.278911/na/json', category: 'research-health', expectedAdapter: 'biorxiv-medrxiv' },
    // commerce-social (2 -> total 20 across all 7 categories)
    { url: 'https://news.ycombinator.com/item?id=41000000', category: 'commerce-social', expectedAdapter: 'hackernews' },
    { url: 'https://apnews.com/hub/us-news', category: 'commerce-social', expectedAdapter: 'ap-news' },
  ];

  assert.equal(TWENTY_URLS.length, 20);
  const categoriesCovered = new Set(TWENTY_URLS.map((u) => u.category));
  assert.equal(categoriesCovered.size, 7, 'must cover all 7 adapter categories');

  for (const item of TWENTY_URLS) {
    const { report, text } = runAdapterWhereWasm(item.url, { repoRoot });
    assert.equal(report.queryKind, 'url');
    const hostIds = new Set((report.hostCandidates ?? []).map((hc: any) => hc.adapterId));
    const matchedHtml = (report.htmlCandidateChain ?? []).find(
      (h: any) => h.matched && hostIds.has(h.adapterId),
    );
    const winner = report.winningTwin ?? matchedHtml;
    assert.ok(winner, `expected winningTwin or matched HTML route for ${item.url}`);
    assert.equal(winner.adapterId, item.expectedAdapter, `adapter mismatch on ${item.url}`);
    assert.equal(winner.category, item.category, `category mismatch on ${item.url}`);
    assert.ok(winner.routeId, `expected routeId on ${item.url}`);
    assert.ok(
      winner.mode || winner.uses || winner.dslVersion === 2 || winner.tier === 'pure-data',
      `expected formatter/tier metadata on ${item.url}`,
    );
    assert.ok(text.includes(item.expectedAdapter), `text output must name ${item.expectedAdapter} for ${item.url}`);
  }

  // Non-match Case 1: Claimed host (`rubygems.org`), non-matching path -> explains exact route skip reason.
  const pathMiss = runAdapterWhereWasm('https://rubygems.org/nonexistent-section/foo/bar/baz', { repoRoot });
  assert.equal(pathMiss.report.winningTwin ?? null, null, 'non-matching path must have no winningTwin');
  assert.ok(
    (pathMiss.report.routeTrace ?? []).some((t: any) => !t.matched && String(t.reason).includes('skipped:')),
    'routeTrace must explain why candidate route was skipped',
  );
  assert.match(pathMiss.text, /skipped:/);

  // Non-match Case 2: Unclaimed host -> explains 0 host candidates.
  const hostMiss = runAdapterWhereWasm('https://unclaimed-domain-partc.example.org/unknown', { repoRoot });
  assert.equal((hostMiss.report.hostCandidates ?? []).length, 0);
  assert.equal(hostMiss.report.winningTwin ?? null, null);
  assert.match(hostMiss.text, /none|0|no pre-fetch twin/i);
});

test('Part C.4c: adapter:dev live watch mode rebuilds on a pure-data YAML edit in < 1000 ms and prints unified diff', async () => {
  const coreWasm = coreWasmPath;
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-partc-dev-watch-'));
  const manifestCopy = join(tmpDir, 'adapter.yaml');
  const fixtureCopy = join(tmpDir, 'rubygems.json');
  cpSync(join(repoRoot, 'internal', 'extract', 'adapters', 'developer', 'rubygems', 'adapter.yaml'), manifestCopy);
  cpSync(join(hubRoot, 'test', 'fixtures', 'adapter-dev', 'rubygems.json'), fixtureCopy);

  const child = spawn(
    process.execPath,
    [
      join(hubRoot, 'scripts', 'dev-adapter.mjs'),
      '--manifest',
      manifestCopy,
      '--fixture',
      fixtureCopy,
      '--no-color',
    ],
    {
      cwd: hubRoot,
      env: { ...process.env, EDGEFETCH_HUB_ROOT: hubRoot, EDGEFETCH_WASM_PATH: coreWasm },
      stdio: ['ignore', 'pipe', 'pipe'],
    },
  );

  let buf = '';
  const waitForSubstring = (needle: string, timeoutMs = 10_000) =>
    new Promise<void>((resolveWait, rejectWait) => {
      if (buf.includes(needle)) {
        resolveWait();
        return;
      }
      const timer = setTimeout(() => {
        rejectWait(new Error(`Timed out waiting for "${needle}" in adapter:dev output:\n${buf}`));
      }, timeoutMs);
      const onData = (chunk: Buffer) => {
        buf += chunk.toString('utf8');
        if (buf.includes(needle)) {
          clearTimeout(timer);
          child.stdout.off('data', onData);
          resolveWait();
        }
      };
      child.stdout.on('data', onData);
    });

  try {
    await waitForSubstring('Watching 2 file(s) with warm Go WASM');
    buf = '';

    // Edit titleTemplate in the pure-data YAML manifest and measure wall-clock time to completed diff output.
    const originalYaml = readFileSync(manifestCopy, 'utf8');
    const editedYaml = originalYaml.replace(
      'titleTemplate: "{name} {version} (RubyGem)"',
      'titleTemplate: "{name} v{version} [LIVE-EDIT]"',
    );
    assert.notEqual(editedYaml, originalYaml, 'expected titleTemplate edit to modify rubygems adapter.yaml');

    const t0 = performance.now();
    writeFileSync(manifestCopy, editedYaml, 'utf8');
    await waitForSubstring('case(s) failed', 3000);
    const rebuildWallMs = performance.now() - t0;

    console.log(`[adapter:dev watch] pure-data YAML edit -> live WASM re-eval + diff completed in ${rebuildWallMs.toFixed(2)} ms`);
    assert.ok(
      rebuildWallMs < 1000,
      `expected adapter:dev YAML edit rebuild in < 1000 ms (including debounce), got ${rebuildWallMs.toFixed(2)} ms`,
    );
    assert.match(buf, /Change detected/);
    assert.match(buf, /\[LIVE-EDIT\]/);
    assert.match(buf, /-\s+# rails/);
    assert.match(buf, /\+\s+# rails v/);
  } finally {
    child.kill();
    rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('Part C.4d: Adapter Playground client loads WASM lazily, evaluates fixtures offline, and never calls fetch on user URLs', async (t) => {
  const siteClientPath = resolve(repoRoot, '..', 'edgefetch-site-keys', 'src', 'lib', 'adapter-playground-client.ts');
  if (!existsSync(siteClientPath)) {
    t.skip(`Sibling edgefetch-site-keys checkout not present at ${siteClientPath}`);
    return;
  }

  const gzippedWasm = gzipSync(readFileSync(coreWasmPath), { level: 1 });
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-partc-playground-'));
  const outBundle = join(tmpDir, 'playground-client.mjs');

  const fetchCalls: string[] = [];
  const origWindow = (globalThis as any).window;
  const origFetch = globalThis.fetch;

  const stubFetch = async (input: string | URL | Request): Promise<Response> => {
    const urlStr = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    fetchCalls.push(urlStr);
    if (urlStr === '/wasm/edgefetch-core.wasm.gz') {
      return new Response(gzippedWasm, {
        status: 200,
        headers: { 'content-type': 'application/wasm' },
      });
    }
    throw new Error(`FORBIDDEN NETWORK FETCH in Playground: ${urlStr}`);
  };

  try {
    const { build } = await import(pathToFileURL(join(hubRoot, 'node_modules', 'esbuild', 'lib', 'main.js')).href);
    await build({
      entryPoints: [siteClientPath],
      bundle: true,
      platform: 'neutral',
      format: 'esm',
      target: 'es2022',
      nodePaths: [join(hubRoot, 'node_modules')],
      outfile: outBundle,
    });

    (globalThis as any).window = { fetch: stubFetch };
    globalThis.fetch = stubFetch as typeof fetch;

    // 1. Lazy load: importing the module must NOT fetch the WASM bundle yet.
    const pg = await import(pathToFileURL(outBundle).href);
    assert.equal(fetchCalls.length, 0, 'Playground must load lazily (0 fetch calls on module import)');

    // 2. First evaluation loads `/wasm/edgefetch-core.wasm.gz` once from same-origin and evaluates rubygems offline.
    const preset0 = pg.PLAYGROUND_PRESETS[0];
    const compiled0 = pg.validatePlaygroundManifestYaml(preset0.yaml);
    assert.equal(compiled0.ok, true, 'expected preset 0 YAML to compile cleanly in browser validator');

    const eval1 = await pg.evaluateFixtureInBrowserWasm({
      manifestJson: compiled0.manifestJson,
      url: preset0.url,
      contentType: preset0.contentType,
      body: preset0.fixtureBody,
    });
    assert.equal(fetchCalls.length, 1, 'First evaluation may only fetch /wasm/edgefetch-core.wasm.gz once');
    assert.equal(fetchCalls[0], '/wasm/edgefetch-core.wasm.gz');
    assert.equal(eval1.response.extracted, true);
    assert.match(eval1.response.doc.title, /rails 8\.0\.1/i);
    assert.equal(eval1.response.doc.records.length, 3);

    // 3. Subsequent evaluations (HTML preset + negative shell + hostile SSRF URL) make ZERO fetch calls!
    fetchCalls.length = 0;
    const preset1 = pg.PLAYGROUND_PRESETS[1];
    const compiled1 = pg.validatePlaygroundManifestYaml(preset1.yaml);
    assert.equal(compiled1.ok, true);
    const eval2 = await pg.evaluateFixtureInBrowserWasm({
      manifestJson: compiled1.manifestJson,
      url: preset1.url,
      contentType: preset1.contentType,
      body: preset1.fixtureBody,
    });
    assert.equal(eval2.response.extracted, true);

    const evalHostileUrl = await pg.evaluateFixtureInBrowserWasm({
      manifestJson: compiled0.manifestJson,
      url: 'http://169.254.169.254/latest/meta-data/',
      contentType: 'application/json',
      body: '{"secret":"nope"}',
    });
    assert.equal(evalHostileUrl.response.extracted, false);
    assert.equal(fetchCalls.length, 0, 'Playground fixture evaluation must NEVER call fetch on user URLs');
  } finally {
    (globalThis as any).window = origWindow;
    globalThis.fetch = origFetch;
    rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('Part C.5: INVENTORY.json pure-data share matches an independent count computed directly from compiled.json', () => {
  const inv = JSON.parse(readFileSync(join(repoRoot, 'docs', 'adapters', 'INVENTORY.json'), 'utf8'));
  const compiled = JSON.parse(readFileSync(join(repoRoot, 'internal', 'extract', 'manifests', 'compiled.json'), 'utf8'));

  let totalManifests = 0;
  let pureDataAdapters = 0;
  let goBackedAdapters = 0;
  let twinTotal = 0;
  let twinPure = 0;
  let twinGo = 0;
  let htmlTotal = 0;
  let htmlPure = 0;
  let htmlGo = 0;

  for (const m of compiled.manifests) {
    totalManifests++;
    const twinRoutes =
      Array.isArray(m.routes) && m.routes.length > 0
        ? m.routes
        : m.match && m.twin && (m.extract || m.dslV2 || m.uses)
          ? [{ match: m.match, twin: m.twin, extract: m.extract, dslV2: m.dslV2, uses: m.uses }]
          : [];
    const htmlRoutes = Array.isArray(m.htmlRoutes) ? m.htmlRoutes : [];

    let adapterHasGo = Boolean(m.catalog);
    for (const r of twinRoutes) {
      twinTotal++;
      if (isPureDataTwinManifestRoute(m, r)) {
        twinPure++;
      } else {
        twinGo++;
        adapterHasGo = true;
      }
    }
    for (const hr of htmlRoutes) {
      htmlTotal++;
      if (isPureDataHtmlManifestRoute(hr)) {
        htmlPure++;
      } else {
        htmlGo++;
        adapterHasGo = true;
      }
    }
    if (adapterHasGo) {
      goBackedAdapters++;
    } else {
      pureDataAdapters++;
    }
  }

  const totalRoutes = twinTotal + htmlTotal;
  const pureDataRoutes = twinPure + htmlPure;
  const goBackedRoutes = twinGo + htmlGo;
  const independentPct = Number(((pureDataRoutes / totalRoutes) * 100).toFixed(2));

  assert.equal(inv.summary.totalAdapters, totalManifests);
  assert.equal(inv.summary.twinRoutes.total, twinTotal);
  assert.equal(inv.summary.twinRoutes.pureData, twinPure);
  assert.equal(inv.summary.twinRoutes.goBacked, twinGo);
  assert.equal(inv.summary.htmlRoutes.total, htmlTotal);
  assert.equal(inv.summary.htmlRoutes.pureData, htmlPure);
  assert.equal(inv.summary.htmlRoutes.goBacked, htmlGo);
  assert.equal(inv.summary.combinedRoutes.total, totalRoutes);
  assert.equal(inv.summary.combinedRoutes.pureData, pureDataRoutes);
  assert.equal(inv.summary.combinedRoutes.goBacked, goBackedRoutes);
  assert.equal(inv.summary.adaptersPureDataOnly, pureDataAdapters);
  assert.equal(inv.summary.adaptersWithGoCode, goBackedAdapters);
  assert.equal(Number(inv.summary.combinedRoutes.pureDataPct.toFixed(2)), independentPct);
});
