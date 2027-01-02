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
 * The outcome `edgefetch scrape` reports for every failure that has no outcome of its own. That covers two different
 * things: the request never got an answer (connect, TLS, timeout: `status` is 0), and the site did answer, with an HTTP
 * status outside 2xx that has no named outcome (`HTTP 500`, `HTTP 401`, ...) or with a robots.txt rule.
 */
export const ERROR_OUTCOME = 'error';

/**
 * How `problem` starts when the site's robots.txt told EdgeFetch not to read the page (internal/crawl/robots.go). The
 * request for the page is then never sent, so `status` is 0, but the refusal is the site's answer. A robots.txt that
 * could not be read starts with `robots_unreachable:` instead and is not in this list.
 */
export const ROBOTS_REFUSAL_PREFIXES = ['robots.txt disallowed ', 'disallowed by /robots.txt'];

const httpStatus = (row) => (Number.isInteger(row.status) && row.status > 0 ? row.status : 0);

/** True when the site's robots.txt refused the page. */
export function isRobotsRefusal(row) {
  const problem = String(row.problem ?? '');
  return ROBOTS_REFUSAL_PREFIXES.some((prefix) => problem.startsWith(prefix));
}

/**
 * True when the row records no answer from the site: outcome `error`, no HTTP status, and no robots.txt refusal. That
 * is a failed measurement, not a result. Every other row is what the site answered, and stays in the table. The
 * crawler uses the same test for a dead request (`res.Status == 0 && res.Outcome == classify.OutcomeError`).
 */
export function isTransportError(row) {
  return row.outcome === ERROR_OUTCOME && httpStatus(row) === 0 && !isRobotsRefusal(row);
}

/**
 * Turns one `edgefetch scrape --json` run into its result object. `runError` is what `execFile` rejected with, or
 * null. The command prints its result and exits 1 when a page was refused, so a non-zero exit alone means nothing.
 * A run that printed no JSON, printed JSON without an outcome, or was killed tells us nothing about the site either,
 * so it is reported as outcome `error` with no status (a transport error) and the reason in `problem`.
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
  return { outcome: ERROR_OUTCOME, problem: `the edgefetch command ${printed} and ${ended}` };
}

/** Rows that ended in a transport error, as `{ id, url, reason }` for the refusal message. */
export function transportErrorRows(rows) {
  return rows
    .filter(isTransportError)
    .map((r) => ({ id: r.page.id, url: r.page.url, reason: r.problem || 'the command gave no reason' }));
}

/**
 * The "Key Phrases Matched" cell of a row. A transport error reads exactly `no: error`; scripts/release-preflight.sh
 * greps the committed REAL-PAGES.md for that cell, so change both together. An `error` the site answered names the
 * answer in brackets, so that grep does not match it.
 */
export function keyPhrasesCell(row) {
  if (row.outcome === 'ok') return `${row.matched} / ${row.page.gold.length}`;
  if (row.outcome !== ERROR_OUTCOME || isTransportError(row)) return `no: ${row.outcome}`;
  return isRobotsRefusal(row) ? 'no: error (robots.txt)' : `no: error (HTTP ${httpStatus(row)})`;
}
