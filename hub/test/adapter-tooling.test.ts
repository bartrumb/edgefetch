import assert from 'node:assert/strict';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import { createHash } from 'node:crypto';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, unlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { performance } from 'node:perf_hooks';
import test from 'node:test';
import { findAdapterFiles } from '../scripts/compile-adapters.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const repoRoot = resolve(hubRoot, '..');
const coreWasmPath = resolve(process.env.EDGEFETCH_WASM_PATH || join(hubRoot, 'src', 'edgefetch-core.wasm'));

function sha256Hex(buf: Buffer | string): string {
  return createHash('sha256').update(buf).digest('hex');
}

test('compiling the adapters twice gives identical files', () => {
  const canonicalPath = join(repoRoot, 'internal', 'extract', 'manifests', 'compiled.json');
  const hubGenPath = join(hubRoot, 'src', 'generated', 'compiled.json');
  const schemaPath = join(repoRoot, 'docs', 'adapters', 'adapter.schema.json');

  // Remove hub/src/generated/compiled.json before Run 1 to simulate a clean git checkout.
  if (existsSync(hubGenPath)) {
    unlinkSync(hubGenPath);
  }

  execFileSync(process.execPath, [join(hubRoot, 'scripts', 'compile-adapters.mjs')], {
    cwd: hubRoot,
    env: { ...process.env, EDGEFETCH_HUB_ROOT: hubRoot },
    stdio: 'pipe',
  });
  const run1Canonical = readFileSync(canonicalPath);
  const run1HubGen = readFileSync(hubGenPath);
  const run1Schema = readFileSync(schemaPath);

  // Remove hub/src/generated/compiled.json again before Run 2 and re-compile.
  unlinkSync(hubGenPath);
  execFileSync(process.execPath, [join(hubRoot, 'scripts', 'compile-adapters.mjs')], {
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

test('every adapter has a README whose links work, and --check finds a stale one', () => {
  const entries = findAdapterFiles(repoRoot);
  assert.equal(entries.length, 442, `expected 442 adapters, found ${entries.length}`);

  let goLinks = 0;
  let fixtureLinks = 0;
  for (const entry of entries) {
    const readme = join(repoRoot, dirname(entry.path), 'README.md');
    assert.ok(existsSync(readme), `missing README.md for adapter ${entry.label}`);
    for (const [, label, href] of readFileSync(readme, 'utf8').matchAll(/\[([^\]]+)\]\(([^)]+)\)/g)) {
      if (/^https?:/.test(href)) continue;
      const target = resolve(dirname(readme), href);
      assert.ok(existsSync(target), `${entry.label} README link target does not exist: ${href}`);
      if (href.endsWith('.go')) {
        assert.ok(readFileSync(target, 'utf8').includes(`\nfunc ${label}(`), `${entry.label}: ${href} has no function ${label}`);
        goLinks++;
      } else if (href.endsWith('.json')) {
        fixtureLinks++;
      }
    }
  }
  const usesGo = entries.flatMap((e) => readFileSync(join(repoRoot, e.path), 'utf8').match(/^\s*uses: legacy\//gm) ?? []);
  assert.equal(goLinks, usesGo.length, 'every route that uses a Go formatter links to it');
  assert.ok(fixtureLinks >= 400, `expected >= 400 fixture links across READMEs, got ${fixtureLinks}`);

  // Verify `compile-adapters.mjs --check` fails in an isolated copy when any README.md is stale.
  const tmpRepo = mkdtempSync(join(tmpdir(), 'ef-stale-readme-'));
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
    execFileSync(process.execPath, [join(hubRoot, 'scripts', 'compile-adapters.mjs')], {
      env: { ...process.env, EDGEFETCH_HUB_ROOT: tmpHubRoot },
      stdio: 'pipe',
    });
    // Mutate the generated README.md and prove `--check` exits non-zero.
    const tmpReadme = join(tmpRepo, 'internal', 'extract', 'adapters', 'developer', 'rubygems', 'README.md');
    writeFileSync(tmpReadme, `${readFileSync(tmpReadme, 'utf8')}\n<!-- stale manual edit -->\n`, 'utf8');
    const staleRes = spawnSync(process.execPath, [join(hubRoot, 'scripts', 'compile-adapters.mjs'), '--check'], {
      env: { ...process.env, EDGEFETCH_HUB_ROOT: tmpHubRoot },
      encoding: 'utf8',
    });
    assert.notEqual(staleRes.status, 0, 'compile-adapters.mjs --check must fail when a generated README.md is stale');
    assert.match(staleRes.stderr, /README\.md is out of date/);
  } finally {
    rmSync(tmpRepo, { recursive: true, force: true });
  }
});

test('adapter:new makes JSON and HTML adapters that compile and pass', () => {
  const coreWasm = coreWasmPath;
  const tmpRepo = mkdtempSync(join(tmpdir(), 'ef-adapter-new-'));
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

test('adapter:dev rebuilds after an edit within a second and prints the difference', async () => {
  const coreWasm = coreWasmPath;
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-dev-watch-'));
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
    const editedYaml = originalYaml.replaceAll(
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
    if (child.exitCode === null && child.signalCode === null) await once(child, 'exit');
    rmSync(tmpDir, { recursive: true, force: true });
  }
});
