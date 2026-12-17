#!/usr/bin/env node
/**
 * Cloudflare Worker upload size budget (CI: runs on the `npm run deploy:dry` output).
 *
 * Wrangler prints `Total Upload: <raw> KiB / gzip: <gz> KiB` for every dry run. Cloudflare refuses a paid-plan Worker
 * whose gzip upload exceeds 10 MiB, and the hub's upload is mostly the Go WASM engine, so this keeps headroom visible:
 *   - largest gzip `<= 9.5 MiB`: OK (exit 0)
 *   - `> 9.5 MiB` and `<= 9.9 MiB`: emits `::warning::` (exit 0)
 *   - `> 9.9 MiB`: emits `::error::` and fails CI (exit 1)
 * No `Total Upload` line at all also fails (exit 2): a silent dry run must not pass the budget.
 *
 * Usage: `node scripts/check-bundle-size.mjs <dry-run-log>` or pipe the log on stdin.
 * Supports `--simulate-gzip-kib=<number>` for deterministic threshold checks.
 */
import { readFileSync } from 'node:fs';

export const BUNDLE_GZIP_WARN_KIB = 9.5 * 1024; // 9728 KiB
export const BUNDLE_GZIP_HARD_LIMIT_KIB = 9.9 * 1024; // 10137.6 KiB

const TOTAL_UPLOAD_RE = /Total Upload:\s*([\d.,]+)\s*KiB\s*\/\s*gzip:\s*([\d.,]+)\s*KiB/g;

/** Returns every `{ rawKiB, gzipKiB }` pair wrangler printed in `text`. */
export function parseTotalUploads(text) {
  const out = [];
  for (const m of String(text).matchAll(TOTAL_UPLOAD_RE)) {
    const rawKiB = Number(m[1].replace(/,/g, ''));
    const gzipKiB = Number(m[2].replace(/,/g, ''));
    if (Number.isFinite(rawKiB) && Number.isFinite(gzipKiB)) out.push({ rawKiB, gzipKiB });
  }
  return out;
}

/** Classifies a gzip upload size in KiB against the budget. */
export function evaluateBundleBudget(gzipKiB) {
  if (gzipKiB > BUNDLE_GZIP_HARD_LIMIT_KIB) return 'fail';
  if (gzipKiB > BUNDLE_GZIP_WARN_KIB) return 'warn';
  return 'ok';
}

const mib = (kib) => (kib / 1024).toFixed(2);

function main() {
  const args = process.argv.slice(2);
  const simArg = args.find((a) => a.startsWith('--simulate-gzip-kib='));
  let uploads;
  if (simArg) {
    const gz = Number(simArg.slice('--simulate-gzip-kib='.length));
    if (!Number.isFinite(gz) || gz <= 0) {
      console.error(`Invalid ${simArg}`);
      return 2;
    }
    uploads = [{ rawKiB: 0, gzipKiB: gz }];
  } else {
    const file = args.find((a) => !a.startsWith('--'));
    const text = file ? readFileSync(file, 'utf8') : readFileSync(0, 'utf8');
    uploads = parseTotalUploads(text);
  }
  if (uploads.length === 0) {
    console.log('::error title=Worker Bundle Budget::No "Total Upload: ... / gzip: ..." line in the wrangler dry-run output.');
    console.log('[Worker Bundle Budget] FAIL: no wrangler Total Upload line found');
    return 2;
  }
  const worst = uploads.reduce((a, b) => (b.gzipKiB > a.gzipKiB ? b : a));
  const detail =
    `gzip upload ${worst.gzipKiB.toFixed(2)} KiB (${mib(worst.gzipKiB)} MiB)` +
    (worst.rawKiB > 0 ? `, raw ${worst.rawKiB.toFixed(2)} KiB (${mib(worst.rawKiB)} MiB)` : '') +
    `, headroom to the 10 MiB limit ${mib(10 * 1024 - worst.gzipKiB)} MiB`;
  const limits = `warn > ${mib(BUNDLE_GZIP_WARN_KIB)} MiB, fail > ${mib(BUNDLE_GZIP_HARD_LIMIT_KIB)} MiB`;
  const verdict = evaluateBundleBudget(worst.gzipKiB);
  if (verdict === 'fail') {
    console.log(`::error title=Worker Bundle Budget Exceeded::Worker ${detail} exceeds the ${mib(BUNDLE_GZIP_HARD_LIMIT_KIB)} MiB budget.`);
    console.log(`[Worker Bundle Budget] FAIL: ${detail} (${limits})`);
    return 1;
  }
  if (verdict === 'warn') {
    console.log(`::warning title=Worker Bundle Headroom Low::Worker ${detail} exceeds the ${mib(BUNDLE_GZIP_WARN_KIB)} MiB warning threshold.`);
    console.log(`[Worker Bundle Budget] WARN: ${detail} (${limits})`);
    return 0;
  }
  console.log(`[Worker Bundle Budget] OK: ${detail} (${limits})`);
  return 0;
}

const isMain = Boolean(process.argv[1]) && process.argv[1].replace(/\\/g, '/').endsWith('/check-bundle-size.mjs');
if (isMain) process.exit(main());
