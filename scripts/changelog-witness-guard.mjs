#!/usr/bin/env node
// Fail a pull request whose new CHANGELOG.md bullets cite nonexistent paths or lack witness tests.
//   node scripts/changelog-witness-guard.mjs <base-sha> <head-sha>
//
// Behavioral bullets added under Fixed, Added, Changed, or Security must:
//   1. Cite only repo paths that exist at <head-sha>.
//   2. When production code changes in the PR, have witness test/golden/fixture changes covering each cited
//      changed Go package, adapter ID, hub/src path, or script (unless the bullet is marked `(docs-only)` /
//      `[docs-only]` or references only documentation/config files).
import { execFileSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';

const BEHAVIORAL_SECTIONS = new Set(['fixed', 'added', 'changed', 'security']);

const REPO_ROOT_PREFIXES = [
  'internal/',
  'cmd/',
  'hub/',
  'scripts/',
  'docs/',
  'bench/',
  'deploy/',
  'addon/',
  'extensions/',
  'telemetry/',
  'sdk/',
];

const DOC_ONLY_TOP_LEVEL = new Set([
  'README.md',
  'SECURITY.md',
  'CHANGELOG.md',
  'LICENSE',
  'AGENTS.md',
  'CONTRIBUTING.md',
  'addon/CHANGELOG.md',
  'hub/LICENSE',
]);

// Go packages whose public behavior is commonly tested through hub/WASM or CLI integration tests.
const INTEGRATION_TESTED_GO_PKGS = new Set([
  'internal/hub',
  'internal/mcpfed',
  'internal/catalog',
  'internal/extract',
  'internal/extract/dsl',
  'internal/classify',
  'internal/company',
  'internal/jobs',
  'internal/hubpages',
  'cmd/edgefetch-wasm',
]);

const KNOWN_FILE_EXT_RE = /\.(?:go|ts|mts|cts|js|mjs|cjs|json|ya?ml|md|sh|sql|toml|txt|svg|html|css)$/i;

function git(args, cwd) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
}

export function extractBacktickTokens(text) {
  const out = [];
  const re = /`([^`\r\n]+)`/g;
  let m;
  while ((m = re.exec(text)) !== null) {
    out.push(m[1].trim());
  }
  return out;
}

function normalizeCitedPath(token) {
  let clean = token.trim();
  if (!clean || /\s/.test(clean)) return null;
  // Drop trailing line numbers / anchors (e.g. file.go:42, file.go:10-20, doc.md#heading).
  clean = clean.replace(/#[^#]*$/, '').replace(/:\d+(?:-\d+)?$/, '');
  if (!REPO_ROOT_PREFIXES.some((prefix) => clean.startsWith(prefix))) return null;
  const isGlobOrDir = clean.endsWith('/') || clean.includes('*');
  let lookup = clean;
  if (lookup.includes('*')) {
    lookup = lookup.slice(0, lookup.indexOf('*'));
  }
  lookup = lookup.replace(/\/+$/, '');
  if (!lookup) return null;
  return { raw: token, path: lookup, isPrefix: isGlobOrDir };
}

export function extractCitedPaths(text) {
  const seen = new Set();
  const out = [];
  for (const token of extractBacktickTokens(text)) {
    const parsed = normalizeCitedPath(token);
    if (!parsed) continue;
    const key = `${parsed.path}|${parsed.isPrefix}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(parsed);
  }
  return out;
}

export function isDocsOrConfigPath(p) {
  if (DOC_ONLY_TOP_LEVEL.has(p)) return true;
  if (p.startsWith('docs/') || p.startsWith('bench/')) return true;
  if (/\.(?:md|txt|svg)$/i.test(p)) return true;
  return false;
}

export function isProductionFile(filePath) {
  if (/\.go$/i.test(filePath) && !/_test\.go$/i.test(filePath)) return true;
  if (filePath.startsWith('hub/src/') || filePath.startsWith('hub/scripts/')) return true;
  if (/^scripts\/[^/]+\.(?:mjs|sh)$/i.test(filePath) && !/\.test\.mjs$/i.test(filePath)) return true;
  if (/^internal\/extract\/adapters\/[^/]+\/[^/]+\/adapter\.yaml$/i.test(filePath)) return true;
  if (/^internal\/websearch\/providers\/[^/]+\/provider\.yaml$/i.test(filePath)) return true;
  return false;
}

export function isWitnessFile(filePath) {
  if (/_test\.go$/i.test(filePath)) return true;
  if (/\.test\.(?:ts|mjs|js)$/i.test(filePath)) return true;
  if (filePath.startsWith('hub/test/') || filePath.startsWith('test/')) return true;
  if (filePath.includes('/testdata/') || filePath.startsWith('testdata/')) return true;
  if (filePath.includes('/fixtures/') || filePath.startsWith('fixtures/')) return true;
  return false;
}

export function goPackageOf(filePath) {
  const p = filePath.replace(/\/+$/, '');
  if (/^(?:internal|cmd)\//.test(p)) {
    if (KNOWN_FILE_EXT_RE.test(p)) {
      const idx = p.lastIndexOf('/');
      return idx > 0 ? p.slice(0, idx) : null;
    }
    return p;
  }
  return null;
}

export function parseAddedLineNumbers(unifiedZeroDiff) {
  const lines = new Set();
  for (const row of unifiedZeroDiff.split(/\r?\n/)) {
    const m = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@/.exec(row);
    if (!m) continue;
    const start = Number(m[1]);
    const count = m[2] === undefined ? 1 : Number(m[2]);
    for (let i = 0; i < count; i++) {
      lines.add(start + i);
    }
  }
  return lines;
}

export function extractAddedChangelogBullets(changelogText, addedLineNumbers) {
  const rows = changelogText.split(/\r?\n/);
  const bullets = [];
  let section = '';
  for (let i = 0; i < rows.length; i++) {
    const lineNo = i + 1;
    const text = rows[i];
    if (/^##\s+/.test(text)) {
      section = '';
      continue;
    }
    const secMatch = /^###\s+([A-Za-z]+)/.exec(text);
    if (secMatch) {
      section = secMatch[1].toLowerCase();
      continue;
    }
    if (!addedLineNumbers.has(lineNo)) continue;
    if (!BEHAVIORAL_SECTIONS.has(section)) continue;
    if (/^-\s+/.test(text)) {
      bullets.push({ line: lineNo, section, text });
    }
  }
  return bullets;
}

function adapterIdFromPath(filePath) {
  const m = /^internal\/extract\/adapters\/[^/]+\/([^/]+)\/adapter\.yaml$/i.exec(filePath);
  return m ? m[1] : null;
}

function isBulletDocsOnly(bullet) {
  if (/[\(\[]\s*docs-only\s*[\)\]]/i.test(bullet.text)) return true;
  const cited = extractCitedPaths(bullet.text);
  if (cited.length === 0) return false;
  return cited.every((c) => isDocsOrConfigPath(c.path));
}

function hasGoPackageWitness(pkg, witnessFiles) {
  if (witnessFiles.some((f) => f.startsWith(`${pkg}/`))) return true;
  if (INTEGRATION_TESTED_GO_PKGS.has(pkg)) {
    if (witnessFiles.some((f) => f.startsWith('hub/test/') || /^cmd\/edgefetch\/.*_test\.go$/i.test(f))) {
      return true;
    }
  }
  return false;
}

function hasAdapterWitness(adapterId, witnessFiles, witnessContents = null) {
  const lower = adapterId.toLowerCase();
  const under = lower.replace(/-/g, '_');
  return witnessFiles.some((f) => {
    const lf = f.toLowerCase();
    if (lf.startsWith('internal/extract/testdata/adapter_goldens/') && (lf.includes(lower) || lf.includes(under))) return true;
    if (lf.includes(`/${lower}/fixtures/`)) return true;
    const isTestFile = /^internal\/extract\/.*_test\.go$/i.test(f) || lf.startsWith('hub/test/') || /^cmd\/edgefetch\/.*_test\.go$/i.test(f);
    if (!isTestFile) return false;
    if (lf.includes(lower) || lf.includes(under)) return true;
    const diffText = witnessContents && typeof witnessContents[f] === 'string' ? witnessContents[f].toLowerCase() : '';
    return diffText !== '' && (diffText.includes(lower) || diffText.includes(under));
  });
}

export function evaluateChangelogWitness({
  changedFiles,
  changelogText,
  addedLineNumbers,
  pathExists,
  witnessContents = null,
}) {
  if (!changedFiles.includes('CHANGELOG.md')) {
    return { ok: true, checkedBullets: 0, errors: [], message: 'No CHANGELOG.md changes.' };
  }

  const bullets = extractAddedChangelogBullets(changelogText, addedLineNumbers);
  if (bullets.length === 0) {
    return { ok: true, checkedBullets: 0, errors: [], message: 'No new behavioral changelog bullets.' };
  }

  const errors = [];

  // Check 1: every cited repo-relative path must exist at <head>.
  for (const bullet of bullets) {
    for (const cited of extractCitedPaths(bullet.text)) {
      if (!pathExists(cited.path, cited.isPrefix)) {
        errors.push(`CHANGELOG.md:${bullet.line}: cited path \`${cited.raw}\` does not exist at head.`);
      }
    }
  }

  // Check 2: when production code changes, require witness tests for each behavioral bullet.
  const prodFiles = changedFiles.filter(isProductionFile);
  const witnessFiles = changedFiles.filter(isWitnessFile);
  if (prodFiles.length === 0) {
    return {
      ok: errors.length === 0,
      checkedBullets: bullets.length,
      errors,
      message:
        errors.length === 0
          ? `Changelog witness guard OK (${bullets.length} bullet(s) checked; no production code changed).`
          : `Changelog witness guard failed with ${errors.length} error(s).`,
    };
  }

  const changedGoPkgs = new Set(prodFiles.map(goPackageOf).filter(Boolean));
  const changedAdapters = new Set(prodFiles.map(adapterIdFromPath).filter(Boolean));
  const changedHubSrc = prodFiles.filter((f) => f.startsWith('hub/src/'));
  const changedScripts = prodFiles.filter((f) => f.startsWith('scripts/') || f.startsWith('hub/scripts/'));

  for (const bullet of bullets) {
    if (isBulletDocsOnly(bullet)) continue;

    if (witnessFiles.length === 0) {
      errors.push(
        `CHANGELOG.md:${bullet.line}: behavioral claim added with production changes (${prodFiles.length} file(s)) but no test, golden, or fixture files changed.`,
      );
      continue;
    }

    const cited = extractCitedPaths(bullet.text);
    const tokens = new Set(extractBacktickTokens(bullet.text));

    // Check cited changed Go packages.
    const checkedPkgs = new Set();
    for (const c of cited) {
      const pkg = goPackageOf(c.path);
      if (!pkg || checkedPkgs.has(pkg)) continue;
      // Match exact changed package or any changed subpackage when a directory prefix like `internal/browser/` is cited.
      const matchingPkgs = [...changedGoPkgs].filter((p) => p === pkg || (c.isPrefix && p.startsWith(`${pkg}/`)));
      for (const mp of matchingPkgs) {
        if (checkedPkgs.has(mp)) continue;
        checkedPkgs.add(mp);
        if (!hasGoPackageWitness(mp, witnessFiles)) {
          errors.push(
            `CHANGELOG.md:${bullet.line}: cites changed package \`${mp}\` with no witness test changed in \`${mp}/\`${
              INTEGRATION_TESTED_GO_PKGS.has(mp) ? ' (or hub/test/, cmd/edgefetch/*_test.go)' : ''
            }.`,
          );
        }
      }
    }

    // Check cited changed adapter IDs.
    for (const adapterId of changedAdapters) {
      if (!tokens.has(adapterId)) continue;
      if (!hasAdapterWitness(adapterId, witnessFiles, witnessContents)) {
        errors.push(
          `CHANGELOG.md:${bullet.line}: cites changed adapter \`${adapterId}\` with no golden, fixture, or test referencing \`${adapterId}\` changed.`,
        );
      }
    }

    // Check cited changed hub/src paths.
    const citesChangedHubSrc = cited.some(
      (c) => c.path.startsWith('hub/src/') && changedHubSrc.some((f) => f === c.path || (c.isPrefix && f.startsWith(`${c.path}/`))),
    );
    if (citesChangedHubSrc && !witnessFiles.some((f) => f.startsWith('hub/test/') || f.startsWith('test/'))) {
      errors.push(`CHANGELOG.md:${bullet.line}: cites changed \`hub/src/\` file(s) with no witness test changed under \`hub/test/\` or \`test/\`.`);
    }

    // Check cited changed scripts paths.
    const citesChangedScript = cited.some(
      (c) =>
        (c.path.startsWith('scripts/') || c.path.startsWith('hub/scripts/')) &&
        changedScripts.some((f) => f === c.path || (c.isPrefix && f.startsWith(`${c.path}/`))),
    );
    if (
      citesChangedScript &&
      !witnessFiles.some((f) => /^scripts\/.*\.test\./i.test(f) || f.startsWith('hub/test/'))
    ) {
      errors.push(`CHANGELOG.md:${bullet.line}: cites changed script(s) with no witness test changed under \`scripts/*.test.*\` or \`hub/test/\`.`);
    }
  }

  return {
    ok: errors.length === 0,
    checkedBullets: bullets.length,
    errors,
    message:
      errors.length === 0
        ? `Changelog witness guard OK (${bullets.length} bullet(s) checked).`
        : `Changelog witness guard failed with ${errors.length} error(s).`,
  };
}

export function runGuard(base, head, cwd = process.cwd()) {
  const mb = git(['merge-base', base, head], cwd).trim();
  const changedFiles = git(['diff', '--name-only', mb, head], cwd)
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);

  if (!changedFiles.includes('CHANGELOG.md')) {
    return { ok: true, checkedBullets: 0, errors: [], message: 'No CHANGELOG.md changes.' };
  }

  const diffOut = git(['diff', '-U0', mb, head, '--', 'CHANGELOG.md'], cwd);
  const addedLineNumbers = parseAddedLineNumbers(diffOut);
  const changelogText = git(['show', `${head}:CHANGELOG.md`], cwd);

  const pathExists = (p, isPrefix) => {
    try {
      if (isPrefix) {
        const listed = git(['ls-tree', '--name-only', head, '--', p], cwd).trim();
        return listed.length > 0;
      }
      execFileSync('git', ['cat-file', '-e', `${head}:${p}`], { cwd, stdio: 'ignore' });
      return true;
    } catch {
      return false;
    }
  };

  const witnessContents = {};
  for (const wf of changedFiles.filter(isWitnessFile)) {
    if (/^internal\/extract\/.*_test\.go$/i.test(wf) || wf.toLowerCase().startsWith('hub/test/') || /^cmd\/edgefetch\/.*_test\.go$/i.test(wf)) {
      try {
        witnessContents[wf] = git(['diff', '-U0', mb, head, '--', wf], cwd);
      } catch {
        // Ignore deleted/unreadable diff targets.
      }
    }
  }

  return evaluateChangelogWitness({ changedFiles, changelogText, addedLineNumbers, pathExists, witnessContents });
}

if (import.meta.url === pathToFileURL(process.argv[1] || '').href) {
  const [base, head] = process.argv.slice(2);
  if (!base || !head) {
    console.error('usage: node scripts/changelog-witness-guard.mjs <base-sha> <head-sha>');
    process.exit(2);
  }
  const result = runGuard(base, head);
  if (!result.ok) {
    for (const err of result.errors) {
      console.log(`::error::${err}`);
    }
    console.error(result.message);
    process.exit(1);
  }
  console.log(result.message);
}
