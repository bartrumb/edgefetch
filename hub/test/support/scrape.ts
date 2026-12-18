// Test support: not part of the Worker.
import { sanitizeMarkdownPageSlice } from '../../src/scrape-advanced';
import { hasPdfMagicHeader, encodeBytesToBase64 } from '../../src/scrape.ts';
import { callCoreWasm } from '../../src/wasm-bridge';
import { recognizeAndHardenMarkdownFences } from './scrape-advanced.ts';

export function splitMarkdownByCodeFences(rawMd: string): string[] {
  return recognizeAndHardenMarkdownFences(rawMd, { harden: false }).segments;
}

export function extractLargestUrlFromSrcset(srcset: string | undefined): string | undefined {
  if (!srcset || !srcset.trim()) return undefined;
  const url = callCoreWasm<{ url: string }>('extract_largest_srcset', { srcset }).url;
  return url || undefined;
}

export function closeUnclosedCodeAfterSlice(sliced: string, allowPdfPageMarkers = false): string {
  return sanitizeMarkdownPageSlice(sliced, 0, sliced, allowPdfPageMarkers);
}

export function collapseAnimatedCounterTickersLinear(prose: string): string {
  if (!prose || (!prose.includes(',') && !/\d{4}/.test(prose))) return prose;
  return callCoreWasm<{ out: string }>('collapse_tickers', { prose }).out;
}

export function deriveQuickMarkdownFromRawBytes(bytes: Uint8Array, baseUrl?: string): string | null {
  if (bytes.byteLength === 0 || hasPdfMagicHeader(bytes)) return null;
  const out = callCoreWasm<{ out: string }>('format_payload', {
    kind: 'quick_bytes',
    dataBase64: encodeBytesToBase64(bytes),
    url: baseUrl ?? '',
  }).out;
  return out || null;
}
