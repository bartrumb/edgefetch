#!/usr/bin/env node
// Checks every gold phrase in urls.json against each page's raw source (plain HTTP GET, no provider involved), so
// the gold set is grounded in the page itself rather than in any tool's output. Entries with `goldVerifiedBy`
// (bot-walled, client-rendered or PDF pages) are skipped because their raw source cannot show the phrases.
//
// Usage: node bench/compare/fetch/verify-gold.mjs
import { readFileSync } from 'node:fs';
import { normalize } from './text.mjs';

const urls = JSON.parse(readFileSync(new URL('./urls.json', import.meta.url), 'utf8'));
const UA = 'EdgeFetch-bench-gold-check/1.0 (+https://github.com/bartrumb/edgefetch)';
let problems = 0;

for (const entry of urls) {
  if (entry.goldVerifiedBy) {
    // Bot-walled pages, client-rendered pages and PDFs: their raw source cannot show the phrases, so they were
    // checked in a real browser (or against the document) when added. Re-check them by hand when editing.
    console.log(`skip  ${entry.id} (verified by ${entry.goldVerifiedBy})`);
    continue;
  }
  let status = 0;
  let body = '';
  try {
    const res = await fetch(entry.url, { headers: { 'user-agent': UA, accept: 'text/html,*/*' }, redirect: 'follow' });
    status = res.status;
    body = await res.text();
  } catch (err) {
    console.log(`ERROR ${entry.id}: ${err.message}`);
    problems++;
    continue;
  }
  const hay = normalize(body);
  const missing = entry.gold.filter((g) => !hay.includes(normalize(g)));
  if (status >= 400 || missing.length) problems++;
  console.log(
    `${status >= 400 || missing.length ? 'FAIL ' : 'ok   '} ${entry.id} status=${status} bytes=${body.length}` +
      (missing.length ? ` missing=${JSON.stringify(missing)}` : ''),
  );
  await new Promise((r) => setTimeout(r, 750));
}
console.log(problems ? `${problems} entr${problems === 1 ? 'y needs' : 'ies need'} attention` : 'all gold phrases found');
process.exitCode = problems ? 1 : 0;
