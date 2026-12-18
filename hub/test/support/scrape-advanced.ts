// Test support: not part of the Worker.
import { type ReopenedMarkdownFence, type MarkdownFenceRecognizerState } from '../../src/scrape-advanced.ts';
import { callCoreWasm, callCoreWasmRawString } from '../../src/wasm-bridge';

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
