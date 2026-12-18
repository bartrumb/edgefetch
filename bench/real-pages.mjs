#!/usr/bin/env node
// Reads the 22 live pages in compare/fetch/urls.json with the edgefetch command and writes REAL-PAGES.md.
//
//   node bench/real-pages.mjs [--bin path/to/edgefetch] [--write]
//
// A page is complete when the output holds every phrase listed for it. The phrases come from the page source, not from
// any tool's output. Nothing is retried, and failed pages stay in the table.

import { execFile } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { estimateTokens, goldRecall } from './compare/fetch/text.mjs';

const run = promisify(execFile);
const here = dirname(fileURLToPath(import.meta.url));
const argv = process.argv.slice(2);
const bin = argv.includes('--bin') ? argv[argv.indexOf('--bin') + 1] : 'edgefetch';
const pages = JSON.parse(readFileSync(join(here, 'compare/fetch/urls.json'), 'utf8'));
const version = (await run(bin, ['--version'])).stdout.split(' (')[0].trim();

/** The page as a plain HTTP client gets it, for the size comparison. Null when the site refuses or sends no text. */
async function plainFetch(url) {
  try {
    const res = await fetch(url, { signal: AbortSignal.timeout(30_000), headers: { 'user-agent': 'edgefetch-bench' } });
    if (!res.ok || !/html|text/.test(res.headers.get('content-type') ?? '')) return null;
    return await res.text();
  } catch {
    return null;
  }
}

const visibleText = (html) =>
  html
    .replace(/<(script|style|noscript|template|svg)\b[\s\S]*?<\/\1>/gi, ' ')
    .replace(/<!--[\s\S]*?-->/g, ' ')
    .replace(/<[^>]+>/g, ' ')
    .replace(/\s+/g, ' ');

const rows = [];
for (const page of pages) {
  const started = performance.now();
  let result;
  try {
    const { stdout } = await run(bin, ['scrape', '--json', page.url], { maxBuffer: 64 << 20, timeout: 120_000 });
    result = JSON.parse(stdout);
  } catch (err) {
    // The command exits with 1 and still prints the result when a page was refused.
    try {
      result = JSON.parse(err.stdout);
    } catch {
      result = { outcome: 'error' };
    }
  }
  const seconds = (performance.now() - started) / 1000;
  const markdown = result.markdown ?? '';
  const html = await plainFetch(page.url);
  const row = {
    page,
    outcome: result.outcome,
    recall: goldRecall(markdown, page.gold),
    tokens: estimateTokens(markdown),
    htmlTokens: html === null ? null : estimateTokens(html),
    textTokens: html === null ? null : estimateTokens(visibleText(html)),
    seconds,
  };
  rows.push(row);
  console.error(`${page.id.padEnd(22)} ${String(row.outcome).padEnd(16)} recall=${row.recall.toFixed(2)} ${row.tokens}t ${seconds.toFixed(1)}s`);
}

const num = (n) => (n === null ? 'n/a' : n.toLocaleString('en-US'));
const status = (r) => {
  if (r.outcome !== 'ok') return `no: ${r.outcome}`;
  return r.recall === 1 ? 'yes' : `no: ${Math.round(r.recall * r.page.gold.length)} of ${r.page.gold.length} phrases`;
};
const median = (xs) => xs.toSorted((a, b) => a - b)[Math.floor(xs.length / 2)];
const complete = rows.filter((r) => r.outcome === 'ok' && r.recall === 1);
const sized = complete.filter((r) => r.htmlTokens);

const report = `# Real pages

${version}, run on ${new Date().toISOString().slice(0, 10)} from one home connection with \`node bench/real-pages.mjs\`.

**${complete.length} of ${rows.length} pages were complete.** Median time ${median(rows.map((r) => r.seconds)).toFixed(1)} seconds, including the \`robots.txt\` check.
On the ${sized.length} complete pages that a plain HTTP client could also download, the Markdown was a median
${Math.round(100 * median(sized.map((r) => r.tokens / r.htmlTokens)))}% of the size of the HTML and ${Math.round(100 * median(sized.map((r) => r.tokens / r.textTokens)))}% of the size of its visible text.

| Page | Complete | HTML | Visible text | Markdown | Seconds |
|---|---|---:|---:|---:|---:|
${rows.map((r) => `| [${r.page.id}](${r.page.url}) | ${status(r)} | ${num(r.htmlTokens)} | ${num(r.textTokens)} | ${num(r.tokens)} | ${r.seconds.toFixed(1)} |`).join('\n')}

Sizes are tokens, estimated at four characters each. "Complete" means that every phrase chosen for the page is in the
output. It does not mean that the output is free of leftovers, and two or three phrases cannot prove that nothing is
missing. Markdown can be larger than the visible text because it keeps link addresses, and larger or smaller than the page
when an adapter reads the site's API instead. "n/a" means the site refused a plain client or sent a PDF.
`;

if (argv.includes('--write')) writeFileSync(join(here, 'REAL-PAGES.md'), report);
else console.log(report);
