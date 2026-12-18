/** Final Markdown shaping: sanitizing, front matter, paging and the inline character budget. */

import {
  cutMarkdownToSanitizerBudget,
  escapeMarkdownFallbackLinear,
  MAX_SANITIZER_WASM_UTF8_BYTES,
  sanitizeMarkdownPageSlice,
  trimTrailingAsciiWhitespaceLinear,
} from '../scrape-advanced';
import { chunkMarkdownForSearch, rankChunksInMemory } from '../search-index';
import { callCoreWasm, callCoreWasmRaw, callCoreWasmRawString, isWasmInputBudgetExceededError } from '../wasm-bridge';
import { SCRAPE_UTF8_ENCODER } from './text';
import type { ScrapedImage } from './types';

export function sanitizeInlineHtmlInMarkdown(md: string, baseUrl?: string, allowPdfPageMarkers = false): string {
  if (!md) return '';
  const meta = {
    baseUrl: baseUrl ?? '',
    allowPdfPageMarkers: Boolean(allowPdfPageMarkers),
  };
  if (md.length <= MAX_SANITIZER_WASM_UTF8_BYTES) {
    try {
      return callCoreWasmRawString('sanitize_markdown', meta, md);
    } catch (err) {
      if (!isWasmInputBudgetExceededError(err)) {
        return escapeMarkdownFallbackLinear(md);
      }
    }
  }
  const { text: boundedMd } = cutMarkdownToSanitizerBudget(md);
  try {
    return callCoreWasmRawString('sanitize_markdown', meta, boundedMd);
  } catch {
    return escapeMarkdownFallbackLinear(boundedMd);
  }
}

export function parseMarkdownFrontmatter(md: string): { title?: string; description?: string; body: string } {
  if (!md || !md.startsWith('---')) return { body: md };
  if (md.length > 65_536) {
    const head = md.slice(0, 65_536);
    const parsedHead = callCoreWasm<{ title?: string; description?: string; body: string }>('parse_frontmatter', { md: head });
    const consumedPrefix = head.length - (parsedHead.body ?? head).length;
    return {
      ...(parsedHead.title ? { title: parsedHead.title } : {}),
      ...(parsedHead.description ? { description: parsedHead.description } : {}),
      body: consumedPrefix > 0 ? md.slice(consumedPrefix) : md,
    };
  }
  const res = callCoreWasm<{ title?: string; description?: string; body: string }>('parse_frontmatter', { md });
  return {
    ...(res.title ? { title: res.title } : {}),
    ...(res.description ? { description: res.description } : {}),
    body: res.body ?? md,
  };
}

export function extractMarkdownLinksAndImages(
  md: string,
  baseUrl: string,
  includeImages: boolean,
): { links: string[]; images: ScrapedImage[]; title?: string; description?: string } {
  const { text: bounded } = cutMarkdownToSanitizerBudget(String(md ?? ''));
  const res = callCoreWasmRaw<{
    links?: string[];
    images?: ScrapedImage[];
    title?: string;
    description?: string;
  }>(
    'extract_md_links_images',
    {
      baseUrl: String(baseUrl ?? ''),
      includeImages: Boolean(includeImages),
    },
    bounded,
  );
  return {
    links: res.links ?? [],
    images: res.images ?? [],
    ...(res.title ? { title: res.title } : {}),
    ...(res.description ? { description: res.description } : {}),
  };
}

export function sliceMarkdownWithOffsetAndMaxChars(
  fullMd: string,
  offset = 0,
  maxChars?: number,
  allowPdfPageMarkers = false,
): {
  markdown: string;
  truncated: boolean;
  offset: number;
  totalChars: number;
  nextOffset: number | null;
  remainingChars: number;
} {
  const totalChars = fullMd.length;
  const safeOffset = Math.min(totalChars, Math.max(0, Math.floor(offset)));
  const windowSrc = safeOffset > 0 ? fullMd.slice(safeOffset) : fullMd;
  if (maxChars !== undefined && windowSrc.length > maxChars) {
    let cut = maxChars;
    const minCut = Math.floor(maxChars * 0.6);
    const paraBreak = windowSrc.lastIndexOf('\n\n', cut);
    const lineBreak = windowSrc.lastIndexOf('\n', cut);
    const spaceBreak = windowSrc.lastIndexOf(' ', cut);
    if (paraBreak >= minCut) cut = paraBreak;
    else if (lineBreak >= minCut) cut = lineBreak;
    else if (spaceBreak >= minCut) cut = spaceBreak;
    const rawSliced = trimTrailingAsciiWhitespaceLinear(windowSrc.slice(0, cut));
    const step = rawSliced.length > 0 ? rawSliced.length : cut;
    const nextOffset = Math.min(totalChars, safeOffset + step);
    const remainingChars = Math.max(0, totalChars - nextOffset);
    const closed = sanitizeMarkdownPageSlice(fullMd, safeOffset, rawSliced, allowPdfPageMarkers);
    return {
      markdown: closed,
      truncated: true,
      offset: safeOffset,
      totalChars,
      nextOffset,
      remainingChars,
    };
  }
  const cleanSlice = sanitizeMarkdownPageSlice(fullMd, safeOffset, windowSrc, allowPdfPageMarkers);
  return {
    markdown: cleanSlice,
    truncated: false,
    offset: safeOffset,
    totalChars,
    nextOffset: null,
    remainingChars: 0,
  };
}

export function finalizeScrapedMarkdown(
  rawMd: string,
  opts: {
    isPdf: boolean;
    includeImages: boolean;
    maxChars?: number;
    baseUrl?: string;
    preserveOriginMarkdown?: boolean;
    allowPdfPageMarkers?: boolean;
  },
): {
  markdown: string;
  truncated?: boolean;
  totalChars?: number;
  nextOffset?: number;
  remainingChars?: number;
  /** Part of the input was cut to the 4 MiB sanitizer budget (before or after sanitizing) and is not retrievable. */
  sourceTruncated?: boolean;
  /** Raw input length in chars when `sourceTruncated` (informational; not a pagination coordinate). */
  sourceChars?: number;
  frontmatterTitle?: string;
  frontmatterDescription?: string;
} {
  const { text: boundedInput, cut: cutBySanitizerBudget } = cutMarkdownToSanitizerBudget(rawMd);
  const fm = opts.isPdf ? { body: boundedInput } : parseMarkdownFrontmatter(boundedInput);
  const fmMeta = {
    ...(fm.title ? { frontmatterTitle: fm.title } : {}),
    ...(fm.description ? { frontmatterDescription: fm.description } : {}),
  };
  const runFinalize = (body: string): string =>
    callCoreWasmRaw<{ markdown: string }>(
      'finalize_markdown',
      {
        baseUrl: opts.baseUrl ?? '',
        options: {
          baseUrl: opts.baseUrl ?? '',
          includeImages: Boolean(opts.includeImages),
          isPdf: Boolean(opts.isPdf),
          preserveOriginMarkdown: Boolean(opts.preserveOriginMarkdown),
          allowPdfPageMarkers: Boolean(opts.allowPdfPageMarkers),
        },
      },
      body,
    ).markdown ?? '';
  let md = '';
  // Sanitizing can grow a document (e.g. every `<` becomes `&lt;`, so a 3.6 MB `a < b` doc becomes 5.4M chars).
  // Every downstream WASM helper (redactPiiText, stripInvisible, neutralize*, decodeHtmlEntities, the read_artifact
  // re-sanitizer) silently cuts input at the sanitizer budget, so the output is bounded to that budget HERE and the
  // cut is reported as truncation (instead of being lost later with no flag).
  let cutAfterSanitize = false;
  try {
    let body = fm.body;
    md = runFinalize(body);
    for (let attempt = 0; attempt < 3 && cutMarkdownToSanitizerBudget(md).cut; attempt++) {
      // Re-sanitize a proportionally shorter prefix of the input so the full sanitizer (not a raw cut) closes fences.
      const mdBytes = SCRAPE_UTF8_ENCODER.encode(md).byteLength;
      const bodyBytes = SCRAPE_UTF8_ENCODER.encode(body).byteLength;
      const targetBytes = Math.floor(bodyBytes * (MAX_SANITIZER_WASM_UTF8_BYTES / mdBytes) * 0.95);
      const shorter = cutMarkdownToSanitizerBudget(body, Math.max(1, targetBytes)).text;
      if (!shorter || shorter.length >= body.length) break;
      body = shorter;
      md = runFinalize(body);
      cutAfterSanitize = true;
    }
    const bounded = cutMarkdownToSanitizerBudget(md);
    if (bounded.cut) {
      md = trimTrailingAsciiWhitespaceLinear(bounded.text);
      cutAfterSanitize = true;
    }
  } catch {
    const escapedFull = escapeMarkdownFallbackLinear(fm.body);
    const escapedBounded = cutMarkdownToSanitizerBudget(escapedFull);
    const escapedFallback = escapedBounded.text;
    const overMax = Boolean(opts.maxChars && escapedFallback.length > opts.maxChars);
    const outMd = overMax ? escapedFallback.slice(0, opts.maxChars) : escapedFallback;
    const fallbackTruncated = cutBySanitizerBudget || escapedBounded.cut || escapedFallback.length < escapedFull.length || overMax;
    return {
      markdown: outMd,
      ...(fallbackTruncated
        ? {
            truncated: true,
            totalChars: escapedFallback.length,
            nextOffset: outMd.length,
            remainingChars: Math.max(0, escapedFallback.length - outMd.length),
            ...(cutBySanitizerBudget || escapedBounded.cut ? { sourceTruncated: true, sourceChars: rawMd.length } : {}),
          }
        : {}),
      ...fmMeta,
    };
  }
  const sourceTruncated = cutBySanitizerBudget || cutAfterSanitize;
  // Pagination coordinates are sanitized-output chars: the same units `read_artifact` (`format: 'markdown'`) serves
  // from the stored sanitized Markdown. Input that never reached the sanitizer is reported via `sourceTruncated` /
  // `sourceChars` (raw input chars), never mixed into `totalChars` / `remainingChars` (nothing can fetch it).
  const sourceMeta = sourceTruncated ? { sourceTruncated: true as const, sourceChars: rawMd.length } : {};
  if (opts.maxChars && md.length > opts.maxChars) {
    const totalChars = md.length;
    let cut = opts.maxChars;
    const minCut = Math.floor(opts.maxChars * 0.6);
    const paraBreak = md.lastIndexOf('\n\n', cut);
    const lineBreak = md.lastIndexOf('\n', cut);
    const spaceBreak = md.lastIndexOf(' ', cut);
    if (paraBreak >= minCut) cut = paraBreak;
    else if (lineBreak >= minCut) cut = lineBreak;
    else if (spaceBreak >= minCut) cut = spaceBreak;
    const rawSliced = trimTrailingAsciiWhitespaceLinear(md.slice(0, cut));
    const nextOffset = rawSliced.length > 0 ? rawSliced.length : cut;
    const remainingChars = Math.max(0, totalChars - nextOffset);
    const sliced = sanitizeMarkdownPageSlice(md, 0, rawSliced, Boolean(opts.allowPdfPageMarkers));
    return { markdown: sliced, truncated: true, totalChars, nextOffset, remainingChars, ...sourceMeta, ...fmMeta };
  }
  if (sourceTruncated) {
    return {
      markdown: md,
      truncated: true,
      totalChars: md.length,
      nextOffset: md.length,
      remainingChars: 0,
      ...sourceMeta,
      ...fmMeta,
    };
  }
  return { markdown: md, ...fmMeta };
}

export function computeMarkdownBudgetWithRecords<T>(
  maxChars: number | undefined,
  formats: Set<string>,
  fullMarkdownLen: number,
  records: T[] | undefined,
): number | undefined {
  if (maxChars === undefined) return undefined;
  if (!formats.has('markdown') || !formats.has('records') || !records || records.length === 0) {
    return maxChars;
  }
  const recordsJsonLen = JSON.stringify(records).length;
  if (fullMarkdownLen + recordsJsonLen <= maxChars) {
    return maxChars;
  }
  const reserveForRecords = Math.min(recordsJsonLen, Math.floor(maxChars * 0.5));
  return Math.max(1, maxChars - reserveForRecords);
}

export type ShapedMarkdown = ReturnType<typeof finalizeScrapedMarkdown>;

/** With a `query`, keeps only the passages that rank for it. */
export function applyQueryFocus(
  focusQuery: string,
  fullMarkdown: string,
): { markdown: string; chunks: Array<{ ordinal: number; heading: string; text: string; score: number }>; queryFiltered: boolean } {
  if (!focusQuery || !fullMarkdown.trim()) {
    return { markdown: fullMarkdown, chunks: [], queryFiltered: false };
  }
  const allChunks = chunkMarkdownForSearch(fullMarkdown);
  const ranked = rankChunksInMemory(allChunks, focusQuery, 5);
  if (ranked.length === 0) {
    return { markdown: fullMarkdown, chunks: [], queryFiltered: false };
  }
  const focused = [...ranked]
    .sort((a, b) => a.ordinal - b.ordinal)
    .map((c) => {
      const trimmed = c.text.trim();
      if (!c.heading || /^#{1,6}\s+/.test(trimmed)) return trimmed;
      return `## ${c.heading}\n${trimmed}`;
    })
    .join('\n\n...\n\n');
  return { markdown: focused, chunks: ranked, queryFiltered: true };
}
