/** Small text helpers: entity decoding, word counts, PII redaction and bounded sanitizing of scraped strings. */

import { replaceHtmlTagsQuoteAwareLinear } from '../safe-input';
import {
  cutMarkdownToSanitizerBudget,
  neutralizeAllUnsafeMarkdownLinksLinear,
  stripInvisibleSmugglingChars,
  trimTrailingAsciiWhitespaceLinear,
} from '../scrape-advanced';
import { callCoreWasm, callCoreWasmRawString, MAX_WASM_INPUT_BYTES } from '../wasm-bridge';

export const SCRAPE_UTF8_ENCODER = new TextEncoder();
export function exactUtf8ByteLen(s: string): number {
  if (s.length * 3 <= MAX_WASM_INPUT_BYTES) return s.length;
  if (s.length > MAX_WASM_INPUT_BYTES) return s.length;
  return SCRAPE_UTF8_ENCODER.encode(s).byteLength;
}

export function decodeHtmlEntities(input: string): string {
  if (!input || !input.includes('&')) return input;
  const { text: bounded } = cutMarkdownToSanitizerBudget(input);
  return callCoreWasmRawString('decode_html_entities', null, bounded);
}

export function cleanInlineHtml(fragment: string): string {
  const stripped = replaceHtmlTagsQuoteAwareLinear(fragment, (t) => (!t.isClosing && t.tagNameLower === 'wbr' ? '' : ' '));
  return stripInvisibleSmugglingChars(decodeHtmlEntities(stripped))
    .replace(/\s+/g, ' ')
    .replace(/(?<!\[) +([,.;:!?)]}])/g, '$1')
    .replace(/ +([’'](?:s|t|re|ve|ll|d|m)\b)/gi, '$1')
    .replace(/\( +(?=[^\s)])/g, '(')
    .replace(/\[\s+(\d{1,4})\s*\]/g, '[$1]')
    .trim();
}

export function countTextWords(text: string): number {
  const trimmed = text.trim();
  if (!trimmed) return 0;
  return (trimmed.match(/[\p{L}\p{N}_'-]+/gu) ?? []).length;
}

export function makeSafeCodeFence(code: string, lang = '', preferTilde = false): string {
  return callCoreWasm<{ out: string }>('make_safe_fence', {
    code: String(code ?? ''),
    lang: String(lang ?? ''),
    preferTilde: Boolean(preferTilde),
  }).out;
}

export function decodeMarkdownEntities(md: string): string {
  if (!md || !md.includes('&')) return md;
  const { text: bounded } = cutMarkdownToSanitizerBudget(md);
  return callCoreWasmRawString('decode_markdown_entities', null, bounded);
}

export function safeDecodeURIComponent(raw: string): string {
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export function sanitizeScrapedMetadataField(raw: string | undefined, maxLen = 2_000): string | undefined {
  if (!raw || typeof raw !== 'string') return undefined;
  const out = callCoreWasm<{ out: string }>('sanitize_scraped_meta', { raw, maxLen }).out;
  return out || undefined;
}

export function sanitizeScrapedTimestampField(raw: string | undefined, maxLen = 128): string | undefined {
  if (!raw || typeof raw !== 'string') return undefined;
  const out = callCoreWasm<{ out: string }>('sanitize_scraped_ts', { raw, maxLen }).out;
  return out || undefined;
}

export function redactPiiText(text: string): string {
  return redactPiiTextReportingCut(text).text;
}

/** `redactPiiText` that also reports whether the input had to be cut to the WASM sanitizer budget first. */
export function redactPiiTextReportingCut(text: string): { text: string; cut: boolean } {
  if (!text) return { text, cut: false };
  const { text: bounded, cut } = cutMarkdownToSanitizerBudget(text);
  return { text: callCoreWasmRawString('redact_pii', null, bounded), cut };
}

/** Bounds `s` to the sanitizer budget every downstream WASM text helper enforces, reporting whether it was cut. */
export function boundToSanitizerBudget(s: string): { text: string; cut: boolean } {
  if (!s) return { text: s, cut: false };
  const res = cutMarkdownToSanitizerBudget(s);
  return res.cut ? { text: trimTrailingAsciiWhitespaceLinear(res.text), cut: true } : { text: s, cut: false };
}

export function sanitizeScrapedTextOut(rawText: string): string {
  if (!rawText) return rawText;
  return neutralizeAllUnsafeMarkdownLinksLinear(stripInvisibleSmugglingChars(decodeHtmlEntities(rawText))).replace(
    /<(?=[a-zA-Z!/\?]|[ \t]*(?:javascript|vbscript|data|file|blob):)/gi,
    '&lt;',
  );
}

export function decodeBase64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

export function encodeBytesToBase64(bytes: Uint8Array): string {
  let bin = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}
