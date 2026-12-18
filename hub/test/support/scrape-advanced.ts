// Test support: not part of the Worker.
import { isAsciiWhitespaceCode, type ReopenedMarkdownFence, type MarkdownFenceRecognizerState } from '../../src/scrape-advanced.ts';
import { callCoreWasm, callCoreWasmRawString } from '../../src/wasm-bridge';

export function isAsciiSpaceOrTabOnly(s: string, start = 0, end = s.length): boolean {
  for (let i = start; i < end; i++) {
    const c = s.charCodeAt(i);
    if (c !== 32 && c !== 9) return false;
  }
  return true;
}

export function trimAsciiWhitespaceLinear(s: string): string {
  let start = 0;
  let end = s.length;
  while (start < end && isAsciiWhitespaceCode(s.charCodeAt(start))) start++;
  while (end > start && isAsciiWhitespaceCode(s.charCodeAt(end - 1))) end--;
  return start === 0 && end === s.length ? s : s.slice(start, end);
}

export function isDisallowedMarkdownLinkDestination(rawHref: string): boolean {
  if (!rawHref) return false;
  if (rawHref.length > 8_192) return true;
  return callCoreWasm<{ disallowed: boolean }>('is_disallowed_link', { href: String(rawHref) }).disallowed;
}

export interface RecognizeMarkdownFencesOptions {
  harden?: boolean;
  preserveCrLf?: boolean;
  initialReopenedFence?: ReopenedMarkdownFence | null;
  initialState?: MarkdownFenceRecognizerState;
  skipLeadingSeparatorEmptyLine?: boolean;
}

export function recognizeAndHardenMarkdownFences(
  rawMd: string,
  options?: RecognizeMarkdownFencesOptions,
): { hardened: string; segments: string[] } {
  if (!rawMd) return { hardened: '', segments: [''] };
  const rawOut = callCoreWasmRawString(
    'recognize_fences',
    {
      harden: Boolean(options?.harden),
      preserveCrLf: Boolean(options?.preserveCrLf),
      ...(options?.initialReopenedFence ? { initialReopenedFence: options.initialReopenedFence } : {}),
      ...(options?.initialState ? { initialState: options.initialState } : {}),
      skipLeadingSeparatorEmptyLine: Boolean(options?.skipLeadingSeparatorEmptyLine),
    },
    rawMd,
  );
  const nulIdx = rawOut.indexOf('\0');
  if (nulIdx < 0) return { hardened: rawOut, segments: [rawOut] };
  const header = rawOut.slice(0, nulIdx);
  if (header === 'J') {
    const parsed = JSON.parse(rawOut.slice(nulIdx + 1)) as { hardened?: string; segments?: string[] };
    return { hardened: parsed.hardened ?? '', segments: parsed.segments ?? [''] };
  }
  const hardened = rawOut.slice(nulIdx + 1);
  if (!header) return { hardened, segments: [hardened] };
  const parts = header.split(',');
  const segments = new Array<string>(parts.length);
  let cur = 0;
  for (let i = 0; i < parts.length; i++) {
    const len = Number(parts[i]);
    segments[i] = hardened.slice(cur, cur + len);
    cur += len;
  }
  return { hardened, segments };
}

export function stripMarkdownTableDividerLinesLinear(s: string): string {
  if (!s || !s.includes('-')) return s;
  return callCoreWasmRawString('strip_table_dividers', null, s);
}
