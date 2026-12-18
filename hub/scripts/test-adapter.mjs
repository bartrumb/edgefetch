#!/usr/bin/env node
// Tests adapters against their recorded pages, or records a page:
//
//   npm run adapter:test                             every adapter
//   npm run adapter:test -- <id>                     one adapter
//   npm run adapter:test -- <id> <url> --record      fetch a live page politely, write a fixture, then test
//
// The tests are Go tests (internal/extract and internal/hub), so `go test ./...` runs them too.

import { execFileSync } from 'node:child_process';
import { existsSync, globSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { redactFixtureSecrets } from './fixture-secret-redactor.mjs';

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(scriptsDir, '..', '..');
const args = process.argv.slice(2);
const [id, url] = args.filter((a) => !a.startsWith('--'));

function fail(message) {
  console.error(message);
  process.exit(1);
}

function run(command, commandArgs, options = {}) {
  try {
    return execFileSync(command, commandArgs, { cwd: repoRoot, stdio: 'inherit', ...options });
  } catch (err) {
    process.exit(err.status || 1);
  }
}

if (id !== undefined && !/^[a-z0-9][a-z0-9_-]{0,63}$/.test(id)) fail(`"${id}" is not an adapter id`);
run(process.execPath, [join(scriptsDir, 'compile-manifests.mjs')]);

if (id) {
  const [manifest] = globSync(`internal/extract/adapters/*/${id}/adapter.yaml`, { cwd: repoRoot });
  if (!manifest) fail(`There is no adapter "${id}". Create it with: npm run adapter:new`);
  if (url) {
    const recorded = run('go', ['run', './cmd/adapterrecord', id, url], { stdio: ['ignore', 'pipe', 'inherit'], encoding: 'utf8' });
    if (args.includes('--record')) record(join(repoRoot, dirname(manifest), 'fixtures'), recorded);
  }
}

const only = id ? `/^${id}$` : '';
run('go', ['test', './internal/extract', '-run', `TestAdapterGoldens${only}`]);
run('go', ['test', './internal/extract', '-run', `TestAdaptersPassOnNothingHostile${only}|TestAdaptersTakeTimeInLineWithThePage${only}`]);
run('go', ['test', './internal/hub', '-run', `TestScrapeReadsEveryAdaptersRecordedPage${only}`]);

function record(dir, recorded) {
  mkdirSync(dir, { recursive: true });
  const slug = new URL(url).pathname.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(-48);
  const name = existsSync(join(dir, 'default.json')) ? slug || 'home' : 'default';
  const { redacted, totalRedacted } = redactFixtureSecrets(recorded);
  const file = join(dir, `${name}.json`);
  writeFileSync(file, redacted);
  console.log(`Wrote ${relative(repoRoot, file)}${totalRedacted ? ` (${totalRedacted} secrets removed)` : ''}`);
  run('go', ['test', './internal/extract', '-run', `TestAdapterGoldens/^${id}$`], { env: { ...process.env, UPDATE_ADAPTER_GOLDENS: '1' } });
}
