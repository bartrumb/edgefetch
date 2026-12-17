// Tests for scripts/release-version.mjs. Run: node --test scripts/release-version.test.mjs
//
// The bump tests run the real script against a copy of the repository's lockstep files in a temp directory, so they
// cover the real file set; the repository itself is never modified.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { LOCKSTEP_FILES, currentVersion, insertReleaseSection, nextVersion } from './release-version.mjs';

const repoRoot = join(dirname(fileURLToPath(import.meta.url)), '..');

// copyRepo copies the script and every file it reads into a temp directory (not a git repository, so the changelog
// draft has no tag to read subjects from).
function copyRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'release-version-'));
  const files = [...LOCKSTEP_FILES, 'scripts/release-version.mjs', 'hub/package-lock.json', 'CHANGELOG.md', 'addon/CHANGELOG.md'];
  for (const rel of new Set(files)) {
    mkdirSync(dirname(join(dir, rel)), { recursive: true });
    cpSync(join(repoRoot, rel), join(dir, rel));
  }
  return dir;
}

function run(dir, ...args) {
  return execFileSync(process.execPath, [join(dir, 'scripts/release-version.mjs'), ...args], { encoding: 'utf8' });
}

const readIn = (dir, rel) => readFileSync(join(dir, rel), 'utf8');

test('bump leaves dependency pins that equal the current version alone', () => {
  const dir = copyRepo();
  try {
    const from = currentVersion();
    const to = nextVersion(from, 'patch');
    // v2.9.2: the hub's `yaml` devDependency was pinned at 2.9.1, the same string as the release, and the bump rewrote
    // it to a yaml@2.9.2 that does not exist, so `npm ci` failed in every CI job.
    const pkgPath = join(dir, 'hub/package.json');
    const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
    pkg.devDependencies = { ...pkg.devDependencies, 'same-version-dep': from };
    pkg.dependencies = { ...pkg.dependencies, 'other-same-version-dep': `^${from}` };
    writeFileSync(pkgPath, `${JSON.stringify(pkg, null, 2)}\n`);

    const out = run(dir, 'bump', 'patch', '--date', '2026-01-02');
    assert.match(out, new RegExp(`Bumped ${from.replaceAll('.', '\\.')} -> ${to.replaceAll('.', '\\.')}`));

    const after = JSON.parse(readIn(dir, 'hub/package.json'));
    assert.equal(after.version, to);
    assert.equal(after.devDependencies['same-version-dep'], from);
    assert.equal(after.dependencies['other-same-version-dep'], `^${from}`);
    const lock = JSON.parse(readIn(dir, 'hub/package-lock.json'));
    assert.equal(lock.version, to);
    assert.equal(lock.packages[''].version, to);
    assert.match(run(dir, 'check'), /Version lockstep OK/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('bump changes nothing in package-lock.json below the root entry', () => {
  const dir = copyRepo();
  try {
    const before = readIn(dir, 'hub/package-lock.json').split('\n');
    run(dir, 'bump', 'patch', '--date', '2026-01-02');
    const after = readIn(dir, 'hub/package-lock.json').split('\n');
    assert.equal(after.length, before.length);
    const changed = before.flatMap((line, i) => (line === after[i] ? [] : [i]));
    assert.ok(changed.length > 0 && changed.length <= 2, `changed lines: ${changed.join(', ')}`);
    for (const i of changed) assert.match(before[i], /^\s*"version": "/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('bump keeps CHANGELOG.md and addon/CHANGELOG.md identical', () => {
  const dir = copyRepo();
  try {
    run(dir, 'bump', 'minor', '--date', '2026-01-02');
    assert.equal(readIn(dir, 'CHANGELOG.md'), readIn(dir, 'addon/CHANGELOG.md'));
    assert.ok(readIn(dir, 'CHANGELOG.md').includes(`## [${nextVersion(currentVersion(), 'minor')}] - 2026-01-02`));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

const HEAD = '# Changelog\n\nIntro.\n\n';
const OLD = '## [1.2.3] - 2026-01-01\n\n### Fixed\n- Old fix.\n';

test('insertReleaseSection turns written Unreleased entries into the release and empties Unreleased', () => {
  const changelog = `${HEAD}## [Unreleased]\n\n### Added\n- **New thing.** Written by hand.\n\n### Fixed\n- A fix.\n\n${OLD}`;
  const { text, fromUnreleased } = insertReleaseSection(changelog, '1.2.4', '2026-01-02', ['feat: ignored subject']);
  assert.equal(fromUnreleased, true);
  assert.equal(
    text,
    `${HEAD}## [Unreleased]\n\n## [1.2.4] - 2026-01-02\n\n### Added\n- **New thing.** Written by hand.\n\n### Fixed\n- A fix.\n\n${OLD}`,
  );
  assert.ok(!text.includes('ignored subject'));
});

test('insertReleaseSection drafts from commit subjects when Unreleased is empty', () => {
  const changelog = `${HEAD}## [Unreleased]\n\n${OLD}`;
  const { text, fromUnreleased } = insertReleaseSection(changelog, '1.2.4', '2026-01-02', [
    'feat(x): add a thing (#1)',
    'fix: repair a thing (#2)',
    'chore(release): v1.2.3',
  ]);
  assert.equal(fromUnreleased, false);
  assert.equal(
    text,
    `${HEAD}## [Unreleased]\n\n## [1.2.4] - 2026-01-02\n\n### Added\n- add a thing (#1)\n\n### Fixed\n- repair a thing (#2)\n\n${OLD}`,
  );
});

test('insertReleaseSection adds the section above the newest release when there is no Unreleased heading', () => {
  const { text } = insertReleaseSection(`${HEAD}${OLD}`, '1.2.4', '2026-01-02', ['fix: a']);
  assert.equal(text, `${HEAD}## [1.2.4] - 2026-01-02\n\n### Fixed\n- a\n\n${OLD}`);
  assert.throws(() => insertReleaseSection(HEAD, '1.2.4', '2026-01-02', []), /no "## \[Unreleased\]"/);
});

test('insertReleaseSection keeps an Unreleased body that runs to the end of the file', () => {
  const { text, fromUnreleased } = insertReleaseSection(`${HEAD}## [Unreleased]\n\n- Only entry.\n`, '0.1.0', '2026-01-02', []);
  assert.equal(fromUnreleased, true);
  assert.equal(text, `${HEAD}## [Unreleased]\n\n## [0.1.0] - 2026-01-02\n\n- Only entry.\n\n`);
});
