// Tests for scripts/changelog-witness-guard.mjs. Run: node --test scripts/changelog-witness-guard.test.mjs
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

import {
  evaluateChangelogWitness,
  extractAddedChangelogBullets,
  extractCitedPaths,
  parseAddedLineNumbers,
  runGuard,
} from './changelog-witness-guard.mjs';

const repoRoot = join(dirname(fileURLToPath(import.meta.url)), '..');

const alwaysExists = () => true;

test('passes when CHANGELOG.md is unchanged', () => {
  const res = evaluateChangelogWitness({
    changedFiles: ['internal/politeness/foo.go'],
    changelogText: '',
    addedLineNumbers: new Set(),
    pathExists: alwaysExists,
  });
  assert.equal(res.ok, true);
  assert.equal(res.checkedBullets, 0);
});

test('fails when production Go file and changelog bullet have no witness tests', () => {
  const text = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Fixed\n- **Pacing (`internal/politeness/foo.go`).** Clamps pause to 1s.\n';
  const res = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/politeness/foo.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(res.ok, false);
  assert.match(res.errors[0], /no test, golden, or fixture files changed/);
});

test('fails when only an unrelated package test changed for a cited Go package', () => {
  const text = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Fixed\n- **Pacing (`internal/politeness/foo.go`).** Clamps pause to 1s.\n';
  const res = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/politeness/foo.go', 'internal/other/bar_test.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(res.ok, false);
  assert.match(res.errors[0], /internal\/politeness/);
});

test('passes when the cited Go package has a changed witness test', () => {
  const text = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Fixed\n- **Pacing (`internal/politeness/foo.go`).** Clamps pause to 1s.\n';
  const res = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/politeness/foo.go', 'internal/politeness/foo_test.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(res.ok, true);
  assert.equal(res.checkedBullets, 1);
});

test('enforces witness test or golden for changed cited adapter IDs', () => {
  const text = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Fixed\n- **Adapter fix (`my-adapter`).** Handles headerless table.\n';
  const missing = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/extract/adapters/gov/my-adapter/adapter.yaml', 'internal/other/bar_test.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(missing.ok, false);
  assert.match(missing.errors[0], /my-adapter/);

  const unrelatedExtractTest = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/extract/adapters/gov/my-adapter/adapter.yaml', 'internal/extract/unrelated_test.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
    witnessContents: { 'internal/extract/unrelated_test.go': '+func TestSomethingElse(t *testing.T) {}' },
  });
  assert.equal(unrelatedExtractTest.ok, false);
  assert.match(unrelatedExtractTest.errors[0], /my-adapter/);

  const targetedExtractTest = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/extract/adapters/gov/my-adapter/adapter.yaml', 'internal/extract/regression_test.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
    witnessContents: { 'internal/extract/regression_test.go': '+// covers my-adapter headerless table' },
  });
  assert.equal(targetedExtractTest.ok, true);

  const ok = evaluateChangelogWitness({
    changedFiles: [
      'CHANGELOG.md',
      'internal/extract/adapters/gov/my-adapter/adapter.yaml',
      'internal/extract/testdata/adapter_goldens/my-adapter.golden.json',
    ],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(ok.ok, true);
});

test('fails when a bullet cites a nonexistent repo path', () => {
  const text = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Fixed\n- **Ghost (`internal/ghost/missing.go`).** Fixed something.\n';
  const res = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/politeness/foo.go', 'internal/politeness/foo_test.go'],
    changelogText: text,
    addedLineNumbers: new Set([6]),
    pathExists: () => false,
  });
  assert.equal(res.ok, false);
  assert.match(res.errors[0], /does not exist at head/);
});

test('allows docs-only bullets and release-bump PRs with no production code changes', () => {
  const docsOnly = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Changed\n- **Docs (docs-only).** Clarifies `SECURITY.md`.\n';
  const r1 = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'internal/politeness/foo.go'],
    changelogText: docsOnly,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(r1.ok, true);

  const releaseBump = '# Changelog\n\n## [2.9.32] - 2026-12-30\n\n### Fixed\n- **Release notes.** Summarizes `README.md` updates.\n';
  const r2 = evaluateChangelogWitness({
    changedFiles: ['CHANGELOG.md', 'README.md'],
    changelogText: releaseBump,
    addedLineNumbers: new Set([6]),
    pathExists: alwaysExists,
  });
  assert.equal(r2.ok, true);
});

test('extractCitedPaths strips line numbers, anchors, and trailing globs', () => {
  const parsed = extractCitedPaths('Fixes `internal/hub/catalog_run.go:165-175`, `internal/browser/`, and `docs/INTERNALS.md#rules`.');
  assert.deepEqual(parsed, [
    { raw: 'internal/hub/catalog_run.go:165-175', path: 'internal/hub/catalog_run.go', isPrefix: false },
    { raw: 'internal/browser/', path: 'internal/browser', isPrefix: true },
    { raw: 'docs/INTERNALS.md#rules', path: 'docs/INTERNALS.md', isPrefix: false },
  ]);
});

test('parseAddedLineNumbers and extractAddedChangelogBullets match unified zero diffs', () => {
  const diff = '@@ -5,0 +6,1 @@\n+- **New.** Added.\n';
  const nums = parseAddedLineNumbers(diff);
  assert.deepEqual([...nums], [6]);
  const bullets = extractAddedChangelogBullets('# Changelog\n\n## [1.0.0]\n\n### Added\n- **New.** Added.\n', nums);
  assert.equal(bullets.length, 1);
  assert.equal(bullets[0].section, 'added');
});

test('real v2.9.31 PR #764 range catches packages and adapters missing witness tests', (t) => {
  try {
    execFileSync('git', ['cat-file', '-e', 'a4fe2a71c^{commit}'], { cwd: repoRoot, stdio: 'ignore' });
    execFileSync('git', ['cat-file', '-e', '33662fa3f^{commit}'], { cwd: repoRoot, stdio: 'ignore' });
  } catch {
    t.skip('shallow clone without v2.9.30/v2.9.31 commits');
    return;
  }
  const res = runGuard('a4fe2a71c', '33662fa3f', repoRoot);
  assert.equal(res.ok, false);
  assert.equal(res.errors.length, 5, res.errors.join('\n'));
  assert.match(res.errors[0], /internal\/nodecall/);
  assert.match(res.errors[1], /internal\/mcpserver/);
  assert.match(res.errors[2], /jira-public/);
  assert.match(res.errors[3], /maven-central/);
  assert.match(res.errors[4], /nsf-awards/);
});
