import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';
import { computeUnifiedLineDiff, runAdapterDevPass } from '../scripts/dev-adapter.mjs';
import { resolveManifestPath } from './helpers/adapter-layout.ts';
import { PERF_SCALE } from './perf-budget.ts';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || '.');
const repoRoot = resolve(hubRoot, '..');
const devScriptPath = join(hubRoot, 'scripts', 'dev-adapter.mjs');
const wasmPath = process.env.EDGEFETCH_WASM_PATH || join(hubRoot, 'src', 'edgefetch-core.wasm');

test('adapter:dev --once passes cleanly on built-in rubygems adapter (< 50 ms warm YAML validation)', () => {
  // Warm call + best-of-3 scaled by PERF_SCALE so V8 coverage + --test-concurrency=4 CI runners never flake.
  const budgetMs = 50 * PERF_SCALE;
  runAdapterDevPass({ adapterId: 'rubygems', hubRoot, repoRoot, wasmPath, useColor: false });

  let pass = runAdapterDevPass({ adapterId: 'rubygems', hubRoot, repoRoot, wasmPath, useColor: false });
  let bestCompileMs = pass.compileMs;
  for (let i = 1; i < 3 && bestCompileMs >= budgetMs; i++) {
    pass = runAdapterDevPass({ adapterId: 'rubygems', hubRoot, repoRoot, wasmPath, useColor: false });
    bestCompileMs = Math.min(bestCompileMs, pass.compileMs);
  }
  assert.equal(pass.ok, true, pass.output);
  assert.equal(pass.exitCode, 0);
  assert.ok(bestCompileMs < budgetMs, `Expected single-YAML validation to stay fast (< ${budgetMs} ms), got ${bestCompileMs.toFixed(2)} ms`);
  // An adapter-local recorded fixture takes precedence; the adapter-dev seed is only the fallback when none exists.
  assert.match(pass.output, /\[PASS\] internal\/extract\/adapters\/developer\/rubygems\/fixtures\/default\.json/);
  assert.doesNotMatch(pass.output, /hub\/test\/fixtures\/adapter-dev\/rubygems\.json/);

  // The adapter-dev seed (with its negative cases) still passes when selected explicitly.
  const seedPass = runAdapterDevPass({
    adapterId: 'rubygems',
    fixturePaths: [join(hubRoot, 'test', 'fixtures', 'adapter-dev', 'rubygems.json')],
    hubRoot,
    repoRoot,
    wasmPath,
    useColor: false,
  });
  assert.equal(seedPass.ok, true, seedPass.output);
  assert.match(seedPass.output, /\[PASS\] hub\/test\/fixtures\/adapter-dev\/rubygems\.json/);
  assert.match(seedPass.output, /\[PASS\] negative:redirect-to-error/);
  assert.match(seedPass.output, /All 4\/4 case\(s\) passed/);

  // Also verify an adapter backed by hub/test/fixtures/adapters/<id>.json (homebrew-formulae)
  const brewPass = runAdapterDevPass({
    adapterId: 'homebrew-formulae',
    hubRoot,
    repoRoot,
    wasmPath,
    useColor: false,
  });
  assert.equal(brewPass.ok, true, brewPass.output);
  assert.match(
    brewPass.output,
    /\[PASS\] (?:internal\/extract\/adapters\/developer\/homebrew-formulae\/fixtures\/default\.json|hub\/test\/fixtures\/adapters\/homebrew-formulae\.json)/,
  );

  // Verify subprocess CLI exit code 0 with --once --no-color
  const cliOut = execFileSync(process.execPath, [devScriptPath, 'rubygems', '--once', '--no-color'], {
    cwd: hubRoot,
    encoding: 'utf8',
    env: { ...process.env, EDGEFETCH_WASM_PATH: wasmPath, EDGEFETCH_HUB_ROOT: hubRoot },
  });
  assert.match(cliOut, /\[PASS\] internal\/extract\/adapters\/developer\/rubygems\/fixtures\/default\.json/);
  assert.match(cliOut, /All \d+\/\d+ case\(s\) passed/);
  assert.equal(cliOut.includes('\x1b['), false, '--no-color must emit zero ANSI escape sequences');
});

test('adapter:dev --once prints colored and plain unified diffs when titleTemplate, bullets, or records[] differ', () => {
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-adapter-dev-diff-'));
  try {
    const origYaml = readFileSync(resolveManifestPath('rubygems', repoRoot), 'utf8');
    const modifiedYaml = origYaml
      .replace(/titleTemplate:\s*['"]?\{name\} \{version\} \(RubyGem\)['"]?/g, 'titleTemplate: "{name} v{version} — Ruby Gem"')
      .replace(/template:\s*['"]?`gem install \{name\}`['"]?/g, 'template: "`bundle add {name}`"');

    const tempManifestPath = join(tmpDir, 'rubygems-modified.yaml');
    writeFileSync(tempManifestPath, modifiedYaml, 'utf8');
    const rubyFixturePath = join(hubRoot, 'test', 'fixtures', 'adapter-dev', 'rubygems.json');

    // 1. Plain unified diff (--no-color)
    const plainRes = runAdapterDevPass({
      adapterId: 'rubygems',
      manifestPath: tempManifestPath,
      fixturePaths: [rubyFixturePath],
      hubRoot,
      repoRoot,
      wasmPath,
      useColor: false,
    });
    assert.equal(plainRes.ok, false);
    assert.equal(plainRes.exitCode, 1);
    assert.match(plainRes.output, /--- expected metadata/);
    assert.match(plainRes.output, /\+\+\+ actual metadata/);
    assert.match(plainRes.output, /- title: rails 8\.1\.4\.1 \(RubyGem\)/);
    assert.match(plainRes.output, /\+ title: rails v8\.1\.4\.1 — Ruby Gem/);
    assert.match(plainRes.output, /--- expected markdown/);
    assert.match(plainRes.output, /\+\+\+ actual markdown/);
    assert.match(plainRes.output, /- - \*\*Install\*\*: `gem install rails`/);
    assert.match(plainRes.output, /\+ - \*\*Install\*\*: `bundle add rails`/);

    // 2. Colored ANSI unified diff (--color via CLI subprocess)
    const cliProc = spawnSync(
      process.execPath,
      [devScriptPath, 'rubygems', '--manifest', tempManifestPath, '--fixture', rubyFixturePath, '--once', '--color'],
      {
        cwd: hubRoot,
        encoding: 'utf8',
        env: { ...process.env, EDGEFETCH_WASM_PATH: wasmPath, EDGEFETCH_HUB_ROOT: hubRoot },
      },
    );
    assert.equal(cliProc.status, 1, 'Expected exit code 1 when fixture output differs');
    assert.ok(cliProc.stdout.includes('\x1b[31m- '), 'Expected ANSI red deletion lines in --color mode');
    assert.ok(cliProc.stdout.includes('\x1b[32m+ '), 'Expected ANSI green addition lines in --color mode');

    // 3. Structured records[] unified diff on a DSL v2 manifest evaluated against real captured RubyGems API JSON
    const capturedRails = JSON.parse(
      readFileSync(join(hubRoot, 'test', 'fixtures', 'captured', 'rubygems-rails-api.json'), 'utf8'),
    );
    const recordsYaml = [
      'id: demo-records-diff',
      'name: Demo Records Diff',
      'category: developer',
      'dsl: 2',
      'description: Verifies structured records[] unified diff output in adapter:dev.',
      'domains:',
      '  - rubygems.org',
      'exampleUrls:',
      '  - https://rubygems.org/gems/rails',
      'match:',
      '  exactSegments: true',
      '  pathSegments: [gems, rails]',
      'twin:',
      '  fetchUrl: https://rubygems.org/api/v1/gems/rails.json',
      '  kind: json',
      '  accept: application/json',
      'dslV2:',
      '  source:',
      '    kind: json',
      '  vars:',
      '    name:',
      '      paths: [name]',
      '  emit:',
      '    titleTemplate: "{name}"',
      '    sections:',
      '      - heading: Runtime Dependencies',
      '        arrayPath: dependencies.runtime',
      '        limit: 1',
      '        itemVars:',
      '          dep:',
      '            paths: [name]',
      '        columns:',
      '          - header: Dependency',
      '            template: "{dep}"',
      '        recordFields:',
      '          package: "gem:{dep}"',
    ].join('\n');
    const recordsManifestPath = join(tmpDir, 'records.yaml');
    const recordsFixturePath = join(tmpDir, 'records-fixture.json');
    writeFileSync(recordsManifestPath, recordsYaml, 'utf8');
    writeFileSync(
      recordsFixturePath,
      JSON.stringify({
        adapterId: 'demo-records-diff',
        mode: 'twin',
        inputUrl: 'https://rubygems.org/gems/rails',
        expectedFetchUrl: 'https://rubygems.org/api/v1/gems/rails.json',
        sourceUrl: capturedRails.url,
        capturedAt: capturedRails.capturedAt,
        body: capturedRails.body,
        expectedRecords: [{ package: 'actioncable' }],
      }),
      'utf8',
    );
    const recRes = runAdapterDevPass({
      manifestPath: recordsManifestPath,
      fixturePaths: [recordsFixturePath],
      hubRoot,
      repoRoot,
      wasmPath,
      useColor: false,
    });
    assert.equal(recRes.ok, false);
    assert.match(recRes.output, /--- expected records\[\]/);
    assert.match(recRes.output, /\+\+\+ actual records\[\]/);
    assert.match(recRes.output, /-     "package": "actioncable"/);
    assert.match(recRes.output, /\+     "package": "gem:actioncable"/);
  } finally {
    rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('adapter:dev --once reports exact file:line:col and Levenshtein "did you mean ...?" hint on typo key', () => {
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-adapter-dev-typo-'));
  try {
    const origYaml = readFileSync(resolveManifestPath('rubygems', repoRoot), 'utf8');
    const typoYaml = origYaml.replace(
      /  fetchUrl:\s*['"]?https:\/\/rubygems\.org\/api\/v1\/gems\/\{gem\}\.json['"]?/,
      '  fetch_url: https://rubygems.org/api/v1/gems/{gem}.json',
    );
    const typoLine = typoYaml.split('\n').find((line) => line.includes('fetch_url:')) ?? '';
    const expectedLine = typoYaml.split('\n').findIndex((line) => line.includes('fetch_url:')) + 1;
    const expectedCol = typoLine.indexOf('fetch_url:') + 1;
    assert.ok(expectedLine > 0 && expectedCol > 0, 'Expected fetch_url replacement in rubygems YAML');
    const typoManifestPath = join(tmpDir, 'rubygems-typo.yaml');
    writeFileSync(typoManifestPath, typoYaml, 'utf8');

    const res = runAdapterDevPass({
      adapterId: 'rubygems',
      manifestPath: typoManifestPath,
      hubRoot,
      repoRoot,
      wasmPath,
      useColor: false,
    });
    assert.equal(res.ok, false);
    assert.equal(res.exitCode, 1);
    assert.match(
      res.output,
      new RegExp(
        `rubygems-typo\\.yaml:${expectedLine}:${expectedCol}: unknown or case-mismatched schema key "fetch_url" in (?:routes\\[\\d+\\]\\.)?twin(?:\\.companion)? \\(did you mean "fetchUrl"\\?\\)`,
      ),
    );

    const cliProc = spawnSync(
      process.execPath,
      [devScriptPath, 'rubygems', '--manifest', typoManifestPath, '--once', '--no-color'],
      {
        cwd: hubRoot,
        encoding: 'utf8',
        env: { ...process.env, EDGEFETCH_WASM_PATH: wasmPath, EDGEFETCH_HUB_ROOT: hubRoot },
      },
    );
    assert.equal(cliProc.status, 1);
    assert.match(cliProc.stdout, new RegExp(`rubygems-typo\\.yaml:${expectedLine}:${expectedCol}:.*did you mean "fetchUrl"\\?`));
  } finally {
    rmSync(tmpDir, { recursive: true, force: true });
  }

  // Unit check on computeUnifiedLineDiff when identical
  assert.equal(computeUnifiedLineDiff('same\ntext\n', 'same\ntext'), '');
});
