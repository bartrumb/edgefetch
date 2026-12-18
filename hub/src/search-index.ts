/**
 * `SEARCH` D1 FTS5 chunking, atomic page replacement, 7 GB warn / 9 GB stop capacity guard, `POST /v1/collections/:id/search`,
 * and `POST /v1/extract` (Tavily / Firecrawl `extract` parity) (`PR S7`).
 *
 * Security & D1 FTS5 Invariants:
 *  - User queries NEVER touch `MATCH` raw: `sanitizeFtsQuery()` extracts up to 12 Unicode alphanumeric terms (`"t1" OR "t2"`).
 *  - Page re-indexing runs `DELETE FROM chunks WHERE collection_id = ? AND page_id = ?` + `INSERT INTO chunks ...` inside
 *    one `db.batch()`, firing the `chunks_ad` + `chunks_ai` triggers atomically so stale search hits are never left behind.
 *  - Only verified documents (`isContentVerifiedInMetaD1 === true`) are indexed into `SEARCH` D1.
 */


import {
  getActiveRequestTracer,
  sanitizeUrlForSpan,
  type ActiveSpanHandle,
  type RequestTracer,
  type TraceContext,
} from './otel';
import { sanitizeFtsQuery, sanitizeStorageUserId, type ArtifactVisibility } from './storage';
import { callCoreWasm } from './wasm-bridge';

export const DEFAULT_CHUNK_CHARS = 1_500;
export const DEFAULT_CHUNK_OVERLAP = 150;
export const MAX_CHUNK_CHARS = 64_000; // Well under D1's 2 MB row limit
export const SEARCH_BATCH_INSERT_LIMIT = 45; // <= 46 statements per db.batch() including initial DELETE
export const WARN_SEARCH_DB_BYTES = 7 * 1024 * 1024 * 1024; // 7 GB warning threshold
export const MAX_SEARCH_DB_BYTES = 9 * 1024 * 1024 * 1024; // 9 GB hard stop for new indexing
export const COLLECTION_ID_RE = /^[A-Za-z0-9_.:-]{1,64}$/;
export const INTERNAL_COLLECTION_ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;

export { ensureD1ColumnIfMissing } from './d1-schema';

/**
 * Resolves a caller-supplied collection name into a tenant-isolated FTS5 `collection_id`:
 *  - Explicit `private:<targetUserId>:<name>` is allowed ONLY when `<targetUserId>` matches `userId` (`403` otherwise).
 *  - Non-owner users (`gh_<id>`) or `visibility === 'private'` automatically namespace `<name>` to `private:<userId>:<name>`.
 *  - Single-owner `userId === 'owner'` with `visibility === 'public'` preserves `<name>` unchanged for backward compatibility.
 */
export function resolveUserCollectionId(
  rawCollectionId: string,
  userId = 'owner',
  visibility: ArtifactVisibility = 'public',
): { ok: true; scopedId: string; displayId: string } | { ok: false; status: number; error: string; message: string } {
  const trimmed = rawCollectionId.trim();
  const safeUser = sanitizeStorageUserId(userId);
  if (trimmed.startsWith('private:')) {
    const m = /^private:([A-Za-z0-9_-]{1,64}):([A-Za-z0-9_.:-]{1,64})$/.exec(trimmed);
    if (!m) {
      return { ok: false, status: 400, error: 'invalid_collection_id', message: 'Invalid private collection identifier' };
    }
    if (m[1] !== safeUser) {
      return { ok: false, status: 403, error: 'forbidden_collection', message: 'Access to another user private collection is forbidden' };
    }
    const scopedId = `private:${safeUser}:${m[2]}`;
    return { ok: true, scopedId, displayId: trimmed };
  }
  if (!COLLECTION_ID_RE.test(trimmed)) {
    return { ok: false, status: 400, error: 'invalid_collection_id', message: 'Invalid collection identifier' };
  }
  if (safeUser !== 'owner' || visibility === 'private') {
    const scopedId = `private:${safeUser}:${trimmed}`;
    if (!INTERNAL_COLLECTION_ID_RE.test(scopedId)) {
      return { ok: false, status: 400, error: 'invalid_collection_id', message: 'Collection identifier exceeds maximum length' };
    }
    return { ok: true, scopedId, displayId: trimmed };
  }
  return { ok: true, scopedId: trimmed, displayId: trimmed };
}

export interface MarkdownChunk {
  ordinal: number;
  heading: string;
  text: string;
}

export interface SearchChunkHit {
  collectionId: string;
  pageId: string;
  documentId: string;
  ordinal: number;
  url: string;
  title: string;
  heading: string;
  snippet?: string;
  text: string;
  score: number;
  fetchedAt: number;
}

export type ReplacePageChunksResult =
  | {
      status: 'indexed';
      chunkCount: number;
      rowsWritten: number;
      dbSizeBytes: number;
      capacityWarning: boolean;
    }
  | {
      status: 'capacity_reached';
      error: 'search_capacity_reached';
      dbSizeBytes: number;
    };

export interface SearchIndex {
  replacePageChunks(params: {
    collectionId: string;
    documentId: string;
    pageId: string;
    url: string;
    title: string;
    markdown: string;
    fetchedAt: number;
  }): Promise<ReplacePageChunksResult>;

  searchCollection(params: {
    collectionId: string;
    query: string;
    limit?: number;
  }): Promise<SearchChunkHit[]>;
}

/** Shortens a title without cutting a character or an HTML entity in half. */
export function capExtractedTitleLength(title: string, maxChars: number): string {
  if (title.length <= maxChars) return title;
  let cut = maxChars;
  if (cut > 0) {
    const prevCode = title.charCodeAt(cut - 1);
    if (prevCode >= 0xd800 && prevCode <= 0xdbff) {
      cut--;
    }
  }
  const sliced = title
    .slice(0, cut)
    .replace(/&(?:#x[0-9a-fA-F]*|#\d*|[A-Za-z][A-Za-z0-9]*)?$/, '');
  return sliced.trim();
}

/**
 * Splits an oversized prose paragraph or list item into link-safe, inline-code-safe sentence units (`<= maxLen`)
 * so `chunkMarkdownForSearch` (`P6`) NEVER cuts inside `[anchor](https://...)` or `` `code` `` and never starts a
 * chunk mid-sentence with a lowercase continuation word or a dangling `](...)` tail.
 */
function splitOversizedBlockIntoSafeUnits(block: string, maxLen: number): Array<{ text: string; allowOverlap: boolean }> {
  const trimmed = block.trim();
  if (!trimmed) return [];
  if (trimmed.length <= maxLen) return [{ text: trimmed, allowOverlap: true }];

  // Step 1: Extract natural sentence spans while respecting inline `` `...` `` and `[...](...)` Markdown links.
  const sentences: string[] = [];
  let inCodeTicks = 0;
  let bracketDepth = 0;
  let linkParenDepth = 0;
  let sentStart = 0;
  const len = trimmed.length;

  for (let i = 0; i < len; i++) {
    const ch = trimmed[i]!;
    if (ch === '`') {
      let run = 1;
      while (i + run < len && trimmed[i + run] === '`') run++;
      if (inCodeTicks === 0) inCodeTicks = run;
      else if (run === inCodeTicks) inCodeTicks = 0;
      i += run - 1;
      continue;
    }
    if (inCodeTicks > 0) continue;

    if (linkParenDepth > 0) {
      if (ch === '(') linkParenDepth++;
      else if (ch === ')') linkParenDepth = Math.max(0, linkParenDepth - 1);
      continue;
    }
    if (ch === '[') {
      bracketDepth++;
      continue;
    }
    if (ch === ']' && bracketDepth > 0) {
      bracketDepth--;
      if (i + 1 < len && trimmed[i + 1] === '(') {
        linkParenDepth = 1;
        i++;
      }
      continue;
    }

    if (bracketDepth === 0 && (ch === '.' || ch === '!' || ch === '?')) {
      // Skip common abbreviations ("e.g.", "i.e.", "vs.", "Mr.", "Dr.", "St.", "U.S.") and decimal numbers ("3.14")
      if (ch === '.' && i > 0 && i + 1 < len && /\d/.test(trimmed[i - 1]!) && /\d/.test(trimmed[i + 1]!)) {
        continue;
      }
      const prevWord = trimmed.slice(Math.max(0, i - 5), i);
      if (ch === '.' && /(?:^|\s)(?:e\.g|i\.e|vs|mr|mrs|ms|dr|jr|sr|st|inc|ltd|co|corp|fig|no)$/i.test(prevWord)) {
        continue;
      }

      let after = i + 1;
      while (after < len && (trimmed[after] === '"' || trimmed[after] === "'" || trimmed[after] === '\u201d' || trimmed[after] === ')' || trimmed[after] === ']')) {
        after++;
      }
      if (after < len && /\s/.test(trimmed[after]!)) {
        let nextNonWs = after;
        while (nextNonWs < len && /\s/.test(trimmed[nextNonWs]!)) nextNonWs++;
        if (nextNonWs < len && /[\p{Lu}0-9#*`\[>-]/u.test(trimmed[nextNonWs]!)) {
          const piece = trimmed.slice(sentStart, after).trim();
          if (piece) sentences.push(piece);
          sentStart = nextNonWs;
          i = nextNonWs - 1;
        }
      }
    }
  }
  const tail = trimmed.slice(sentStart).trim();
  if (tail) sentences.push(tail);

  // Step 2: Pack sentences up to `maxLen`; if a single mega-sentence still exceeds `maxLen`, split at link-safe whitespace with `allowOverlap: false`.
  const units: Array<{ text: string; allowOverlap: boolean }> = [];
  for (const sent of sentences) {
    if (sent.length <= maxLen) {
      units.push({ text: sent, allowOverlap: true });
      continue;
    }
    // Split oversized single sentence only at whitespace outside `[...](...)` and `` `...` ``
    let pos = 0;
    while (pos < sent.length) {
      if (sent.length - pos <= maxLen) {
        const rem = sent.slice(pos).trim();
        if (rem) units.push({ text: rem, allowOverlap: false });
        break;
      }
      let bestWs = -1;
      let firstSafeWsAfter = -1;
      let cTicks = 0;
      let bDepth = 0;
      let pDepth = 0;
      const scanLimit = Math.min(sent.length, pos + maxLen + 240);
      for (let j = pos; j < scanLimit; j++) {
        const c = sent[j]!;
        if (c === '`') {
          let r = 1;
          while (j + r < scanLimit && sent[j + r] === '`') r++;
          if (cTicks === 0) cTicks = r;
          else if (r === cTicks) cTicks = 0;
          j += r - 1;
          continue;
        }
        if (cTicks > 0) continue;
        if (pDepth > 0) {
          if (c === '(') pDepth++;
          else if (c === ')') pDepth = Math.max(0, pDepth - 1);
          continue;
        }
        if (c === '[') {
          bDepth++;
          continue;
        }
        if (c === ']' && bDepth > 0) {
          bDepth--;
          if (j + 1 < scanLimit && sent[j + 1] === '(') {
            pDepth = 1;
            j++;
          }
          continue;
        }
        if (bDepth === 0 && pDepth === 0 && /\s/.test(c)) {
          if (j - pos <= maxLen) {
            bestWs = j;
          } else if (firstSafeWsAfter === -1) {
            firstSafeWsAfter = j;
            break;
          }
        }
      }
      const cut = bestWs > pos + Math.floor(maxLen * 0.25) ? bestWs : firstSafeWsAfter > pos ? firstSafeWsAfter : Math.min(sent.length, pos + maxLen);
      const sub = sent.slice(pos, cut).trim();
      if (sub) units.push({ text: sub, allowOverlap: false });
      pos = cut;
      while (pos < sent.length && /\s/.test(sent[pos]!)) pos++;
    }
  }
  return units;
}

interface AtomicMdUnit {
  text: string;
  sepBefore: ' ' | '\n' | '\n\n';
  allowOverlap: boolean;
}

function parseSectionIntoAtomicUnits(sectionBody: string, safeTarget: number): AtomicMdUnit[] {
  const lines = sectionBody.split('\n');
  const rawBlocks: Array<{ kind: 'heading' | 'fence' | 'table' | 'list' | 'quote' | 'para'; text: string; fenceHeader?: string; fenceClose?: string }> = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i]!;
    const trimmed = line.trim();
    if (!trimmed) {
      i++;
      continue;
    }

    // 1. Fenced code block
    const fm = /^(`{3,}|~{3,})(.*)$/.exec(trimmed);
    if (fm?.[1] && !(fm[1][0] === '`' && fm[2]!.includes('`'))) {
      const fChar = fm[1][0]!;
      const fLen = fm[1].length;
      const fLines = [line];
      i++;
      let closed = false;
      while (i < lines.length) {
        const cl = lines[i]!;
        fLines.push(cl);
        i++;
        const ct = cl.trim();
        const cm = /^(`{3,}|~{3,})\s*$/.exec(ct);
        if (cm?.[1] && cm[1][0] === fChar && cm[1].length >= fLen) {
          closed = true;
          break;
        }
      }
      const closeFence = fChar.repeat(fLen);
      if (!closed) fLines.push(closeFence);
      rawBlocks.push({ kind: 'fence', text: fLines.join('\n'), fenceHeader: trimmed, fenceClose: closeFence });
      continue;
    }

    // 2. Heading
    if (/^#{1,6}\s+/.test(trimmed)) {
      rawBlocks.push({ kind: 'heading', text: trimmed });
      i++;
      continue;
    }

    // 3. Markdown Table
    if (trimmed.startsWith('|')) {
      const tLines: string[] = [];
      while (i < lines.length && lines[i]!.trim().startsWith('|')) {
        tLines.push(lines[i]!);
        i++;
      }
      rawBlocks.push({ kind: 'table', text: tLines.join('\n') });
      continue;
    }

    // 4. List item (`- `, `* `, `+ `, `1. ` + indented continuation lines)
    if (/^(?:[-*+]|\d+[.)])\s+/.test(trimmed)) {
      const itemLines = [line];
      i++;
      while (i < lines.length) {
        const nl = lines[i]!;
        const nt = nl.trim();
        if (!nt) break;
        if (/^(?:[-*+]|\d+[.)])\s+/.test(nt) && !/^\s{2,}/.test(nl)) break;
        if (/^(?:#{1,6}\s+|`{3,}|~{3,}|\|)/.test(nt)) break;
        itemLines.push(nl);
        i++;
      }
      rawBlocks.push({ kind: 'list', text: itemLines.join('\n') });
      continue;
    }

    // 5. Blockquote
    if (trimmed.startsWith('>')) {
      const qLines: string[] = [];
      while (i < lines.length && lines[i]!.trim().startsWith('>')) {
        qLines.push(lines[i]!);
        i++;
      }
      rawBlocks.push({ kind: 'quote', text: qLines.join('\n') });
      continue;
    }

    // 6. Prose paragraph
    const pLines: string[] = [];
    while (i < lines.length) {
      const pl = lines[i]!;
      const pt = pl.trim();
      if (!pt) break;
      if (/^(?:#{1,6}\s+|`{3,}|~{3,}|\||>|(?:[-*+]|\d+[.)])\s+)/.test(pt)) break;
      pLines.push(pl);
      i++;
    }
    if (pLines.length > 0) {
      rawBlocks.push({ kind: 'para', text: pLines.join('\n') });
    } else {
      i++;
    }
  }

  const units: AtomicMdUnit[] = [];
  let prevKind: string | null = null;

  for (const b of rawBlocks) {
    const sepBefore: '\n' | '\n\n' = prevKind === 'list' && b.kind === 'list' ? '\n' : '\n\n';
    prevKind = b.kind;

    if (b.text.length <= safeTarget) {
      units.push({
        text: b.text,
        sepBefore,
        allowOverlap: b.kind === 'para' || b.kind === 'list' || b.kind === 'quote',
      });
      continue;
    }

    if (b.kind === 'fence') {
      const innerLines = b.text.split('\n');
      const openHdr = b.fenceHeader ?? '```';
      const closeHdr = b.fenceClose ?? '```';
      const bodyLines = innerLines.slice(1, innerLines.length - 1);
      const maxInner = Math.max(80, safeTarget - openHdr.length - closeHdr.length - 4);
      let curLines: string[] = [];
      let curLen = 0;
      for (const cl of bodyLines) {
        if (curLines.length > 0 && curLen + cl.length + 1 > maxInner) {
          units.push({ text: `${openHdr}\n${curLines.join('\n')}\n${closeHdr}`, sepBefore: '\n\n', allowOverlap: false });
          curLines = [];
          curLen = 0;
        }
        curLines.push(cl);
        curLen += cl.length + 1;
      }
      if (curLines.length > 0) {
        units.push({ text: `${openHdr}\n${curLines.join('\n')}\n${closeHdr}`, sepBefore: '\n\n', allowOverlap: false });
      }
      continue;
    }

    if (b.kind === 'table') {
      const tRows = b.text.split('\n');
      const hasHeader = tRows.length >= 2 && /^\|\s*[-:]+/.test(tRows[1]!.trim());
      const headerPrefix = hasHeader ? `${tRows[0]}\n${tRows[1]}` : '';
      const dataRows = hasHeader ? tRows.slice(2) : tRows;
      let curRows: string[] = headerPrefix ? [headerPrefix] : [];
      let curLen = headerPrefix.length;
      for (const r of dataRows) {
        if (curRows.length > (headerPrefix ? 1 : 0) && curLen + r.length + 1 > safeTarget) {
          units.push({ text: curRows.join('\n'), sepBefore: '\n\n', allowOverlap: false });
          curRows = headerPrefix ? [headerPrefix] : [];
          curLen = headerPrefix.length;
        }
        curRows.push(r);
        curLen += r.length + 1;
      }
      if (curRows.length > (headerPrefix ? 1 : 0)) {
        units.push({ text: curRows.join('\n'), sepBefore: '\n\n', allowOverlap: false });
      }
      continue;
    }

    const subUnits = splitOversizedBlockIntoSafeUnits(b.text, safeTarget);
    subUnits.forEach((su, idx) => {
      units.push({
        text: su.text,
        sepBefore: idx === 0 ? sepBefore : ' ',
        allowOverlap: su.allowOverlap,
      });
    });
  }

  return units;
}

/**
 * Splits extracted Markdown or text into ~1,500-character chunks on clean block & sentence boundaries (`P6`),
 * preserving Markdown `#`..`######` section headings on every chunk while guaranteeing that NO chunk ever cuts
 * inside `[anchor](url)` links or starts mid-sentence with a lowercase fragment or dangling `](...)` link tail.
 */
export function chunkMarkdownForSearch(
  markdown: string,
  targetChars = DEFAULT_CHUNK_CHARS,
  overlapChars = DEFAULT_CHUNK_OVERLAP,
): MarkdownChunk[] {
  const clean = markdown.replace(/\r\n/g, '\n').trim();
  if (!clean) return [];

  const safeTarget = Math.min(MAX_CHUNK_CHARS, Math.max(200, Math.floor(targetChars)));
  const safeOverlap = Math.min(Math.floor(safeTarget / 3), Math.max(0, Math.floor(overlapChars)));

  // Split into sections at Markdown headings first (ignoring `#` comments inside fenced code blocks) so every chunk knows its nearest heading.
  const lines = clean.split('\n');
  const sections: Array<{ heading: string; body: string }> = [];
  let currentHeading = '';
  let buf: string[] = [];
  let secFenceChar = '';
  let secFenceLen = 0;

  for (const line of lines) {
    const trimmedLine = line.trim();
    const fenceMatch = /^(`{3,}|~{3,})(.*)$/.exec(trimmedLine);
    if (fenceMatch?.[1] && !(!secFenceChar && fenceMatch[1][0] === '`' && fenceMatch[2]!.includes('`'))) {
      const ch = fenceMatch[1][0]!;
      const len = fenceMatch[1].length;
      if (!secFenceChar) {
        secFenceChar = ch;
        secFenceLen = len;
      } else if (ch === secFenceChar && len >= secFenceLen && /^[`~]+\s*$/.test(trimmedLine)) {
        secFenceChar = '';
        secFenceLen = 0;
      }
      buf.push(line);
      continue;
    }
    const hm = !secFenceChar ? /^(#{1,6})\s+(.+)$/.exec(trimmedLine) : null;
    if (hm) {
      if (buf.length > 0) {
        const body = buf.join('\n').trim();
        if (body) sections.push({ heading: currentHeading, body });
        buf = [];
      }
      currentHeading = hm[2]!.trim().slice(0, 200);
      buf.push(line);
    } else {
      buf.push(line);
    }
  }
  if (buf.length > 0) {
    let body = buf.join('\n').trim();
    if (secFenceChar && body) {
      body = `${body}\n${secFenceChar.repeat(secFenceLen)}`;
    }
    if (body) sections.push({ heading: currentHeading, body });
  }

  const chunks: MarkdownChunk[] = [];
  for (const sec of sections) {
    const text = sec.body;
    if (text.length <= safeTarget) {
      chunks.push({ ordinal: chunks.length, heading: sec.heading, text });
      continue;
    }

    const units = parseSectionIntoAtomicUnits(text, safeTarget);
    if (units.length === 0) continue;

    let curUnits: AtomicMdUnit[] = [];
    let curLen = 0;

    const renderUnits = (arr: AtomicMdUnit[]): string => {
      if (arr.length === 0) return '';
      let out = arr[0]!.text;
      for (let k = 1; k < arr.length; k++) {
        out += arr[k]!.sepBefore + arr[k]!.text;
      }
      return out.trim();
    };

    for (let uIdx = 0; uIdx < units.length; uIdx++) {
      const u = units[uIdx]!;
      const addedLen = curUnits.length === 0 ? u.text.length : u.sepBefore.length + u.text.length;

      // Never strand a lone section heading in its own tiny chunk before the first content block.
      const onlyHeadingSoFar = curUnits.length === 1 && /^#{1,6}\s+/.test(curUnits[0]!.text);

      if (curUnits.length > 0 && !onlyHeadingSoFar && curLen + addedLen > safeTarget) {
        const rendered = renderUnits(curUnits);
        if (rendered) {
          chunks.push({ ordinal: chunks.length, heading: sec.heading, text: rendered });
        }

        // Carry over trailing complete sentence/list/paragraph units (`allowOverlap === true`) up to `safeOverlap` chars!
        const overlapSeed: AtomicMdUnit[] = [];
        if (safeOverlap > 0) {
          let ovLen = 0;
          for (let back = curUnits.length - 1; back >= 0; back--) {
            const cand = curUnits[back]!;
            if (!cand.allowOverlap) break;
            const candCost = overlapSeed.length === 0 ? cand.text.length : cand.sepBefore.length + cand.text.length;
            if (ovLen + candCost > safeOverlap) break;
            overlapSeed.unshift(cand);
            ovLen += candCost;
          }
        }
        curUnits = [...overlapSeed];
        curLen = renderUnits(curUnits).length;
      }

      const nextAdded = curUnits.length === 0 ? u.text.length : u.sepBefore.length + u.text.length;
      curUnits.push(u);
      curLen += nextAdded;
    }

    if (curUnits.length > 0) {
      const rendered = renderUnits(curUnits);
      if (rendered) {
        chunks.push({ ordinal: chunks.length, heading: sec.heading, text: rendered });
      }
    }
  }

  return chunks;
}

function buildCompactQuerySnippet(text: string, queryTerms: readonly string[], maxLen = 200): string | undefined {
  const clean = text.replace(/\s+/g, ' ').trim();
  if (clean.length <= 280) return undefined;
  const lower = clean.toLowerCase();
  let bestIdx = -1;
  for (const term of queryTerms) {
    if (!term) continue;
    const idx = lower.indexOf(term.toLowerCase());
    if (idx !== -1 && (bestIdx === -1 || idx < bestIdx)) {
      bestIdx = idx;
    }
  }
  if (bestIdx === -1) {
    return `${clean.slice(0, maxLen - 3).trimEnd()}...`;
  }
  const half = Math.floor((maxLen - 6) / 2);
  let start = Math.max(0, bestIdx - half);
  if (start > 0) {
    const sp = clean.indexOf(' ', start);
    if (sp !== -1 && sp - start < 24) start = sp + 1;
  }
  let end = Math.min(clean.length, start + (maxLen - 6));
  if (end < clean.length) {
    const sp = clean.lastIndexOf(' ', end);
    if (sp > start + 40) end = sp;
  }
  const prefix = start > 0 ? '...' : '';
  const suffix = end < clean.length ? '...' : '';
  const slice = `${prefix}${clean.slice(start, end).trim()}${suffix}`;
  return slice.length > maxLen ? `${slice.slice(0, maxLen - 3).trimEnd()}...` : slice;
}

export class D1FtsSearchIndex implements SearchIndex {
  private lastKnownDbSizeBytes = 0;
  private readonly warnBytes: number;
  private readonly maxBytes: number;
  private readonly onCapacityWarning?: (sizeBytes: number) => Promise<void> | void;

  constructor(
    private readonly db: D1Database,
    options: {
      warnBytes?: number;
      maxBytes?: number;
      initialSizeBytes?: number;
      onCapacityWarning?: (sizeBytes: number) => Promise<void> | void;
    } = {},
  ) {
    this.warnBytes = options.warnBytes ?? WARN_SEARCH_DB_BYTES;
    this.maxBytes = options.maxBytes ?? MAX_SEARCH_DB_BYTES;
    this.lastKnownDbSizeBytes = options.initialSizeBytes ?? 0;
    this.onCapacityWarning = options.onCapacityWarning;
  }

  private async observeMeta(meta?: D1Meta): Promise<void> {
    const sizeAfter = (meta as { size_after?: number } | undefined)?.size_after;
    if (typeof sizeAfter === 'number' && Number.isFinite(sizeAfter) && sizeAfter >= 0) {
      this.lastKnownDbSizeBytes = sizeAfter;
      if (sizeAfter >= this.warnBytes && this.onCapacityWarning) {
        await this.onCapacityWarning(sizeAfter);
      }
    }
  }

  async replacePageChunks(params: {
    collectionId: string;
    documentId: string;
    pageId: string;
    url: string;
    title: string;
    markdown: string;
    fetchedAt: number;
    tracer?: RequestTracer | TraceContext;
  }): Promise<ReplacePageChunksResult> {
    const { collectionId, documentId, pageId, url, title, markdown, fetchedAt } = params;
    if (!INTERNAL_COLLECTION_ID_RE.test(collectionId)) {
      throw new Error(`invalid collectionId: ${collectionId}`);
    }

    const activeTracer = getActiveRequestTracer(params.tracer);
    const runReplace = async (span?: ActiveSpanHandle): Promise<ReplacePageChunksResult> => {
    // Probe current D1 database size via a lightweight no-op metadata read if unknown, and enforce the 9 GB stop ceiling.
    if (this.lastKnownDbSizeBytes === 0) {
      const probe = await this.db.prepare('SELECT 1 AS ok').run();
      await this.observeMeta(probe.meta);
    }
    if (this.lastKnownDbSizeBytes >= this.maxBytes) {
      span?.setAttribute('edgefetch.fts5.status', 'capacity_reached');
      span?.setAttribute('edgefetch.fts5.capacity_warning', true);
      return {
        status: 'capacity_reached',
        error: 'search_capacity_reached',
        dbSizeBytes: this.lastKnownDbSizeBytes,
      };
    }

    const chunks = chunkMarkdownForSearch(markdown);
    const safeTitle = capExtractedTitleLength(title, 300);

    // Batch 0 ALWAYS starts with `DELETE FROM chunks WHERE collection_id = ? AND page_id = ?` so old FTS tokens are purged atomically.
    const firstSlice = chunks.slice(0, SEARCH_BATCH_INSERT_LIMIT);
    const firstStmts: D1PreparedStatement[] = [
      this.db.prepare('DELETE FROM chunks WHERE collection_id = ? AND page_id = ?').bind(collectionId, pageId),
    ];
    for (const ch of firstSlice) {
      firstStmts.push(
        this.db
          .prepare(
            `INSERT INTO chunks (collection_id, document_id, page_id, ordinal, url, title, heading, text, fetched_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
          )
          .bind(collectionId, documentId, pageId, ch.ordinal, url, safeTitle, ch.heading, ch.text, fetchedAt),
      );
    }

    let rowsWritten = 0;
    const firstRes = await this.db.batch(firstStmts);
    for (const r of firstRes) {
      rowsWritten += r.meta?.rows_written ?? 0;
      await this.observeMeta(r.meta);
    }

    for (let offset = SEARCH_BATCH_INSERT_LIMIT; offset < chunks.length; offset += SEARCH_BATCH_INSERT_LIMIT) {
      if (this.lastKnownDbSizeBytes >= this.maxBytes) {
        span?.setAttribute('edgefetch.fts5.status', 'capacity_reached');
        span?.setAttribute('edgefetch.fts5.capacity_warning', true);
        return {
          status: 'capacity_reached',
          error: 'search_capacity_reached',
          dbSizeBytes: this.lastKnownDbSizeBytes,
        };
      }
      const slice = chunks.slice(offset, offset + SEARCH_BATCH_INSERT_LIMIT);
      const stmts = slice.map((ch) =>
        this.db
          .prepare(
            `INSERT INTO chunks (collection_id, document_id, page_id, ordinal, url, title, heading, text, fetched_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(collection_id, page_id, ordinal) DO UPDATE SET
               document_id = excluded.document_id,
               url = excluded.url,
               title = excluded.title,
               heading = excluded.heading,
               text = excluded.text,
               fetched_at = excluded.fetched_at`,
          )
          .bind(collectionId, documentId, pageId, ch.ordinal, url, safeTitle, ch.heading, ch.text, fetchedAt),
      );
      const res = await this.db.batch(stmts);
      for (const r of res) {
        rowsWritten += r.meta?.rows_written ?? 0;
        await this.observeMeta(r.meta);
      }
    }

    const capacityWarning = this.lastKnownDbSizeBytes >= this.warnBytes;
    span?.setAttribute('edgefetch.fts5.status', 'indexed');
    span?.setAttribute('edgefetch.fts5.chunk_count', chunks.length);
    span?.setAttribute('edgefetch.fts5.rows_written', rowsWritten);
    span?.setAttribute('edgefetch.fts5.capacity_warning', capacityWarning);
    return {
      status: 'indexed',
      chunkCount: chunks.length,
      rowsWritten,
      dbSizeBytes: this.lastKnownDbSizeBytes,
      capacityWarning,
    };
    };

    if (!activeTracer) return runReplace();
    return activeTracer.withSpan(
      'edgefetch.fts5.index',
      {
        kind: 3,
        attributes: {
          'db.system': 'sqlite',
          'db.operation': 'replace_page_chunks',
          'edgefetch.collection_id': collectionId,
          'url.full': sanitizeUrlForSpan(url),
        },
      },
      (span) => runReplace(span),
    );
  }

  async searchCollection(params: {
    collectionId: string;
    query: string;
    limit?: number;
    tracer?: RequestTracer | TraceContext;
  }): Promise<SearchChunkHit[]> {
    const { collectionId, query, limit = 10 } = params;
    if (!INTERNAL_COLLECTION_ID_RE.test(collectionId)) return [];
    const rawWords = typeof query === 'string' ? query.match(/[\p{L}\p{N}_]+/gu) ?? [] : [];
    const hasBooleanSyntaxChars = typeof query === 'string' && /[()"^*:]/.test(query);
    const cleanedWords = rawWords.filter((w) => {
      if (/^(?:AND|OR|NOT|NEAR)$/.test(w)) return false;
      if ((rawWords.length > 1 || hasBooleanSyntaxChars) && /^(?:and|or|not|near)$/i.test(w)) return false;
      return true;
    });
    const safeMatch = cleanedWords.length > 0 ? sanitizeFtsQuery(cleanedWords.join(' ')) : '';
    if (!safeMatch) return [];
    const queryTerms = [...safeMatch.matchAll(/"([^"]+)"/g)].map((m) => m[1]!.toLowerCase()).filter(Boolean);
    if (queryTerms.length === 0) return [];

    const safeLimit = Math.min(50, Math.max(1, Math.floor(limit)));
    const activeTracer = getActiveRequestTracer(params.tracer);
    const runSearch = async (span?: ActiveSpanHandle): Promise<SearchChunkHit[]> => {
    const rows = await this.db
      .prepare(
        `SELECT c.page_id,
                c.document_id,
                c.ordinal,
                c.url,
                c.title,
                c.heading,
                c.text,
                c.fetched_at,
                bm25(chunks_fts, 5.0, 2.0, 1.0) AS rank,
                snippet(chunks_fts, 2, '', '', '...', 32) AS snippet
         FROM chunks_fts
         JOIN chunks c ON c.id = chunks_fts.rowid
         WHERE chunks_fts MATCH ?
           AND c.collection_id = ?
         ORDER BY rank
         LIMIT ?`,
      )
      .bind(safeMatch, collectionId, safeLimit)
      .all<{
        page_id: string;
        document_id: string;
        ordinal: number;
        url: string;
        title: string;
        heading: string;
        text: string;
        fetched_at: number;
        rank: number;
        snippet: string;
      }>();

    await this.observeMeta(rows.meta);
    const rawRows = rows.results ?? [];
    if (rawRows.length === 0) {
      span?.setAttribute('edgefetch.fts5.hit_count', 0);
      span?.setAttribute('search.hit_count', 0);
      return [];
    }

    const rowTokens = rawRows.map((r) => {
      const rRec = r as Record<string, unknown>;
      const safeTitle = typeof r.title === 'string' ? r.title : '';
      const safeHeading = typeof r.heading === 'string' ? r.heading : typeof rRec.heading_path === 'string' ? rRec.heading_path : '';
      const safeText = typeof r.text === 'string' ? r.text : typeof rRec.content === 'string' ? rRec.content : '';
      const titleToks = safeTitle.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [];
      const headingToks = safeHeading.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [];
      const textToks = safeText.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [];
      const allToks = [...titleToks, ...headingToks, ...textToks];
      return { safeTitle, safeHeading, safeText, titleToks, headingToks, textToks, allToks };
    });

    const avgLen = Math.max(
      1,
      rowTokens.reduce((sum, rt) => sum + rt.allToks.length, 0) / Math.max(1, rowTokens.length),
    );
    const df = new Map<string, number>();
    for (const qt of queryTerms) {
      let c = 0;
      for (const rt of rowTokens) {
        if (rt.allToks.includes(qt)) c++;
      }
      df.set(qt, c);
    }

    const scoredCandidates: Array<{ hit: SearchChunkHit; rawRank: number }> = [];
    const k1 = 1.5;
    const b = 0.75;
    for (let i = 0; i < rawRows.length; i++) {
      const r = rawRows[i]!;
      const rt = rowTokens[i]!;
      const tfAll = new Map<string, number>();
      for (const tok of rt.allToks) tfAll.set(tok, (tfAll.get(tok) ?? 0) + 1);
      const titleSet = new Set(rt.titleToks);
      const headingSet = new Set(rt.headingToks);

      let matchedTerms = 0;
      let bm25Local = 0;
      for (const qt of queryTerms) {
        const freq = tfAll.get(qt) ?? 0;
        if (freq === 0) continue;
        matchedTerms++;
        const docFreq = df.get(qt) ?? 1;
        const idf = Math.log(1 + (rawRows.length - docFreq + 0.5) / (docFreq + 0.5) + 0.35);
        const tfNorm = (freq * (k1 + 1)) / (freq + k1 * (1 - b + (b * rt.allToks.length) / avgLen));
        const fieldBoost = (titleSet.has(qt) ? 1.55 : 1.0) * (headingSet.has(qt) ? 1.35 : 1.0);
        bm25Local += idf * tfNorm * fieldBoost;
      }
      if (matchedTerms === 0) continue;

      const coverageBoost = (matchedTerms / queryTerms.length) * 0.65;
      const ftsSignal = Number.isFinite(r.rank) && r.rank < 0 ? Math.min(4, Math.abs(r.rank) * 0.25) : 0;
      const densityBoost = Math.min(0.45, (matchedTerms / Math.sqrt(Math.max(8, rt.textToks.length))) * 0.5);
      const rawScore = Math.max(0.12, bm25Local + coverageBoost + ftsSignal + densityBoost);
      const roundedScore = Number(rawScore.toFixed(2));
      const compactSnippet = buildCompactQuerySnippet(rt.safeText, queryTerms, 200);

      scoredCandidates.push({
        rawRank: Number.isFinite(r.rank) ? r.rank : 0,
        hit: {
          collectionId,
          pageId: r.page_id,
          documentId: r.document_id,
          ordinal: r.ordinal,
          url: r.url,
          title: rt.safeTitle,
          heading: rt.safeHeading,
          ...(compactSnippet !== undefined ? { snippet: compactSnippet } : {}),
          text: rt.safeText,
          score: roundedScore,
          fetchedAt: r.fetched_at,
        },
      });
    }

    scoredCandidates.sort((a, b2) =>
      b2.hit.score !== a.hit.score
        ? b2.hit.score - a.hit.score
        : a.rawRank !== b2.rawRank
          ? a.rawRank - b2.rawRank
          : a.hit.ordinal - b2.hit.ordinal,
    );
    const hits = scoredCandidates.map((c) => c.hit);
    span?.setAttribute('edgefetch.fts5.hit_count', hits.length);
    span?.setAttribute('search.hit_count', hits.length);
    return hits;
    };

    if (!activeTracer) return runSearch();
    return activeTracer.withSpan(
      'edgefetch.search.fts5',
      {
        kind: 3,
        attributes: {
          'db.system': 'sqlite',
          'db.operation': 'search',
          'edgefetch.collection_id': collectionId,
          'search.collection_id': collectionId,
          'edgefetch.fts5.limit': safeLimit,
          'edgefetch.fts5.term_count': safeMatch.split(' OR ').length,
        },
      },
      (span) => runSearch(span),
    );
  }
}

function chunkBoilerplateMultiplier(text: string, heading = ''): number {
  const trimmed = text.trim();
  if (!trimmed) return 0.1;
  // P4: Down-weight EEO, disability accommodations, AI-in-hiring, and applicant privacy notices so they never outrank pay/role facts.
  if (callCoreWasm<{ boilerplate: boolean }>('jobs_is_legal_boilerplate', { text: trimmed, heading }).boilerplate) {
    return 0.18;
  }
  if (/was this (page )?helpful|all rights reserved|cookie preferences|privacy policy\s*\|\s*terms/i.test(trimmed)) {
    return 0.25;
  }
  if (/"@context"\s*:\s*"https?:\/\/schema\.org"/i.test(trimmed)) {
    return 0.2;
  }
  if (/^(?:on this page|table of contents|in this article|related resources|was this page helpful\??)$/i.test(heading.trim())) {
    return 0.35;
  }
  const withoutLinks = trimmed.replace(/\[([^\]]*)\]\([^)]+\)/g, ' ');
  const linkSyntaxChars = trimmed.length - withoutLinks.length;
  const linkRatio = linkSyntaxChars / Math.max(1, trimmed.length);
  const proseChars = withoutLinks.replace(/[#>*_`\-\s|]+/g, ' ').trim().length;
  if (linkRatio > 0.55 || (trimmed.length > 120 && proseChars < 50)) {
    return 0.25;
  }
  return 1.0;
}

/** In-memory BM25 chunk scorer used by `POST /v1/extract` to select top `chunksPerSource` passages for a `query`. */
export function rankChunksInMemory(
  chunks: MarkdownChunk[],
  query: string,
  topK: number,
): Array<MarkdownChunk & { score: number }> {
  const safeTopK = Math.max(1, Math.min(20, Math.floor(topK)));
  if (chunks.length === 0) return [];
  const terms = [...new Set((query.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? []).filter((t) => t.length >= 2))].slice(0, 12);
  if (terms.length === 0) {
    return chunks.slice(0, safeTopK).map((c) => ({ ...c, score: 1 }));
  }

  const tokenized: string[][] = chunks.map((c) => [...(`${c.heading} ${c.text}`.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? [])]);
  const avgLen = Math.max(1, tokenized.reduce((s, t) => s + t.length, 0) / tokenized.length);
  const df = new Map<string, number>();
  for (const q of terms) {
    let count = 0;
    for (const toks of tokenized) if (toks.includes(q)) count++;
    df.set(q, count);
  }

  const k1 = 1.5;
  const b = 0.75;
  const scored = chunks.map((chunk, idx) => {
    const toks = tokenized[idx]!;
    const tf = new Map<string, number>();
    for (const t of toks) tf.set(t, (tf.get(t) ?? 0) + 1);
    let rawScore = 0;
    for (const q of terms) {
      const f = tf.get(q) ?? 0;
      if (f === 0) continue;
      const n = df.get(q) ?? 0;
      const idf = Math.log(1 + (chunks.length - n + 0.5) / (n + 0.5));
      const norm = (f * (k1 + 1)) / (f + k1 * (1 - b + (b * toks.length) / avgLen));
      const headingBoost = chunk.heading.toLowerCase().includes(q) ? 1.35 : 1.0;
      rawScore += idf * norm * headingBoost;
    }
    rawScore *= chunkBoilerplateMultiplier(chunk.text, chunk.heading);
    return { ...chunk, score: Number(rawScore.toFixed(4)) };
  });

  scored.sort((a, b2) => (b2.score !== a.score ? b2.score - a.score : a.ordinal - b2.ordinal));
  return scored.slice(0, safeTopK);
}
