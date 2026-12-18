// Test support: not part of the Worker.
import {
  type ScannedHtmlTag,
  MAX_HTML_SCAN_CHARS,
  scanHtmlTagsLinear,
  guardSplitTagReassemblyOnEmptyRemoval,
  isAsciiAlpha,
  lruGet,
  lruSet,
  buildRe2RegExp,
} from '../../src/safe-input.ts';

/**
 * Linear O(N) replacer for specific open/void tags (`<img>`, `<input>`, `<meta>`, `<link>`, `<br>`, `<hr>`, `<wbr>`).
 */
export function replaceHtmlOpenTagsLinear(
  rawHtml: string,
  tagNamesLower: ReadonlySet<string> | readonly string[],
  replacer: (tag: ScannedHtmlTag) => string,
  maxChars = MAX_HTML_SCAN_CHARS,
): string {
  const src = rawHtml.length > maxChars ? rawHtml.slice(0, maxChars) : rawHtml;
  if (src.indexOf('<') < 0) return src;
  const targetSet = tagNamesLower instanceof Set ? tagNamesLower : new Set(tagNamesLower);
  const out: string[] = [];
  let cursor = 0;
  scanHtmlTagsLinear(
    src,
    (tag) => {
      if (tag.isClosing || tag.isDeclaration || !targetSet.has(tag.tagNameLower)) return;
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
    false,
  );
  if (cursor === 0) return src;
  if (cursor < src.length) out.push(src.slice(cursor));
  return out.join('');
}

/**
 * Linear O(N) CommonMark-aware sanitizer (`R3-H2`) that escapes any residual `<` followed by `[A-Za-z/!?]`
 * outside fenced code blocks (` ``` ` / ` ~~~ `) and closed inline backtick code spans (`` `...` ``) as `&lt;`.
 */
export function escapeResidualHtmlTagsOutsideCode(
  markdown: string,
  maxChars = MAX_HTML_SCAN_CHARS,
): string {
  if (!markdown || markdown.indexOf('<') < 0) return markdown;
  const src = markdown.length > maxChars ? markdown.slice(0, maxChars) : markdown;
  const len = src.length;
  const out: string[] = [];
  let cursor = 0;
  let i = 0;
  let atLineStart = true;

  // Monotonic per-backtick-run-length cursors (`<= 32` chars) so 200k unclosed backticks run in guaranteed O(N) time!
  const cachedTickPos = new Map<number, number>();
  const scannedTickTo = new Map<number, number>();
  let nextParaBreak = -2;

  const isCodeSpanBreakingLineAt = (lineStart: number): boolean => {
    let p = lineStart;
    while (p < len && (src.charCodeAt(p) === 32 || src.charCodeAt(p) === 9)) p++;
    if (p >= len || src.charCodeAt(p) === 10 || src.charCodeAt(p) === 13) return true; // blank line
    const leadSpaces = p - lineStart;
    const c = src.charCodeAt(p);
    // Blockquote, ATX heading, code fence (`<= 3` spaces)
    if (leadSpaces <= 3) {
      if (c === 62 /* '>' */) return true;
      if (c === 35 /* '#' */) {
        let h = p;
        while (h < len && src.charCodeAt(h) === 35 && h - p < 7) h++;
        if (h - p <= 6 && (h >= len || src.charCodeAt(h) === 32 || src.charCodeAt(h) === 9 || src.charCodeAt(h) === 10 || src.charCodeAt(h) === 13)) {
          return true;
        }
      }
      if (c === 96 /* '`' */ || c === 126 /* '~' */) {
        let f = p + 1;
        while (f < len && src.charCodeAt(f) === c) f++;
        if (f - p >= 3) return true;
      }
      // Setext underline (`===` / `---`) or thematic break (`***`, `---`, `___`)
      if (c === 61 /* '=' */ || c === 45 /* '-' */ || c === 42 /* '*' */ || c === 95 /* '_' */) {
        let q = p;
        let sameCount = 0;
        let onlyMarkerAndWs = true;
        while (q < len && src.charCodeAt(q) !== 10 && src.charCodeAt(q) !== 13) {
          const qc = src.charCodeAt(q);
          if (qc === c) sameCount++;
          else if ((c === 61 || qc !== 32) && qc !== 9) {
            onlyMarkerAndWs = false;
            break;
          }
          q++;
        }
        if (onlyMarkerAndWs && ((c === 61 || c === 45) ? sameCount >= 1 : sameCount >= 3)) {
          return true;
        }
      }
    }
    // Unordered (`- `, `* `, `+ `) or ordered (`1. `, `1) `) list item
    if (c === 45 /* '-' */ || c === 42 /* '*' */ || c === 43 /* '+' */) {
      if (p + 1 < len && (src.charCodeAt(p + 1) === 32 || src.charCodeAt(p + 1) === 9)) return true;
    } else if (c >= 48 && c <= 57) {
      let d = p + 1;
      while (d < len && d - p < 9 && src.charCodeAt(d) >= 48 && src.charCodeAt(d) <= 57) d++;
      if (d < len && (src.charCodeAt(d) === 46 /* '.' */ || src.charCodeAt(d) === 41 /* ')' */)) {
        if (d + 1 < len && (src.charCodeAt(d + 1) === 32 || src.charCodeAt(d + 1) === 9)) return true;
      }
    }
    return false;
  };

  const findParaBreakFrom = (fromIdx: number): number => {
    if (nextParaBreak !== -1 && nextParaBreak < fromIdx) {
      let search = fromIdx;
      nextParaBreak = -1;
      while (search < len) {
        const nl = src.indexOf('\n', search);
        if (nl < 0) break;
        if (nl + 1 < len && isCodeSpanBreakingLineAt(nl + 1)) {
          nextParaBreak = nl;
          break;
        }
        search = nl + 1;
      }
    }
    return nextParaBreak;
  };

  const findClosingBacktickRun = (tickLen: number, fromIdx: number): number => {
    if (tickLen > 32) return -1;
    let pos = cachedTickPos.get(tickLen) ?? -2;
    while (pos !== -1 && pos < fromIdx) {
      let search = Math.max(fromIdx, scannedTickTo.get(tickLen) ?? 0);
      pos = -1;
      while (search < len) {
        const hit = src.indexOf('`', search);
        if (hit < 0) {
          scannedTickTo.set(tickLen, len);
          break;
        }
        let end = hit + 1;
        while (end < len && src.charCodeAt(end) === 96 /* '`' */) end++;
        const runLen = end - hit;
        scannedTickTo.set(tickLen, end);
        if (runLen === tickLen && (hit === 0 || src.charCodeAt(hit - 1) !== 96)) {
          pos = hit;
          break;
        }
        search = end;
      }
      cachedTickPos.set(tickLen, pos);
    }
    return pos;
  };

  while (i < len) {
    if (atLineStart) {
      let indent = 0;
      while (indent < 3 && i + indent < len && src.charCodeAt(i + indent) === 32) indent++;
      const fPos = i + indent;
      const fCh = fPos < len ? src.charCodeAt(fPos) : 0;
      if ((fCh === 96 /* '`' */ || fCh === 126 /* '~' */) && (fPos >= len || src.charCodeAt(fPos) !== 32)) {
        let fEnd = fPos + 1;
        while (fEnd < len && src.charCodeAt(fEnd) === fCh) fEnd++;
        const fenceLen = fEnd - fPos;
        if (fenceLen >= 3) {
          const lineEnd = src.indexOf('\n', fEnd);
          const infoEnd = lineEnd < 0 ? len : lineEnd;
          // In CommonMark, backtick fence info strings cannot contain backticks
          const validFenceOpen = fCh === 126 || src.slice(fEnd, infoEnd).indexOf('`') < 0;
          if (validFenceOpen && lineEnd >= 0) {
            let scanLine = lineEnd + 1;
            let closedEnd = -1;
            let dedentedAmbiguous = false;
            while (scanLine < len) {
              const nextNl = src.indexOf('\n', scanLine);
              const lEnd = nextNl < 0 ? len : nextNl;
              let wsCols = 0;
              let wsPos = scanLine;
              while (wsPos < lEnd && src.charCodeAt(wsPos) === 32) {
                wsCols++;
                wsPos++;
              }
              const isBlankLine = wsPos === lEnd || (wsPos + 1 === lEnd && src.charCodeAt(wsPos) === 13);
              if (!isBlankLine && indent > 0 && wsCols < indent) {
                // Indented fence followed by dedented line may close container fence in nested CommonMark contexts; fail closed!
                dedentedAmbiguous = true;
                break;
              }
              if (wsCols <= 3) {
                let cPos = scanLine + wsCols;
                let cTicks = 0;
                while (cPos < lEnd && src.charCodeAt(cPos) === fCh) {
                  cTicks++;
                  cPos++;
                }
                if (cTicks >= fenceLen) {
                  while (
                    cPos < lEnd &&
                    (src.charCodeAt(cPos) === 32 || src.charCodeAt(cPos) === 9 || src.charCodeAt(cPos) === 13)
                  ) {
                    cPos++;
                  }
                  if (cPos === lEnd) {
                    closedEnd = nextNl < 0 ? len : nextNl + 1;
                    break;
                  }
                }
              }
              if (nextNl < 0) break;
              scanLine = nextNl + 1;
            }
            if (!dedentedAmbiguous && closedEnd >= 0) {
              i = closedEnd;
              atLineStart = true;
              continue;
            }
          }
        }
      }
      atLineStart = false;
    }

    const ch = src.charCodeAt(i);
    if (ch === 10 /* '\n' */) {
      atLineStart = true;
      i++;
      continue;
    }
    if (ch === 96 /* '`' */) {
      let bs = 0;
      let bp = i - 1;
      while (bp >= 0 && src.charCodeAt(bp) === 92 /* '\\' */) {
        bs++;
        bp--;
      }
      if ((bs & 1) === 1) {
        i++;
        continue;
      }
      let tEnd = i + 1;
      while (tEnd < len && src.charCodeAt(tEnd) === 96) tEnd++;
      const tickLen = tEnd - i;
      const closeHit = findClosingBacktickRun(tickLen, tEnd);
      if (closeHit >= tEnd) {
        const paraBreak = findParaBreakFrom(tEnd);
        if (paraBreak < 0 || closeHit < paraBreak) {
          i = closeHit + tickLen;
          continue;
        }
      }
      i = tEnd;
      continue;
    }
    if (ch === 60 /* '<' */ && i + 1 < len) {
      const next = src.charCodeAt(i + 1);
      if (isAsciiAlpha(next) || next === 47 /* '/' */ || next === 33 /* '!' */ || next === 63 /* '?' */) {
        if (i > cursor) out.push(src.slice(cursor, i));
        out.push('&lt;');
        cursor = i + 1;
      }
    }
    i++;
  }

  if (cursor === 0 && markdown.length <= maxChars) return markdown;
  if (cursor < len) out.push(src.slice(cursor));
  if (markdown.length > maxChars) {
    // Also escape any `<` in the tail beyond `maxChars` without code-span tracking so >2MiB markdown never passes raw `<tag`
    out.push(markdown.slice(maxChars).replace(/<(?=[A-Za-z/!?])/g, '&lt;'));
  }
  return out.join('');
}

/** Escapes all ECMAScript RegExp metacharacters in an untrusted literal string (`M5`). */
export function escapeRegexLiteral(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

export const MAX_LINEAR_REGEX_LEN = 512;

export const MAX_LINEAR_REGEX_SUBJECT_LEN = 32_768;

export const linearRegexLru = new Map<string, RegExp | null>();

export function hasExcessiveBoundedRepetition(pattern: string, maxExpandedUnits = 256): boolean {
  let inClass = false;
  let classStart = -1;
  const groupCostStack: number[] = [0];
  for (let i = 0; i < pattern.length; i++) {
    const c = pattern[i]!;
    if (c === '\\') {
      i++;
      continue;
    }
    if (inClass) {
      const initial = i === classStart + 1 || (i === classStart + 2 && pattern[classStart + 1] === '^');
      if (c === ']' && !initial) inClass = false;
      continue;
    }
    if (c === '[') {
      inClass = true;
      classStart = i;
      groupCostStack[groupCostStack.length - 1]! += 1;
      continue;
    }
    if (c === '(') {
      groupCostStack.push(0);
      continue;
    }
    if (c === ')') {
      const innerCost = Math.max(1, groupCostStack.length > 1 ? groupCostStack.pop()! : 1);
      const bm = /^\{(\d+)(?:,(\d*))?\}/.exec(pattern.slice(i + 1));
      if (bm) {
        const minN = Number(bm[1]);
        const maxN = bm[2] === undefined ? minN : bm[2] === '' ? minN : Number(bm[2]);
        if (minN > 64 || maxN > 64) return true;
        const prod = innerCost * Math.max(1, maxN);
        if (prod > maxExpandedUnits) return true;
        groupCostStack[groupCostStack.length - 1]! += prod;
        i += bm[0].length;
      } else {
        groupCostStack[groupCostStack.length - 1]! += innerCost;
      }
      if (groupCostStack[groupCostStack.length - 1]! > maxExpandedUnits) return true;
      continue;
    }
    if (c === '{') {
      const bm = /^\{(\d+)(?:,(\d*))?\}/.exec(pattern.slice(i));
      if (bm) {
        const minN = Number(bm[1]);
        const maxN = bm[2] === undefined ? minN : bm[2] === '' ? minN : Number(bm[2]);
        if (minN > 64 || maxN > 64) return true;
        groupCostStack[groupCostStack.length - 1]! += Math.max(1, maxN);
        if (groupCostStack[groupCostStack.length - 1]! > maxExpandedUnits) return true;
        i += bm[0].length - 1;
        continue;
      }
    }
  }
  return false;
}

/**
 * Compiles a regular expression up to `512` chars using Google's `RE2JS` DFA/NFA engine (`O(N)` worst-case time,
 * `subject.length <= 32_768`, LRU-cached across calls, never invoking V8's backtracking `RegExp`).
 */
export function compileLinearRegex(pattern: string, flags = ''): RegExp | null {
  if (typeof pattern !== 'string' || !pattern || pattern.length > MAX_LINEAR_REGEX_LEN) return null;
  if (typeof flags !== 'string' || flags.length > 8) return null;

  const cacheKey = `${pattern}\u0000${flags}`;
  const cached = lruGet(linearRegexLru, cacheKey);
  if (cached.hit) return cached.value;

  if (/\\[1-9]|\\k<|\(\?<[=!]/i.test(pattern) || hasExcessiveBoundedRepetition(pattern, 256)) {
    lruSet(linearRegexLru, cacheKey, null);
    return null;
  }

  let effectivePattern = pattern;
  let effectiveFlags = flags;
  if (effectivePattern.startsWith('(?i)')) {
    effectivePattern = effectivePattern.slice(4);
    if (!effectivePattern) {
      lruSet(linearRegexLru, cacheKey, null);
      return null;
    }
    if (!effectiveFlags.includes('i')) effectiveFlags += 'i';
  }

  const seenFlags = new Set<string>();
  for (const f of effectiveFlags) {
    if (!'dgimsuy'.includes(f) || seenFlags.has(f)) {
      lruSet(linearRegexLru, cacheKey, null);
      return null;
    }
    seenFlags.add(f);
  }

  const built = buildRe2RegExp(pattern, effectivePattern, seenFlags, MAX_LINEAR_REGEX_SUBJECT_LEN);
  lruSet(linearRegexLru, cacheKey, built);
  return built;
}
