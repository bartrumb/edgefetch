// Tests for bench/real-pages.mjs: a page that got no answer from the site must stop the run from being published,
// while a page the site refused stays a result. Nothing here leaves this machine: the `edgefetch` command is a stub
// script, the page list is a temporary file whose URLs point at a server started by the test, and --write goes to a
// temporary file.
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import {
  ERROR_OUTCOME,
  ROBOTS_REFUSAL_PREFIXES,
  isRobotsRefusal,
  isTransportError,
  keyPhrasesCell,
  readScrapeRun,
  transportErrorRows,
} from './compare/fetch/text.mjs';

const run = promisify(execFile);
const here = dirname(fileURLToPath(import.meta.url));
const script = join(here, 'real-pages.mjs');
const previousReport = '# Real pages\n\nthe previously published table\n';

// Stands in for the edgefetch command. It answers by the path of the URL it is asked to scrape.
const stubCommand = `const args = process.argv.slice(2);
if (args[0] === '--version') {
  console.log('edgefetch 0.0.0-stub (test build)');
} else {
  const path = new URL(args[2]).pathname;
  if (path === '/answered') {
    console.log(JSON.stringify({ outcome: 'ok', markdown: '# Stub Page\\n\\nThe Chosen Phrase is here.', extractorId: 'stub' }));
  } else if (path === '/rate-limited') {
    console.log(JSON.stringify({ outcome: 'rate_limited', status: 429, problem: 'HTTP 429 (Retry-After: 60)' }));
    process.exitCode = 1;
  } else if (path === '/unreachable') {
    console.log(JSON.stringify({ outcome: 'error', status: 0, problem: 'dial tcp: i/o timeout' }));
    process.exitCode = 1;
  } else if (path === '/server-error') {
    console.log(JSON.stringify({ outcome: 'error', status: 500, problem: 'HTTP 500' }));
    process.exitCode = 1;
  } else if (path === '/robots-disallowed') {
    console.log(JSON.stringify({ outcome: 'error', status: 0, problem: 'robots.txt disallowed /robots-disallowed' }));
    process.exitCode = 1;
  } else if (path === '/ai-input-no') {
    console.log(JSON.stringify({ outcome: 'error', status: 0, problem: 'disallowed by /robots.txt Content-Signal: ai-input=no' }));
    process.exitCode = 1;
  } else {
    process.exitCode = 2;
  }
}
`;

let dir;
let server;
let origin;

before(async () => {
  dir = mkdtempSync(join(tmpdir(), 'edgefetch-real-pages-'));
  writeFileSync(join(dir, 'edgefetch-stub.mjs'), stubCommand);
  // --write requires the Readability baseline. These two local packages satisfy that check without npm; they return
  // no article, so the Readability column reads n/a. The check in real-pages.mjs itself is not relaxed for tests.
  const readabilityDir = join(dir, 'readability');
  mkdirSync(join(readabilityDir, 'node_modules', '@mozilla', 'readability'), { recursive: true });
  mkdirSync(join(readabilityDir, 'node_modules', 'linkedom'), { recursive: true });
  writeFileSync(join(readabilityDir, 'package.json'), '{"name":"readability-stub","private":true}\n');
  writeFileSync(
    join(readabilityDir, 'node_modules', '@mozilla', 'readability', 'index.js'),
    'exports.Readability = class { parse() { return null; } };\n',
  );
  writeFileSync(join(readabilityDir, 'node_modules', 'linkedom', 'index.js'), 'exports.parseHTML = () => ({ document: null });\n');

  server = createServer((req, res) => {
    res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    res.end('<html><body><h1>Stub Page</h1><p>The Chosen Phrase is here.</p></body></html>');
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  origin = `http://127.0.0.1:${server.address().port}`;
});

after(async () => {
  await new Promise((resolve) => server.close(resolve));
  rmSync(dir, { recursive: true, force: true });
});

/** Runs real-pages.mjs on `pages` with the stub command. Returns the exit code, both streams and the output path. */
async function runRealPages(name, pages, { write }) {
  const urlsPath = join(dir, `${name}-urls.json`);
  const outPath = join(dir, `${name}-REAL-PAGES.md`);
  writeFileSync(urlsPath, JSON.stringify(pages));
  writeFileSync(outPath, previousReport);
  const args = [script, '--bin', join(dir, 'edgefetch-stub.mjs')];
  if (write) args.push('--write');
  const env = {
    ...process.env,
    READABILITY_DIR: join(dir, 'readability'),
    REAL_PAGES_URLS: urlsPath,
    REAL_PAGES_OUT: outPath,
  };
  try {
    const { stdout, stderr } = await run(process.execPath, args, { env });
    return { code: 0, stdout, stderr, outPath };
  } catch (err) {
    return { code: err.code, stdout: err.stdout, stderr: err.stderr, outPath };
  }
}

/**
 * The pages the refusal message lists: the indented lines after its heading. The per-page progress lines that
 * real-pages.mjs also prints to stderr come before the heading and are left out.
 */
function refusedLines(stderr) {
  const lines = stderr.split('\n');
  const heading = lines.findIndex((line) => line.includes('got no answer from the site'));
  assert.notEqual(heading, -1, `stderr must say that pages got no answer:\n${stderr}`);
  return lines.slice(heading + 1).filter((line) => line.startsWith('  '));
}

const page = (id, path) => ({ id, category: 'test', table: 'html', url: `${origin}${path}`, gold: ['Chosen Phrase'] });

test('--write refuses, exits 3 and leaves the published file alone when a page ends in a transport error', async () => {
  // The answered page comes first: one good row must not let the run through.
  const pages = [page('answered-page', '/answered'), page('unreachable-page', '/unreachable')];
  const r = await runRealPages('transport-error', pages, { write: true });
  assert.equal(r.code, 3, r.stderr);
  assert.equal(readFileSync(r.outPath, 'utf8'), previousReport);
  assert.match(r.stderr, /1 of 2 pages got no answer from the site/);
  assert.match(r.stderr, /was not written/);
  // Only the unreachable page is listed, with its id, URL and the reason the command gave.
  assert.deepEqual(refusedLines(r.stderr), [`  unreachable-page  ${origin}/unreachable  dial tcp: i/o timeout`]);
});

test('--write refuses when the command prints no JSON for a page', async () => {
  const r = await runRealPages('no-json', [page('silent-page', '/prints-nothing')], { write: true });
  assert.equal(r.code, 3, r.stderr);
  assert.equal(readFileSync(r.outPath, 'utf8'), previousReport);
  assert.deepEqual(refusedLines(r.stderr), [
    `  silent-page  ${origin}/prints-nothing  the edgefetch command printed no JSON result and exited with 2`,
  ]);
});

test('--write still publishes a page the site refused: rate_limited is a result', async () => {
  const pages = [page('answered-page', '/answered'), page('limited-page', '/rate-limited')];
  const r = await runRealPages('site-answer', pages, { write: true });
  assert.equal(r.code, 0, r.stderr);
  const written = readFileSync(r.outPath, 'utf8');
  assert.notEqual(written, previousReport);
  assert.match(written, /^edgefetch 0\.0\.0-stub, run on /m);
  assert.match(written, /\*\*1 of 2 pages matched all chosen key phrases\.\*\*/);
  const row = written.split('\n').find((line) => line.startsWith('| [limited-page]'));
  assert.ok(row, written);
  assert.ok(row.includes('| no: rate_limited |'), row);
  assert.ok(!r.stderr.includes('got no answer from the site'), r.stderr);
});

test('--write still publishes outcome "error" when the site answered: an HTTP error status or a robots.txt refusal', async () => {
  const pages = [
    page('answered-page', '/answered'),
    page('server-error-page', '/server-error'),
    page('robots-page', '/robots-disallowed'),
    page('content-signal-page', '/ai-input-no'),
  ];
  const r = await runRealPages('site-answered-error', pages, { write: true });
  assert.equal(r.code, 0, r.stderr);
  assert.ok(!r.stderr.includes('got no answer from the site'), r.stderr);
  const written = readFileSync(r.outPath, 'utf8');
  assert.notEqual(written, previousReport);
  const rowOf = (id) => written.split('\n').find((line) => line.startsWith(`| [${id}]`)) ?? '';
  assert.ok(rowOf('server-error-page').includes('| no: error (HTTP 500) |'), written);
  assert.ok(rowOf('robots-page').includes('| no: error (robots.txt) |'), written);
  assert.ok(rowOf('content-signal-page').includes('| no: error (robots.txt) |'), written);
  // The cell release-preflight.sh fails a committed file for must not appear in a table of site answers.
  assert.ok(!written.includes('| no: error |'), written);
});

test('a transport error still stops the run when another page ended in an error the site answered', async () => {
  const pages = [page('server-error-page', '/server-error'), page('unreachable-page', '/unreachable')];
  const r = await runRealPages('mixed-errors', pages, { write: true });
  assert.equal(r.code, 3, r.stderr);
  assert.equal(readFileSync(r.outPath, 'utf8'), previousReport);
  assert.deepEqual(refusedLines(r.stderr), [`  unreachable-page  ${origin}/unreachable  dial tcp: i/o timeout`]);
});

test('without --write the table is still printed and the exit code is 3; release-preflight greps for its error cell', async () => {
  const r = await runRealPages('print-only', [page('unreachable-page', '/unreachable')], { write: false });
  assert.equal(r.code, 3, r.stderr);
  assert.equal(readFileSync(r.outPath, 'utf8'), previousReport);
  const row = r.stdout.split('\n').find((line) => line.startsWith('| [unreachable-page]'));
  assert.ok(row, r.stdout);
  // scripts/release-preflight.sh fails a committed REAL-PAGES.md that holds this cell. If the cell text changes, the
  // grep there must change with it, or it silently stops matching.
  const cell = '| no: error |';
  assert.ok(row.includes(cell), row);
  const preflight = readFileSync(join(here, '..', 'scripts', 'release-preflight.sh'), 'utf8');
  assert.ok(preflight.includes(`grep -F "${cell}" bench/REAL-PAGES.md`), 'release-preflight.sh must grep for the same cell');
});

test('keyPhrasesCell renders a transport error as "no: error" and a site answer by its outcome', () => {
  const gold = { gold: ['a', 'b'] };
  assert.equal(keyPhrasesCell({ outcome: ERROR_OUTCOME, matched: 0, page: gold }), 'no: error');
  assert.equal(keyPhrasesCell({ outcome: ERROR_OUTCOME, status: 0, problem: 'dial tcp: i/o timeout', matched: 0, page: gold }), 'no: error');
  assert.equal(keyPhrasesCell({ outcome: ERROR_OUTCOME, status: 500, problem: 'HTTP 500', matched: 0, page: gold }), 'no: error (HTTP 500)');
  assert.equal(
    keyPhrasesCell({ outcome: ERROR_OUTCOME, status: 0, problem: 'robots.txt disallowed /private', matched: 0, page: gold }),
    'no: error (robots.txt)',
  );
  assert.equal(keyPhrasesCell({ outcome: 'rate_limited', matched: 0, page: gold }), 'no: rate_limited');
  assert.equal(keyPhrasesCell({ outcome: 'ok', matched: 1, page: gold }), '1 / 2');
});

test('readScrapeRun keeps what the command reported and calls a run with no usable result a transport error', () => {
  // The command exits 1 for every refused page, so a non-zero exit does not change a reported outcome.
  const refused = readScrapeRun('{"outcome":"rate_limited","problem":"HTTP 429"}', { code: 1 });
  assert.deepEqual(refused, { outcome: 'rate_limited', problem: 'HTTP 429' });
  assert.deepEqual(readScrapeRun('{"outcome":"ok","markdown":"x"}', null), { outcome: 'ok', markdown: 'x' });
  assert.deepEqual(readScrapeRun('{"outcome":"error","problem":"dial tcp: i/o timeout"}', { code: 1 }), {
    outcome: 'error',
    problem: 'dial tcp: i/o timeout',
  });

  assert.deepEqual(readScrapeRun('', { code: 2 }), {
    outcome: 'error',
    problem: 'the edgefetch command printed no JSON result and exited with 2',
  });
  assert.deepEqual(readScrapeRun(undefined, { killed: true, signal: 'SIGTERM', code: null }), {
    outcome: 'error',
    problem: 'the edgefetch command printed no JSON result and was killed (SIGTERM)',
  });
  assert.deepEqual(readScrapeRun('{"markdown":"text without an outcome"}', null), {
    outcome: 'error',
    problem: 'the edgefetch command printed a result with no outcome and exited with 0',
  });
  for (const notAResult of ['null', '[]', '"ok"', '{"outcome":""}', '{"outcome":7}', 'panic: runtime error']) {
    assert.equal(readScrapeRun(notAResult, { code: 1 }).outcome, 'error', notAResult);
  }
});

test('isTransportError is true only for outcome "error" with no HTTP status and no robots.txt refusal', () => {
  const error = (fields) => ({ outcome: ERROR_OUTCOME, ...fields });
  // No answer: the crawler reports status 0, and a run that printed no result has no status at all.
  assert.equal(isTransportError(error({ status: 0, problem: 'dial tcp: i/o timeout' })), true);
  assert.equal(isTransportError(error({ problem: 'the edgefetch command printed no JSON result and exited with 2' })), true);
  assert.equal(isTransportError(readScrapeRun('', { code: 2 })), true);
  // robots.txt itself could not be read: nothing was learned about the page.
  assert.equal(isTransportError(error({ status: 0, problem: 'robots_unreachable: dial tcp: i/o timeout' })), true);
  assert.equal(
    isTransportError(error({ status: 0, problem: 'robots_unreachable: robots.txt disallowed redirect target: x' })),
    true,
  );
  // The site answered.
  for (const status of [400, 401, 405, 451, 500, 502, 504]) {
    assert.equal(isTransportError(error({ status, problem: `HTTP ${status}` })), false, String(status));
  }
  assert.equal(isTransportError(error({ status: 0, problem: 'robots.txt disallowed /private' })), false);
  assert.equal(isTransportError(error({ status: 0, problem: 'disallowed by /robots.txt Content-Signal: ai-input=no' })), false);
  // Every other outcome is a result whatever its status.
  for (const outcome of ['ok', 'rate_limited', 'challenge', 'stop', 'not_found', 'gone', 'dns_not_found']) {
    assert.equal(isTransportError({ outcome, status: 0, problem: '' }), false, outcome);
  }
});

test('the robots.txt refusal reasons are the ones the crawler writes', () => {
  // isRobotsRefusal matches the start of `problem`. If internal/crawl/robots.go rewords its reasons, a robots.txt
  // refusal would be taken for a transport error and stop every release, so the wording is pinned to the Go source.
  const robotsSource = readFileSync(join(here, '..', 'internal', 'crawl', 'robots.go'), 'utf8');
  assert.ok(robotsSource.includes('reason:  "robots.txt disallowed " + u.Path'), 'robots.go no longer writes "robots.txt disallowed <path>"');
  assert.ok(
    robotsSource.includes('reason:  "disallowed by /robots.txt Content-Signal: ai-input=no"'),
    'robots.go no longer writes "disallowed by /robots.txt Content-Signal: ai-input=no"',
  );
  assert.deepEqual(ROBOTS_REFUSAL_PREFIXES, ['robots.txt disallowed ', 'disallowed by /robots.txt']);
  assert.equal(isRobotsRefusal({ problem: 'robots.txt disallowed /a' }), true);
  assert.equal(isRobotsRefusal({ problem: 'dial tcp: i/o timeout' }), false);
  assert.equal(isRobotsRefusal({}), false);
});

test('transportErrorRows lists only the transport errors, with a reason for each', () => {
  const rows = [
    { outcome: 'ok', problem: '', page: { id: 'a', url: 'https://a.example/' } },
    { outcome: 'error', problem: 'dial tcp: i/o timeout', page: { id: 'b', url: 'https://b.example/' } },
    { outcome: 'rate_limited', problem: 'HTTP 429', page: { id: 'c', url: 'https://c.example/' } },
    { outcome: 'challenge', problem: 'WAF', page: { id: 'd', url: 'https://d.example/' } },
    { outcome: 'not_found', problem: 'HTTP 404', page: { id: 'e', url: 'https://e.example/' } },
    { outcome: 'error', problem: '', page: { id: 'f', url: 'https://f.example/' } },
    { outcome: 'error', status: 500, problem: 'HTTP 500', page: { id: 'g', url: 'https://g.example/' } },
    { outcome: 'error', status: 0, problem: 'robots.txt disallowed /h', page: { id: 'h', url: 'https://h.example/' } },
  ];
  assert.deepEqual(transportErrorRows(rows), [
    { id: 'b', url: 'https://b.example/', reason: 'dial tcp: i/o timeout' },
    { id: 'f', url: 'https://f.example/', reason: 'the command gave no reason' },
  ]);
  assert.deepEqual(transportErrorRows(rows.filter((r) => r.outcome !== 'error')), []);
});
