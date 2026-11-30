#!/usr/bin/env node
// Fetch track: sends every URL in urls.json to each provider's single-page extract endpoint and scores the Markdown.
//
// Usage: node bench/compare/fetch/run-fetch.mjs [--providers edgefetch,tinyfish] [--limit N] [--only id1,id2]
// Keys: bench/compare/.env (see .env.example). Providers whose keys are missing are skipped and listed.
//
// Per page and provider it records: success (content returned), gold recall (share of the page's gold phrases in the
// output), full recall (every gold phrase present = "correct page"), output tokens (~4 chars per token, same rule for
// every provider), and latency. The summary reports success rate, correct-page rate, mean recall, mean tokens,
// p50/p95 latency and list cost per 1,000 correct pages. Raw outputs are not saved, only scores and lengths.
import { mkdirSync, readFileSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { PROVIDERS } from './providers.mjs';
import { estimateTokens, goldRecall } from './text.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const COMPARE = join(HERE, '..');
const MIN_CONTENT_CHARS = 100;

function loadEnv(path) {
  if (!existsSync(path)) return;
  for (const line of readFileSync(path, 'utf8').split(/\r?\n/)) {
    const m = /^\s*([A-Z0-9_]+)\s*=\s*(.*?)\s*$/.exec(line);
    if (m && m[2] && !process.env[m[1]]) process.env[m[1]] = m[2].replace(/^["']|["']$/g, '');
  }
}

function arg(name) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 ? process.argv[i + 1] : undefined;
}

function percentile(values, p) {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length - 1, Math.ceil((p / 100) * sorted.length) - 1)];
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

loadEnv(join(COMPARE, '.env'));
let urls = JSON.parse(readFileSync(join(HERE, 'urls.json'), 'utf8'));
const only = arg('only')?.split(',');
if (only) urls = urls.filter((u) => only.includes(u.id));
const limit = Number(arg('limit') ?? 0);
if (limit > 0) urls = urls.slice(0, limit);

const requested = (arg('providers') ?? Object.keys(PROVIDERS).join(',')).split(',').map((s) => s.trim());
const unknown = requested.filter((p) => !PROVIDERS[p]);
if (unknown.length) {
  console.error(`unknown providers: ${unknown.join(', ')} (known: ${Object.keys(PROVIDERS).join(', ')})`);
  process.exit(2);
}
const active = requested.filter((p) => PROVIDERS[p].env.every((k) => process.env[k]));
const skipped = requested.filter((p) => !active.includes(p));
if (skipped.length) console.log(`skipped (missing keys): ${skipped.join(', ')}`);
if (!active.length) {
  console.error('no provider has its keys set; fill in bench/compare/.env');
  process.exit(1);
}
console.log(`fetch track: ${urls.length} URLs x ${active.join(', ')}`);

async function runProvider(name) {
  const p = PROVIDERS[name];
  const rows = [];
  for (const u of urls) {
    let out;
    try {
      out = await p.fetch(u.url);
    } catch (err) {
      out = { ok: false, status: 0, ms: null, text: '', error: err.name === 'TimeoutError' ? 'timeout' : err.message };
    }
    const text = out.text ?? '';
    const success = !out.error && text.length >= MIN_CONTENT_CHARS;
    const recall = success ? goldRecall(text, u.gold) : 0;
    rows.push({
      provider: name,
      id: u.id,
      category: u.category,
      status: out.status,
      success,
      recall,
      correct: success && recall === 1,
      chars: text.length,
      tokens: estimateTokens(text),
      ms: out.ms == null ? null : Math.round(out.ms),
      error: out.error ?? null,
      meta: out.meta ?? {},
    });
    console.log(
      `${name.padEnd(16)} ${u.id.padEnd(22)} ${success ? 'ok  ' : 'FAIL'} recall=${recall.toFixed(2)} ` +
        `tokens=${estimateTokens(text)} ms=${out.ms == null ? '-' : Math.round(out.ms)}${out.error ? ` err=${String(out.error).slice(0, 80)}` : ''}`,
    );
    if (p.minGapMs) await sleep(p.minGapMs);
  }
  return rows;
}

const rows = (await Promise.all(active.map(runProvider))).flat();

const summary = active.map((name) => {
  const r = rows.filter((x) => x.provider === name);
  const ok = r.filter((x) => x.success);
  const correct = r.filter((x) => x.correct).length;
  const price = PROVIDERS[name].pricePerPageUsd;
  const latencies = r.map((x) => x.ms).filter((x) => x != null);
  return {
    provider: name,
    pages: r.length,
    successRate: ok.length / r.length,
    correctRate: correct / r.length,
    meanRecall: r.reduce((s, x) => s + x.recall, 0) / r.length,
    meanTokens: ok.length ? Math.round(ok.reduce((s, x) => s + x.tokens, 0) / ok.length) : null,
    p50Ms: percentile(latencies, 50),
    p95Ms: percentile(latencies, 95),
    usdPer1kCorrect: price == null ? null : correct ? (price * r.length * 1000) / correct : null,
  };
});

const pct = (v) => `${(v * 100).toFixed(1)}%`;
const lines = [
  `# Fetch track results (${new Date().toISOString()})`,
  '',
  `${urls.length} URLs. Correct = every gold phrase present. Tokens ~ chars/4 on successful pages. Cost = list price.`,
  '',
  '| Provider | Success | Correct pages | Mean recall | Mean tokens | p50 | p95 | $ / 1K correct |',
  '|---|---:|---:|---:|---:|---:|---:|---:|',
  ...summary.map(
    (s) =>
      `| ${s.provider} | ${pct(s.successRate)} | ${pct(s.correctRate)} | ${pct(s.meanRecall)} | ${s.meanTokens ?? '-'} | ` +
      `${s.p50Ms ?? '-'} ms | ${s.p95Ms ?? '-'} ms | ${s.usdPer1kCorrect == null ? 'self-hosted / n.a.' : `$${s.usdPer1kCorrect.toFixed(2)}`} |`,
  ),
  '',
  '## Per page',
  '',
  `| Page | Category | ${active.join(' | ')} |`,
  `|---|---|${active.map(() => '---:').join('|')}|`,
  ...urls.map((u) => {
    const cells = active.map((name) => {
      const x = rows.find((r) => r.provider === name && r.id === u.id);
      return x.success ? `${x.correct ? '✓' : pct(x.recall)} · ${x.tokens}t` : `fail${x.status ? ` ${x.status}` : ''}`;
    });
    return `| ${u.id} | ${u.category} | ${cells.join(' | ')} |`;
  }),
];

const outDir = join(COMPARE, 'results', `fetch-${new Date().toISOString().replace(/[:.]/g, '').slice(0, 15)}Z`);
mkdirSync(outDir, { recursive: true });
writeFileSync(join(outDir, 'results.json'), JSON.stringify({ urls: urls.length, providers: active, summary, rows }, null, 2));
writeFileSync(join(outDir, 'summary.md'), `${lines.join('\n')}\n`);
console.log(`\n${lines.slice(0, 6 + summary.length).join('\n')}\n\nresults: ${outDir}`);
