// Shared text helpers for the fetch track: gold-phrase matching and a provider-neutral token estimate.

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
