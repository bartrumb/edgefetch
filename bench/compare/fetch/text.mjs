// Shared helpers for the fetch track: gold-phrase matching, a provider-neutral token estimate, and how
// bench/real-pages.mjs reads one `edgefetch scrape --json` run into a table row.

const NAMED_ENTITIES = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };

function safeFromCodePoint(match, cp) {
  return Number.isInteger(cp) && cp >= 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : match;
}

/** Lower-cases, decodes common HTML entities, drops Markdown emphasis and collapses whitespace. */
export function normalize(text) {
  return String(text ?? '')
    .replace(/&#x([0-9a-f]+);/gi, (m, h) => safeFromCodePoint(m, parseInt(h, 16)))
    .replace(/&#(\d+);/g, (m, d) => safeFromCodePoint(m, Number(d)))
    .replace(/&([a-z]+);/gi, (m, n) => NAMED_ENTITIES[n.toLowerCase()] ?? m)
    .replace(/[*_`]+/g, '')
    .replace(/[‘’]/g, "'")
    .replace(/[“”]/g, '"')
    .replace(/\s+/g, ' ')
    .toLowerCase();
}

/** Fraction of gold phrases present in `text` (each phrase normalized the same way). */
export function goldRecall(text, gold) {
  if (!gold.length) return 1;
  const hay = normalize(text);
  return gold.filter((g) => hay.includes(normalize(g))).length / gold.length;
}

/**
 * Token estimate: ~4 characters per token. Every provider is measured the same way, so ratios between providers
 * hold even though the absolute number differs from any one model's tokenizer.
 */
export function estimateTokens(text) {
  return Math.ceil(String(text ?? '').length / 4);
}

/**
 * The outcome EdgeFetch reports when the request never got an answer from the site (DNS, connect, TLS, timeout). It is
 * a failed measurement, not a result: every other outcome (`rate_limited`, `challenge`, `not_found`, ...) is what the
 * site answered.
 */
export const TRANSPORT_ERROR_OUTCOME = 'error';

/**
 * Turns one `edgefetch scrape --json` run into its result object. `runError` is what `execFile` rejected with, or
 * null. The command prints its result and exits 1 when a page was refused, so a non-zero exit alone means nothing.
 * A run that printed no JSON, printed JSON without an outcome, or was killed tells us nothing about the site either,
 * so it is reported as a transport error with the reason in `problem`.
 */
export function readScrapeRun(stdout, runError) {
  let parsed = null;
  try {
    parsed = JSON.parse(String(stdout ?? ''));
  } catch {
    parsed = null;
  }
  const isObject = parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed);
  if (isObject && typeof parsed.outcome === 'string' && parsed.outcome !== '') return parsed;
  const printed = isObject ? 'printed a result with no outcome' : 'printed no JSON result';
  let ended = 'exited with 0';
  if (runError) {
    ended =
      runError.killed || runError.signal
        ? `was killed (${runError.signal || 'no signal name'})`
        : `exited with ${runError.code ?? 'an unknown status'}`;
  }
  return { outcome: TRANSPORT_ERROR_OUTCOME, problem: `the edgefetch command ${printed} and ${ended}` };
}

/** Rows that ended in a transport error, as `{ id, url, reason }` for the refusal message. */
export function transportErrorRows(rows) {
  return rows
    .filter((r) => r.outcome === TRANSPORT_ERROR_OUTCOME)
    .map((r) => ({ id: r.page.id, url: r.page.url, reason: r.problem || 'the command gave no reason' }));
}

/**
 * The "Key Phrases Matched" cell of a row. scripts/release-preflight.sh greps the committed REAL-PAGES.md for the
 * text this returns on a transport error (`no: error`), so change both together.
 */
export function keyPhrasesCell(row) {
  if (row.outcome !== 'ok') return `no: ${row.outcome}`;
  return `${row.matched} / ${row.page.gold.length}`;
}
