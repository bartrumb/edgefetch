import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const guardScript = join(dirname(fileURLToPath(import.meta.url)), 'autoheal-patch-guard.sh');
const ADAPTER = 'internal/extract/adapters/developer/demo';
const GOLDEN = 'internal/extract/testdata/adapter_goldens/demo.golden.json';

function makeRepo(t) {
  const root = mkdtempSync(join(tmpdir(), 'edgefetch-patch-guard-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' });
  const write = (rel, text) => {
    mkdirSync(dirname(join(root, rel)), { recursive: true });
    writeFileSync(join(root, rel), text);
  };
  git('init', '-q');
  git('config', 'user.name', 'test');
  git('config', 'user.email', 'test@example.invalid');
  git('config', 'core.autocrlf', 'false');
  write(`${ADAPTER}/adapter.yaml`, 'id: demo\n');
  write(`${ADAPTER}/README.md`, '# demo\n');
  write(`${ADAPTER}/fixtures/one.json`, '{}\n');
  write(GOLDEN, '{}\n');
  write('docs/adapters/live-status.json', '{}\n');
  write('docs/adapters/removed-adapters.json', '{}\n');
  write('README.md', 'readme\n');
  write('.github/CODEOWNERS', '* @owner\n');
  write('internal/extract/adapter_hostile_test.go', 'package extract\n');
  write('scripts/tool.sh', 'true\n');
  git('add', '-A');
  git('commit', '-q', '-m', 'base');
  const guard = () => {
    const res = spawnSync('bash', [guardScript], { cwd: root, encoding: 'utf8' });
    return { status: res.status, out: `${res.stdout}${res.stderr}` };
  };
  return { root, git, write, guard };
}

test('patch guard accepts adapter repairs, status updates and a quarantined adapter', (t) => {
  const { git, write, guard } = makeRepo(t);
  write(`${ADAPTER}/adapter.yaml`, 'id: demo\nname: Demo\n');
  write(`${ADAPTER}/fixtures/autoheal-witness.json`, '{"adapterId":"demo"}\n');
  write(GOLDEN, '{"markdown":"x"}\n');
  write('docs/adapters/live-status.json', '{"total":1}\n');
  write('README.md', 'readme 2\n');
  git('add', '-A');
  assert.deepEqual(guard(), { status: 0, out: '' });

  git('rm', '-q', '-r', '-f', ADAPTER, GOLDEN);
  write('docs/adapters/removed-adapters.json', '{"removed":["demo"]}\n');
  git('add', '-A');
  assert.deepEqual(guard(), { status: 0, out: '' });
});

test('patch guard reports the old path of a file moved into the adapter tree', (t) => {
  const { git, guard } = makeRepo(t);
  git('mv', '.github/CODEOWNERS', `${ADAPTER}/fixtures/owners.json`);
  git('mv', 'internal/extract/adapter_hostile_test.go', `${ADAPTER}/fixtures/hostile.json`);
  // Rename detection would list only the two new paths; the guard must see the two deletions.
  assert.match(git('diff', '--cached', '--name-only', '-M'), /^internal\/extract\/adapters\/.*\n.*fixtures\/owners\.json\n$/);
  const res = guard();
  assert.equal(res.status, 1);
  assert.match(res.out, /\.github\/CODEOWNERS \(deleted\)/);
  assert.match(res.out, /internal\/extract\/adapter_hostile_test\.go \(deleted\)/);
});

test('patch guard rejects deletions and edits outside the adapter paths', (t) => {
  for (const change of [
    (r) => r.git('rm', '-q', 'README.md'),
    (r) => r.git('rm', '-q', 'docs/adapters/live-status.json'),
    (r) => r.git('rm', '-q', 'scripts/tool.sh'),
    (r) => r.write('scripts/tool.sh', 'false\n'),
    (r) => r.write('.github/workflows/new.yml', 'on: push\n'),
    (r) => r.write('internal/extract/new_test.go', 'package extract\n'),
  ]) {
    const repo = makeRepo(t);
    change(repo);
    repo.git('add', '-A');
    assert.equal(repo.guard().status, 1);
  }
});

test('patch guard rejects other file types and modes inside the adapter tree', (t) => {
  for (const rel of [
    `${ADAPTER}/zz_test.go`,
    `${ADAPTER}/fixtures/page.html`,
    `${ADAPTER}/fixtures/run.sh`,
    `${ADAPTER}/other.yaml`,
    'internal/extract/testdata/adapter_goldens/demo.txt',
    'internal/extract/adapters/new.go',
  ]) {
    const repo = makeRepo(t);
    repo.write(rel, 'x\n');
    repo.git('add', '-A');
    const res = repo.guard();
    assert.equal(res.status, 1, rel);
    assert.ok(res.out.includes(`${rel} (added or changed)`), res.out);
  }
  for (const mode of ['120000', '100755', '160000']) {
    const repo = makeRepo(t);
    const blob = repo.git('rev-parse', 'HEAD:README.md').trim();
    const commit = repo.git('rev-parse', 'HEAD').trim();
    const rel = `${ADAPTER}/fixtures/linked.json`;
    repo.git('update-index', '--add', '--cacheinfo', `${mode},${mode === '160000' ? commit : blob},${rel}`);
    const res = repo.guard();
    assert.equal(res.status, 1, mode);
    assert.ok(res.out.includes(`${rel} (file mode ${mode})`), res.out);
  }
});

test('patch guard fails when the staged changes cannot be read', (t) => {
  const { root } = makeRepo(t);
  const res = spawnSync('bash', [guardScript], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, GIT_DIR: join(root, 'no-such-git-dir') },
  });
  assert.notEqual(res.status, 0, `${res.stdout}${res.stderr}`);
});
