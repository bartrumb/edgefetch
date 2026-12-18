/**
 * Linear-time HTML scanners, checked caller regexes, bounded request-body streaming,
 * and IPv6 `/64` rate-limit key canonicalization (`hub/src/safe-input.ts`).
 */

import { callCoreWasmRaw, compileWasmRe2, type WasmRe2Compiled } from './wasm-bridge';

export const MAX_HTML_SCAN_CHARS = 2 * 1024 * 1024; // 2 MiB ceiling on regex/DOM scan inputs (M4)

const utf8Decoder = new TextDecoder();

/**
 * Streams `request.body` up to `maxBytes` UTF-8 bytes (`M6`), aborting immediately as soon as
 * `Content-Length` or cumulative chunk bytes exceed `maxBytes` — never buffering unbounded payloads in RAM.
 */
export async function readBodyTextCapped(
  request: Request,
  maxBytes: number,
): Promise<{ ok: true; text: string; byteLength: number } | { ok: false; error: 'too_large' | 'read_error' }> {
  const MAX_CLEAN_DRAIN_BYTES = 2 * 1024 * 1024;
  const clHeader = request.headers.get('content-length');
  if (clHeader !== null && clHeader.trim() !== '') {
    const cl = Number(clHeader);
    if (!Number.isFinite(cl) || cl < 0 || cl > maxBytes) {
      // Drain small over-limit bodies (`<= 2 MiB`) with zero buffering so HTTP/1.1 clients on Windows loopback never
      // hit TCP `ECONNRESET` while reading the `413` response; for larger uploads, return immediately (`O(1)`).
      if (Number.isFinite(cl) && cl > 0 && cl <= MAX_CLEAN_DRAIN_BYTES && request.body) {
        const r = request.body.getReader();
        let drained = 0;
        try {
          for (;;) {
            const { done, value } = await r.read();
            if (done) break;
            drained += value?.byteLength ?? 0;
            if (drained > MAX_CLEAN_DRAIN_BYTES) break;
          }
        } catch {
          // ignore
        } finally {
          r.releaseLock();
        }
      }
      return { ok: false, error: 'too_large' };
    }
  }
  if (!request.body) {
    return { ok: true, text: '', byteLength: 0 };
  }
  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        total += value.byteLength;
        if (total > maxBytes) {
          // Do not await reader.cancel(): cancelling one branch of a WHATWG ReadableStreamTee
          // (e.g., request.clone()) waits indefinitely on the unconsumed sibling branch in Node.js.
          void reader.cancel('body exceeds maxBytes').catch(() => undefined);
          return { ok: false, error: 'too_large' };
        }
        chunks.push(value);
      }
    }
  } catch {
    void reader.cancel().catch(() => undefined);
    return { ok: false, error: 'read_error' };
  } finally {
    try {
      reader.releaseLock();
    } catch {
      // ignore
    }
  }

  if (chunks.length === 0) return { ok: true, text: '', byteLength: 0 };
  if (chunks.length === 1) {
    return { ok: true, text: utf8Decoder.decode(chunks[0]!), byteLength: total };
  }
  const joined = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    joined.set(c, off);
    off += c.byteLength;
  }
  return { ok: true, text: utf8Decoder.decode(joined), byteLength: total };
}

/**
 * Decodes a URI component without throwing an uncaught `URIError` on malformed percent-encoding (`%zz`, `%E0%A4%A`).
 */
export function safeDecodeURIComponent(raw: string): string | null {
  try {
    return decodeURIComponent(raw);
  } catch {
    return null;
  }
}

/**
 * ASCII-only lowercasing (`A-Z` -> `a-z`) that strictly preserves UTF-16 `.length` and 1:1 code-unit offsets on 100%
 * of inputs (`M3` — prevents `'İ'.toLowerCase()` -> `'i\u0307'` length expansion from shifting slice indices!).
 */
export function asciiLower(s: string): string {
  return s.replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) | 32));
}

export function isTagNameBoundary(ch: number): boolean {
  // space (0x20), tab (0x09), LF (0x0A), VT (0x0B), FF (0x0C), CR (0x0D), '/' (0x2F), '>' (0x3E) (`M3` & `R3-H2`)
  return ch === 32 || ch === 9 || ch === 10 || ch === 11 || ch === 12 || ch === 13 || ch === 47 || ch === 62;
}

export function isAsciiAlpha(ch: number): boolean {
  const lower = ch | 32;
  return lower >= 97 && lower <= 122;
}

export interface ScannerDeadState {
  mask?: Uint8Array;
  noCommentCloseFrom?: number;
  noCdataCloseFrom?: number;
  nextStdCommentClose?: number;
  nextBangCommentClose?: number;
  nextCdataClose?: number;
  nextGtPos?: number;
  nextNameBoundary?: number;
}

function markDeadTagScanPath(src: string, fromIdx: number, stopIdx: number, deadMask: Uint8Array): void {
  let state = 0; // 0 = unquoted, 1 = ", 2 = '
  for (let i = fromIdx; i < stopIdx; i++) {
    const bit = 1 << state;
    if ((deadMask[i]! & bit) !== 0) break;
    deadMask[i]! |= bit;
    const ch = src.charCodeAt(i);
    if (state === 1) {
      if (ch === 34) state = 0;
    } else if (state === 2) {
      if (ch === 39) state = 0;
    } else if (ch === 34) {
      state = 1;
    } else if (ch === 39) {
      state = 2;
    }
  }
}

/**
 * Quote-aware scan for closing `>` starting at `fromIdx` (`H1`).
 * When `deadRef` is provided, lazily allocates a 3-state `(unquoted, ", ')` memoization bitmask on the first
 * unclosed-tag failure so 24,000+ unclosed `<a href="` or `<span style="` tags run in guaranteed **O(N)** total time!
 */
export function findTagOpenEndQuoteAware(
  src: string,
  fromIdx: number,
  deadRef?: ScannerDeadState,
): number {
  if (deadRef?.nextGtPos === -1) return -1;
  if (deadRef && (deadRef.nextGtPos === undefined || deadRef.nextGtPos < fromIdx)) {
    const gt = src.indexOf('>', fromIdx);
    deadRef.nextGtPos = gt;
    if (gt < 0) return -1;
  } else if (!deadRef && src.indexOf('>', fromIdx) < 0) {
    return -1;
  }
  const existingMask = deadRef?.mask;
  if (existingMask && fromIdx < existingMask.length && (existingMask[fromIdx]! & 1) !== 0) {
    return -1;
  }
  let state = 0; // 0 = unquoted, 1 = ", 2 = '
  for (let i = fromIdx; i < src.length; i++) {
    if (existingMask && (existingMask[i]! & (1 << state)) !== 0) {
      markDeadTagScanPath(src, fromIdx, i, existingMask);
      return -1;
    }
    const ch = src.charCodeAt(i);
    if (state === 1) {
      if (ch === 34) state = 0;
    } else if (state === 2) {
      if (ch === 39) state = 0;
    } else if (ch === 34) {
      state = 1;
    } else if (ch === 39) {
      state = 2;
    } else if (ch === 62 /* '>' */) {
      return i;
    }
  }
  if (deadRef) {
    if (!deadRef.mask) deadRef.mask = new Uint8Array(src.length);
    markDeadTagScanPath(src, fromIdx, src.length, deadRef.mask);
  }
  return -1;
}

/**
 * Finds the exclusive end index (right after `>`) of an HTML5 comment starting with `<!--` at `ltIdx` (`R3-H1`).
 * Handles WHATWG HTML5 abrupt comments (`<!-->`, `<!--->`), bang-closed comments (`--!>`), and standard `-->`
 * with monotonic + dead-path memoization so `'<!--'.repeat(70_000)` runs in guaranteed **O(N)** (`< 5ms`) time!
 */
function findHtmlCommentCloseEnd(src: string, ltIdx: number, deadRef: ScannerDeadState): number {
  const bodyStart = ltIdx + 4;
  const len = src.length;
  if (bodyStart < len && src.charCodeAt(bodyStart) === 62 /* '>' */) {
    return bodyStart + 1;
  }
  if (bodyStart + 1 < len && src.charCodeAt(bodyStart) === 45 /* '-' */ && src.charCodeAt(bodyStart + 1) === 62 /* '>' */) {
    return bodyStart + 2;
  }
  if (deadRef.noCommentCloseFrom !== undefined && bodyStart >= deadRef.noCommentCloseFrom) {
    return -1;
  }
  let stdIdx = deadRef.nextStdCommentClose ?? -2;
  if (stdIdx !== -1 && stdIdx < bodyStart) {
    stdIdx = src.indexOf('-->', bodyStart);
    deadRef.nextStdCommentClose = stdIdx;
  }
  let bangIdx = deadRef.nextBangCommentClose ?? -2;
  if (bangIdx !== -1 && bangIdx < bodyStart) {
    bangIdx = src.indexOf('--!>', bodyStart);
    deadRef.nextBangCommentClose = bangIdx;
  }
  if (stdIdx < 0 && bangIdx < 0) {
    if (deadRef.noCommentCloseFrom === undefined || bodyStart < deadRef.noCommentCloseFrom) {
      deadRef.noCommentCloseFrom = bodyStart;
    }
    return -1;
  }
  if (stdIdx >= 0 && (bangIdx < 0 || stdIdx <= bangIdx)) {
    return stdIdx + 3;
  }
  return bangIdx + 4;
}

export interface ScannedHtmlTag {
  index: number;
  end: number; // exclusive index right after '>'
  rawTag: string;
  tagNameLower: string; // e.g. 'div', 'a', '!doctype', '?xml'
  isClosing: boolean;
  isSelfClosing: boolean;
  isDeclaration: boolean;
  attrs: string;
}

function tryParseTagAt(
  src: string,
  ltIdx: number,
  deadRef: ScannerDeadState,
  allowDeclarations: boolean,
): ScannedHtmlTag | null {
  const len = src.length;
  if (ltIdx + 2 > len) return null;
  let p = ltIdx + 1;
  const first = src.charCodeAt(p);
  let isClosing = false;
  let isDeclaration = false;

  if (first === 47 /* '/' */) {
    isClosing = true;
    p++;
    if (p >= len || !isAsciiAlpha(src.charCodeAt(p))) return null;
  } else if (allowDeclarations && (first === 33 /* '!' */ || first === 63 /* '?' */)) {
    isDeclaration = true;
    p++;
    if (p >= len) return null;
    // Handle `<!-- ... -->` / `<!-->` / `<!--->` / `--!>` or `<![CDATA[ ... ]]>` or `<!DOCTYPE ...>` / `<?xml ...>`
    const declNext = src.charCodeAt(p);
    if (first === 33 && declNext === 45 && p + 1 < len && src.charCodeAt(p + 1) === 45) {
      const end = findHtmlCommentCloseEnd(src, ltIdx, deadRef);
      if (end < 0) return null;
      const bodyStart = ltIdx + 4;
      const innerEnd = end <= bodyStart + 2 ? bodyStart : src.charCodeAt(end - 2) === 33 /* '!' */ ? end - 4 : end - 3;
      return {
        index: ltIdx,
        end,
        rawTag: src.slice(ltIdx, end),
        tagNameLower: '!--',
        isClosing: false,
        isSelfClosing: true,
        isDeclaration: true,
        attrs: innerEnd > bodyStart ? src.slice(bodyStart, innerEnd) : '',
      };
    }
    if (first === 33 && declNext === 91 /* '[' */ && src.startsWith('[CDATA[', p)) {
      const afterCdata = p + 7;
      if (deadRef.noCdataCloseFrom !== undefined && afterCdata >= deadRef.noCdataCloseFrom) {
        return null;
      }
      let cdataEnd = deadRef.nextCdataClose ?? -2;
      if (cdataEnd !== -1 && cdataEnd < afterCdata) {
        cdataEnd = src.indexOf(']]>', afterCdata);
        deadRef.nextCdataClose = cdataEnd;
      }
      if (cdataEnd < 0) {
        if (deadRef.noCdataCloseFrom === undefined || afterCdata < deadRef.noCdataCloseFrom) {
          deadRef.noCdataCloseFrom = afterCdata;
        }
        return null;
      }
      const end = cdataEnd + 3;
      return {
        index: ltIdx,
        end,
        rawTag: src.slice(ltIdx, end),
        tagNameLower: '![cdata[',
        isClosing: false,
        isSelfClosing: true,
        isDeclaration: true,
        attrs: src.slice(afterCdata, cdataEnd),
      };
    }
    if (!isAsciiAlpha(declNext)) return null;
  } else if (!isAsciiAlpha(first)) {
    return null;
  }

  const nameStart = isDeclaration ? ltIdx + 1 : p;
  p++;
  // HTML5 Tag Name state (`R3-H2` & `R4-H1`): once `<` + ASCII alpha opens a tag, ALL characters up to a tag-name boundary
  // (`\t`, `\n`, `\v`, `\f`, `\r`, `' '`, `'/'`, `'>'`) belong to this single tag name, with monotonic boundary caching so `'<x'.repeat(8000)` runs in O(N).
  let nameEnd = deadRef.nextNameBoundary ?? -2;
  if (nameEnd !== -1 && nameEnd < p) {
    let q = p;
    while (q < len && !isTagNameBoundary(src.charCodeAt(q))) q++;
    nameEnd = q < len ? q : -1;
    deadRef.nextNameBoundary = nameEnd;
  }
  if (nameEnd === -1) return null;
  p = nameEnd;

  // HTML5 End Tag state (`R3-H2`): closing tags `</tag ...>` close at the FIRST `>` without parsing quoted attributes!
  const openEnd = isClosing ? src.indexOf('>', p) : findTagOpenEndQuoteAware(src, p, deadRef);
  if (openEnd < 0) {
    if (isClosing) deadRef.nextGtPos = -1;
    return null;
  }

  const rawName = src.slice(nameStart, p);
  const cleanName = rawName.indexOf('\u0000') >= 0 ? rawName.replace(/\u0000/g, '') : rawName;
  const tagNameLower = asciiLower(cleanName);
  const rawAttrs = src.slice(p, openEnd);
  const isSelfClosing = !isClosing && (isDeclaration || src.charCodeAt(openEnd - 1) === 47 /* '/' */);
  const attrs = !isClosing && !isDeclaration && isSelfClosing ? rawAttrs.slice(0, -1) : rawAttrs;
  return {
    index: ltIdx,
    end: openEnd + 1,
    rawTag: src.slice(ltIdx, openEnd + 1),
    tagNameLower,
    isClosing,
    isSelfClosing,
    isDeclaration,
    attrs,
  };
}

/**
 * Stops a removed tag from joining the text around it into a new one: `<<form>img src=x>` must not become `<img src=x>`.
 * When the output so far ends in an unfinished `<name`, that `<` is escaped.
 */
export function guardSplitTagReassemblyOnEmptyRemoval(out: string[], nextSuffix: string): void {
  if (!nextSuffix) return;
  let chunkIdx = out.length - 1;
  while (chunkIdx >= 0 && out[chunkIdx]!.length === 0) chunkIdx--;
  if (chunkIdx < 0) return;
  const tail = out[chunkIdx]!;
  const minScan = Math.max(0, tail.length - 64);
  for (let i = tail.length - 1; i >= minScan; i--) {
    const ch = tail[i]!;
    if (ch === '<') {
      out[chunkIdx] = `${tail.slice(0, i)}&lt;${tail.slice(i + 1)}`;
      return;
    }
    if ('>"\'= \t\n\v\f\r'.includes(ch)) return;
  }
}

/**
 * General O(N) quote-aware HTML tag scanner (`H1` & `R3-H1`).
 * Never rescans unclosed `<tag ...`, `<!--`, or `<![CDATA[` suffixes thanks to dead-path memoization.
 */
export function scanHtmlTagsLinear(
  rawHtml: string,
  onTag: (tag: ScannedHtmlTag) => void | boolean,
  maxChars = MAX_HTML_SCAN_CHARS,
  allowDeclarations = false,
): void {
  const src = rawHtml.length > maxChars ? rawHtml.slice(0, maxChars) : rawHtml;
  const deadRef: ScannerDeadState = {};
  let pos = src.indexOf('<');
  while (pos >= 0 && pos < src.length) {
    if (deadRef.nextGtPos === -1) break;
    const parsed = tryParseTagAt(src, pos, deadRef, allowDeclarations);
    if (!parsed) {
      if (deadRef.mask || deadRef.noCommentCloseFrom !== undefined || deadRef.noCdataCloseFrom !== undefined || deadRef.nextGtPos === -1) {
        if (deadRef.nextGtPos === undefined || (deadRef.nextGtPos !== -1 && deadRef.nextGtPos <= pos)) {
          deadRef.nextGtPos = src.indexOf('>', pos + 1);
        }
        if (deadRef.nextGtPos < 0) break;
      }
      if (allowDeclarations && pos + 3 < src.length && src.charCodeAt(pos + 1) === 33) {
        if (src.charCodeAt(pos + 2) === 45 && src.charCodeAt(pos + 3) === 45) {
          pos = src.indexOf('<', pos + 4);
          continue;
        }
        if (src.charCodeAt(pos + 2) === 91 && src.startsWith('[CDATA[', pos + 2)) {
          pos = src.indexOf('<', pos + 9);
          continue;
        }
      }
      pos = src.indexOf('<', pos + 1);
      continue;
    }
    const cont = onTag(parsed);
    if (cont === false) break;
    pos = src.indexOf('<', parsed.end);
  }
}

/**
 * Linear O(N) quote-aware HTML tag replacer (`H1` & `R3-H2`).
 */
export function replaceHtmlTagsQuoteAwareLinear(
  rawHtml: string,
  replacer: (tag: ScannedHtmlTag) => string,
  maxChars = MAX_HTML_SCAN_CHARS,
  allowDeclarations = true,
): string {
  const src = rawHtml.length > maxChars ? rawHtml.slice(0, maxChars) : rawHtml;
  if (src.indexOf('<') < 0) return src;
  const out: string[] = [];
  let cursor = 0;
  scanHtmlTagsLinear(
    src,
    (tag) => {
      if (tag.index > cursor) out.push(src.slice(cursor, tag.index));
      const rep = replacer(tag);
      if (rep === '' && tag.end < src.length) {
        guardSplitTagReassemblyOnEmptyRemoval(out, src.slice(tag.end, tag.end + 24));
      } else {
        out.push(rep);
      }
      cursor = tag.end;
    },
    maxChars,
    allowDeclarations,
  );
  if (cursor === 0) return src;
  if (cursor < src.length) out.push(src.slice(cursor));
  return out.join('');
}

function findNextValidCloseTag(lower: string, src: string, closeNeedle: string, fromIdx: number): number {
  let closePos = lower.indexOf(closeNeedle, fromIdx);
  while (closePos >= 0) {
    const afterCloseName = closePos + closeNeedle.length;
    if (afterCloseName < src.length && isTagNameBoundary(src.charCodeAt(afterCloseName))) {
      return closePos;
    }
    closePos = lower.indexOf(closeNeedle, afterCloseName);
  }
  return -1;
}

/**
 * Linear O(N) paired-element replacer (`<a>...</a>`, `<pre>...</pre>`, `<h1..h6>`, `<math>`, `<figcaption>`, etc.).
 * Uses BOTH 3-state quote dead-path memoization AND monotonic per-tag close-position caching so unclosed tags,
 * unclosed quotes, `'<a><a>'.repeat(12000)`, and `maxInnerChars`-bounded elements run in guaranteed O(N) time (`H1` & `R3-H2`).
 */
export function replacePairedHtmlElementsLinear(
  rawHtml: string,
  tagNamesLower: readonly string[],
  replacer: (fullMatch: string, tagNameLower: string, attrs: string, innerHtml: string) => string,
  options?: { maxChars?: number; maxInnerChars?: number },
): string {
  const maxChars = options?.maxChars ?? MAX_HTML_SCAN_CHARS;
  const maxInnerChars = options?.maxInnerChars ?? MAX_HTML_SCAN_CHARS;
  const src = rawHtml.length > maxChars ? rawHtml.slice(0, maxChars) : rawHtml;
  if (src.indexOf('<') < 0) return src;
  const lower = asciiLower(src);
  const targetSet = new Set(tagNamesLower);
  let hasAny = false;
  for (const t of targetSet) {
    if (lower.indexOf(`<${t}`) >= 0) {
      hasAny = true;
      break;
    }
  }
  if (!hasAny) return src;

  const deadRef: ScannerDeadState = {};
  // Monotonic cached close tag index per tag name (`-2` = uninitialized, `-1` = none left anywhere in `src`)
  const cachedCloseByTag = new Map<string, number>();
  for (const t of targetSet) cachedCloseByTag.set(t, -2);

  const out: string[] = [];
  let cursor = 0;
  let pos = src.indexOf('<');

  while (pos >= 0 && pos < src.length) {
    const parsed = tryParseTagAt(src, pos, deadRef, false);
    if (!parsed) {
      if (deadRef.mask || deadRef.nextGtPos === -1) {
        if (deadRef.nextGtPos === undefined || (deadRef.nextGtPos !== -1 && deadRef.nextGtPos <= pos)) {
          deadRef.nextGtPos = src.indexOf('>', pos + 1);
        }
        if (deadRef.nextGtPos < 0) break;
      }
      pos = src.indexOf('<', pos + 1);
      continue;
    }
    if (parsed.isClosing || parsed.isDeclaration || !targetSet.has(parsed.tagNameLower)) {
      pos = src.indexOf('<', parsed.end);
      continue;
    }
    if (parsed.isSelfClosing) {
      if (parsed.index > cursor) out.push(src.slice(cursor, parsed.index));
      const rep = replacer(parsed.rawTag, parsed.tagNameLower, parsed.attrs, '');
      if (rep === '' && parsed.end < src.length) {
        guardSplitTagReassemblyOnEmptyRemoval(out, src.slice(parsed.end, parsed.end + 24));
      } else {
        out.push(rep);
      }
      cursor = parsed.end;
      pos = src.indexOf('<', cursor);
      continue;
    }

    const tag = parsed.tagNameLower;
    let closePos = cachedCloseByTag.get(tag) ?? -2;
    if (closePos !== -1 && closePos < parsed.end) {
      closePos = findNextValidCloseTag(lower, src, `</${tag}`, parsed.end);
      cachedCloseByTag.set(tag, closePos);
    }
    if (closePos < 0) {
      pos = src.indexOf('<', parsed.end);
      continue;
    }
    if (closePos - parsed.end > maxInnerChars) {
      pos = src.indexOf('<', parsed.end);
      continue;
    }
    // HTML5 End Tag state (`R3-H2`): closing tags close at the FIRST `>`, never swallowing quoted attributes across later elements!
    const closeEnd = src.indexOf('>', closePos + 2 + tag.length);
    if (closeEnd < 0) {
      cachedCloseByTag.set(tag, -1);
      pos = src.indexOf('<', parsed.end);
      continue;
    }
    if (parsed.index > cursor) out.push(src.slice(cursor, parsed.index));
    const inner = src.slice(parsed.end, closePos);
    const rep = replacer(src.slice(parsed.index, closeEnd + 1), tag, parsed.attrs, inner);
    if (rep === '' && closeEnd + 1 < src.length) {
      guardSplitTagReassemblyOnEmptyRemoval(out, src.slice(closeEnd + 1, closeEnd + 25));
    } else {
      out.push(rep);
    }
    cursor = closeEnd + 1;
    pos = src.indexOf('<', cursor);
  }

  if (cursor === 0) return src;
  if (cursor < src.length) out.push(src.slice(cursor));
  return out.join('');
}

const MAX_USER_REGEX_SUBJECT_LEN = 2048;
const MAX_RE2_LRU_ENTRIES = 512;

/** A caller's pattern that passed the engine's checks. `test` is false for a subject above the length cap. */
export interface SafeUserRegex {
  source: string;
  re2: string;
  test(subject: string): boolean;
}

const safeUserRegexLru = new Map<string, SafeUserRegex | null>();
const safeUnionMatcherLru = new Map<string, (subject: string) => boolean>();

function lruGet<V>(map: Map<string, V>, key: string): V | undefined {
  const value = map.get(key);
  if (value !== undefined) {
    map.delete(key);
    map.set(key, value);
  }
  return value;
}

function lruSet<V>(map: Map<string, V>, key: string, value: V, maxEntries = MAX_RE2_LRU_ENTRIES): void {
  if (map.has(key)) map.delete(key);
  else if (map.size >= maxEntries) {
    const oldest = map.keys().next().value;
    if (oldest !== undefined) map.delete(oldest);
  }
  map.set(key, value);
}

/** Compiles on first use: checking a pattern must not cost a matcher. A failed compile throws, it is not "no match". */
function re2Tester(re2: string, hint: string, maxSubjectLen: number): (subject: string) => boolean {
  let compiled: WasmRe2Compiled | null = null;
  return (subject) => {
    if (typeof subject !== 'string' || subject.length > maxSubjectLen) return false;
    if (hint && !subject.includes(hint)) return false;
    compiled ??= compileWasmRe2(re2);
    if (!compiled) throw new Error('safe pattern did not compile');
    return compiled.test(subject);
  };
}

/**
 * Checks caller-supplied patterns in one engine call (Go `saferegex.Compile`). An entry is null when the pattern is
 * invalid or could be costly. An engine failure throws.
 */
export function compileSafeUserRegexes(patterns: readonly string[], flags = ''): Array<SafeUserRegex | null> {
  const out = patterns.map((p) => (typeof p === 'string' ? lruGet(safeUserRegexLru, `${flags}\u0000${p}`) : null));
  const missing = patterns.filter((_, i) => out[i] === undefined);
  if (missing.length === 0) return out as Array<SafeUserRegex | null>;
  const checked = callCoreWasmRaw<{ patterns: Array<{ re2: string; hint: string } | null> }>(
    'user_regex',
    { flags },
    JSON.stringify(missing),
  ).patterns;
  let next = 0;
  return out.map((known, i) => {
    if (known !== undefined) return known;
    const ok = checked[next++];
    const source = patterns[i]!;
    const built = ok ? { source, re2: ok.re2, test: re2Tester(ok.re2, ok.hint, MAX_USER_REGEX_SUBJECT_LEN) } : null;
    lruSet(safeUserRegexLru, `${flags}\u0000${source}`, built);
    return built;
  });
}

/** One pattern of `compileSafeUserRegexes`; an engine failure counts as an unsafe pattern. */
export function compileSafeUserRegex(pattern: string, flags = ''): SafeUserRegex | null {
  try {
    return compileSafeUserRegexes([pattern], flags)[0] ?? null;
  } catch {
    return null;
  }
}

/**
 * One matcher for a list of safe patterns, so 20 crawl patterns cost one engine call per URL. Null when a pattern is
 * unsafe. An engine failure throws, so that `excludePaths` fail closed.
 */
export function compileSafeUserRegexUnion(
  patterns: readonly string[],
  maxSubjectLen = MAX_USER_REGEX_SUBJECT_LEN,
): ((subject: string) => boolean) | null {
  if (patterns.length === 0) return () => false;
  const cacheKey = `${maxSubjectLen}\u0000${patterns.join('\u0000')}`;
  const cached = lruGet(safeUnionMatcherLru, cacheKey);
  if (cached) return cached;
  const parts = compileSafeUserRegexes(patterns);
  if (!parts.every((p) => p !== null)) return null;
  const union = parts.length > 1 ? compileWasmRe2(parts.map((p) => `(?:${p.re2})`).join('|')) : null;
  // Two patterns may use the same group name, which one RE2 expression cannot.
  const matches = union ? (subject: string) => union.test(subject) : (subject: string) => parts.some((p) => p.test(subject));
  const matcher = (subject: string) => typeof subject === 'string' && subject.length <= maxSubjectLen && matches(subject);
  lruSet(safeUnionMatcherLru, cacheKey, matcher, 128);
  return matcher;
}

function parseStrictIpv4Canonical(s: string): string | null {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(s);
  if (!m) return null;
  const octets: number[] = [];
  for (let i = 1; i <= 4; i++) {
    const n = Number(m[i]);
    if (!Number.isInteger(n) || n < 0 || n > 255) return null;
    octets.push(n);
  }
  return `${octets[0]}.${octets[1]}.${octets[2]}.${octets[3]}`;
}

/**
 * Canonicalizes a client IP for brute-force lockout / rate-limiting (`H4`, `R3-M4`, & `Low`):
 *  - Strips `:port` from IPv4 (`1.2.3.4:12345` -> `1.2.3.4`) and bracketed IPv6 (`[::1]:12345` -> `::1`).
 *  - Strips IPv4-mapped IPv6 prefix in both dotted-quad (`::ffff:192.0.2.1`) and hex (`::ffff:c000:0201`) forms.
 *  - Collapses IPv6 addresses to their `/64` subnet prefix (`2001:0db8:0001:0002::/64`) so an attacker rotating
 *    host addresses inside one `/64` allocation shares one lockout bucket.
 */
export function normalizeClientRateLimitIp(rawIp: string | null | undefined): string {
  let clean = (rawIp ?? '').split(',')[0]?.trim().toLowerCase() ?? '';
  if (!clean) return 'local';
  if (clean.startsWith('[') && clean.includes(']')) {
    clean = clean.slice(1, clean.indexOf(']'));
  } else {
    const v4PortMatch = /^(\d{1,3}(?:\.\d{1,3}){3}):\d{1,5}$/.exec(clean);
    if (v4PortMatch) {
      clean = v4PortMatch[1]!;
    }
  }
  if (clean.startsWith('::ffff:')) {
    const v4 = parseStrictIpv4Canonical(clean.slice('::ffff:'.length));
    if (v4) return v4;
  }
  const directV4 = parseStrictIpv4Canonical(clean);
  if (directV4) return directV4;

  if (clean === '::1') return '127.0.0.1';
  if (clean.includes(':')) {
    const zoneIdx = clean.indexOf('%');
    const noZone = zoneIdx >= 0 ? clean.slice(0, zoneIdx) : clean;
    const expanded = expandIpv6Hextets(noZone);
    if (expanded) {
      // Check canonical IPv4-mapped IPv6 (`0000:0000:0000:0000:0000:ffff:XXYY:ZZWW`) and `::1`
      const isZeros0to4 =
        expanded[0] === '0000' &&
        expanded[1] === '0000' &&
        expanded[2] === '0000' &&
        expanded[3] === '0000' &&
        expanded[4] === '0000';
      if (isZeros0to4 && expanded[5] === '0000' && expanded[6] === '0000' && expanded[7] === '0001') {
        return '127.0.0.1';
      }
      if (isZeros0to4 && expanded[5] === 'ffff') {
        const hi = parseInt(expanded[6]!, 16);
        const lo = parseInt(expanded[7]!, 16);
        return `${(hi >> 8) & 255}.${hi & 255}.${(lo >> 8) & 255}.${lo & 255}`;
      }
      return `${expanded.slice(0, 4).join(':')}::/64`;
    }
  }
  return clean.slice(0, 45);
}

function expandIpv6Hextets(addr: string): string[] | null {
  let clean = addr;
  const lastColon = clean.lastIndexOf(':');
  if (lastColon >= 0 && clean.slice(lastColon + 1).includes('.')) {
    const v4 = parseStrictIpv4Canonical(clean.slice(lastColon + 1));
    if (!v4) return null;
    const oct = v4.split('.').map(Number);
    const hi = ((oct[0]! << 8) | oct[1]!).toString(16);
    const lo = ((oct[2]! << 8) | oct[3]!).toString(16);
    clean = `${clean.slice(0, lastColon)}:${hi}:${lo}`;
  }
  const parts = clean.split('::');
  if (parts.length > 2) return null;
  const left = parts[0] ? parts[0].split(':').filter(Boolean) : [];
  const right = parts.length === 2 && parts[1] ? parts[1].split(':').filter(Boolean) : [];
  const missing = 8 - (left.length + right.length);
  if ((parts.length === 1 && missing !== 0) || missing < 0) return null;
  const full = [...left, ...Array<string>(parts.length === 2 ? missing : 0).fill('0'), ...right];
  if (full.length !== 8) return null;
  const padded: string[] = [];
  for (const h of full) {
    if (!/^[0-9a-f]{1,4}$/i.test(h)) return null;
    padded.push(h.toLowerCase().padStart(4, '0'));
  }
  return padded;
}
