#!/usr/bin/env node
// Reads the 22 live pages in compare/fetch/urls.json with the edgefetch command and writes REAL-PAGES.md.
//
//   node bench/real-pages.mjs [--bin path/to/edgefetch] [--write]
//
// For the Mozilla Readability baseline column, install `@mozilla/readability` and `linkedom` in
// `READABILITY_DIR` (defaults to `/tmp/readability-bench`):
//   mkdir -p /tmp/readability-bench && npm --prefix /tmp/readability-bench init -y && npm --prefix /tmp/readability-bench install @mozilla/readability linkedom
//
// A page passes key-phrase recall when the output holds every phrase listed for it. The phrases come from the page
// source, not from any tool's output. Nothing is retried, and pages the site refused stay in the table.
//
// A page whose request never got an answer from the site (outcome "error" with no HTTP status: connect, TLS, timeout,
// or a command that was killed or printed no JSON) is not a result. When any page ends that way, the pages and reasons
// are printed to stderr and the exit code is 3; with --write, REAL-PAGES.md is left as it was. Run the whole benchmark
// again once the cause is fixed: rows are never retried one by one. Outcome "error" with an HTTP status (500, 401, ...)
// or with a robots.txt refusal is the site's answer: it stays in the table as "no: error (HTTP 500)" or
// "no: error (robots.txt)".
//
// Exit codes: 0 done; 1 the command, urls file or Readability check failed; 2 --write without the Readability
// packages; 3 a transport error.
//
// For bench/real-pages.test.mjs, which must not touch the network or the published file:
//   --bin stub.mjs         a path ending in .mjs or .js is run with this Node, so a stub needs no shell wrapper;
//   REAL_PAGES_URLS=file   read the page list from this file instead of compare/fetch/urls.json;
//   REAL_PAGES_OUT=file    --write writes this file instead of REAL-PAGES.md.

import { execFile } from 'node:child_process';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { estimateTokens, goldRecall, keyPhrasesCell, readScrapeRun, transportErrorRows } from './compare/fetch/text.mjs';

const run = promisify(execFile);
const here = dirname(fileURLToPath(import.meta.url));
let Readability = null;
let parseHTML = null;
try {
  const pkgPath = join(process.env.READABILITY_DIR || '/tmp/readability-bench', 'package.json');
  if (existsSync(pkgPath)) {
    const req = createRequire(pkgPath);
    ({ Readability } = req('@mozilla/readability'));
    ({ parseHTML } = req('linkedom'));
  }
} catch {
  Readability = null;
  parseHTML = null;
}
const argv = process.argv.slice(2);
if (argv.includes('--write') && (!Readability || !parseHTML)) {
  console.error('Install @mozilla/readability and linkedom in READABILITY_DIR (/tmp/readability-bench) before --write.');
  process.exit(2);
}
const bin = argv.includes('--bin') ? argv[argv.indexOf('--bin') + 1] : 'edgefetch';
// Windows cannot start a script file as a program, so a script given as --bin runs under this Node.
const binIsScript = /\.m?js$/i.test(bin);
const edgefetch = (args, options) =>
  binIsScript ? run(process.execPath, [bin, ...args], options) : run(bin, args, options);
const pages = JSON.parse(readFileSync(process.env.REAL_PAGES_URLS || join(here, 'compare/fetch/urls.json'), 'utf8'));
const outPath = process.env.REAL_PAGES_OUT || join(here, 'REAL-PAGES.md');
const version = (await edgefetch(['--version'])).stdout.split(' (')[0].trim();

/** The page as a plain HTTP client gets it, for the size comparison. Null when the site refuses or sends no text. */
const lastPlainFetchByHost = new Map();
async function plainFetch(url) {
  try {
    const host = new URL(url).hostname.toLowerCase();
    const prev = lastPlainFetchByHost.get(host) ?? 0;
    const waitMs = prev + 1000 - Date.now();
    if (waitMs > 0) await new Promise((r) => setTimeout(r, waitMs));
    lastPlainFetchByHost.set(host, Date.now());
    const res = await fetch(url, {
      signal: AbortSignal.timeout(30_000),
      headers: {
        'user-agent': 'EdgeFetch (bot@edgefetch.dev)',
        accept: 'text/html,text/plain,*/*;q=0.8',
      },
    });
    if (!res.ok || !/html|text|xml|json/i.test(res.headers.get('content-type') ?? '')) return null;
    return { body: await res.text(), contentType: res.headers.get('content-type') ?? '' };
  } catch {
    return null;
  }
}

function stripNonContentBlocks(html) {
  return html
    .replace(/<(script|style|noscript|template|svg)\b[\s\S]*?<\/\1>/gi, ' ')
    .replace(/<!--[\s\S]*?-->/g, ' ');
}

function runReadability(url, html, contentType) {
  if (!Readability || !parseHTML || !html || !/html/i.test(contentType)) return null;
  try {
    // Strip Declarative Shadow DOM <template><style> and script/svg blocks before linkedom
    // parsing so hidden CSS inside shadow templates cannot inflate Readability textContent.
    const { document } = parseHTML(stripNonContentBlocks(html));
    if (!document?.documentElement) return null;
    for (const el of document.querySelectorAll('script, style, noscript, template, svg')) {
      el.remove();
    }
    try {
      Object.defineProperty(document, 'baseURI', { value: url, configurable: true });
    } catch {
      // Ignore if read-only in this DOM implementation.
    }
    const article = new Readability(document).parse();
    return [article?.title, article?.byline, article?.textContent]
      .map((s) => (s ?? '').replace(/\s+/g, ' ').trim())
      .filter(Boolean)
      .join(' ');
  } catch {
    return null;
  }
}

const visibleText = (html) =>
  stripNonContentBlocks(html)
    .replace(/<[^>]+>/g, ' ')
    .replace(/\s+/g, ' ');

const rows = [];
for (const page of pages) {
  const started = performance.now();
  let result;
  try {
    const { stdout } = await edgefetch(['scrape', '--json', page.url], { maxBuffer: 64 << 20, timeout: 120_000 });
    result = readScrapeRun(stdout, null);
  } catch (err) {
    // The command exits with 1 and still prints the result when a page was refused.
    result = readScrapeRun(err.stdout, err);
  }
  const seconds = (performance.now() - started) / 1000;
  const markdown = result.markdown ?? '';
  const contentSource = String(result.contentSource ?? '');
  const isTwin = page.table ? page.table === 'twin' : contentSource.startsWith('twin:');
  const extractorId = String(result.extractorId ?? '');
  const plain = await plainFetch(page.url);
  const html = plain?.body ?? null;
  const readabilityText = plain ? runReadability(page.url, plain.body, plain.contentType) : null;
  const readabilityRecall = readabilityText === null ? null : goldRecall(readabilityText, page.gold);
  const readabilityMatched = readabilityRecall === null ? null : Math.round(readabilityRecall * page.gold.length);
  const recall = goldRecall(markdown, page.gold);
  const row = {
    page,
    outcome: result.outcome,
    status: Number.isInteger(result.status) ? result.status : 0,
    problem: String(result.problem ?? ''),
    contentSource,
    extractorId,
    isTwin,
    recall,
    matched: Math.round(recall * page.gold.length),
    tokens: estimateTokens(markdown),
    htmlTokens: html === null ? null : estimateTokens(html),
    textTokens: html === null ? null : estimateTokens(visibleText(html)),
    readabilityMatched,
    readabilityRecall,
    readabilityTokens: readabilityText === null ? null : estimateTokens(readabilityText),
    seconds,
  };
  rows.push(row);
  if (row.readabilityTokens !== null && row.textTokens !== null && row.readabilityTokens > Math.ceil(row.textTokens * 1.05) + 32) {
    throw new Error(
      `Readability token inflation on ${page.id}: readabilityTokens=${row.readabilityTokens} exceeds visible textTokens=${row.textTokens}`,
    );
  }
  console.error(
    `${page.id.padEnd(22)} ${String(row.outcome).padEnd(10)} ${isTwin ? 'twin' : 'page'} recall=${recall.toFixed(2)} ${row.tokens}t ${seconds.toFixed(1)}s`,
  );
}

const num = (n) => (n === null ? 'n/a' : n.toLocaleString('en-US'));
const median = (xs) => {
  if (xs.length === 0) return 0;
  const s = xs.toSorted((a, b) => a - b);
  const mid = Math.floor(s.length / 2);
  return s.length % 2 === 1 ? s[mid] : (s[mid - 1] + s[mid]) / 2;
};
const passed = rows.filter((r) => r.outcome === 'ok' && r.recall === 1);
const tableA = rows.filter((r) => !r.isTwin);
const tableB = rows.filter((r) => r.isTwin);
const sizedA = tableA.filter((r) => r.outcome === 'ok' && r.recall === 1 && r.htmlTokens > 0);
const sizedB = tableB.filter((r) => r.outcome === 'ok' && r.recall === 1 && r.htmlTokens > 0);

const ratioSummary = (subset, label) => {
  if (subset.length === 0) return '';
  const pctHtml = Math.round(100 * median(subset.map((r) => r.tokens / r.htmlTokens)));
  const withText = subset.filter((r) => r.textTokens > 0);
  const textPart =
    withText.length > 0
      ? ` and **${Math.round(100 * median(withText.map((r) => r.tokens / r.textTokens)))}%** of visible text`
      : '';
  return `Across the ${subset.length} ${label} pages a plain HTTP client could also download, Markdown was a median **${pctHtml}%** of raw HTML${textPart}.`;
};

const readA = tableA.filter((r) => r.readabilityRecall !== null);
const readAPass = readA.filter((r) => r.readabilityRecall === 1);
const readB = tableB.filter((r) => r.readabilityRecall !== null);
const readBPass = readB.filter((r) => r.readabilityRecall === 1);

const readabilitySummary = (subset, passedSubset, label) => {
  if (subset.length === 0) return '';
  const efPass = subset.filter((r) => r.outcome === 'ok' && r.recall === 1).length;
  const paired = subset.filter((r) => r.outcome === 'ok' && r.tokens > 0 && r.readabilityTokens !== null && r.readabilityTokens > 0);
  const medianNote = paired.length > 0
    ? ` (paired median across ${paired.length} pages both fetched: Readability ${num(Math.round(median(paired.map((r) => r.readabilityTokens))))} tokens vs EdgeFetch ${num(Math.round(median(paired.map((r) => r.tokens))))} tokens)`
    : '';
  return ` On the ${subset.length} ${label} HTML pages a plain HTTP GET downloaded, Mozilla Readability matched all key phrases on **${passedSubset.length}/${subset.length}** vs EdgeFetch **${efPass}/${subset.length}**${medianNote}.`;
};

const readabilityCell = (r) => {
  if (r.readabilityRecall === null) return 'n/a';
  return `${r.readabilityMatched}/${r.page.gold.length} (${num(r.readabilityTokens)})`;
};

const renderTable = (subset, includeAdapter) => {
  const head = includeAdapter
    ? '| Page | Source / Adapter | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |\n|---|---|---|---:|---:|---:|---:|---:|'
    : '| Page | Extractor | Key Phrases Matched | HTML | Visible text | Readability (phrases / tokens) | Markdown | Seconds |\n|---|---|---|---:|---:|---:|---:|---:|';
  const body = subset
    .map((r) => {
      const via = includeAdapter
        ? r.contentSource
          ? `\`${r.contentSource}\``
          : r.extractorId
            ? `\`twin:${r.extractorId}\` (${r.outcome})`
            : `twin (${r.outcome})`
        : r.extractorId
          ? `\`${r.extractorId}\``
          : 'generic';
      return `| [${r.page.id}](${r.page.url}) | ${via} | ${keyPhrasesCell(r)} | ${num(r.htmlTokens)} | ${num(r.textTokens)} | ${readabilityCell(r)} | ${num(r.tokens)} | ${r.seconds.toFixed(1)} |`;
    })
    .join('\n');
  return `${head}\n${body}`;
};

const report = `# Real pages

${version}, run on ${new Date().toISOString().slice(0, 10)} from one home connection with \`node bench/real-pages.mjs\`.

**${passed.length} of ${rows.length} pages matched all chosen key phrases.** Median time ${median(rows.map((r) => r.seconds)).toFixed(1)} seconds, including the \`robots.txt\` check.

Results are split so full-page HTML/PDF extraction is not mixed with structured official API-twin responses (which can be much smaller than the HTML page they replace, or larger when expanding comments/data).

## Table A: Full-Page HTML & PDF Extraction (${tableA.length} pages)

Origin HTML pages (including HTML layout adapters) and PDF documents fetched directly. ${ratioSummary(sizedA, 'Table A')}${readabilitySummary(readA, readAPass, 'Table A')}

${renderTable(tableA, false)}

## Table B: Official API-Twin Resolution (${tableB.length} pages)

Pages resolved to an official JSON, XML, RSS, or raw Markdown API endpoint (\`contentSource: "twin:<id>"\`). ${ratioSummary(sizedB, 'Table B')}${readabilitySummary(readB, readBPass, 'Table B')}

${renderTable(tableB, true)}

---

**Methodology & limitations:**
- Single home connection, internal 22-page set, no retries; a run in which any page gets no answer from the site (a transport error, not an HTTP error status or a \`robots.txt\` refusal) is not published. Individual timings vary with cold DNS/TLS/edge latency (for example, \`go.dev/doc/effective_go\` took ~5.5 s on a cold run and ~0.4 s on an immediate repeat).
- Sizes are approximate tokens (4 characters per token). \`n/a\` in **HTML / Visible text** means the site refused a plain HTTP GET (non-2xx) or returned a PDF/non-HTML document; \`n/a\` in **Readability** means no plain HTML body was available for \`@mozilla/readability\`.
- **Readability** column runs \`@mozilla/readability\` (via \`linkedom\`) on the same plain HTTP GET HTML response with whitespace collapsed identically to **Visible text**. \`plainFetch\` sends the same honest \`EdgeFetch (bot@edgefetch.dev)\` User-Agent with \`>= 1 s\` per-host spacing (never spoofing a browser UA), so WAF-gated HTML pages return \`n/a\` while official API twins succeed. Token medians are computed strictly across paired rows where both tools succeeded (never averaging \`0\`-token failures into medians), and Table A vs Table B membership is fixed statically per target in \`bench/compare/fetch/urls.json\` so failed twins stay in Table B. To populate Readability locally, install both packages in \`READABILITY_DIR\` (defaults to \`/tmp/readability-bench\`): \`mkdir -p /tmp/readability-bench && npm --prefix /tmp/readability-bench init -y && npm --prefix /tmp/readability-bench install @mozilla/readability linkedom\`.
- **Key Phrases Matched** only checks whether 1–3 phrases chosen from the page source appear in the output. It does not prove that nothing was missed or that no extra boilerplate remained.
- Markdown can exceed visible text because it preserves link URLs, code formatting, or API fields.
`;

const unanswered = transportErrorRows(rows);
const write = argv.includes('--write');
if (unanswered.length > 0) {
  console.error(
    `real-pages: ${unanswered.length} of ${rows.length} pages got no answer from the site (a transport error), which is not a result${write ? `; ${outPath} was not written` : ''}:`,
  );
  for (const u of unanswered) console.error(`  ${u.id}  ${u.url}  ${u.reason}`);
  console.error('Find the cause, then run the whole benchmark again. Rows are not retried one by one.');
  process.exitCode = 3;
}
if (!write) console.log(report);
else if (unanswered.length === 0) writeFileSync(outPath, report);
