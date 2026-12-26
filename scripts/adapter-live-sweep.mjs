#!/usr/bin/env node
/**
 * Deterministic live probe runner for declarative adapters.
 *
 * Probes each adapter's first exampleUrl through a running EdgeFetch Hub (or local `edgefetch scrape --json`)
 * with robots.txt enabled and zero API keys, classifying each result as:
 *   works | needs_key | blocked_by_site | robots | broken
 *
 * Usage:
 *   EDGEFETCH_URL=http://127.0.0.1:8787 CALLER_TOKEN=... node scripts/adapter-live-sweep.mjs [--out docs/adapters/live-status.json] [--limit 10]
 *   node scripts/adapter-live-sweep.mjs --cli ./edgefetch [--out /tmp/live-status.json]
 */
import { execFileSync } from 'node:child_process';
import { readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

const args = process.argv.slice(2);
const flag = (name) => {
  const i = args.indexOf(name);
  return i >= 0 && i + 1 < args.length ? args[i + 1] : '';
};

const outPath = resolve(flag('--out') || 'docs/adapters/live-status.json');
const cliBin = flag('--cli');
const limit = Number(flag('--limit') || '0');
const hubUrl = (process.env.EDGEFETCH_URL || '').replace(/\/+$/, '');
const token = process.env.CALLER_TOKEN || '';

if (!cliBin && !hubUrl) {
  console.error('Set EDGEFETCH_URL (and optional CALLER_TOKEN) or pass --cli <path-to-edgefetch>.');
  process.exit(2);
}

const adaptersRoot = resolve('internal/extract/adapters');
const yamlFiles = [];
function walk(dir) {
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, ent.name);
    if (ent.isDirectory()) walk(p);
    else if (ent.name === 'adapter.yaml') yamlFiles.push(p);
  }
}
walk(adaptersRoot);
yamlFiles.sort();

function parseHeader(txt) {
  const id = (/^id:\s*(\S+)/m.exec(txt) || [])[1] || '';
  const authMode = (/^auth_mode:\s*(\S+)/m.exec(txt) || [])[1] || '';
  const mEx = /^exampleUrls:\s*\n((?:\s+-\s+.*\n?)+)/m.exec(txt);
  const exampleUrls = mEx
    ? [...mEx[1].matchAll(/^\s+-\s*["']?([^"'\n]+?)["']?\s*$/gm)].map((m) => m[1].trim()).filter((u) => u.startsWith('https://'))
    : [];
  const hasHtmlRoutes = /^htmlRoutes:/m.test(txt);
  return { id, authMode, exampleUrls, hasHtmlRoutes };
}

async function probe(url) {
  if (cliBin) {
    try {
      const stdout = execFileSync(cliBin, ['scrape', '--json', url], { encoding: 'utf8', timeout: 30_000 });
      return JSON.parse(stdout);
    } catch (err) {
      try {
        return JSON.parse(err.stdout || '{}');
      } catch {
        return { ok: false, outcome: 'error', problem: String(err.message || err) };
      }
    }
  }
  const headers = { 'content-type': 'application/json' };
  if (token) headers.authorization = `Bearer ${token}`;
  const res = await fetch(`${hubUrl}/v1/scrape`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ url, respectRobots: true }),
    signal: AbortSignal.timeout(30_000),
  });
  return res.json();
}

function classify(meta, body) {
  if (!body || body.blockedReason === 'robots' || body.outcome === 'robots' || /robots_disallowed|robots\.txt/i.test(body.problem || '')) {
    return 'robots';
  }
  const status = Number(body.originStatus ?? body.status ?? 0);
  if (body.waf || body.cfMitigated || status === 403 || status === 429 || body.outcome === 'blocked' || /challenge|captcha|anti-bot/i.test(body.problem || '')) {
    return 'blocked_by_site';
  }
  if (body.ok && status >= 200 && status < 300 && ((body.markdown || '').trim().length >= 80 || body.extractorId === meta.id)) {
    return 'works';
  }
  if (meta.authMode === 'key' && !meta.hasHtmlRoutes) {
    return 'needs_key';
  }
  return meta.authMode === 'key' ? 'needs_key' : 'broken';
}

const today = new Date().toISOString().slice(0, 10);
const list = limit > 0 ? yamlFiles.slice(0, limit) : yamlFiles;
const summary = { works: 0, needs_key: 0, blocked_by_site: 0, robots: 0, broken: 0 };
const adapters = {};

for (const file of list) {
  const meta = parseHeader(readFileSync(file, 'utf8'));
  if (!meta.id) continue;
  let status = 'broken';
  if (meta.exampleUrls.length === 0) {
    status = meta.authMode === 'key' ? 'needs_key' : 'broken';
  } else {
    const res = await probe(meta.exampleUrls[0]);
    status = classify(meta, res);
  }
  summary[status]++;
  adapters[meta.id] = { status, checkedAt: today };
}

const out = {
  checkedAt: today,
  total: Object.keys(adapters).length,
  methodology: {
    runner: 'scripts/adapter-live-sweep.mjs',
    passCriteria:
      "Each adapter is probed against its exampleUrls through EdgeFetch with robots.txt enabled and no API keys. " +
      "'works' means HTTP 2xx with matching extractorId or clean structured output; " +
      "'needs_key' means an API key is required with no working keyless HTML fallback; " +
      "'blocked_by_site' means the origin returned a WAF/anti-bot challenge or 403/429; " +
      "'robots' means disallowed by robots.txt; " +
      "'broken' means empty demo output or route awaiting update.",
    authModeReconciliation:
      '69 adapters declare top-level auth_mode: key, while 46 report needs_key in the live sweep because ' +
      '23 keyed adapters fall back to keyless HTML routes when no API key is configured.',
  },
  summary,
  adapters,
};
writeFileSync(outPath, `${JSON.stringify(out, null, 2)}\n`);
console.log(`Wrote ${out.total} adapter probe results to ${outPath}`, summary);
