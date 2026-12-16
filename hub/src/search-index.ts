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
  clampMaxAgeMsByPolicy,
  resolveAdapterPolicyById,
  resolveAdapterPolicyForUrl,
} from './adapter-policy';
import {
  appendAdapterPackTrace,
  getActiveAdapterPackSeq,
  type PackEnvFlags,
} from './pack-verify';
import {
  buildKeyRequiredResponse,
  computeCallerApiKeysScopeHash,
  hasExplicitCallerApiKeys,
  isSameApiEndpointOriginAndPath,
  resolveOfficialApiKey,
  type ApiKeyVaultStore,
  type ResolveOfficialApiKeyResult,
} from './api-keys';
import {
  buildTwinHubRequestSpec,
  classifyWireErrorItemWaf,
  isFinalTwinChallenge,
  isTwinNotFoundAnswer,
  decodeWireItemBodyText,
  evaluateTwinResponseRedirect,
  executeKeyedTwinOfficialFetch,
  isTrustedTwinRedirectUrl,
  selectRawBodyForContentState,
} from './twin-transport';
import type { McpVaultStore } from './mcp-vault';
import {
  buildDetectOnlyErrorResponse,
  classifyDetectOnly,
  extractDetectOnlyJsonLdDoc,
  type DetectOnlyClassification,
} from './detect-only';
import { hasHtmlSiteAdapterForHost, resolveSiteExtractorTwin } from './extractors/registry';
import {
  checkUnboundedTwinEndpointGuard,
  resolveAndFetchPlatformCompanionTwin,
  type FetchBoundedTwinFn,
} from './extractors/twin-companions';
import {
  acquireIsolateByteBudget,
  isWasmInputBudgetExceededError,
  MAX_WASM_INPUT_BYTES,
} from './wasm-bridge';
import { distillCapturedJsonResponses } from './extractors/framework-hydration';
import { extractUniversalSchemaOrg } from './extractors/schema-org';
import {
  analyzeUrlRedirect,
  buildBlockedInfo,
  chunkJsonRecords,
  detectWorkdayRedirectStub,
  extractJobPostingJsonLd,
  formatJobPostingHeaderMarkdown,
  hasExecutableScriptTag,
  isJobLegalBoilerplateChunk,
  isThinScriptedPage,
  resolveAtsPreFetchSpec,
  type BlockedSuggestion,
  type RedirectAnalysis,
  type StructuredJobPosting,
} from './jobs';
import {
  DNS_NOT_FOUND_MESSAGE,
  HTML_PAGE_ACCEPT,
  isDnsNotFoundError,
  isSchemeDowngradeError,
  isSsrfBlockedError,
  resolveValidatedFinalUrl,
  SCHEME_DOWNGRADE_BLOCKED_INFO,
  scrubResolverIpFromError,
  SSRF_BLOCKED_INFO,
  validatePublicHttpsTargetUrl,
} from './overflow';
import {
  getActiveRequestTracer,
  sanitizeUrlForSpan,
  setActiveSpanAttribute,
  type ActiveSpanHandle,
  type RequestTracer,
  type TraceContext,
} from './otel';
import { extractRobotsBypassHostsFromTrace } from './robots-bypass';
import { sha256HexString } from './ingest';
import {
  cleanPdfMarkdown,
  decodeHtmlEntities,
  decodeMarkdownEntities,
  deleteOptionsScrapeCache,
  detectUnsupportedBinaryPayload,
  extractHtmlDocument,
  extractPdfTitle,
  formatDelimitedTableToMarkdown,
  formatFeedXmlToMarkdown,
  formatGitPatchToMarkdown,
  formatIcalendarToMarkdown,
  formatSourceCodeUrlToMarkdown,
  formatVcardToMarkdown,
  hashCallerCookies,
  lookupCachedScrape,
  lookupCompanionMdUrl,
  lookupOptionsScrapeCache,
  redactPiiText,
  sanitizeInlineHtmlInMarkdown,
  SCRAPE_PIPELINE_VERSION,
  tryParseJsonPayloadForScrape,
  writeOptionsScrapeCache,
} from './scrape';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasAnyCallerCookies,
  hasAnyCallerHeader,
  normalizeCallerHeadersRecord,
  normalizeVisibility,
  resolveAllowPageKeyTwins,
  sanitizeFtsQuery,
  sanitizeStorageUserId,
  type ArtifactRetention,
  type ArtifactVisibility,
  type OptionalStorageBindings,
} from './storage';
import {
  classifyContentState,
  classifyWafAndChallenge,
  isEligibleForWaybackFallback,
  recoverSsrHydrationContent,
  tryFetchWaybackSnapshot,
  type ContentState,
  type WafClassification,
} from './waf';
import {
  isEligibleForExternalSpaFallback,
  listConfiguredSpaFallbacks,
  normalizeSpaFallbackMode,
  robotsFetchViaNode,
  tryExternalSpaFallback,
  type SpaFallbackProvider,
} from './spa-fallback';

export const DEFAULT_CHUNK_CHARS = 1_500;
export const DEFAULT_CHUNK_OVERLAP = 150;
export const MAX_CHUNK_CHARS = 64_000; // Well under D1's 2 MB row limit
export const SEARCH_BATCH_INSERT_LIMIT = 45; // <= 46 statements per db.batch() including initial DELETE
export const WARN_SEARCH_DB_BYTES = 7 * 1024 * 1024 * 1024; // 7 GB warning threshold
export const MAX_SEARCH_DB_BYTES = 9 * 1024 * 1024 * 1024; // 9 GB hard stop for new indexing
export const COLLECTION_ID_RE = /^[A-Za-z0-9_.:-]{1,64}$/;
export const INTERNAL_COLLECTION_ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;

export { ensureD1ColumnIfMissing } from './d1-schema';

const searchDbSchemaVerified = new WeakSet<object>();

export function markSearchDbSchemaVerified(searchDb: D1Database): boolean {
  const key = searchDb as unknown as object;
  const already = searchDbSchemaVerified.has(key);
  searchDbSchemaVerified.add(key);
  return already;
}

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

/**
 * Strips YAML frontmatter (`---\n...\n---`) from origin-served `text/markdown` documents (e.g. Cloudflare "Markdown for
 * Agents") so extracted chunks don't waste tokens on metadata blocks, while preserving `title:` if present.
 */
const MAX_EXTRACTED_TITLE_CHARS = 1_024;
const MAX_EXTRACTED_TITLE_RAW_CHARS = 4_096;

export function capExtractedTitleLength(title: string, maxChars = MAX_EXTRACTED_TITLE_CHARS): string {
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

export function sanitizeExtractedTitle(rawTitle: string | undefined, finalUrl: string, redactPii: boolean): string | undefined {
  if (!rawTitle) return undefined;
  const stripTitleLinks = (s: string) =>
    s.replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\[([^\]]+)\]\([^)]*\)/g, '$1');
  const sanitizePass = (input: string): string => {
    const decoded = decodeHtmlEntities(input);
    const redacted = redactPii ? redactPiiText(decoded) : decoded;
    const stripped = stripTitleLinks(redacted);
    const cleaned = sanitizeInlineHtmlInMarkdown(stripped, finalUrl)
      .replace(/<(?=[A-Za-z/!?])/g, '&lt;')
      .replace(/\s+/g, ' ')
      .trim();
    return redactPii ? redactPiiText(cleaned) : cleaned;
  };
  let current =
    rawTitle.length > MAX_EXTRACTED_TITLE_RAW_CHARS ? rawTitle.slice(0, MAX_EXTRACTED_TITLE_RAW_CHARS) : rawTitle;
  for (let i = 0; i < 4; i++) {
    const next = sanitizePass(current);
    if (next === current) break;
    current = next;
  }
  const capped = capExtractedTitleLength(current, MAX_EXTRACTED_TITLE_CHARS);
  if (capped !== current) {
    current = capped;
    for (let i = 0; i < 2; i++) {
      const next = sanitizePass(current);
      if (next === current) break;
      current = next;
    }
    current = capExtractedTitleLength(current, MAX_EXTRACTED_TITLE_CHARS);
  }
  return current || undefined;
}

function sanitizeAndRedactExtractMarkdown(rawMd: string, finalUrl: string, redactPii: boolean): string {
  const preRedacted = redactPii ? redactPiiText(rawMd) : rawMd;
  const sanitized = sanitizeInlineHtmlInMarkdown(preRedacted, finalUrl).trim();
  if (!redactPii) return sanitized;
  const postRedacted = redactPiiText(sanitized);
  return postRedacted === sanitized ? sanitized : sanitizeInlineHtmlInMarkdown(postRedacted, finalUrl).trim();
}

export function stripYamlFrontmatter(md: string): { title?: string; body: string } {
  const normalized = md.replace(/\r\n/g, '\n');
  const m = /^---\n([\s\S]{1,4000}?)\n---(?:\n+|$)/.exec(normalized);
  if (!m) return { body: normalized };
  let title: string | undefined;
  for (const line of m[1]!.split('\n')) {
    const tm = /^title\s*:\s*(.+)$/i.exec(line.trim());
    if (tm?.[1]) {
      title = tm[1].trim().replace(/^(['"])([\s\S]*)\1$/, '$2').trim();
      break;
    }
  }
  return {
    ...(title ? { title } : {}),
    body: normalized.slice(m[0].length),
  };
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
export function bm25RankToScore(rank: number): number {
  if (!Number.isFinite(rank)) return 0;
  const clamped = Math.max(-50, Math.min(50, rank));
  return Number((1 / (1 + Math.exp(clamped))).toFixed(4));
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
  if (isJobLegalBoilerplateChunk(trimmed, heading)) {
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

export interface ExtractRequestPayload {
  urls?: unknown;
  query?: unknown;
  jsonFilter?: unknown;
  renderMode?: unknown;
  blockTrackers?: unknown;
  chunksPerSource?: unknown;
  includeRawContent?: unknown;
  include_raw_content?: unknown;
  maxAgeMs?: unknown;
  redactPii?: unknown;
  waybackFallback?: unknown;
  spaFallback?: unknown;
  noCache?: unknown;
  collectionId?: unknown;
  visibility?: unknown;
  headers?: unknown;
  allowPageKeyTwins?: unknown;
  apiKeys?: unknown;
  ephemeral?: boolean;
  respectRobots?: unknown;
  robots?: unknown;
  target?: unknown;
  site?: unknown;
}

function countExtractWords(s: string): number {
  return (s.trim().match(/[\p{L}\p{N}_'-]+/gu) ?? []).length;
}

export async function executeExtractCall(params: {
  payload: ExtractRequestPayload;
  env: OptionalStorageBindings;
  executeHubFetch: (
    target: 'auto' | 'agent',
    body: string,
    site?: string,
    source?: string,
    artifactRetention?: ArtifactRetention | 'off',
    hydrateInline?: boolean,
    collectionId?: string,
  ) => Promise<{ status: number; via: string; bodyText: string; retryAfter?: string }>;
  source?: string;
  selfHost?: string;
  userId?: string;
  now?: number;
  tracer?: RequestTracer | TraceContext;
  /**
   * Optional wall-clock budget for the whole call (used by `search` enrichment). Every node dispatch is capped to the
   * time remaining, and optional follow-up fetches (HTML retry, Workday stub, browser-auto render, external SPA
   * fallback) are skipped once too little is left. URLs that miss the budget come back as failed entries. Unset keeps
   * the standalone `extract` tool's unbounded behaviour.
   */
  budgetMs?: number;
  /**
   * Optional per-host fetch cap (used by `search` enrichment). Nodes fetch same-host URLs serially behind the per-host
   * politeness floor (~2-4 s per page), so the 3rd+ URL from one host rarely fits a search budget. In request order,
   * the first `maxFetchPerHost` URLs per host are fetched normally; later same-host URLs are served from the scrape
   * cache when fresh and otherwise returned as `failedResults` with `error: "host_fetch_cap"` without being fetched.
   */
  maxFetchPerHost?: number;
  apiKeyVaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
}): Promise<{ status: number; via: string; body: Record<string, unknown>; retryAfter?: string }> {
  const activeTracer = getActiveRequestTracer(params.tracer);
  const runExtract = async (): Promise<{ status: number; via: string; body: Record<string, unknown>; retryAfter?: string }> => {
  const {
    payload,
    env,
    executeHubFetch,
    source = 'extract',
    selfHost,
    userId = 'owner',
    now = Date.now(),
    apiKeyVaultStore,
    mcpVaultStore,
  } = params;
  const budgetMsNorm =
    typeof params.budgetMs === 'number' && Number.isFinite(params.budgetMs) && params.budgetMs > 0
      ? params.budgetMs
      : null;
  const budgetDeadlineAt = budgetMsNorm !== null ? Date.now() + budgetMsNorm : null;
  /** `capSecs` clamped to the budget left, rounded to the nearest whole second (never below 1; flooring dropped ~1 s after a few ms of setup), or `capSecs` when unbudgeted. */
  const budgetSecs = (capSecs: number): number =>
    budgetDeadlineAt === null ? capSecs : Math.max(1, Math.min(capSecs, Math.round((budgetDeadlineAt - Date.now()) / 1_000)));
  /** True when unbudgeted, or when at least `minSecs` of the budget remain for an optional follow-up fetch. */
  const hasBudgetFor = (minSecs: number): boolean =>
    budgetDeadlineAt === null || budgetDeadlineAt - Date.now() >= minSecs * 1_000;
  const hasCallerApiKeys = hasExplicitCallerApiKeys(payload, payload.headers);
  let visibility = normalizeVisibility(payload.visibility, payload.headers, {
    cookies: (payload as { cookies?: unknown }).cookies,
    preferMcp:
      (payload as { useConnectedMcp?: unknown }).useConnectedMcp === true ||
      (payload as { preferMcp?: unknown }).preferMcp === true,
    hasAuthContext: Boolean((payload as { auth?: unknown }).auth),
    hasApiKeys: hasCallerApiKeys,
    userId,
  });
  let isPrivateExtract = visibility === 'private' || sanitizeStorageUserId(userId) !== 'owner';
  const cookieRejection = findCallerCookieRejection(payload);
  if (cookieRejection.rejected) {
    return { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivateExtract) };
  }
  if (!Array.isArray(payload.urls) || payload.urls.length === 0 || payload.urls.length > 20) {
    return {
      status: 400,
      via: 'hub',
      body: {
        ok: false,
        ...(isPrivateExtract ? { visibility: 'private' as const } : {}),
        error: 'invalid_urls',
        message: 'urls must be an array of 1..20 public https:// URLs',
      },
    };
  }

  const normalizedUrls: string[] = [];
  const seenNormalizedUrls = new Set<string>();
  const detectOnlyRefusedByUrl = new Map<string, DetectOnlyClassification>();
  const detectOnlyJsonLdByUrl = new Map<string, DetectOnlyClassification>();
  for (const raw of payload.urls) {
    const check = validatePublicHttpsTargetUrl(raw, selfHost);
    if (!check.ok) {
      return {
        status: 400,
        via: 'hub',
        body: {
          ok: false,
          ...(isPrivateExtract ? { visibility: 'private' as const } : {}),
          error: 'invalid_urls',
          message: check.message,
        },
      };
    }
    const unboundedBlocked = checkUnboundedTwinEndpointGuard(check.url, check.normalized);
    if (unboundedBlocked) {
      return {
        ...unboundedBlocked,
        body: {
          ...unboundedBlocked.body,
          ...(isPrivateExtract ? { visibility: 'private' as const } : {}),
        },
      };
    }
    const detectOnlyHit = classifyDetectOnly(check.normalized);
    if (detectOnlyHit) {
      if (!detectOnlyHit.allowJsonLdFallback) {
        detectOnlyRefusedByUrl.set(check.normalized, detectOnlyHit);
      } else {
        detectOnlyJsonLdByUrl.set(check.normalized, detectOnlyHit);
      }
    }
    if (!seenNormalizedUrls.has(check.normalized)) {
      seenNormalizedUrls.add(check.normalized);
      normalizedUrls.push(check.normalized);
    }
  }
  if (normalizedUrls.length > 0 && detectOnlyRefusedByUrl.size === normalizedUrls.length) {
    const firstHit = detectOnlyRefusedByUrl.get(normalizedUrls[0]!)!;
    setActiveSpanAttribute('edgefetch.adapter_id', firstHit.adapter, activeTracer ?? undefined);
    return buildDetectOnlyErrorResponse(firstHit, isPrivateExtract);
  }
  const allowPageKeyTwins = resolveAllowPageKeyTwins(payload, env);
  const callerRespectRobots =
    typeof payload.respectRobots === 'boolean'
      ? payload.respectRobots
      : typeof payload.robots === 'boolean'
        ? payload.robots
        : true;

  const query = typeof payload.query === 'string' ? payload.query.trim() : '';
  const jsonFilterStr = typeof payload.jsonFilter === 'string' ? payload.jsonFilter.trim() : '';
  const rawRenderModeStr = typeof payload.renderMode === 'string' ? payload.renderMode.trim().toLowerCase() : '';
  const explicitRenderMode: 'always' | 'auto' | 'off' | undefined =
    rawRenderModeStr === 'always' || rawRenderModeStr === 'browser'
      ? 'always'
      : rawRenderModeStr === 'auto' || rawRenderModeStr === 'off'
        ? rawRenderModeStr
        : undefined;
  const effectiveRenderMode: 'always' | 'auto' | 'off' = explicitRenderMode ?? 'auto';

  const envRecord = env as unknown as Record<string, unknown>;
  const vaultMasterKey =
    typeof envRecord.API_KEY_VAULT_MASTER_KEY === 'string' && envRecord.API_KEY_VAULT_MASTER_KEY.trim()
      ? envRecord.API_KEY_VAULT_MASTER_KEY
      : typeof envRecord.VAULT_MASTER_KEY === 'string'
        ? envRecord.VAULT_MASTER_KEY
        : undefined;
  const resolvedKeyByUrl = new Map<
    string,
    {
      twin: NonNullable<ReturnType<typeof resolveSiteExtractorTwin>>;
      keyRes: Extract<ResolveOfficialApiKeyResult, { ok: true }>;
    }
  >();
  const keyRequiredByUrl = new Map<
    string,
    {
      twin: NonNullable<ReturnType<typeof resolveSiteExtractorTwin>>;
      keyRes: Extract<ResolveOfficialApiKeyResult, { ok: false }>;
    }
  >();
  const vaultErrorByUrl = new Map<
    string,
    {
      twin: NonNullable<ReturnType<typeof resolveSiteExtractorTwin>>;
      keyRes: Extract<ResolveOfficialApiKeyResult, { ok: false }>;
    }
  >();
  const keySkippedHtmlFallbackUrls = new Set<string>();
  const resolvedKeyScopes: string[] = [];

  for (const u of normalizedUrls) {
    if (detectOnlyRefusedByUrl.has(u) || detectOnlyJsonLdByUrl.has(u) || resolveAtsPreFetchSpec(u)) {
      continue;
    }
    const preTwin = resolveSiteExtractorTwin(u, { allowPageKeyTwins });
    if (preTwin?.authMode !== 'key') continue;
    if (effectiveRenderMode === 'always' && preTwin.id !== 'walmart') continue;
    const keyRes = await resolveOfficialApiKey({
      provider: preTwin.id,
      adapterId: preTwin.id,
      targetUrl: preTwin.fetchUrl,
      userId,
      vaultStore: apiKeyVaultStore,
      mcpVaultStore,
      vaultMasterKey,
      callerApiKeys: (payload as { apiKeys?: unknown }).apiKeys,
      callerHeaders: payload.headers,
      env: envRecord,
    });
    if (keyRes.ok) {
      if (keyRes.requiresPrivateVisibility) {
        visibility = 'private';
        isPrivateExtract = true;
      }
      resolvedKeyByUrl.set(u, { twin: preTwin, keyRes });
      resolvedKeyScopes.push(`${preTwin.id}:${keyRes.keyScope}`);
    } else if (keyRes.outcome === 'vault_error') {
      vaultErrorByUrl.set(u, { twin: preTwin, keyRes });
    } else if (isSameApiEndpointOriginAndPath(preTwin.fetchUrl, u) || preTwin.id === 'walmart') {
      keyRequiredByUrl.set(u, { twin: preTwin, keyRes });
    } else {
      keySkippedHtmlFallbackUrls.add(u);
    }
  }
  if (normalizedUrls.length > 0 && vaultErrorByUrl.size === normalizedUrls.length) {
    const firstVaultErr = vaultErrorByUrl.get(normalizedUrls[0]!)!;
    setActiveSpanAttribute('edgefetch.adapter_id', firstVaultErr.twin.id, activeTracer ?? undefined);
    return {
      status: firstVaultErr.keyRes.status,
      via: 'hub',
      body: {
        ok: false,
        success: false,
        outcome: firstVaultErr.keyRes.outcome,
        error: firstVaultErr.keyRes.error,
        adapter: firstVaultErr.keyRes.adapter,
        provider: firstVaultErr.keyRes.provider,
        message: firstVaultErr.keyRes.message,
        ...(isPrivateExtract ? { visibility: 'private' as const } : {}),
      },
    };
  }
  if (normalizedUrls.length > 0 && keyRequiredByUrl.size === normalizedUrls.length) {
    const firstKeyReq = keyRequiredByUrl.get(normalizedUrls[0]!)!;
    setActiveSpanAttribute('edgefetch.adapter_id', firstKeyReq.twin.id, activeTracer ?? undefined);
    return buildKeyRequiredResponse({
      adapter: firstKeyReq.twin.id,
      provider: firstKeyReq.keyRes.provider,
      envKeyName: firstKeyReq.keyRes.envKeyName,
      vaultProvider: firstKeyReq.keyRes.vaultProvider,
      message: firstKeyReq.keyRes.message,
      isPrivate: isPrivateExtract,
    });
  }
  const blockTrackersOpt = typeof payload.blockTrackers === 'boolean' ? payload.blockTrackers : undefined;
  const chunksPerSource =
    typeof payload.chunksPerSource === 'number' && Number.isFinite(payload.chunksPerSource)
      ? Math.min(10, Math.max(1, Math.floor(payload.chunksPerSource)))
      : 3;
  const maxAgeMs =
    typeof payload.maxAgeMs === 'number' && Number.isFinite(payload.maxAgeMs) ? Math.max(0, Math.floor(payload.maxAgeMs)) : 0;
  const redactPii = Boolean(payload.redactPii);
  const waybackFallback = Boolean(payload.waybackFallback);
  const spaFallbackMode = normalizeSpaFallbackMode(payload.spaFallback);
  const normalizedCallerHeaders = normalizeCallerHeadersRecord(payload.headers);
  const hasNormalizedCallerHeaders = Object.keys(normalizedCallerHeaders).length > 0;
  const hasCallerHeaders = hasNormalizedCallerHeaders || hasAnyCallerHeader(payload.headers);
  const callerSetsAccept = Object.keys(normalizedCallerHeaders).some((h) => h.toLowerCase() === 'accept');
  // Like `scrape`: a page whose site adapter parses HTML is requested as HTML. A site that negotiates Markdown would
  // otherwise answer with Markdown the adapter cannot read.
  const htmlAdapterAccept = (pageUrl: string): { accept?: string } =>
    !callerSetsAccept && hasHtmlSiteAdapterForHost(pageUrl) ? { accept: HTML_PAGE_ACCEPT } : {};
  const callerCookiesRaw = (payload as { cookies?: unknown }).cookies;
  const hasCallerCookies = hasAnyCallerCookies(callerCookiesRaw);
  const cookiesCacheHash = hasCallerCookies ? await hashCallerCookies(callerCookiesRaw) : undefined;
  const callerApiKeysScope = hasCallerApiKeys ? await computeCallerApiKeysScopeHash(payload, payload.headers) : undefined;
  const apiKeysScopeHash =
    resolvedKeyScopes.length > 0 || callerApiKeysScope
      ? resolvedKeyScopes.length > 0
        ? await sha256HexString(JSON.stringify({ caller: callerApiKeysScope ?? null, official: resolvedKeyScopes }))
        : callerApiKeysScope
      : undefined;
  const extractOptionsHash = await sha256HexString(
    JSON.stringify({
      v: SCRAPE_PIPELINE_VERSION,
      mode: 'extract',
      renderMode: rawRenderModeStr || effectiveRenderMode,
      ...(blockTrackersOpt === false ? { blockTrackers: false } : {}),
      redactPii,
      ...(jsonFilterStr ? { jsonFilter: jsonFilterStr } : {}),
      ...(cookiesCacheHash ? { cookies: cookiesCacheHash } : {}),
      ...(!allowPageKeyTwins ? { allowPageKeyTwins: false } : {}),
      ...(apiKeysScopeHash ? { keyScope: apiKeysScopeHash } : {}),
    }),
  );
  let collectionId: string | undefined;
  if (typeof payload.collectionId === 'string' && payload.collectionId.trim()) {
    const resolvedColl = resolveUserCollectionId(payload.collectionId, userId, visibility);
    if (!resolvedColl.ok) {
      return {
        status: resolvedColl.status,
        via: 'hub',
        body: {
          ok: false,
          ...(isPrivateExtract ? { visibility: 'private' as const } : {}),
          error: resolvedColl.error,
          message: 'Invalid or unauthorized collectionId',
        },
      };
    }
    collectionId = resolvedColl.scopedId;
  }
  const target: 'auto' | 'agent' =
    payload.target === 'agent' ? 'agent' : 'auto';
  const site = typeof payload.site === 'string' && payload.site.trim() ? payload.site.trim() : undefined;

  const htmlFragToMd = (frag: string, fragBase?: string) => {
    const sub = extractHtmlDocument(frag, { baseUrl: fragBase, onlyMainContent: false, redactPii });
    return { markdown: sub.markdown, links: sub.links };
  };

  const byUrl = new Map<
    string,
    {
      url: string;
      finalUrl?: string;
      redirectInfo?: RedirectAnalysis;
      status: number;
      cached: boolean;
      title?: string;
      extractorId?: string;
      markdown?: string;
      jobPosting?: StructuredJobPosting;
      contentState?: ContentState;
      contentSource?: 'meta-description' | 'ssr-hydration' | 'wayback';
      waybackSnapshotUrl?: string;
      waybackTimestamp?: string;
      renderedVia?: 'browser' | 'browser-auto' | SpaFallbackProvider;
      preChunkedRecords?: MarkdownChunk[];
      recordCount?: number;
      totalRecords?: number;
      failedReason?: string;
      retryable?: boolean;
      errorMessage?: string;
      waf?: WafClassification;
      blocked?: BlockedSuggestion | Record<string, unknown>;
      truncated?: boolean;
      fetchCompletedAt?: number;
      trace?: Array<Record<string, unknown>>;
    }
  >();

  const toFetch: Array<{ idx: number; url: string }> = [];
  const fetchCapPerHost =
    typeof params.maxFetchPerHost === 'number' && Number.isFinite(params.maxFetchPerHost) && params.maxFetchPerHost >= 1
      ? Math.floor(params.maxFetchPerHost)
      : null;
  const fetchesQueuedByHost = new Map<string, number>();
  for (let i = 0; i < normalizedUrls.length; i++) {
    const u = normalizedUrls[i]!;
    const refusedDetectOnly = detectOnlyRefusedByUrl.get(u);
    if (refusedDetectOnly) {
      setActiveSpanAttribute('edgefetch.adapter_id', refusedDetectOnly.adapter, activeTracer ?? undefined);
      byUrl.set(u, {
        url: u,
        status: 422,
        cached: false,
        failedReason: 'detect_only',
        retryable: false,
        errorMessage: refusedDetectOnly.guidance,
      });
      continue;
    }
    const vaultErrEntry = vaultErrorByUrl.get(u);
    if (vaultErrEntry) {
      setActiveSpanAttribute('edgefetch.adapter_id', vaultErrEntry.twin.id, activeTracer ?? undefined);
      byUrl.set(u, {
        url: u,
        status: vaultErrEntry.keyRes.status,
        cached: false,
        failedReason: vaultErrEntry.keyRes.error,
        retryable: false,
        errorMessage: vaultErrEntry.keyRes.message,
      });
      continue;
    }
    const keyRequiredEntry = keyRequiredByUrl.get(u);
    if (keyRequiredEntry) {
      setActiveSpanAttribute('edgefetch.adapter_id', keyRequiredEntry.twin.id, activeTracer ?? undefined);
      byUrl.set(u, {
        url: u,
        status: 422,
        cached: false,
        failedReason: 'key_required',
        retryable: false,
        errorMessage: keyRequiredEntry.keyRes.message,
      });
      continue;
    }
    const preTwinForUrl = !detectOnlyJsonLdByUrl.has(u)
      ? resolveSiteExtractorTwin(u, { allowPageKeyTwins })
      : null;
    const urlMaxAgeMs = clampMaxAgeMsByPolicy(maxAgeMs, u, preTwinForUrl?.id);
    if (isPrivateExtract && Boolean(payload.noCache) && payload.ephemeral !== true && env.ARTIFACTS && !hasCallerHeaders) {
      await deleteOptionsScrapeCache({
        bucket: env.ARTIFACTS,
        isPrivate: true,
        userId,
        url: u,
        optionsHash: extractOptionsHash,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
      }).catch(() => undefined);
    }
    if (
      callerRespectRobots &&
      isPrivateExtract &&
      urlMaxAgeMs > 0 &&
      !payload.noCache &&
      !hasCallerHeaders &&
      env.ARTIFACTS
    ) {
      const cacheStartMs = Date.now();
      const hit = await lookupOptionsScrapeCache({
        bucket: env.ARTIFACTS,
        isPrivate: true,
        userId,
        url: u,
        optionsHash: extractOptionsHash,
        maxAgeMs: urlMaxAgeMs,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        now,
      });
      if (hit) {
        if (activeTracer) {
          const cacheSpan = activeTracer.startSpan('cache:r2-d1', {
            kind: 1,
            startTimeMs: cacheStartMs,
            attributes: {
              'cache.hit': true,
              'cache.tier': 'private-r2',
              'cache.revalidated': false,
              'url.full': sanitizeUrlForSpan(u),
              'http.response.status_code': hit.status,
              'edgefetch.pipeline_version': hit.pipelineVersion,
            },
          });
          cacheSpan.setStatus(true);
          cacheSpan.end();
        }
        const effectiveHitBase = hit.finalUrl || u;
        const strippedCached = stripYamlFrontmatter(hit.markdown);
        const cleanCachedMd = sanitizeInlineHtmlInMarkdown(decodeMarkdownEntities(strippedCached.body), effectiveHitBase);
        const validContentState: ContentState | undefined =
          hit.contentState === 'active' ||
          hit.contentState === 'closed_posting' ||
          hit.contentState === 'soft_404' ||
          hit.contentState === 'login_wall' ||
          hit.contentState === 'empty_shell' ||
          hit.contentState === 'temporarily_unavailable'
            ? hit.contentState
            : undefined;
        const validRenderedVia: 'browser' | 'browser-auto' | SpaFallbackProvider | undefined =
          hit.renderedVia === 'browser' ||
          hit.renderedVia === 'browser-auto' ||
          hit.renderedVia === 'crawl4ai' ||
          hit.renderedVia === 'firecrawl'
            ? hit.renderedVia
            : undefined;
        byUrl.set(u, {
          url: u,
          ...(hit.finalUrl ? { finalUrl: hit.finalUrl } : {}),
          ...(hit.finalUrl && hit.finalUrl !== u ? { redirectInfo: analyzeUrlRedirect(u, hit.finalUrl) } : {}),
          status: hit.status,
          cached: true,
          ...(hit.title || strippedCached.title ? { title: hit.title || strippedCached.title } : {}),
          ...(validContentState ? { contentState: validContentState } : {}),
          ...(validRenderedVia ? { renderedVia: validRenderedVia } : {}),
          markdown: redactPii ? redactPiiText(cleanCachedMd) : cleanCachedMd,
        });
        continue;
      }
    } else if (
      callerRespectRobots &&
      !isPrivateExtract &&
      urlMaxAgeMs > 0 &&
      !payload.noCache &&
      blockTrackersOpt !== false &&
      (!explicitRenderMode || explicitRenderMode === 'auto') &&
      !jsonFilterStr &&
      !hasCallerHeaders &&
      !hasCallerCookies &&
      !hasCallerApiKeys &&
      !resolvedKeyByUrl.has(u) &&
      (!allowPageKeyTwins || !(preTwinForUrl && (preTwinForUrl.requiresPageKeyOptIn || preTwinForUrl.authMode === 'page-key'))) &&
      env.ARTIFACTS &&
      env.META
    ) {
      const cacheStartMs = Date.now();
      const hit = await lookupCachedScrape({
        bucket: env.ARTIFACTS,
        metaDb: env.META,
        url: u,
        maxAgeMs: urlMaxAgeMs,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        now,
        allowPageKeyTwins,
        ...(selfHost ? { selfHost } : {}),
      });
      if (hit) {
        if (activeTracer) {
          const cacheSpan = activeTracer.startSpan('cache:r2-d1', {
            kind: 1,
            startTimeMs: cacheStartMs,
            attributes: {
              'cache.hit': true,
              'cache.tier': 'r2-d1',
              'cache.revalidated': false,
              'url.full': sanitizeUrlForSpan(u),
              'http.response.status_code': hit.status,
              'edgefetch.pipeline_version': hit.pipelineVersion,
            },
          });
          cacheSpan.setStatus(true);
          cacheSpan.end();
        }
        const strippedCached = stripYamlFrontmatter(hit.markdown);
        const cleanCachedMd = sanitizeInlineHtmlInMarkdown(decodeMarkdownEntities(strippedCached.body), u);
        byUrl.set(u, {
          url: u,
          status: hit.status,
          cached: true,
          ...(hit.title || strippedCached.title ? { title: hit.title || strippedCached.title } : {}),
          markdown: redactPii ? redactPiiText(cleanCachedMd) : cleanCachedMd,
        });
        continue;
      }
    }
    if (fetchCapPerHost !== null) {
      let capHost = u;
      try {
        capHost = new URL(u).hostname.toLowerCase();
      } catch {
        // keep the raw URL as its own bucket
      }
      const queued = fetchesQueuedByHost.get(capHost) ?? 0;
      if (queued >= fetchCapPerHost) {
        byUrl.set(u, {
          url: u,
          status: 0,
          cached: false,
          failedReason: 'host_fetch_cap',
          retryable: true,
          errorMessage: `Skipped: already fetching ${fetchCapPerHost} page(s) from ${capHost} in this batch (per-host politeness keeps same-host fetches serial).`,
        });
        continue;
      }
      fetchesQueuedByHost.set(capHost, queued + 1);
    }
    toFetch.push({ idx: i, url: u });
  }

  const traceByUrl = new Map<string, Array<Record<string, unknown>>>();
  let via = isPrivateExtract ? 'cache:private-r2' : 'cache:r2-d1';
  if (toFetch.length === 0 && activeTracer) {
    setActiveSpanAttribute('edgefetch.via', via, activeTracer);
    setActiveSpanAttribute('edgefetch.cached', true, activeTracer);
  }
  if (toFetch.length > 0) {
    const isEphemeral = Boolean(payload.ephemeral) && !collectionId;
    const hasShortCacheTtlCap = toFetch.some((item) => {
      const pol = resolveAdapterPolicyForUrl(item.url);
      if (pol.maxCacheTtlMs && pol.maxCacheTtlMs <= 86_400_000) return true;
      const twin = !detectOnlyJsonLdByUrl.has(item.url)
        ? resolveSiteExtractorTwin(item.url, { allowPageKeyTwins })
        : null;
      if (twin?.id) {
        const twinPol = resolveAdapterPolicyById(twin.id);
        if (twinPol.maxCacheTtlMs && twinPol.maxCacheTtlMs <= 86_400_000) return true;
      }
      return false;
    });
    const retentionMode: ArtifactRetention | 'off' | undefined =
      isEphemeral || isPrivateExtract || !callerRespectRobots
        ? 'off'
        : env.ARTIFACTS && env.META && blockTrackersOpt !== false && !hasShortCacheTtlCap
          ? 'stored'
          : env.ARTIFACTS
            ? 'transient'
            : undefined;

    const atsByIdx = new Map<number, NonNullable<ReturnType<typeof resolveAtsPreFetchSpec>>>();
    const twinByIdx = new Map<number, NonNullable<ReturnType<typeof resolveSiteExtractorTwin>>>();
    const companionByIdx = new Map<number, string>();
    const pageKeyPrecheckedPageItems = new Map<number, Record<string, unknown>>();
    const pageKeyBlockedIndices = new Set<number>();
    const keyedTwinFetches: Array<{
      idx: number;
      url: string;
      twin: NonNullable<ReturnType<typeof resolveSiteExtractorTwin>>;
      keyRes: Extract<ResolveOfficialApiKeyResult, { ok: true }>;
    }> = [];
    const keyFetchDirectErrorByIdx = new Map<
      number,
      { adapterId: string; status: number; error: string; message: string }
    >();

    const initialRequests: Array<Record<string, unknown> | null> = toFetch.map((item) => {
      const isJsonLdOnlyItem = detectOnlyJsonLdByUrl.has(item.url);
      const itemPolicy = resolveAdapterPolicyForUrl(item.url);
      // P1 & P2: Route Ashby, Workday CXS (`GET` & `POST`), Greenhouse, and Lever URLs directly to their structured APIs!
      const ats = callerRespectRobots && !isJsonLdOnlyItem ? resolveAtsPreFetchSpec(item.url) : null;
      if (ats) {
        atsByIdx.set(item.idx, ats);
        return {
          id: `ext-${item.idx + 1}`,
          url: ats.fetchUrl,
          method: ats.method,
          ...(ats.requestBody ? { requestBody: ats.requestBody } : {}),
          ...(ats.contentType ? { contentType: ats.contentType } : {}),
          kind: ats.kind,
          accept: ats.accept,
          maxBytes: MAX_WASM_INPUT_BYTES,
        };
      }
      const twinCandidate =
        callerRespectRobots && !isJsonLdOnlyItem && !keySkippedHtmlFallbackUrls.has(item.url)
          ? resolveSiteExtractorTwin(item.url, { allowPageKeyTwins })
          : null;
      const twin =
        twinCandidate && (effectiveRenderMode !== 'always' || twinCandidate.id === 'walmart')
          ? twinCandidate
          : null;
      if (twin) {
        if (twin.authMode === 'key') {
          const resolvedKey = resolvedKeyByUrl.get(item.url);
          if (resolvedKey) {
            twinByIdx.set(item.idx, twin);
            keyedTwinFetches.push({ idx: item.idx, url: item.url, twin, keyRes: resolvedKey.keyRes });
            return null;
          }
          const reqKeyErr = keyRequiredByUrl.get(item.url);
          if (reqKeyErr) {
            keyFetchDirectErrorByIdx.set(item.idx, {
              adapterId: twin.id,
              status: 422,
              error: 'key_required',
              message: reqKeyErr.keyRes.message,
            });
            return null;
          }
          // Unconfigured HTML->API twin: fall through cleanly to companion/HTML scrape.
        } else {
          twinByIdx.set(item.idx, twin);
          return buildTwinHubRequestSpec({
            requestId: `ext-${item.idx + 1}`,
            twin,
            fallbackUaProfile: itemPolicy.userAgentProfile,
            includeExplicitMaxBytes: true,
          });
        }
      }
      const companionMd =
        callerRespectRobots && !isJsonLdOnlyItem && effectiveRenderMode !== 'always'
          ? lookupCompanionMdUrl(item.url, now)
          : undefined;
      if (companionMd) {
        companionByIdx.set(item.idx, companionMd);
        return {
          id: `ext-${item.idx + 1}`,
          url: companionMd,
          kind: 'text',
          accept: 'text/markdown',
          ...(hasNormalizedCallerHeaders ? { headers: normalizedCallerHeaders } : {}),
        };
      }
      const itemRenderAlways = !isJsonLdOnlyItem && explicitRenderMode === 'always';
      return {
        id: `ext-${item.idx + 1}`,
        url: item.url,
        kind: itemRenderAlways ? 'render' : 'scrape',
        ...(itemRenderAlways ? {} : htmlAdapterAccept(item.url)),
        renderMode: itemRenderAlways ? 'always' : 'off',
        ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
        ...(itemPolicy.userAgentProfile ? { userAgentProfile: itemPolicy.userAgentProfile } : {}),
        ...(itemPolicy.minIntervalMs ? { minIntervalMs: itemPolicy.minIntervalMs } : {}),
        ...(itemPolicy.maxFetchBytes ? { maxBytes: itemPolicy.maxFetchBytes } : {}),
        ...(itemPolicy.allowTruncatedStream ? { allowTruncatedStream: true } : {}),
        ...(hasNormalizedCallerHeaders ? { headers: normalizedCallerHeaders } : {}),
        formats: ['markdown'],
        onlyMainContent: true,
        discoverLlms: false,
        redactPii,
      };
    });

    // Dual robots.txt check for resolved `page-key` twins BEFORE hitting the twin endpoint.
    const pageKeyPrecheckTargets = toFetch.filter((item) => {
      const twin = twinByIdx.get(item.idx);
      return Boolean(twin && (twin.requiresPageKeyOptIn || twin.authMode === 'page-key') && twin.fetchUrl !== item.url);
    });
    if (pageKeyPrecheckTargets.length > 0) {
      const precheckCall = {
        maxSeconds: budgetSecs(isEphemeral ? 25 : 40),
        options: {
          includeBody: true,
          respectRobots: true,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          discoverLlms: false,
          concurrency: 4,
          pauseMs: isEphemeral ? 500 : 800,
          pauseJitterMs: isEphemeral ? 150 : 200,
        },
        requests: pageKeyPrecheckTargets.map((item) => {
          const itemPolicy = resolveAdapterPolicyForUrl(item.url);
          return {
            id: `ext-pagecheck-${item.idx + 1}`,
            url: item.url,
            kind: 'scrape',
            ...htmlAdapterAccept(item.url),
            renderMode: 'off',
            ...(itemPolicy.userAgentProfile ? { userAgentProfile: itemPolicy.userAgentProfile } : {}),
            ...(itemPolicy.minIntervalMs ? { minIntervalMs: itemPolicy.minIntervalMs } : {}),
            ...(hasNormalizedCallerHeaders ? { headers: normalizedCallerHeaders } : {}),
            formats: ['markdown'],
            onlyMainContent: true,
            discoverLlms: false,
            redactPii,
          };
        }),
      };
      const precheckOut = await executeHubFetch(
        target,
        JSON.stringify(precheckCall),
        site,
        `${source}:page-key-robots`,
        retentionMode,
        isPrivateExtract ? true : !isEphemeral,
        isPrivateExtract ? undefined : collectionId,
      );
      if (precheckOut.status === 200) {
        const parsedPre = JSON.parse(precheckOut.bodyText) as { results?: Array<Record<string, unknown>> };
        const preById = new Map<string, Record<string, unknown>>();
        for (const r of parsedPre.results ?? []) {
          if (typeof r.id === 'string') preById.set(r.id, r);
        }
        for (const item of pageKeyPrecheckTargets) {
          const pItem = preById.get(`ext-pagecheck-${item.idx + 1}`);
          if (pItem) {
            pageKeyPrecheckedPageItems.set(item.idx, { ...pItem, id: `ext-${item.idx + 1}` });
          }
          if (!pItem || pItem.outcome !== 'ok') {
            pageKeyBlockedIndices.add(item.idx);
            twinByIdx.delete(item.idx);
          }
        }
      } else {
        for (const item of pageKeyPrecheckTargets) {
          pageKeyBlockedIndices.add(item.idx);
          twinByIdx.delete(item.idx);
        }
      }
    }

    const filteredRequests = initialRequests.filter(
      (req, idxPos): req is Record<string, unknown> => req !== null && !pageKeyBlockedIndices.has(toFetch[idxPos]!.idx),
    );
    const call = {
      maxSeconds: budgetSecs(isEphemeral ? 35 : 110),
      options: {
        includeBody: true,
        respectRobots: callerRespectRobots,
        maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
        discoverLlms: false,
        concurrency: 4,
        pauseMs: isEphemeral ? 500 : 800,
        pauseJitterMs: isEphemeral ? 150 : 200,
      },
      requests: filteredRequests,
    };
    const [fetchOut, keyedResults] = await Promise.all([
      filteredRequests.length > 0
        ? executeHubFetch(
            target,
            JSON.stringify(call),
            site,
            source,
            retentionMode,
            isPrivateExtract ? true : !isEphemeral,
            isPrivateExtract ? undefined : collectionId,
          )
        : Promise.resolve<{ status: number; via: string; bodyText: string; retryAfter?: string }>({
            status: 200,
            via: 'hub',
            bodyText: JSON.stringify({ results: [] }),
          }),
      Promise.all(
        keyedTwinFetches.map(async (kf) => ({
          kf,
          keyOut: await executeKeyedTwinOfficialFetch({
            twin: kf.twin,
            requestedUrl: kf.url,
            apiKey: kf.keyRes.apiKey,
            callerApiKeys: (payload as { apiKeys?: unknown }).apiKeys,
            callerHeaders: payload.headers,
            env: envRecord,
            fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH,
            selfHost,
            nowMs: now,
          }),
        })),
      ),
    ]);
    const mainFetchCompletedAt = params.now ?? Date.now();
    via = filteredRequests.length > 0 ? fetchOut.via : keyedResults.length > 0 ? 'hub:official-api' : fetchOut.via;
    let batchHubErrCode: unknown;
    const resMap = new Map<string, Record<string, unknown>>();
    if (fetchOut.status !== 200) {
      let errBody: Record<string, unknown> = { ok: false, error: 'extract_failed' };
      try {
        errBody = { ok: false, ...(JSON.parse(fetchOut.bodyText) as Record<string, unknown>) };
      } catch {
        // ignore
      }
      batchHubErrCode = errBody.error;
      const canSpaRescue =
        listConfiguredSpaFallbacks(env).length > 0 &&
        isEligibleForExternalSpaFallback({
          mode: spaFallbackMode,
          status: fetchOut.status,
          errorCode: batchHubErrCode,
          problem: typeof errBody.message === 'string' ? errBody.message : '',
        });
      if (!canSpaRescue) {
        return {
          status: fetchOut.status,
          via,
          ...(fetchOut.status === 429 && fetchOut.retryAfter ? { retryAfter: fetchOut.retryAfter } : {}),
          body: { ...errBody, ...(isPrivateExtract ? { visibility: 'private' as const } : {}) },
        };
      }
    } else {
      const parsed = JSON.parse(fetchOut.bodyText) as { results?: Array<Record<string, unknown>> };
      for (const r of parsed.results ?? []) {
        if (typeof r.id === 'string') resMap.set(r.id, r);
      }
      for (const [idx, pItem] of pageKeyPrecheckedPageItems.entries()) {
        if (pageKeyBlockedIndices.has(idx)) {
          resMap.set(`ext-${idx + 1}`, pItem);
        }
      }
    }
    for (const { kf, keyOut } of keyedResults) {
      if (keyOut.ok) {
        resMap.set(`ext-${kf.idx + 1}`, {
          id: `ext-${kf.idx + 1}`,
          ...keyOut.item,
        });
      } else if (keyOut.isDirectEndpointError) {
        keyFetchDirectErrorByIdx.set(kf.idx, {
          adapterId: kf.twin.id,
          status: keyOut.status,
          error: keyOut.error,
          message: keyOut.message,
        });
      } else {
        resMap.set(`ext-${kf.idx + 1}`, {
          id: `ext-${kf.idx + 1}`,
          outcome: 'error',
          status: keyOut.status,
          problem: keyOut.message,
        });
      }
    }

    const ghOversizedLiteItems = toFetch.filter((item) => {
      const atsSpec = atsByIdx.get(item.idx);
      if (!atsSpec || (atsSpec.id !== 'greenhouse-board' && atsSpec.id !== 'greenhouse-eu-board')) return false;
      const r = resMap.get(`ext-${item.idx + 1}`);
      if (
        r?.outcome === 'challenge' ||
        r?.outcome === 'robots_disallowed' ||
        r?.outcome === 'content_signal_disallowed' ||
        r?.waf ||
        (typeof r?.status === 'number' && r.status >= 400 && r.status < 500)
      ) {
        return false;
      }
      const rBody = typeof r?.body === 'string' && r.bodyEncoding !== 'base64' ? r.body : '';
      return Boolean(r?.truncated === true || (r?.outcome === 'error' && !rBody.trim()));
    });
    if (ghOversizedLiteItems.length > 0 && hasBudgetFor(3)) {
      const liteRequests: Array<Record<string, unknown>> = [];
      const liteSpecByIdx = new Map<number, NonNullable<ReturnType<typeof resolveAtsPreFetchSpec>>>();
      for (const item of ghOversizedLiteItems) {
        const prevSpec = atsByIdx.get(item.idx);
        const liteSpec = resolveAtsPreFetchSpec(item.url, { liteBoard: true });
        if (prevSpec && liteSpec && liteSpec.fetchUrl !== prevSpec.fetchUrl) {
          liteSpecByIdx.set(item.idx, liteSpec);
          liteRequests.push({
            id: `ext-${item.idx + 1}`,
            url: liteSpec.fetchUrl,
            method: liteSpec.method,
            kind: liteSpec.kind,
            accept: liteSpec.accept,
            maxBytes: MAX_WASM_INPUT_BYTES,
          });
        }
      }
      if (liteRequests.length > 0) {
        const liteOut = await executeHubFetch(
          target,
          JSON.stringify({
            maxSeconds: budgetSecs(isEphemeral ? 25 : 45),
            options: {
              includeBody: true,
              respectRobots: true,
              maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
              discoverLlms: false,
              concurrency: 4,
              pauseMs: isEphemeral ? 500 : 800,
              pauseJitterMs: isEphemeral ? 150 : 200,
            },
            requests: liteRequests,
          }),
          site,
          `${source}:ats-lite-fallback`,
          retentionMode,
          isPrivateExtract ? true : !isEphemeral,
          isPrivateExtract ? undefined : collectionId,
        );
        if (liteOut.status === 200) {
          const liteParsed = JSON.parse(liteOut.bodyText) as { results?: Array<Record<string, unknown>> };
          for (const lr of liteParsed.results ?? []) {
            if (typeof lr.id !== 'string' || !lr.id.startsWith('ext-')) continue;
            const idxNum = Number.parseInt(lr.id.slice(4), 10) - 1;
            const liteSpec = liteSpecByIdx.get(idxNum);
            const lrBody = typeof lr.body === 'string' && lr.bodyEncoding !== 'base64' ? lr.body : '';
            if (liteSpec && lr.outcome === 'ok' && lrBody.trim() && isTrustedTwinRedirectUrl(liteSpec.id, liteSpec.fetchUrl, lr, selfHost)) {
              atsByIdx.set(idxNum, liteSpec);
              resMap.set(lr.id, lr);
            }
          }
        }
      }
    }

    const fallbackHtmlItems = toFetch.filter((item) => {
      if (keyFetchDirectErrorByIdx.has(item.idx)) return false;
      const atsSpec = atsByIdx.get(item.idx);
      const twinSpec = twinByIdx.get(item.idx);
      if (twinSpec?.authMode === 'key' && (isSameApiEndpointOriginAndPath(twinSpec.fetchUrl, item.url) || twinSpec.id === 'walmart')) {
        return false;
      }
      const compUrl = companionByIdx.get(item.idx);
      const hadTwinOrComp = Boolean(atsSpec || twinSpec || compUrl);
      if (!hadTwinOrComp) return false;
      const r = resMap.get(`ext-${item.idx + 1}`);
      const adapterFetchUrl = atsSpec?.fetchUrl ?? twinSpec?.fetchUrl ?? compUrl;
      if (adapterFetchUrl && isFinalTwinChallenge(r, adapterFetchUrl, item.url)) return false;
      if (twinSpec && isTwinNotFoundAnswer(r, twinSpec, typeof r?.body === 'string' ? r.body : '')) return false;
      if (!r || r.outcome !== 'ok') {
        if (twinSpec && twinSpec.fetchUrl === item.url && r && explicitRenderMode !== 'always') {
          return false;
        }
        return true;
      }
      if (atsSpec && !isTrustedTwinRedirectUrl(atsSpec.id, atsSpec.fetchUrl, r, selfHost)) return true;
      if (twinSpec) {
        const redirectCheck = evaluateTwinResponseRedirect({
          twin: twinSpec,
          requestedUrl: item.url,
          item: r,
          selfHost,
        });
        if (!redirectCheck.trusted) {
          return !redirectCheck.directUntrustedSoft404;
        }
      }
      if (compUrl && !isTrustedTwinRedirectUrl(undefined, compUrl, r, selfHost)) return true;
      return false;
    });
    const retryUrls = new Set(fallbackHtmlItems.map((f) => f.url));
    let retryFetchCompletedAt = mainFetchCompletedAt;
    const itemsRequiringRetryFetch: typeof fallbackHtmlItems = [];
    for (const fItem of fallbackHtmlItems) {
      const precheckedPage = pageKeyPrecheckedPageItems.get(fItem.idx);
      if (precheckedPage && precheckedPage.outcome === 'ok') {
        atsByIdx.delete(fItem.idx);
        twinByIdx.delete(fItem.idx);
        companionByIdx.delete(fItem.idx);
        resMap.set(`ext-${fItem.idx + 1}`, precheckedPage);
      } else {
        itemsRequiringRetryFetch.push(fItem);
      }
    }
    if (itemsRequiringRetryFetch.length > 0 && hasBudgetFor(3)) {
      for (const fItem of itemsRequiringRetryFetch) {
        atsByIdx.delete(fItem.idx);
        twinByIdx.delete(fItem.idx);
        companionByIdx.delete(fItem.idx);
        resMap.delete(`ext-${fItem.idx + 1}`);
      }
      const retryCall = {
        maxSeconds: budgetSecs(isEphemeral ? 25 : 95),
        options: {
          includeBody: true,
          respectRobots: callerRespectRobots,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          discoverLlms: false,
          concurrency: 4,
          pauseMs: isEphemeral ? 500 : 800,
          pauseJitterMs: isEphemeral ? 150 : 200,
        },
        requests: itemsRequiringRetryFetch.map((item) => {
          const itemPolicy = resolveAdapterPolicyForUrl(item.url);
          return {
            id: `ext-${item.idx + 1}`,
            url: item.url,
            kind: explicitRenderMode === 'always' ? 'render' : 'scrape',
            ...(explicitRenderMode === 'always' ? {} : htmlAdapterAccept(item.url)),
            ...(explicitRenderMode ? { renderMode: explicitRenderMode } : {}),
            ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
            ...(itemPolicy.userAgentProfile ? { userAgentProfile: itemPolicy.userAgentProfile } : {}),
            ...(itemPolicy.minIntervalMs ? { minIntervalMs: itemPolicy.minIntervalMs } : {}),
            ...(hasNormalizedCallerHeaders ? { headers: normalizedCallerHeaders } : {}),
            formats: ['markdown'],
            onlyMainContent: true,
            discoverLlms: false,
            redactPii,
          };
        }),
      };
      const retryOut = await executeHubFetch(
        target,
        JSON.stringify(retryCall),
        site,
        `${source}:retry-html`,
        retentionMode,
        isPrivateExtract ? true : !isEphemeral,
        isPrivateExtract ? undefined : collectionId,
      );
      retryFetchCompletedAt = params.now ?? Date.now();
      if (retryOut.status === 200) {
        const retryParsed = JSON.parse(retryOut.bodyText) as { results?: Array<Record<string, unknown>> };
        for (const r of retryParsed.results ?? []) {
          if (typeof r.id === 'string') resMap.set(r.id, r);
        }
      }
    }

    for (const item of toFetch) {
      const directKeyErr = keyFetchDirectErrorByIdx.get(item.idx);
      if (directKeyErr) {
        setActiveSpanAttribute('edgefetch.adapter_id', directKeyErr.adapterId, activeTracer ?? undefined);
        byUrl.set(item.url, {
          url: item.url,
          status: directKeyErr.status,
          cached: false,
          failedReason: directKeyErr.error,
          retryable: false,
          errorMessage: directKeyErr.message,
        });
        continue;
      }
      let itemFetchCompletedAt = retryUrls.has(item.url) ? retryFetchCompletedAt : mainFetchCompletedAt;
      let r = resMap.get(`ext-${item.idx + 1}`);
      if (Array.isArray(r?.trace) && r.trace.length > 0) {
        traceByUrl.set(item.url, r.trace as Array<Record<string, unknown>>);
      }
      if (!r || r.outcome !== 'ok') {
        const rawProb = typeof r?.problem === 'string' && r.problem ? r.problem : String(r?.outcome ?? 'error');
        const prob = scrubResolverIpFromError(rawProb);
        if (isDnsNotFoundError(r?.outcome, prob) && !waybackFallback) {
          byUrl.set(item.url, {
            url: item.url,
            status: 502,
            cached: false,
            failedReason: 'dns_not_found',
            retryable: false,
            errorMessage: DNS_NOT_FOUND_MESSAGE,
          });
          continue;
        }
        if (isSchemeDowngradeError(r?.outcome, prob, r?.blockedReason)) {
          byUrl.set(item.url, {
            url: item.url,
            status: typeof r?.status === 'number' ? r.status : 0,
            cached: false,
            failedReason: 'blocked',
            blocked: { ...SCHEME_DOWNGRADE_BLOCKED_INFO },
          });
          continue;
        }
        if (isSsrfBlockedError(r?.outcome, prob, r?.blockedReason)) {
          byUrl.set(item.url, {
            url: item.url,
            status: typeof r?.status === 'number' ? r.status : 0,
            cached: false,
            failedReason: 'blocked',
            blocked: { ...SSRF_BLOCKED_INFO },
          });
          continue;
        }
        const { rawErrBody, errWaf } = classifyWireErrorItemWaf(r);

        if (
          !detectOnlyJsonLdByUrl.has(item.url) &&
          isEligibleForExternalSpaFallback({
            mode: spaFallbackMode,
            outcome: r?.outcome ?? 'error',
            status:
              r?.status ??
              (batchHubErrCode === 'browser_worker_required' || batchHubErrCode === 'fat_agent_required' ? 503 : 0),
            errorCode: batchHubErrCode,
            problem: prob,
            waf: errWaf,
          })
        ) {
          const spaOut = await tryExternalSpaFallback({
            url: item.url,
            env,
            mode: spaFallbackMode,
            robotsAlreadyVerified: false,
            robotsFetchFn: robotsFetchViaNode(executeHubFetch, site),
            onlyMainContent: true,
            noCache: Boolean(payload.noCache),
            ...(selfHost ? { selfHost } : {}),
            ...(activeTracer ? { tracer: activeTracer } : {}),
          });
          if (spaOut) {
            via = spaOut.via;
            const safeSpaFinalUrl = resolveValidatedFinalUrl(spaOut.finalUrl, item.url, selfHost);
            const cleanSpaMd = sanitizeInlineHtmlInMarkdown(spaOut.markdown, safeSpaFinalUrl).trim();
            byUrl.set(item.url, {
              url: item.url,
              finalUrl: safeSpaFinalUrl,
              redirectInfo: analyzeUrlRedirect(item.url, safeSpaFinalUrl),
              status: spaOut.status,
              cached: false,
              ...(spaOut.title ? { title: spaOut.title } : {}),
              contentState: 'active',
              renderedVia: spaOut.provider,
              markdown: redactPii ? redactPiiText(cleanSpaMd) : cleanSpaMd,
              fetchCompletedAt: params.now ?? Date.now(),
            });
            continue;
          }
        }

        if (
          waybackFallback &&
          isEligibleForWaybackFallback({
            outcome: r?.outcome,
            status: r?.status,
            problem: prob,
            waf: errWaf,
          })
        ) {
          const wb = await tryFetchWaybackSnapshot({
            url: item.url,
            target,
            site,
            source,
            artifactRetention: retentionMode === 'off' ? 'off' : 'transient',
            executeHubFetch,
          });
          if (wb) {
            const wbExt = extractHtmlDocument(wb.rawBody, { baseUrl: item.url, onlyMainContent: true, redactPii });
            const rawWbMd = wbExt.markdown.trim() || wb.rawBody.trim();
            const wbMd = sanitizeInlineHtmlInMarkdown(rawWbMd, item.url).trim();
            byUrl.set(item.url, {
              url: item.url,
              finalUrl: item.url,
              status: 200,
              cached: false,
              ...(wbExt.title ? { title: wbExt.title } : {}),
              contentSource: 'wayback',
              waybackSnapshotUrl: wb.snapshotUrl,
              waybackTimestamp: wb.timestamp,
              markdown: redactPii ? redactPiiText(wbMd) : wbMd,
            });
            continue;
          }
        }

        const effectiveProb = errWaf ? errWaf.summary : prob;
        const itemPayHeaders =
          r?.paymentHeaders && typeof r.paymentHeaders === 'object' && !Array.isArray(r.paymentHeaders)
            ? (r.paymentHeaders as Record<string, string>)
            : undefined;
        const blocked = buildBlockedInfo(item.url, errWaf ? 'challenge' : r?.outcome, effectiveProb, r?.status, {
          ...(itemPayHeaders ? { headers: itemPayHeaders } : {}),
          ...(rawErrBody ? { rawBody: rawErrBody } : {}),
        });
        byUrl.set(item.url, {
          url: item.url,
          status: typeof r?.status === 'number' ? r.status : 0,
          cached: false,
          failedReason: effectiveProb,
          ...(errWaf ? { waf: errWaf } : {}),
          ...(blocked ? { blocked } : {}),
        });
        continue;
      }

      const twinSpecForDecode = twinByIdx.get(item.idx);
      const decodedWire = await decodeWireItemBodyText(r, twinSpecForDecode?.id);
      let rawBodyStr = decodedWire.rawBodyStr;
      const effectiveBodyEncoding = decodedWire.decodedFromBase64 ? 'utf-8' : r.bodyEncoding;
      let finalUrl = resolveValidatedFinalUrl(r.finalUrl, item.url, selfHost);
      if (rawBodyStr.length > 1_048_576) {
        const finalPol = resolveAdapterPolicyForUrl(finalUrl);
        if (finalPol.maxFetchBytes && finalPol.maxFetchBytes > 0 && rawBodyStr.length > finalPol.maxFetchBytes) {
          let end = finalPol.maxFetchBytes;
          const last = rawBodyStr.charCodeAt(end - 1);
          if (last >= 0xd800 && last <= 0xdbff) end--;
          rawBodyStr = rawBodyStr.slice(0, end);
        }
      }
      if (
        r.markdownOverBudget === true ||
        (rawBodyStr.length > MAX_WASM_INPUT_BYTES) ||
        (typeof r.markdown === 'string' && r.markdown.length > MAX_WASM_INPUT_BYTES)
      ) {
        byUrl.set(item.url, {
          url: item.url,
          finalUrl,
          status: typeof r.status === 'number' ? r.status : 200,
          cached: false,
          failedReason: 'Document too large for edge processing (> 4 MiB WASM input budget)',
        });
        continue;
      }
      const extLease = await acquireIsolateByteBudget(
        Math.min(
          MAX_WASM_INPUT_BYTES,
          Math.max(65_536, rawBodyStr.length > 0 ? rawBodyStr.length : typeof r.markdown === 'string' ? r.markdown.length : 65_536),
        ),
        200,
      );
      if (!extLease) {
        byUrl.set(item.url, {
          url: item.url,
          finalUrl,
          status: 429,
          cached: false,
          retryable: true,
          failedReason: 'isolate_memory_busy',
        });
        continue;
      }
      try {
      let renderedVia: 'browser' | 'browser-auto' | SpaFallbackProvider | undefined =
        explicitRenderMode === 'always' && !detectOnlyJsonLdByUrl.has(item.url)
          ? 'browser'
          : r.rendered === true && (!rawBodyStr || hasExecutableScriptTag(rawBodyStr))
            ? 'browser-auto'
            : undefined;

      // R2 & R3: Guard against HTTP 200 WAF/CAPTCHA interstitials with all 4 anti-false-positive layers!
      const okWaf =
        (r.waf && typeof r.waf === 'object' ? (r.waf as WafClassification) : null) ??
        (rawBodyStr ? classifyWafAndChallenge({ status: typeof r.status === 'number' ? r.status : 200, rawBody: rawBodyStr }) : null);
      if (okWaf) {
        const blocked = buildBlockedInfo(finalUrl, 'challenge', okWaf.summary, r.status);
        byUrl.set(item.url, {
          url: item.url,
          status: typeof r.status === 'number' ? r.status : 200,
          cached: false,
          failedReason: okWaf.summary,
          waf: okWaf,
          ...(blocked ? { blocked } : {}),
        });
        continue;
      }

      // Handle ATS pre-fetch adapter response (`P1` Ashby, `P2` Workday CXS, Greenhouse, Lever)
      const atsSpec = atsByIdx.get(item.idx);
      if (atsSpec && rawBodyStr && isTrustedTwinRedirectUrl(atsSpec.id, atsSpec.fetchUrl, r, selfHost)) {
        const filteredBoard =
          jsonFilterStr || atsSpec.id.endsWith('-board')
            ? chunkJsonRecords({
                rawBody: rawBodyStr,
                contentType: 'application/json',
                url: item.url,
                ...(jsonFilterStr ? { jsonFilter: jsonFilterStr } : {}),
                htmlToMd: htmlFragToMd,
              })
            : null;
        const formatted = atsSpec.format(rawBodyStr, item.url, htmlFragToMd);
        if ((jsonFilterStr && filteredBoard) || (formatted && formatted.markdown.trim())) {
          setActiveSpanAttribute('edgefetch.adapter_id', atsSpec.id, activeTracer ?? undefined);
          const mdRaw = sanitizeInlineHtmlInMarkdown(
            jsonFilterStr && filteredBoard ? filteredBoard.markdown : formatted!.markdown,
            item.url,
          ).trim();
          const cleanMd = redactPii ? redactPiiText(mdRaw) : mdRaw;
          byUrl.set(item.url, {
            url: item.url,
            finalUrl: item.url,
            status: typeof r.status === 'number' ? r.status : 200,
            cached: false,
            title: (jsonFilterStr && filteredBoard ? filteredBoard.title : formatted?.title) || undefined,
            markdown: cleanMd,
            truncated: r.truncated === true || (r.bodyOmitted === true && r.extractedOnNode !== true),
            fetchCompletedAt: itemFetchCompletedAt,
            ...(formatted?.jobPosting ? { jobPosting: formatted.jobPosting } : {}),
            ...(filteredBoard && (jsonFilterStr || atsSpec.id.endsWith('-board'))
              ? {
                  preChunkedRecords: filteredBoard.chunks.map((c) => {
                    const sanitizedChunk = sanitizeInlineHtmlInMarkdown(c.text, item.url).trim();
                    const sanitizedHeading = c.heading
                      ? sanitizeInlineHtmlInMarkdown(c.heading, item.url).replace(/\s+/g, ' ').trim()
                      : c.heading;
                    return {
                      ...c,
                      ...(sanitizedHeading !== undefined ? { heading: sanitizedHeading } : {}),
                      text: redactPii ? redactPiiText(sanitizedChunk) : sanitizedChunk,
                    };
                  }),
                  recordCount: filteredBoard.matchedRecords,
                  totalRecords: filteredBoard.totalRecords,
                }
              : {}),
          });
          continue;
        }
      }

      // Handle Site Extractor Twin response
      const twinSpec = twinByIdx.get(item.idx);
      if (twinSpec) {
        const redirectCheck = evaluateTwinResponseRedirect({
          twin: twinSpec,
          requestedUrl: item.url,
          item: r,
          selfHost,
        });
        if (!redirectCheck.trusted) {
          setActiveSpanAttribute('edgefetch.adapter_id', twinSpec.id, activeTracer ?? undefined);
          byUrl.set(item.url, {
            url: item.url,
            finalUrl: item.url,
            status: typeof r.status === 'number' ? r.status : 200,
            cached: false,
            contentState: 'soft_404',
            markdown: '',
            fetchCompletedAt: itemFetchCompletedAt,
          });
          continue;
        }
        if (rawBodyStr) {
          const twinOut = twinSpec.formatTwin(rawBodyStr, item.url, htmlFragToMd);
          if (twinOut && twinOut.markdown.trim()) {
            setActiveSpanAttribute('edgefetch.adapter_id', twinSpec.id, activeTracer ?? undefined);
            const sanitizedTwin = sanitizeInlineHtmlInMarkdown(twinOut.markdown, item.url).trim();
            const twinState = classifyContentState({
              status: typeof r.status === 'number' ? r.status : 200,
              url: twinSpec.fetchUrl,
              finalUrl: typeof r.finalUrl === 'string' && r.finalUrl.trim() ? r.finalUrl.trim() : twinSpec.fetchUrl,
              title: twinOut.title,
              markdown: sanitizedTwin,
              rawHtml: rawBodyStr,
              nowMs: itemFetchCompletedAt,
            });
            byUrl.set(item.url, {
              url: item.url,
              finalUrl: item.url,
              status: typeof r.status === 'number' ? r.status : 200,
              cached: false,
              title: twinOut.title,
              extractorId: twinSpec.id,
              contentState: twinState.state,
              markdown: redactPii ? redactPiiText(sanitizedTwin) : sanitizedTwin,
              truncated: r.truncated === true || (r.bodyOmitted === true && r.extractedOnNode !== true),
              fetchCompletedAt: itemFetchCompletedAt,
            });
            continue;
          }
        }
      }

      // P2: Workday Redirect Stub Rescue (`{"widget":"redirect","url":"/Workday","externalSpa":true}`)
      const wdStub = rawBodyStr ? detectWorkdayRedirectStub(rawBodyStr, finalUrl) : null;
      if (wdStub) {
        const stubAts = resolveAtsPreFetchSpec(wdStub.redirectUrl);
        if (stubAts && hasBudgetFor(3)) {
          try {
            const stubOut = await executeHubFetch(
              target,
              JSON.stringify({
                maxSeconds: budgetSecs(25),
                options: { includeBody: true, respectRobots: true, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
                requests: [
                  {
                    id: 'wd-stub-1',
                    url: stubAts.fetchUrl,
                    method: stubAts.method,
                    ...(stubAts.requestBody ? { requestBody: stubAts.requestBody } : {}),
                    ...(stubAts.contentType ? { contentType: stubAts.contentType } : {}),
                    kind: stubAts.kind,
                    accept: stubAts.accept,
                  },
                ],
              }),
              site,
              `${source}:workday-stub`,
              retentionMode,
              isPrivateExtract ? true : !isEphemeral,
              isPrivateExtract ? undefined : collectionId,
            );
            const stubFetchNow = params.now ?? Date.now();
            if (stubOut.status === 200) {
              const stubParsed = JSON.parse(stubOut.bodyText) as { results?: Array<Record<string, unknown>> };
              const stubItem = stubParsed.results?.[0];
              const stubBody = typeof stubItem?.body === 'string' && stubItem.bodyEncoding !== 'base64' ? stubItem.body : '';
              const stubFmt =
                stubItem?.outcome === 'ok' &&
                stubBody &&
                isTrustedTwinRedirectUrl(stubAts.id, stubAts.fetchUrl, stubItem, selfHost)
                  ? stubAts.format(stubBody, wdStub.redirectUrl, htmlFragToMd)
                  : null;
              if (stubFmt && stubFmt.markdown.trim()) {
                setActiveSpanAttribute('edgefetch.adapter_id', stubAts.id, activeTracer ?? undefined);
                const sanitizedStub = sanitizeInlineHtmlInMarkdown(stubFmt.markdown, wdStub.redirectUrl).trim();
                byUrl.set(item.url, {
                  url: item.url,
                  finalUrl: wdStub.redirectUrl,
                  redirectInfo: analyzeUrlRedirect(item.url, wdStub.redirectUrl),
                  status: typeof stubItem?.status === 'number' ? stubItem.status : 200,
                  cached: false,
                  title: stubFmt.title,
                  markdown: redactPii ? redactPiiText(sanitizedStub) : sanitizedStub,
                  truncated: stubItem?.truncated === true || (stubItem?.bodyOmitted === true && stubItem?.extractedOnNode !== true),
                  fetchCompletedAt: stubFetchNow,
                  ...(stubFmt.jobPosting ? { jobPosting: stubFmt.jobPosting } : {}),
                });
                continue;
              }
            }
          } catch {
            // Fall through if stub resolution fails.
          }
        }
      }

      const ctLower = typeof r.contentType === 'string' ? r.contentType.toLowerCase() : '';
      const isPdf = Boolean(
        (typeof r.pdfEngine === 'string' && r.pdfEngine) ||
          ctLower.includes('application/pdf') ||
          /\.pdf(?:$|[?#])/i.test(item.url) ||
          /^https?:\/\/(?:export\.)?arxiv\.org\/pdf\/[A-Za-z0-9._/-]+$/i.test(item.url),
      );
      const binaryProblem = detectUnsupportedBinaryPayload({
        rawBody: rawBodyStr,
        contentType: r.contentType,
        url: item.url,
        bodyEncoding: effectiveBodyEncoding,
        isPdf,
      });
      if (binaryProblem) {
        byUrl.set(item.url, {
          url: item.url,
          status: typeof r.status === 'number' ? r.status : 200,
          cached: false,
          failedReason: binaryProblem,
        });
        continue;
      }
      const isVcard = Boolean(!isPdf && (ctLower.includes('vcard') || /^BEGIN:VCARD\b/im.test(rawBodyStr.trim())));
      let isHtml = Boolean(
        !isPdf &&
          !isVcard &&
          rawBodyStr &&
          (ctLower.includes('html') || /^\s*<!doctype\s+html|^\s*<html|<(head|body|main|article)\b/i.test(rawBodyStr)),
      );

      // P5: Per-record JSON array chunking (`1 chunk = 1 record`, HTML converted to Markdown, `jsonFilter` applied)
      const icsDoc = !isPdf && !isVcard && !isHtml && rawBodyStr ? formatIcalendarToMarkdown(rawBodyStr) : null;
      const feedDoc = !isPdf && !isVcard && !isHtml && !icsDoc && rawBodyStr ? formatFeedXmlToMarkdown(rawBodyStr, finalUrl) : null;
      const jsonDoc =
        !isPdf && !isVcard && !isHtml && !icsDoc && !feedDoc && rawBodyStr
          ? tryParseJsonPayloadForScrape(rawBodyStr, r.contentType, finalUrl)
          : null;
      const isNotebookOrOpenApi = Boolean(
        jsonDoc?.parsed &&
          typeof jsonDoc.parsed === 'object' &&
          !Array.isArray(jsonDoc.parsed) &&
          ('openapi' in (jsonDoc.parsed as Record<string, unknown>) ||
            'swagger' in (jsonDoc.parsed as Record<string, unknown>) ||
            'nbformat' in (jsonDoc.parsed as Record<string, unknown>)),
      );
      const jsonRecordsDoc =
        !isPdf && !isVcard && !isHtml && !icsDoc && !feedDoc && !isNotebookOrOpenApi && rawBodyStr
          ? chunkJsonRecords({
              rawBody: rawBodyStr,
              contentType: r.contentType,
              url: finalUrl,
              ...(jsonFilterStr ? { jsonFilter: jsonFilterStr } : {}),
              htmlToMd: htmlFragToMd,
            })
          : null;
      if (jsonRecordsDoc) {
        const sanitizedJsonMd = sanitizeInlineHtmlInMarkdown(jsonRecordsDoc.markdown, finalUrl).trim();
        const cleanJsonMd = redactPii ? redactPiiText(sanitizedJsonMd) : sanitizedJsonMd;
        const jsonRecState = classifyContentState({
          status: typeof r.status === 'number' ? r.status : 200,
          url: item.url,
          finalUrl,
          title: jsonRecordsDoc.title,
          markdown: cleanJsonMd,
          rawHtml: rawBodyStr.replace(/^\ufeff+/, '').trimStart().slice(0, 65_536),
          nowMs: now,
        });
        byUrl.set(item.url, {
          url: item.url,
          finalUrl,
          redirectInfo: analyzeUrlRedirect(item.url, finalUrl),
          status: typeof r.status === 'number' ? r.status : 200,
          cached: false,
          title: jsonRecordsDoc.title,
          contentState: jsonRecState.state,
          markdown: cleanJsonMd,
          truncated: r.truncated === true || (r.bodyOmitted === true && r.extractedOnNode !== true),
          fetchCompletedAt: itemFetchCompletedAt,
          preChunkedRecords: jsonRecordsDoc.chunks.map((c) => {
            const sanitizedChunk = sanitizeInlineHtmlInMarkdown(c.text, finalUrl).trim();
            const sanitizedHeading = c.heading
              ? sanitizeInlineHtmlInMarkdown(c.heading, finalUrl).replace(/\s+/g, ' ').trim()
              : c.heading;
            return {
              ...c,
              ...(sanitizedHeading !== undefined ? { heading: sanitizedHeading } : {}),
              text: redactPii ? redactPiiText(sanitizedChunk) : sanitizedChunk,
            };
          }),
          recordCount: jsonRecordsDoc.matchedRecords,
          totalRecords: jsonRecordsDoc.totalRecords,
        });
        continue;
      }

      const csvDoc =
        !isPdf && !isVcard && !isHtml && !icsDoc && !feedDoc && !jsonDoc && rawBodyStr
          ? formatDelimitedTableToMarkdown(rawBodyStr, r.contentType, finalUrl)
          : null;
      const patchDoc =
        !isPdf && !isVcard && !isHtml && !icsDoc && !feedDoc && !jsonDoc && !csvDoc && rawBodyStr
          ? formatGitPatchToMarkdown(rawBodyStr, r.contentType, finalUrl)
          : null;
      const srcDoc =
        !isPdf && !isVcard && !isHtml && !icsDoc && !feedDoc && !jsonDoc && !csvDoc && !patchDoc && rawBodyStr
          ? formatSourceCodeUrlToMarkdown(rawBodyStr, r.contentType, finalUrl)
          : null;
      const structuredDoc = icsDoc || feedDoc || jsonDoc || csvDoc || patchDoc || srcDoc;
      let md: string;
      let title: string | undefined;
      let extractorId: string | undefined;
      let jobPosting: StructuredJobPosting | undefined;
      let contentSource: 'meta-description' | 'ssr-hydration' | undefined;
      let isAuthoritativeAdapter = false;

      if (isVcard) {
        const vc = formatVcardToMarkdown(rawBodyStr);
        const sanitizedVc = sanitizeInlineHtmlInMarkdown(vc.markdown, finalUrl).trim();
        md = redactPii ? redactPiiText(sanitizedVc) : sanitizedVc;
        title = vc.title;
      } else if (structuredDoc) {
        const cleanStructured = sanitizeInlineHtmlInMarkdown(decodeMarkdownEntities(structuredDoc.markdown), finalUrl).trim();
        md = redactPii ? redactPiiText(cleanStructured) : cleanStructured;
        title = structuredDoc.title;
      } else {
        let extracted: ReturnType<typeof extractHtmlDocument> | undefined = isHtml
          ? extractHtmlDocument(rawBodyStr, { baseUrl: finalUrl, onlyMainContent: true, redactPii })
          : r.extractedOnNode === true
            ? {
                markdown: typeof r.markdown === 'string' ? r.markdown : '',
                text: typeof r.text === 'string' ? r.text : typeof r.markdown === 'string' ? r.markdown : '',
                ...(typeof r.title === 'string' && r.title ? { title: r.title } : {}),
                ...(typeof r.description === 'string' && r.description ? { description: r.description } : {}),
                links: Array.isArray(r.links) ? (r.links as string[]) : [],
                images: [],
                branding: { canonicalUrl: finalUrl },
              }
            : undefined;

        isAuthoritativeAdapter = Boolean(extracted?.authoritative);
        const isJsonLdOnlyItem = detectOnlyJsonLdByUrl.has(item.url);
        let platformCompDoc: { extractorId: string; title: string; markdown: string } | null = null;
        if (
          !isAuthoritativeAdapter &&
          !platformCompDoc &&
          !isJsonLdOnlyItem &&
          isHtml &&
          !isPdf &&
          explicitRenderMode !== 'always'
        ) {
          const itemHeaders =
            r.headers && typeof r.headers === 'object' && !Array.isArray(r.headers)
              ? (r.headers as Record<string, string | undefined>)
              : undefined;
          const fetchBoundedForExtract: FetchBoundedTwinFn = async ({
            url: epUrl,
            tag,
            kind,
            accept,
            trustAdapterId,
            method,
            requestBody,
            contentType,
          }) => {
            const epOut = await executeHubFetch(
              target,
              JSON.stringify({
                maxSeconds: budgetSecs(25),
                options: {
                  includeBody: true,
                  respectRobots: true,
                  maxBytes: MAX_WASM_INPUT_BYTES,
                  maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
                },
                requests: [
                  {
                    id: tag,
                    url: epUrl,
                    kind,
                    accept,
                    ...(method ? { method } : {}),
                    ...(requestBody ? { requestBody } : {}),
                    ...(contentType ? { contentType } : {}),
                  },
                ],
              }),
              site,
              `${source}:${tag}`,
              retentionMode,
              isPrivateExtract ? true : !isEphemeral,
              isPrivateExtract ? undefined : collectionId,
            );
            if (epOut.status !== 200) return null;
            const epParsed = JSON.parse(epOut.bodyText) as { results?: Array<Record<string, unknown>> };
            const epItem = epParsed.results?.[0];
            if (!epItem || epItem.outcome !== 'ok' || !isTrustedTwinRedirectUrl(trustAdapterId, epUrl, epItem, selfHost)) {
              return null;
            }
            const epBody = typeof epItem.body === 'string' && epItem.bodyEncoding !== 'base64' ? epItem.body : '';
            if (!epBody.trim()) return null;
            return { item: epItem, body: epBody, via: epOut.via };
          };
          const compRes = await resolveAndFetchPlatformCompanionTwin({
            finalUrl,
            rawHtml: rawBodyStr,
            allowPageKeyTwins,
            headers: itemHeaders,
            selfHost,
            existingExtractorId: extracted?.extractorId,
            fetchBoundedTwin: fetchBoundedForExtract,
          });
          if (compRes && compRes.doc.markdown.trim()) {
            extractorId = compRes.extractorId;
            setActiveSpanAttribute('edgefetch.adapter_id', compRes.extractorId, activeTracer ?? undefined);
            platformCompDoc = {
              extractorId: compRes.extractorId,
              title: compRes.doc.title,
              markdown: compRes.doc.markdown,
            };
          }
        }
        let universalSchema =
          !isAuthoritativeAdapter && !platformCompDoc && isHtml && !isPdf && (isJsonLdOnlyItem || countExtractWords(extracted?.markdown ?? '') < 80)
            ? extractUniversalSchemaOrg(rawBodyStr, finalUrl, htmlFragToMd)
            : null;
        if (isJsonLdOnlyItem && !universalSchema?.markdown && isHtml && !isPdf) {
          universalSchema = extractDetectOnlyJsonLdDoc(rawBodyStr, finalUrl);
        }
        if (isJsonLdOnlyItem && !universalSchema?.markdown) {
          const hit = detectOnlyJsonLdByUrl.get(item.url)!;
          setActiveSpanAttribute('edgefetch.adapter_id', hit.adapter, activeTracer ?? undefined);
          byUrl.set(item.url, {
            url: item.url,
            status: 422,
            cached: false,
            failedReason: 'detect_only',
            retryable: false,
            errorMessage: hit.guidance,
          });
          continue;
        }
        if (isJsonLdOnlyItem && universalSchema?.markdown) {
          const hit = detectOnlyJsonLdByUrl.get(item.url);
          if (hit) {
            setActiveSpanAttribute('edgefetch.adapter_id', hit.adapter, activeTracer ?? undefined);
          }
        }
        const schemaUpgraded = Boolean(
          universalSchema?.markdown &&
            (isJsonLdOnlyItem ||
              countExtractWords(universalSchema.markdown) >= Math.max(25, countExtractWords(extracted?.markdown ?? '') * 2)),
        );

        // R6 v2: SSR Hydration State Recovery (`__NEXT_DATA__`, linear RSC, Nuxt 3 `devalue`, Remix, Apollo, Angular, Wix) before falling back to Chromium!
        const ssrHydrated =
          !isAuthoritativeAdapter && !platformCompDoc && !isJsonLdOnlyItem && isHtml && !isPdf && !schemaUpgraded && countExtractWords(extracted?.markdown ?? '') < 80
            ? recoverSsrHydrationContent(rawBodyStr, finalUrl, htmlFragToMd)
            : null;
        if (
          ssrHydrated &&
          (countExtractWords(ssrHydrated.markdown) > countExtractWords(extracted?.markdown ?? '') * 2 ||
            Boolean(ssrHydrated.records && ssrHydrated.records.length >= 3))
        ) {
          contentSource = 'ssr-hydration';
        }

        // P3: Automatic browser switch on thin / filter-only scripted HTML pages (`renderedVia: "browser-auto"`).
        if (
          !isAuthoritativeAdapter &&
          !platformCompDoc &&
          !isJsonLdOnlyItem &&
          !extracted?.extractorId &&
          isHtml &&
          !contentSource &&
          !schemaUpgraded &&
          effectiveRenderMode === 'auto' &&
          r.rendered !== true &&
          isThinScriptedPage(rawBodyStr, extracted?.markdown ?? '') &&
          hasBudgetFor(6) &&
          !['closed_posting', 'temporarily_unavailable'].includes(
            classifyContentState({
              status: typeof r.status === 'number' ? r.status : 200,
              url: item.url,
              finalUrl,
              title: extracted?.title,
              markdown: extracted?.markdown ?? '',
              rawHtml: rawBodyStr,
              rendered: false,
              nowMs: params.now ?? Date.now(),
            }).state,
          )
        ) {
          try {
            const autoRes = await executeHubFetch(
              'agent',
              JSON.stringify({
                maxSeconds: budgetSecs(40),
                options: {
                  includeBody: true,
                  respectRobots: true,
                  maxBytes: 16 * 1024 * 1024,
                  maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
                  timeoutMs: Math.max(1_000, Math.min(35_000, (budgetSecs(40) - 1) * 1_000)),
                },
                requests: [
                  {
                    id: `ext-auto-${item.idx + 1}`,
                    url: finalUrl,
                    kind: 'render',
                    renderMode: 'always',
                    ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
                    ...(hasNormalizedCallerHeaders ? { headers: normalizedCallerHeaders } : {}),
                    formats: ['markdown'],
                    onlyMainContent: true,
                    redactPii,
                    waitForMs: 1_800,
                  },
                ],
              }),
              site,
              `${source}:browser-auto`,
              retentionMode,
              isPrivateExtract ? true : !isEphemeral,
              isPrivateExtract ? undefined : collectionId,
            );
            const autoFetchNow = params.now ?? Date.now();
            if (autoRes.status === 200) {
              const autoParsed = JSON.parse(autoRes.bodyText) as { results?: Array<Record<string, unknown>> };
              const autoItem = autoParsed.results?.[0];
              const autoHtml = typeof autoItem?.body === 'string' && autoItem.bodyEncoding !== 'base64' ? autoItem.body : '';
              if (autoItem?.outcome === 'ok' && autoHtml) {
                const autoFinal = resolveValidatedFinalUrl(autoItem.finalUrl, finalUrl, selfHost);
                const autoExt = extractHtmlDocument(autoHtml, { baseUrl: autoFinal, onlyMainContent: true, redactPii });
                const hasAutoJson = Array.isArray(autoItem.capturedJson) && autoItem.capturedJson.length > 0;
                if (countExtractWords(autoExt.markdown) > countExtractWords(extracted?.markdown ?? '') || hasAutoJson) {
                  r = autoItem;
                  itemFetchCompletedAt = autoFetchNow;
                  rawBodyStr = autoHtml;
                  finalUrl = autoFinal;
                  isHtml = true;
                  extracted = autoExt;
                  renderedVia = 'browser-auto';
                }
              }
            }
          } catch {
            // Keep static extraction when no browser-v1 node is connected.
          }
        }

        const cdpDistilled =
          Array.isArray(r.capturedJson) && r.capturedJson.length > 0
            ? distillCapturedJsonResponses(r.capturedJson, finalUrl)
            : null;
        const jp = !isAuthoritativeAdapter && isHtml ? extractJobPostingJsonLd(rawBodyStr, finalUrl, extracted?.markdown ?? '') : null;
        if (jp) jobPosting = jp;

        const rawCandidateMd =
          platformCompDoc?.markdown ||
          (contentSource === 'ssr-hydration' && ssrHydrated ? ssrHydrated.markdown : undefined) ||
          (schemaUpgraded && universalSchema?.markdown ? universalSchema.markdown : undefined) ||
          (cdpDistilled?.markdown && countExtractWords(extracted?.markdown ?? '') < 80
            ? [extracted?.markdown ?? '', cdpDistilled.markdown].filter(Boolean).join('\n\n')
            : undefined) ||
          (isHtml ? extracted?.markdown : undefined) ||
          (!isHtml && typeof r.markdown === 'string' && r.markdown ? r.markdown : '') ||
          extracted?.markdown ||
          (isHtml ? '' : rawBodyStr);
        const stripped = stripYamlFrontmatter(rawCandidateMd);
        const decodedBody = decodeMarkdownEntities(stripped.body);
        let cleaned = sanitizeAndRedactExtractMarkdown(decodedBody, finalUrl, redactPii);
        if (isPdf) {
          cleaned = cleanPdfMarkdown(cleaned);
          if (redactPii) cleaned = sanitizeAndRedactExtractMarkdown(cleaned, finalUrl, true);
        }
        md = cleaned.trim();
        const rawCandidateTitle =
          platformCompDoc?.title ||
          (contentSource === 'ssr-hydration' ? ssrHydrated?.title : undefined) ||
          extracted?.title ||
          stripped.title ||
          (typeof r.title === 'string' && r.title ? decodeHtmlEntities(r.title) : undefined) ||
          (isPdf && md ? extractPdfTitle(md, finalUrl) : undefined);
        title = sanitizeExtractedTitle(rawCandidateTitle, finalUrl, redactPii);

        // P4: Prepend structured JobPosting facts header so pay/workplace/location rank #1 during passage selection!
        if (jobPosting) {
          const jpHdr = formatJobPostingHeaderMarkdown(jobPosting, md);
          if (jpHdr && !/\*\*Compensation\*\*:/.test(md.slice(0, 400))) {
            const safeJpTitle = sanitizeInlineHtmlInMarkdown(jobPosting.title, finalUrl).replace(/\s+/g, ' ').trim();
            const safeJpHdr = sanitizeInlineHtmlInMarkdown(jpHdr, finalUrl).trim();
            const topH = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(md);
            const assembledJpMd = topH
              ? `${topH[1]}\n\n${safeJpHdr}\n\n${topH[2]}`
              : `# ${safeJpTitle}\n\n${safeJpHdr}\n\n${md}`;
            md = sanitizeAndRedactExtractMarkdown(assembledJpMd, finalUrl, redactPii);
          }
        }

        // P1: Meta-description rescue when extracted HTML body has < 50 words and `metadata.description` has >= 18 words.
        const desc = extracted?.description;
        const mdWords = countExtractWords(md);
        const descWords = desc ? countExtractWords(desc) : 0;
        if (!isAuthoritativeAdapter && !platformCompDoc && isHtml && !isPdf && mdWords < 50 && desc && descWords >= 18 && descWords > mdWords * 2) {
          const rawRescued = [title ? `# ${title}` : '', desc].filter(Boolean).join('\n\n');
          md = sanitizeAndRedactExtractMarkdown(decodeMarkdownEntities(rawRescued), finalUrl, redactPii);
          contentSource = 'meta-description';
        }
        if (!platformCompDoc && extracted?.extractorId) {
          extractorId = extracted.extractorId;
          setActiveSpanAttribute('edgefetch.adapter_id', extracted.extractorId, activeTracer ?? undefined);
        }
      }

      const itemStatusForState = typeof r.status === 'number' ? r.status : 200;
      const rawBodyForContentState = selectRawBodyForContentState({
        rawBodyStr,
        contentType: r.contentType,
        status: itemStatusForState,
        isHtml,
        isPdf,
        isAuthoritativeAdapter,
      });
      let stateRes = classifyContentState({
        status: itemStatusForState,
        url: item.url,
        finalUrl,
        title,
        markdown: md,
        ...(rawBodyForContentState !== undefined ? { rawHtml: rawBodyForContentState } : {}),
        ...(jobPosting?.validThrough ? { validThrough: jobPosting.validThrough } : {}),
        nowMs: now,
      });

      if (
        !isAuthoritativeAdapter &&
        !detectOnlyJsonLdByUrl.has(item.url) &&
        isHtml &&
        !isPdf &&
        effectiveRenderMode !== 'off' &&
        countExtractWords(md) < 50 &&
        isThinScriptedPage(rawBodyStr, md) &&
        hasBudgetFor(8) &&
        isEligibleForExternalSpaFallback({
          mode: spaFallbackMode,
          outcome: 'ok',
          status: r.status ?? 200,
          waf: okWaf,
          contentState: stateRes.state,
          isThinSpa200: true,
        })
      ) {
        const spaOut = await tryExternalSpaFallback({
          url: finalUrl,
          env,
          mode: spaFallbackMode,
          robotsAlreadyVerified: true,
          onlyMainContent: true,
          noCache: Boolean(payload.noCache),
          ...(selfHost ? { selfHost } : {}),
          ...(activeTracer ? { tracer: activeTracer } : {}),
        });
        if (spaOut && countExtractWords(spaOut.markdown) > countExtractWords(md)) {
          const safeSpaFinalUrl = resolveValidatedFinalUrl(spaOut.finalUrl, finalUrl, selfHost);
          const sanitizedSpaMd = sanitizeInlineHtmlInMarkdown(spaOut.markdown, safeSpaFinalUrl).trim();
          md = redactPii ? redactPiiText(sanitizedSpaMd) : sanitizedSpaMd;
          finalUrl = safeSpaFinalUrl;
          if (spaOut.title) title = spaOut.title;
          via = spaOut.via;
          renderedVia = spaOut.provider;
          contentSource = undefined;
          stateRes = { state: 'active' };
          itemFetchCompletedAt = params.now ?? Date.now();
        }
      }

      byUrl.set(item.url, {
        url: item.url,
        finalUrl,
        redirectInfo: analyzeUrlRedirect(item.url, finalUrl),
        status: typeof r.status === 'number' ? r.status : 200,
        cached: false,
        ...(title ? { title } : {}),
        ...(extractorId ? { extractorId } : {}),
        ...(jobPosting ? { jobPosting } : {}),
        contentState: stateRes.state,
        ...(contentSource ? { contentSource } : {}),
        ...(renderedVia ? { renderedVia } : {}),
        markdown: md,
        truncated: r.truncated === true || (r.bodyOmitted === true && r.extractedOnNode !== true),
        fetchCompletedAt: itemFetchCompletedAt,
      });
      } catch (extWasmErr) {
        if (isWasmInputBudgetExceededError(extWasmErr)) {
          byUrl.set(item.url, {
            url: item.url,
            finalUrl,
            status: typeof r.status === 'number' ? r.status : 200,
            cached: false,
            failedReason: 'Document too large for edge processing (> 4 MiB WASM input budget)',
          });
        } else {
          throw extWasmErr;
        }
      } finally {
        extLease.release();
      }
    }
  }

  const wantRawContent = payload.includeRawContent === true || payload.include_raw_content === true;
  const queryTermsForMatch = query
    ? [...new Set((query.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? []).filter((t) => t.length >= 2))].slice(0, 12)
    : [];
  const results: Array<Record<string, unknown>> = [];
  const failedResults: Array<Record<string, unknown>> = [];
  const batchExtractTrace: Array<Record<string, unknown>> = [];
  const seenBatchTraceKeys = new Set<string>();
  const appendBatchExtractTrace = (traceItems: Array<Record<string, unknown>> | undefined): void => {
    if (!traceItems) return;
    for (const st of traceItems) {
      const key = `${String(st.step ?? '')}|${String(st.outcome ?? '')}|${String(st.host ?? '')}|${String(st.source ?? '')}|${String(st.hop ?? 0)}`;
      if (!seenBatchTraceKeys.has(key)) {
        seenBatchTraceKeys.add(key);
        batchExtractTrace.push(st);
      }
    }
  };
  for (const u of normalizedUrls) {
    const entry = byUrl.get(u);
    const itemTrace = entry?.trace ?? traceByUrl.get(u);
    appendBatchExtractTrace(itemTrace);
    if (!entry || entry.failedReason !== undefined) {
      const entryAny = entry as Record<string, unknown> | undefined;
      failedResults.push({
        url: u,
        status: entry?.status ?? 0,
        error: entry?.failedReason ?? 'not_fetched',
        ...(typeof entryAny?.retryable === 'boolean' ? { retryable: entryAny.retryable } : {}),
        ...(typeof entryAny?.errorMessage === 'string' ? { message: entryAny.errorMessage } : {}),
        ...(entry?.waf ? { waf: entry.waf } : {}),
        ...(entry?.blocked ? { blocked: entry.blocked } : {}),
        ...(itemTrace ? { trace: itemTrace } : {}),
      });
      continue;
    }
    const effectiveBase = entry.finalUrl || u;
    const safeFinalTitle = entry.title ? sanitizeExtractedTitle(entry.title, effectiveBase, redactPii) : undefined;
    const safeIndexMarkdown = entry.markdown
      ? sanitizeAndRedactExtractMarkdown(entry.markdown, effectiveBase, redactPii)
      : '';
    if (
      callerRespectRobots &&
      isPrivateExtract &&
      !entry.cached &&
      !Boolean(payload.noCache) &&
      !hasCallerHeaders &&
      entry.truncated !== true &&
      entry.contentSource !== 'wayback' &&
      entry.status >= 200 &&
      entry.status < 300 &&
      // Transient "temporarily unavailable" pages are treated like a non-2xx fetch: never cached as content.
      entry.contentState !== 'temporarily_unavailable' &&
      safeIndexMarkdown &&
      payload.ephemeral !== true
    ) {
      if (env.ARTIFACTS) {
        const mdSha = await sha256HexString(safeIndexMarkdown);
        const docId = `pdoc_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${u}:${extractOptionsHash}`)).slice(0, 32)}`;
        await writeOptionsScrapeCache({
          bucket: env.ARTIFACTS,
          isPrivate: true,
          userId,
          optionsHash: extractOptionsHash,
          record: {
            url: u,
            ...(entry.finalUrl ? { finalUrl: entry.finalUrl } : {}),
            markdown: safeIndexMarkdown,
            contentSha256: mdSha,
            documentId: docId,
            pipelineVersion: SCRAPE_PIPELINE_VERSION,
            ...(safeFinalTitle ? { title: safeFinalTitle } : {}),
            ...(entry.contentState ? { contentState: entry.contentState } : {}),
            ...(entry.renderedVia ? { renderedVia: entry.renderedVia } : {}),
            status: entry.status,
            lastFetchedAt: entry.fetchCompletedAt ?? now,
          },
        }).catch(() => undefined);
      }
    }
    if (
      isPrivateExtract &&
      !entry.cached &&
      entry.contentState !== 'soft_404' &&
      entry.contentState !== 'login_wall' &&
      entry.contentState !== 'temporarily_unavailable' &&
      safeIndexMarkdown &&
      payload.ephemeral !== true &&
      collectionId &&
      env.SEARCH
    ) {
      const idx = new D1FtsSearchIndex(env.SEARCH);
      const privPageId = `pg_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${u}`)).slice(0, 32)}`;
      const privDocId = `pdoc_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${safeIndexMarkdown}`)).slice(0, 32)}`;
      await idx
        .replacePageChunks({
          collectionId,
          documentId: privDocId,
          pageId: privPageId,
          url: u,
          title: safeFinalTitle || u,
          markdown: safeIndexMarkdown,
          fetchedAt: entry.fetchCompletedAt ?? now,
        })
        .catch(() => undefined);
    }
    const allChunks = entry.preChunkedRecords ?? chunkMarkdownForSearch(safeIndexMarkdown);
    let matchedQueryTerms = 0;
    if (query) {
      if (queryTermsForMatch.length > 0) {
        const combinedToks = new Set(
          allChunks.flatMap((c) => `${c.heading} ${c.text}`.toLowerCase().match(/[\p{L}\p{N}_]+/gu) ?? []),
        );
        for (const qt of queryTermsForMatch) {
          if (combinedToks.has(qt)) matchedQueryTerms++;
        }
      }
    }
    if (query && matchedQueryTerms === 0) {
      const fullCleanRaw = wantRawContent ? safeIndexMarkdown : undefined;
      results.push({
        url: u,
        ...(entry.finalUrl && entry.finalUrl !== u ? { finalUrl: entry.finalUrl } : {}),
        ...(entry.redirectInfo?.redirected ? entry.redirectInfo : {}),
        status: entry.status,
        cached: entry.cached,
        ...(safeFinalTitle ? { title: safeFinalTitle } : {}),
        ...(entry.extractorId ? { extractorId: entry.extractorId } : {}),
        ...(entry.contentState ? { contentState: entry.contentState } : {}),
        ...(entry.contentSource ? { contentSource: entry.contentSource } : {}),
        ...(entry.waybackSnapshotUrl ? { waybackSnapshotUrl: entry.waybackSnapshotUrl, waybackTimestamp: entry.waybackTimestamp } : {}),
        ...(entry.renderedVia ? { renderedVia: entry.renderedVia } : {}),
        ...(entry.jobPosting ? { jobPosting: entry.jobPosting } : {}),
        ...(entry.recordCount !== undefined ? { recordCount: entry.recordCount, totalRecords: entry.totalRecords } : {}),
        ...(itemTrace ? { trace: itemTrace } : {}),
        matchedQueryTerms: 0,
        noRelevantMatch: true,
        score: 0,
        note: 'Zero query terms matched any extracted passage on this page.',
        ...(fullCleanRaw !== undefined ? { rawContent: fullCleanRaw } : {}),
        chunks: [],
      });
      continue;
    }
    const rawSelectedChunks = query
      ? rankChunksInMemory(allChunks, query, chunksPerSource).filter((c) => c.score > 0)
      : allChunks.slice(0, chunksPerSource).map((c) => ({ ...c, score: 1 }));
    const selectedChunks = rawSelectedChunks.map((c) => {
      const cleanText = sanitizeAndRedactExtractMarkdown(c.text, effectiveBase, redactPii);
      const cleanHeading = c.heading
        ? sanitizeAndRedactExtractMarkdown(c.heading, effectiveBase, redactPii).replace(/\s+/g, ' ').trim()
        : c.heading;
      return {
        ...c,
        ...(cleanHeading !== undefined ? { heading: cleanHeading } : {}),
        text: cleanText,
      };
    });
    const safeRawContent = wantRawContent
      ? query
        ? sanitizeAndRedactExtractMarkdown(
            [...selectedChunks]
              .sort((a, b) => a.ordinal - b.ordinal)
              .map((c) => (c.heading && !/^#{1,6}\s/.test(c.text.trimStart()) ? `## ${c.heading}\n${c.text}` : c.text))
              .join('\n\n...\n\n'),
            effectiveBase,
            redactPii,
          )
        : safeIndexMarkdown
      : undefined;
    results.push({
      url: u,
      ...(entry.finalUrl && entry.finalUrl !== u ? { finalUrl: entry.finalUrl } : {}),
      ...(entry.redirectInfo?.redirected ? entry.redirectInfo : {}),
      status: entry.status,
      cached: entry.cached,
      ...(safeFinalTitle ? { title: safeFinalTitle } : {}),
      ...(entry.extractorId ? { extractorId: entry.extractorId } : {}),
      ...(entry.contentState ? { contentState: entry.contentState } : {}),
      ...(entry.contentSource ? { contentSource: entry.contentSource } : {}),
      ...(entry.waybackSnapshotUrl ? { waybackSnapshotUrl: entry.waybackSnapshotUrl, waybackTimestamp: entry.waybackTimestamp } : {}),
      ...(entry.renderedVia ? { renderedVia: entry.renderedVia } : {}),
      ...(entry.jobPosting ? { jobPosting: entry.jobPosting } : {}),
      ...(entry.recordCount !== undefined ? { recordCount: entry.recordCount, totalRecords: entry.totalRecords } : {}),
      ...(itemTrace ? { trace: itemTrace } : {}),
      ...(query ? { matchedQueryTerms, score: selectedChunks[0]?.score ?? 0 } : {}),
      ...(safeRawContent !== undefined ? { rawContent: safeRawContent } : {}),
      chunks: selectedChunks,
    });
  }

  const extractBypassHosts = extractRobotsBypassHostsFromTrace(batchExtractTrace);
  if (extractBypassHosts.length > 0) {
    setActiveSpanAttribute('edgefetch.robots.bypassed', true, activeTracer ?? undefined);
    setActiveSpanAttribute('edgefetch.robots.bypass_host', extractBypassHosts.join(','), activeTracer ?? undefined);
  }

  return {
    status: 200,
    via,
    body: {
      ok: true,
      ...(isPrivateExtract ? { visibility: 'private' as const } : {}),
      ...(query ? { query } : {}),
      ...(jsonFilterStr ? { jsonFilter: jsonFilterStr } : {}),
      ...(collectionId ? { collectionId } : {}),
      ...(batchExtractTrace.length > 0 ? { trace: batchExtractTrace } : {}),
      results,
      failedResults,
    },
  };
  };
  const rawExtractOut = await (activeTracer ? activeTracer.run(runExtract) : runExtract());
  const activePackSeq = getActiveAdapterPackSeq(params.env as unknown as PackEnvFlags);
  setActiveSpanAttribute('edgefetch.pack_seq', activePackSeq, activeTracer ?? undefined);
  const mergedTrace =
    activePackSeq > 0 ? appendAdapterPackTrace(rawExtractOut.body.trace, activePackSeq) : rawExtractOut.body.trace;
  return {
    ...rawExtractOut,
    body: {
      packSeq: activePackSeq,
      ...rawExtractOut.body,
      ...(Array.isArray(mergedTrace) && mergedTrace.length > 0 ? { trace: mergedTrace } : {}),
    },
  };
}
