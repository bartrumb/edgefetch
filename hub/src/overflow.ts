/**
 * Cloudflare overflow fetch & RFC 9309 `robots.txt` evaluator (`H-S4`, `A4`, `A5`).
 *
 * Security & Politeness Invariants:
 *  - `RobotsMaxBytes = 524_288` (`512 KiB`, >= RFC 9309 §2.5 500 KiB minimum) with UTF-8 BOM stripping,
 *    RFC 9309 §2.2.2 percent-encoding normalization, exact product-token matching, and iterative O(P*T) wildcard matching.
 *  - `redirect: 'manual'` up to 5 hops: EVERY hop re-validates `https://` on port `443`, blocks credentials / IP literals /
 *    recursive self-hub hostnames, enforces per-host `pauseMs` / `Crawl-delay`, and re-checks `/robots.txt` BEFORE fetching.
 *  - Per-request (`30s`) AND total-call (`maxSeconds`) `AbortSignal` deadlines prevent hung streams from ignoring budgets.
 *  - `respectRobots: false` is rejected unless every target host matches the owner's explicit `ROBOTS_BYPASS_HOSTS` allowlist
 *    (empty/off by default) and emits a security event when used.
 */
import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from './adapter-policy';
import { parseExactRetryAfterMs, recomputeSummary, type CrawlResultItem } from './agent-hub';
import { signOutboundBotHeaders } from './bot-auth';
import { filterSafeResponseHeaders } from './framework-detect';
import { getActiveRequestTracer } from './otel';
import { appendAdapterPackTrace, getActiveAdapterPackSeq } from './pack-verify';
import { isPublicOrPrivateSuffix } from './psl';
import { extractRobotsBypassHostsFromTrace, type RobotsBypassTraceStep } from './robots-bypass';
import { classifyWafAndChallenge } from './waf';
import { callCoreWasm } from './wasm-bridge';

export const ROBOTS_MAX_BYTES = 1024 * 1024; // 1 MiB >= RFC 9309 500 KiB minimum
export const MAX_OVERFLOW_BATCH_BYTES = 18 * 1024 * 1024; // 18 MiB aggregate batch cap across all requests (`Low`)
const ROBOTS_TIMEOUT_MS = 10_000;
const PER_REQ_TIMEOUT_MS = 30_000;
const MAX_REDIRECT_HOPS = 5;
const ROBOTS_CACHE_MIN_MS = 60_000;
const ROBOTS_CACHE_MAX_MS = 86_400_000;
const ROBOTS_CACHE_DEFAULT_MS = 3_600_000;
export const ROBOTS_UNREACHABLE_CACHE_MAX_MS = 10_000; // <= 10s negative cache ceiling on transient `robots_unreachable`
const MAX_ROBOTS_CACHE_ENTRIES = 512;
export const MARKDOWN_FOR_AGENTS_ACCEPT =
  'text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, */*;q=0.7';

export interface ContentSignals {
  search?: boolean;
  aiInput?: boolean;
  aiTrain?: boolean;
}

export interface ParsedRobots {
  unreachable: boolean;
  dnsNotFound?: boolean;
  reason?: string;
  crawlDelayMs: number;
  rules: Array<{ pattern: string; allow: boolean }>;
  contentSignals?: ContentSignals;
  disallowAiInput?: boolean;
  cacheTtlMs?: number;
  doNotCacheShared?: boolean;
  /**
   * The `/robots.txt` response itself (no redirect), kept so an explicit request for the same file (e.g. `map`'s
   * Sitemap: discovery) is answered from this cache instead of a second, paced fetch. Set only for a definitive
   * 2xx (`rawBody`, <= `ROBOTS_RAW_CACHE_MAX_BYTES`) or 4xx (status only) answer.
   */
  rawStatus?: number;
  rawBody?: string;
}

/** Largest robots.txt body kept for answering explicit `/robots.txt` requests from cache. */
export const ROBOTS_RAW_CACHE_MAX_BYTES = 64 << 10;

export const DNS_NOT_FOUND_MESSAGE = 'Domain does not exist (DNS NXDOMAIN). Do not retry.';

export const SSRF_BLOCKED_INFO = {
  reason: 'ssrf' as const,
  retryable: false,
  message: 'Target or redirect resolved to a non-public/metadata IP address and was blocked.',
};

export const SCHEME_DOWNGRADE_BLOCKED_INFO = {
  reason: 'scheme_downgrade' as const,
  retryable: false,
  message: 'HTTPS-to-HTTP redirect downgrade is not permitted.',
};

/** Detects HTTPS -> HTTP redirect downgrade rejections across Go agents and Workers fetch. */
export function isSchemeDowngradeError(outcome: unknown, problem: unknown, blockedReason?: unknown): boolean {
  const br = typeof blockedReason === 'string' ? blockedReason.trim().toLowerCase() : '';
  if (br === 'scheme_downgrade') return true;
  const out = typeof outcome === 'string' ? outcome.trim().toLowerCase() : '';
  if (out === 'scheme_downgrade') return true;
  const prob = typeof problem === 'string' ? problem : '';
  if (!prob) return false;
  return /https-to-http\s+redirect\s+downgrade|scheme_downgrade|redirect\s+downgrade\s+to\s+cleartext\s+http/i.test(prob);
}

/** Scrubs internal/container DNS resolver IP:port suffixes (`on 127.0.0.11:53`, `on [::1]:53`) from error messages. */
export function scrubResolverIpFromError(raw: string): string {
  if (!raw) return raw;
  return raw
    .replace(/\s+on\s+(?:\[[0-9a-fA-F:.]+\]|(?:\d{1,3}\.){3}\d{1,3})(?::\d+)?\b/gi, '')
    .replace(/\b(?:\d{1,3}\.){3}\d{1,3}:53:?\s*/g, '')
    .replace(/\s{2,}/g, ' ')
    .trim();
}

/** Detects non-retryable DNS NXDOMAIN / host-not-found errors across Go agents and Workers fetch. */
export function isDnsNotFoundError(outcome: unknown, problem: unknown): boolean {
  const out = typeof outcome === 'string' ? outcome.trim().toLowerCase() : '';
  if (out === 'dns_not_found') return true;
  const prob = typeof problem === 'string' ? problem : '';
  if (!prob) return false;
  return /\b(?:enotfound|nxdomain|dns_not_found|eai_noname)\b|no such host|name or service not known|nodename nor servname provided|domain does not exist/i.test(
    prob,
  );
}

/** Detects SSRF / non-public peer / cloud metadata IP blocks across Go agents and Workers fetch. */
export function isSsrfBlockedError(outcome: unknown, problem: unknown, blockedReason?: unknown): boolean {
  if (isSchemeDowngradeError(outcome, problem, blockedReason)) return false;
  const br = typeof blockedReason === 'string' ? blockedReason.trim().toLowerCase() : '';
  if (br === 'ssrf') return true;
  const out = typeof outcome === 'string' ? outcome.trim().toLowerCase() : '';
  if (out === 'blocked_ssrf') return true;
  const prob = typeof problem === 'string' ? problem : '';
  if (!prob) return false;
  return /\b(?:blocked_ssrf|ssrf)\b|non-public(?:\s+ip|\s+peer|\s+address)?|metadata\s+(?:ip|endpoint|address|service)|private\s+(?:ip|network|address)|loopback\s+(?:ip|address)|link-local\s+(?:ip|address)|disallowed_url|disallowed\s+redirect\s+target|forbidden\s+redirect\s+target|resolved\s+to\s+(?:a\s+)?(?:private|loopback|link-local|reserved|non-public|internal)/i.test(
    prob,
  );
}

const TRANSIENT_SOCKET_OR_TIMEOUT_RE =
  /fetch failed|the operation was aborted due to timeout|\btimed out\b|\btimeout\b|\beconnreset\b|\betimedout\b|\beconnrefused\b|\bepipe\b|\behostunreach\b|\benetunreach\b|socket hang up|connection reset|premature close|other side closed|\bund_err_/i;

function isRetryableTransientFetchError(err: unknown, scrubbedMsg: string): boolean {
  const errObj = err && typeof err === 'object' ? (err as { name?: unknown; code?: unknown; cause?: unknown }) : null;
  const causeObj =
    errObj?.cause && typeof errObj.cause === 'object'
      ? (errObj.cause as { code?: unknown; message?: unknown })
      : null;
  const errCode = typeof errObj?.code === 'string' ? errObj.code : '';
  const causeCode = typeof causeObj?.code === 'string' ? causeObj.code : '';
  const causeMsg = typeof causeObj?.message === 'string' ? scrubResolverIpFromError(causeObj.message) : '';
  const diag = [scrubbedMsg, errCode, causeCode, causeMsg].filter(Boolean).join(' ');
  if (
    isDnsNotFoundError(undefined, diag) ||
    isSsrfBlockedError(undefined, diag) ||
    isSchemeDowngradeError(undefined, diag) ||
    /maxseconds budget exhausted|robots\.txt|content-signal|disallowed/i.test(diag)
  ) {
    return false;
  }
  const errName = typeof errObj?.name === 'string' ? errObj.name : '';
  if (errName === 'TimeoutError' || errName === 'AbortError') {
    return true;
  }
  return TRANSIENT_SOCKET_OR_TIMEOUT_RE.test(diag);
}

function isUnreservedAsciiByte(b: number): boolean {
  return (
    (b >= 0x41 && b <= 0x5a) || // A-Z
    (b >= 0x61 && b <= 0x7a) || // a-z
    (b >= 0x30 && b <= 0x39) || // 0-9
    b === 0x2d || // -
    b === 0x2e || // .
    b === 0x5f || // _
    b === 0x7e // ~
  );
}

/** Normalizes percent-encoding in `/robots.txt` rules and target paths per RFC 9309 §2.2.2. */
export function normalizeRobotsURI(raw: string): string {
  const bytes = new TextEncoder().encode(raw);
  let out = '';
  for (let i = 0; i < bytes.length; i++) {
    const b = bytes[i]!;
    if (b === 0x25 && i + 2 < bytes.length) {
      const hex = String.fromCharCode(bytes[i + 1]!, bytes[i + 2]!);
      if (/^[0-9a-fA-F]{2}$/.test(hex)) {
        const decoded = parseInt(hex, 16);
        if (isUnreservedAsciiByte(decoded)) {
          out += String.fromCharCode(decoded);
        } else {
          out += `%${hex.toUpperCase()}`;
        }
        i += 2;
        continue;
      }
    }
    if (b >= 0x80) {
      out += `%${b.toString(16).toUpperCase().padStart(2, '0')}`;
    } else {
      out += String.fromCharCode(b);
    }
  }
  return out;
}

function asciiLowerRobotsString(raw: string): string {
  let hasUpper = false;
  for (let i = 0; i < raw.length; i++) {
    const c = raw.charCodeAt(i);
    if (c >= 0x41 && c <= 0x5a) {
      hasUpper = true;
      break;
    }
  }
  if (!hasUpper) return raw;
  return raw.replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) | 32));
}

function canonicalProductToken(raw: string): string {
  let tok = asciiLowerRobotsString(trimAsciiSpaceTab(raw));
  if (!tok) return '';
  if (tok === '*') return '*';
  const slash = tok.indexOf('/');
  if (slash >= 0) {
    tok = trimAsciiSpaceTab(tok.slice(0, slash));
  }
  const sp = tok.search(/[ \t]/);
  if (sp >= 0) {
    tok = trimAsciiSpaceTab(tok.slice(0, sp));
  }
  return tok;
}

const MAX_ROBOTS_MATCH_SCAN_BYTES = 4 * 1024 * 1024; // 4 MiB complexity ceiling matching `politeness.go`

function matchRobotsPatternWithWork(rawPattern: string, target: string): { matched: boolean; work: number } {
  const anchoredEnd = rawPattern.endsWith('$');
  let pattern = anchoredEnd ? rawPattern.slice(0, -1) : rawPattern;
  if (pattern.includes('**')) {
    pattern = pattern.replace(/\*{2,}/g, '*');
  }
  if (!pattern.includes('*')) {
    return {
      matched: anchoredEnd ? target === pattern : target.startsWith(pattern),
      work: pattern.length,
    };
  }
  const trailingStar = pattern.endsWith('*');
  const parts = pattern.split('*');
  let minLen = 0;
  let lastNonEmpty = '';
  for (const p of parts) {
    if (p) {
      minLen += p.length;
      lastNonEmpty = p;
    }
  }
  if (target.length < minLen) {
    return { matched: false, work: 0 };
  }
  const firstLit = parts[0]!;
  if (firstLit && !target.startsWith(firstLit)) {
    return { matched: false, work: firstLit.length };
  }
  if (anchoredEnd && !trailingStar && lastNonEmpty && !target.endsWith(lastNonEmpty)) {
    return { matched: false, work: lastNonEmpty.length };
  }
  let pos = firstLit.length;
  let work = pos;
  let remLit = minLen - pos;
  for (let i = 1; i < parts.length; i++) {
    if (target.length - pos < remLit) {
      return { matched: false, work };
    }
    const part = parts[i]!;
    if (!part) continue;
    const idx = target.indexOf(part, pos);
    if (idx < 0) {
      return { matched: false, work: work + (target.length - pos) };
    }
    const step = idx - pos + part.length;
    pos = idx + part.length;
    work += step;
    remLit -= part.length;
  }
  return { matched: true, work };
}

/** Iterative O(P*T) wildcard matcher (`*` and trailing `$`) with zero ReDoS surface. */
export function matchRobotsPattern(rawPattern: string, target: string): boolean {
  return matchRobotsPatternWithWork(rawPattern, target).matched;
}

function trimAsciiSpaceTab(s: string): string {
  let start = 0;
  let end = s.length;
  while (start < end && (s.charCodeAt(start) === 32 || s.charCodeAt(start) === 9)) start++;
  while (end > start && (s.charCodeAt(end - 1) === 32 || s.charCodeAt(end - 1) === 9)) end--;
  return start === 0 && end === s.length ? s : s.slice(start, end);
}

function applySingleContentSignalPair(rawKey: string, rawValue: string, target: ContentSignals): boolean {
  const k = asciiLowerRobotsString(trimAsciiSpaceTab(rawKey));
  if (k !== 'search' && k !== 'ai-input' && k !== 'ai-train') return false;
  let v = trimAsciiSpaceTab(rawValue);
  if (v.length >= 2 && ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'")))) {
    v = trimAsciiSpaceTab(v.slice(1, -1));
  }
  v = asciiLowerRobotsString(v);
  if (v !== 'yes' && v !== 'no') return false;
  const allowed = v === 'yes';
  if (k === 'search') target.search = allowed;
  else if (k === 'ai-input') target.aiInput = allowed;
  else if (k === 'ai-train') target.aiTrain = allowed;
  return true;
}

function parseContentSignalLine(rawVal: string, target: ContentSignals): void {
  const bounded = rawVal.length > 524_288 ? rawVal.slice(0, 524_288) : rawVal;
  for (const seg of bounded.split(/[,;]/)) {
    if (!seg || seg.includes('\0')) continue;
    const eq = seg.indexOf('=');
    if (eq <= 0) continue;
    applySingleContentSignalPair(seg.slice(0, eq), seg.slice(eq + 1), target);
  }
}

function mergeGroupSignals(into: ContentSignals, from: ContentSignals): void {
  for (const key of ['search', 'aiInput', 'aiTrain'] as const) {
    if (from[key] !== undefined) {
      // Across multiple combined groups of the same specificity, explicit `no` (`false`) takes restrictive precedence.
      into[key] = into[key] === false ? false : from[key];
    }
  }
}

export function parseRobotsCacheControlTtlMs(cacheControlHeader: string | null | undefined, defaultMs = ROBOTS_CACHE_DEFAULT_MS): number {
  if (typeof cacheControlHeader === 'string' && cacheControlHeader.trim()) {
    const m = /(?:^|[,\s])max-age\s*=\s*"?(\d+)"?/i.exec(cacheControlHeader);
    if (m?.[1]) {
      const secs = Number(m[1]);
      if (Number.isFinite(secs) && secs >= 0) {
        return Math.min(ROBOTS_CACHE_MAX_MS, Math.max(ROBOTS_CACHE_MIN_MS, Math.round(secs * 1_000)));
      }
    }
  }
  return Math.min(ROBOTS_CACHE_MAX_MS, Math.max(ROBOTS_CACHE_MIN_MS, defaultMs));
}

function trimRobotsWSAndZeroWidth(s: string): string {
  return s.replace(/^[ \t\uFEFF\u200B\u200C\u200D\u2060]+|[ \t\uFEFF\u200B\u200C\u200D\u2060]+$/g, '');
}

function trimLeftRobotsWSAndZeroWidthRightAsciiWS(s: string): string {
  const leftTrimmed = s.replace(/^[ \t\uFEFF\u200B\u200C\u200D\u2060]+/, '');
  return trimAsciiSpaceTab(leftTrimmed);
}

function canonicalizeNormalizedRobotsTarget(norm: string): string {
  const qIdx = norm.indexOf('?');
  const pathPart = qIdx >= 0 ? norm.slice(0, qIdx) : norm;
  const queryPart = qIdx >= 0 ? norm.slice(qIdx) : '';
  if (
    pathPart.startsWith('/') &&
    !pathPart.includes('//') &&
    !pathPart.includes('/.') &&
    !pathPart.includes(';')
  ) {
    return norm;
  }
  const trailingSlash =
    pathPart.endsWith('/') || pathPart.endsWith('/.') || pathPart.endsWith('/..');
  const rawSegs = pathPart.split('/');
  const segs: string[] = [];
  for (let seg of rawSegs) {
    const semi = seg.indexOf(';');
    if (semi >= 0) seg = seg.slice(0, semi);
    if (seg === '' || seg === '.') continue;
    if (seg === '..') {
      if (segs.length > 0) segs.pop();
      continue;
    }
    segs.push(seg);
  }
  const builtPath = `/${segs.join('/')}${trailingSlash && segs.length > 0 ? '/' : ''}`;
  return `${builtPath}${queryPart}`;
}

function truncateRobotsBodyAtMaxBytes(rawBody: string): string {
  // Fast skip when UTF-16 code unit count guarantees `<= 1 MiB` UTF-8 (`max 3 bytes/unit` for non-surrogate, `4 bytes/pair` -> `2 bytes/unit`).
  if (rawBody.length <= 340_000) {
    return rawBody;
  }
  const utf8 = new TextEncoder().encode(rawBody);
  if (utf8.byteLength <= ROBOTS_MAX_BYTES) {
    return rawBody;
  }
  const sliced = new TextDecoder('utf-8', { fatal: false }).decode(utf8.subarray(0, ROBOTS_MAX_BYTES));
  let lastNl = -1;
  for (let i = sliced.length - 1; i >= 0; i--) {
    const c = sliced.charCodeAt(i);
    if (c === 10 || c === 13 || c === 0x0085 || c === 0x2028 || c === 0x2029) {
      lastNl = i;
      break;
    }
  }
  return lastNl >= 0 ? sliced.slice(0, lastNl) : '';
}

function deduplicateParsedRules(rules: Array<{ pattern: string; allow: boolean }>): Array<{ pattern: string; allow: boolean }> {
  if (rules.length <= 1) return rules;
  const seen = new Set<string>();
  const out: Array<{ pattern: string; allow: boolean }> = [];
  for (const r of rules) {
    if (!r.pattern) continue;
    const key = `${r.allow ? '1' : '0'}:${r.pattern}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(r);
  }
  return out;
}

const STRICT_CRAWL_DELAY_DECIMAL_RE = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/;

export function parseOverflowRobotsTxt(rawBody: string, userAgent = 'EdgeFetch/2.6.0'): ParsedRobots {
  const cappedBody = truncateRobotsBodyAtMaxBytes(rawBody);
  // Match Go `politeness.ParseRobotsTxt`: strip leading zero-width/BOM runes (`\uFEFF`, `\u200B`..`\u200D`, `\u2060`) and normalize line breaks.
  const body = cappedBody
    .replace(/^[\uFEFF\u200B\u200C\u200D\u2060]+/, '')
    .replace(/\r\n|\r|\u0085|\u2028|\u2029/g, '\n');
  const uaToken = canonicalProductToken(userAgent);
  const preGroupSignals: ContentSignals = {};
  const groups: Array<{
    agents: string[];
    rules: Array<{ pattern: string; allow: boolean }>;
    crawlDelayMs: number;
    signals: ContentSignals;
  }> = [];
  let cur = {
    agents: [] as string[],
    rules: [] as Array<{ pattern: string; allow: boolean }>,
    crawlDelayMs: 0,
    signals: {} as ContentSignals,
  };
  let seenDirective = false;
  let seenAnyUserAgent = false;

  for (const rawLine of body.split('\n')) {
    const hashIdx = rawLine.indexOf('#');
    const noComment = hashIdx >= 0 ? rawLine.slice(0, hashIdx) : rawLine;
    // Match Go `politeness.ParseRobotsTxt`: left-trim zero-width + ASCII space/tab; right-trim ASCII space/tab only!
    const line = trimLeftRobotsWSAndZeroWidthRightAsciiWS(noComment);
    if (!line) {
      // RFC 9309 §2.2.1: blank lines inside a group do NOT close the current User-agent group.
      continue;
    }
    const colon = line.indexOf(':');
    if (colon <= 0) continue;
    const rawField = line.slice(0, colon);
    if (rawField.includes('\0')) continue;
    const field = asciiLowerRobotsString(trimRobotsWSAndZeroWidth(rawField));
    const rawVal = trimAsciiSpaceTab(line.slice(colon + 1));
    const nulIdx = rawVal.indexOf('\0');
    const val = nulIdx >= 0 ? trimAsciiSpaceTab(rawVal.slice(0, nulIdx)) : rawVal;
    if (field === 'user-agent') {
      seenAnyUserAgent = true;
      if (seenDirective && cur.agents.length > 0) {
        groups.push(cur);
        cur = { agents: [], rules: [], crawlDelayMs: 0, signals: {} };
        seenDirective = false;
      }
      const parsedUa = canonicalProductToken(val);
      if (!parsedUa) {
        continue;
      }
      cur.agents.push(parsedUa);
    } else if (field === 'allow' && cur.agents.length > 0) {
      seenDirective = true;
      if (val !== '') {
        const norm = normalizeRobotsURI(val);
        if (norm.startsWith('/') || norm.startsWith('*')) {
          cur.rules.push({ pattern: norm, allow: true });
        }
      }
    } else if (field === 'disallow' && cur.agents.length > 0) {
      seenDirective = true;
      if (val !== '') {
        const norm = normalizeRobotsURI(val);
        if (norm.startsWith('/') || norm.startsWith('*')) {
          cur.rules.push({ pattern: norm, allow: false });
        }
      }
    } else if (field === 'crawl-delay' && cur.agents.length > 0) {
      seenDirective = true;
      if (STRICT_CRAWL_DELAY_DECIMAL_RE.test(val)) {
        const secs = Number(val);
        if (Number.isFinite(secs) && secs > 0) {
          cur.crawlDelayMs = secs >= 30 ? 30_000 : Math.floor((secs * 1e9) / 1e6);
        }
      }
    } else if (field === 'content-signal') {
      if (cur.agents.length > 0) {
        seenDirective = true;
        if (rawVal) parseContentSignalLine(rawVal, cur.signals);
      } else if (!seenAnyUserAgent && rawVal) {
        parseContentSignalLine(rawVal, preGroupSignals);
      }
    }
  }
  if (cur.agents.length > 0) groups.push(cur);

  const specific: Array<{ pattern: string; allow: boolean }> = [];
  const wildcard: Array<{ pattern: string; allow: boolean }> = [];
  const specificSignals: ContentSignals = {};
  const wildcardSignals: ContentSignals = {};
  let specificDelay = 0;
  let wildcardDelay = 0;
  let hasSpecific = false;

  for (const g of groups) {
    const matchesSpecific = Boolean(uaToken && g.agents.includes(uaToken));
    const matchesWildcard = g.agents.includes('*');
    if (matchesSpecific) {
      hasSpecific = true;
      specific.push(...g.rules);
      specificDelay = Math.max(specificDelay, g.crawlDelayMs);
      mergeGroupSignals(specificSignals, g.signals);
    }
    if (matchesWildcard) {
      wildcard.push(...g.rules);
      wildcardDelay = Math.max(wildcardDelay, g.crawlDelayMs);
      mergeGroupSignals(wildcardSignals, g.signals);
    }
  }

  // Inherit unset Content-Signal keys from `*` groups, and fall back to pre-group `Content-Signal:` lines.
  const winningSignals: ContentSignals = {};
  for (const key of ['search', 'aiInput', 'aiTrain'] as const) {
    const resolved =
      hasSpecific && specificSignals[key] !== undefined
        ? specificSignals[key]
        : wildcardSignals[key] !== undefined
          ? wildcardSignals[key]
          : preGroupSignals[key];
    if (resolved !== undefined) {
      winningSignals[key] = resolved;
    }
  }

  const hasAnySignal =
    winningSignals.search !== undefined || winningSignals.aiInput !== undefined || winningSignals.aiTrain !== undefined;
  const disallowAiInput = winningSignals.aiInput === false;
  const chosenRules = deduplicateParsedRules(hasSpecific ? specific : wildcard);

  return {
    unreachable: false,
    ...(disallowAiInput ? { reason: 'content-signal: ai-input=no in robots.txt', disallowAiInput: true } : {}),
    ...(hasAnySignal ? { contentSignals: winningSignals } : {}),
    crawlDelayMs: hasSpecific ? specificDelay : wildcardDelay,
    rules: chosenRules,
  };
}

function isSingleNormalizedTargetAllowed(rules: Array<{ pattern: string; allow: boolean }>, target: string): boolean {
  const ordered = [...rules]
    .filter((r) => Boolean(r.pattern))
    .sort((a, b) => {
      if (a.pattern.length !== b.pattern.length) return b.pattern.length - a.pattern.length;
      if (a.allow !== b.allow) return a.allow ? -1 : 1;
      return 0;
    });
  let scanned = 0;
  for (const r of ordered) {
    const { matched, work } = matchRobotsPatternWithWork(r.pattern, target);
    scanned += work;
    if (matched) return r.allow;
    if (scanned > MAX_ROBOTS_MATCH_SCAN_BYTES) {
      return false;
    }
  }
  return true;
}

export function isRobotsAllowed(entry: ParsedRobots, rawPathAndQuery: string): boolean {
  if (entry.unreachable || entry.dnsNotFound || entry.disallowAiInput) return false;
  if (entry.rules.length === 0) return true;
  let pathOnly = rawPathAndQuery || '/';
  const hashIdx = pathOnly.indexOf('#');
  if (hashIdx >= 0) pathOnly = pathOnly.slice(0, hashIdx);
  if (!pathOnly) pathOnly = '/';
  const normRaw = normalizeRobotsURI(pathOnly);
  if (!isSingleNormalizedTargetAllowed(entry.rules, normRaw)) {
    return false;
  }
  const normCanon = canonicalizeNormalizedRobotsTarget(normRaw);
  if (normCanon !== normRaw && !isSingleNormalizedTargetAllowed(entry.rules, normCanon)) {
    return false;
  }
  return true;
}

export function parseHostAllowlist(raw?: string): string[] {
  if (!raw?.trim()) return [];
  const merged = callCoreWasm<{ envHosts?: string[] }>('robots_bypass_merge', {
    envRaw: raw,
    storedJson: '',
    allowPrivate: false,
  });
  return Array.isArray(merged.envHosts) ? merged.envHosts : [];
}

export function isHostInAllowlist(host: string, allowlist: string[]): boolean {
  const h = host.trim();
  if (!h || allowlist.length === 0) return false;
  return callCoreWasm<{ allowed: boolean }>('robots_bypass_match', { host: h, allowlist }).allowed === true;
}

/** Validates a raw JSON call body against the owner's `ROBOTS_BYPASS_HOSTS` policy (`A5`) via Go WASM. */
export function validateCallRobotsPolicy(
  rawBody: string,
  bypassAllowlist: string[],
): { ok: true; bypassedHosts: string[] } | { ok: false; error: string; message: string } {
  if (!rawBody.includes('false')) {
    return { ok: true, bypassedHosts: [] };
  }
  const decision = callCoreWasm<{
    ok: boolean;
    error?: string;
    message?: string;
    bypassedHosts?: string[];
  }>('robots_bypass_check_call', {
    rawBody,
    allowlist: bypassAllowlist,
  });
  if (!decision.ok) {
    return {
      ok: false,
      error: decision.error ?? 'robots_required',
      message: decision.message ?? 'disabling robots.txt is not permitted',
    };
  }
  return {
    ok: true,
    bypassedHosts: Array.isArray(decision.bypassedHosts) ? decision.bypassedHosts : [],
  };
}

const DISALLOWED_HOST_SUFFIXES = [
  '.localhost',
  '.localhost.localdomain',
  '.local',
  '.internal',
  '.arpa',
  '.intranet',
  '.corp',
  '.lan',
  '.nip.io',
  '.sslip.io',
  '.xip.io',
  '.localtest.me',
  '.lvh.me',
  '.vcap.me',
  '.traefik.me',
  '.1u.ms',
  '.rebind.network',
];

const DISALLOWED_EXACT_HOSTS = new Set([
  'localhost',
  'localhost.localdomain',
  'nip.io',
  'sslip.io',
  'xip.io',
  'localtest.me',
  'lvh.me',
  'vcap.me',
  'traefik.me',
  '1u.ms',
  'rebind.network',
  'metadata.goog',
  'metadata.google.internal',
  'instance-data.ec2.internal',
]);

/**
 * Validates that a hostname is a public internet DNS name and NOT an IP literal, numeric/hex IPv4 obfuscation,
 * loopback/LAN/metadata name, wildcard DNS-rebinding domain, or recursive self-hub hostname.
 */
export function isSafePublicHostname(rawHost: string, selfHost?: string): boolean {
  const host = rawHost.trim().toLowerCase().replace(/\.+$/, '');
  if (!host || host.length > 253 || !host.includes('.') || /[\s\0-\x1f]/.test(host)) {
    return false;
  }
  if (host.includes(':') || host.startsWith('[') || host.endsWith(']')) {
    return false;
  }
  if (DISALLOWED_EXACT_HOSTS.has(host)) {
    return false;
  }
  for (const suffix of DISALLOWED_HOST_SUFFIXES) {
    if (host.endsWith(suffix)) return false;
  }
  const canonicalSelf = selfHost?.trim().toLowerCase().replace(/\.+$/, '') ?? '';
  if (canonicalSelf && host === canonicalSelf) {
    return false;
  }
  const labels = host.split('.');
  if (labels.some((lbl) => !lbl || lbl.startsWith('-') || lbl.endsWith('-'))) {
    return false;
  }
  // ICANN TLDs are never purely numeric or hex; rejecting numeric/hex final labels blocks dotted IPv4,
  // 2/3-part IPv4 (`127.1`), octal (`0177.0.0.1`), hex (`0x7f.0.0.1`), and integer IPv4s (`2130706433`).
  const tld = labels[labels.length - 1]!;
  if (/^(?:\d+|0x[0-9a-f]+)$/i.test(tld)) {
    return false;
  }
  if (isPublicOrPrivateSuffix(host)) {
    return false;
  }
  return true;
}

function isNonPublicIpv4Octets(a: number, b: number, c: number, d: number): boolean {
  if (a === 0 || a === 10 || a === 127 || a >= 224) return true;
  if (a === 100 && b >= 64 && b <= 127) return true; // RFC 6598 CGNAT
  if (a === 169 && b === 254) return true; // RFC 3927 link-local / cloud IMDS
  if (a === 172 && b >= 16 && b <= 31) return true; // RFC 1918
  if (a === 192 && b === 168) return true; // RFC 1918
  if (a === 192 && b === 0 && (c === 0 || c === 2)) return true; // IETF / TEST-NET-1
  if (a === 192 && b === 88 && c === 99) return true; // 6to4 relay anycast
  if (a === 198 && (b === 18 || b === 19)) return true; // benchmarking
  if (a === 198 && b === 51 && c === 100) return true; // TEST-NET-2
  if (a === 203 && b === 0 && c === 113) return true; // TEST-NET-3
  void d;
  return false;
}

/** Classifies normalized `URL.hostname` (or raw host) if it is an IPv4/IPv6 address literal. */
export function classifyIpLiteralHost(rawHost: string): 'private_ip' | 'public_ip' | null {
  const host = rawHost.trim().toLowerCase().replace(/\.+$/, '');
  if (!host) return null;
  if (host.startsWith('[') || host.endsWith(']') || host.includes(':')) {
    const inner = host.replace(/^\[|\]$/g, '');
    if (
      inner === '::' ||
      inner === '::1' ||
      inner.startsWith('fe8') ||
      inner.startsWith('fe9') ||
      inner.startsWith('fea') ||
      inner.startsWith('feb') ||
      inner.startsWith('fc') ||
      inner.startsWith('fd') ||
      inner.startsWith('ff') ||
      inner.startsWith('2001:db8:') ||
      inner.startsWith('100::')
    ) {
      return 'private_ip';
    }
    const mappedHex = /^::ffff:([0-9a-f]{1,4}):([0-9a-f]{1,4})$/i.exec(inner);
    if (mappedHex) {
      const hi = parseInt(mappedHex[1]!, 16);
      const lo = parseInt(mappedHex[2]!, 16);
      return isNonPublicIpv4Octets((hi >> 8) & 0xff, hi & 0xff, (lo >> 8) & 0xff, lo & 0xff) ? 'private_ip' : 'public_ip';
    }
    const mappedDot = /^::ffff:(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/i.exec(inner);
    if (mappedDot) {
      const [a, b, c, d] = [Number(mappedDot[1]), Number(mappedDot[2]), Number(mappedDot[3]), Number(mappedDot[4])];
      if (a <= 255 && b <= 255 && c <= 255 && d <= 255) {
        return isNonPublicIpv4Octets(a, b, c, d) ? 'private_ip' : 'public_ip';
      }
    }
    return 'public_ip';
  }
  const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host);
  if (v4) {
    const [a, b, c, d] = [Number(v4[1]), Number(v4[2]), Number(v4[3]), Number(v4[4])];
    if (a <= 255 && b <= 255 && c <= 255 && d <= 255) {
      return isNonPublicIpv4Octets(a, b, c, d) ? 'private_ip' : 'public_ip';
    }
    return 'private_ip';
  }
  const labels = host.split('.');
  const tld = labels[labels.length - 1] ?? '';
  if (/^(?:\d+|0x[0-9a-f]+)$/i.test(tld)) {
    return 'private_ip';
  }
  return null;
}

export type TargetUrlRejectionReason =
  | 'ssrf'
  | 'ip_literal_not_allowed'
  | 'scheme_not_allowed'
  | 'port_not_allowed'
  | 'credentials_not_allowed'
  | 'invalid_url';

/** Validates a public `https://` target URL on port 443 against SSRF, DNS-rebinding, and recursive self-hub fetching. */
export function validatePublicHttpsTargetUrl(
  raw: unknown,
  selfHost?: string,
):
  | { ok: true; url: URL; normalized: string }
  | { ok: false; error: 'invalid_url'; reason: TargetUrlRejectionReason; message: string } {
  if (typeof raw !== 'string' || !raw.trim()) {
    return { ok: false, error: 'invalid_url', reason: 'invalid_url', message: 'url must be a non-empty https:// string' };
  }
  let u: URL;
  try {
    u = new URL(raw.trim());
  } catch {
    return { ok: false, error: 'invalid_url', reason: 'invalid_url', message: `invalid URL: ${raw}` };
  }
  if (u.protocol !== 'https:') {
    return { ok: false, error: 'invalid_url', reason: 'scheme_not_allowed', message: 'only https:// URLs are permitted' };
  }
  if (u.username || u.password) {
    return {
      ok: false,
      error: 'invalid_url',
      reason: 'credentials_not_allowed',
      message: 'URLs with embedded credentials are not permitted',
    };
  }
  if (u.port && u.port !== '443') {
    return { ok: false, error: 'invalid_url', reason: 'port_not_allowed', message: 'only port 443 is permitted' };
  }
  if (!isSafePublicHostname(u.hostname, selfHost)) {
    const ipKind = classifyIpLiteralHost(u.hostname);
    if (ipKind === 'public_ip') {
      return {
        ok: false,
        error: 'invalid_url',
        reason: 'ip_literal_not_allowed',
        message: `IP address literals are not allowed (${u.hostname}); provide a public DNS hostname.`,
      };
    }
    if (ipKind === 'private_ip') {
      return {
        ok: false,
        error: 'invalid_url',
        reason: 'ssrf',
        message: `disallowed non-public IP address (${u.hostname}): private, loopback, and metadata IPs are blocked`,
      };
    }
    return { ok: false, error: 'invalid_url', reason: 'ssrf', message: `disallowed hostname: ${u.hostname}` };
  }
  return { ok: true, url: u, normalized: u.toString() };
}

/**
 * Validates a node/remote-supplied `finalUrl` against public-HTTPS SSRF rules, returning the
 * canonical normalized URL when valid or `fallbackUrl` when absent/invalid.
 */
export function resolveValidatedFinalUrl(rawFinal: unknown, fallbackUrl: string, selfHost?: string): string {
  if (typeof rawFinal !== 'string' || !rawFinal.trim()) {
    return fallbackUrl;
  }
  const check = validatePublicHttpsTargetUrl(rawFinal, selfHost);
  return check.ok ? check.normalized : fallbackUrl;
}

/** Validates all target URLs inside a serialized Hub fetch call payload before dispatching to any agent or container. */
export function validateCallTargetUrls(
  rawBody: string,
  selfHost?: string,
): { ok: true } | { ok: false; error: 'invalid_url'; message: string } {
  let parsed: {
    requests?: Array<{
      url?: unknown;
      sessionId?: unknown;
      actions?: Array<{ type?: unknown; url?: unknown }>;
      interact?: {
        sessionId?: unknown;
        actions?: Array<{ type?: unknown; url?: unknown }>;
      };
    }>;
  };
  try {
    parsed = JSON.parse(rawBody) as typeof parsed;
  } catch {
    return { ok: true }; // downstream handles malformed JSON
  }
  const reqs = Array.isArray(parsed.requests) ? parsed.requests : [];
  for (let i = 0; i < reqs.length; i++) {
    const req = reqs[i];
    if (!req || typeof req !== 'object') continue;
    const rawUrl = req.url;
    const resumeSessionId =
      (typeof req.sessionId === 'string' && req.sessionId.trim()) ||
      (req.interact && typeof req.interact === 'object' && typeof req.interact.sessionId === 'string' && req.interact.sessionId.trim()) ||
      '';
    const hasSessionResume = resumeSessionId.length > 0;
    if ((rawUrl === undefined || (typeof rawUrl === 'string' && rawUrl.trim() === '')) && hasSessionResume) {
      // Allowed for `interact` session resume / close turns where `url` is omitted.
    } else if (rawUrl !== undefined) {
      const check = validatePublicHttpsTargetUrl(rawUrl, selfHost);
      if (!check.ok) {
        return { ok: false, error: 'invalid_url', message: `request ${i}: ${check.message}` };
      }
    }
    const allActions = [
      ...(Array.isArray(req.actions) ? req.actions : []),
      ...(req.interact && typeof req.interact === 'object' && Array.isArray(req.interact.actions) ? req.interact.actions : []),
    ];
    for (let j = 0; j < allActions.length; j++) {
      const act = allActions[j];
      if (act && typeof act === 'object' && String(act.type ?? '').toLowerCase() === 'navigate') {
        const navCheck = validatePublicHttpsTargetUrl(act.url, selfHost);
        if (!navCheck.ok) {
          return { ok: false, error: 'invalid_url', message: `request ${i} action ${j}: ${navCheck.message}` };
        }
      }
    }
  }
  return { ok: true };
}

function isDisallowedOverflowUrl(u: URL, canonicalSelf: string): boolean {
  return (
    u.protocol !== 'https:' ||
    Boolean(u.username || u.password) ||
    Boolean(u.port && u.port !== '443') ||
    !isSafePublicHostname(u.hostname, canonicalSelf)
  );
}

function overflowBytesToHex(buf: ArrayBuffer | Uint8Array): string {
  const view = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  let out = '';
  for (let i = 0; i < view.length; i++) out += view[i]!.toString(16).padStart(2, '0');
  return out;
}

function bytesToBase64(bytes: Uint8Array): string {
  const chunkSize = 0x8000;
  const parts: string[] = [];
  for (let i = 0; i < bytes.byteLength; i += chunkSize) {
    const slice = bytes.subarray(i, Math.min(bytes.byteLength, i + chunkSize));
    parts.push(String.fromCharCode(...slice));
  }
  return btoa(parts.join(''));
}

const TEXTUAL_WIRE_CONTENT_TYPE_RE =
  /^(?:text\/|application\/(?:xhtml\+xml|xml|json|ld\+json|problem\+json|atom\+xml|rss\+xml)\b|[a-z0-9.+-]+\/[a-z0-9.+-]+\+(?:xml|json)\b)/i;
const WIRE_CT_CHARSET_RE = /;\s*charset\s*=\s*(?:"([^"]+)"|'([^']+)'|([^\s;]+))/i;
const HTML_META_CHARSET_RE = /<meta\b[^>]{0,240}\bcharset\s*=\s*(?:["']\s*)?([A-Za-z0-9._-]{2,40})/i;

function isTextualWireContentType(contentType?: unknown): boolean {
  if (typeof contentType !== 'string') return false;
  const media = contentType.split(';')[0]!.trim().toLowerCase();
  if (!media) return false;
  return TEXTUAL_WIRE_CONTENT_TYPE_RE.test(media);
}

function hasBinaryControlBytes(bytes: Uint8Array): boolean {
  const sampleLen = Math.min(bytes.byteLength, 4096);
  if (sampleLen === 0) return false;
  let ctrlCount = 0;
  for (let i = 0; i < sampleLen; i++) {
    const b = bytes[i]!;
    if (b === 0) return true;
    if ((b < 0x20 && b !== 0x09 && b !== 0x0a && b !== 0x0d && b !== 0x0c) || b === 0x7f) {
      ctrlCount++;
    }
  }
  return ctrlCount / sampleLen > 0.02;
}

function normalizeTextDecoderLabel(rawLabel: string): string {
  const lower = rawLabel.trim().toLowerCase();
  if (!lower || lower === 'utf-8' || lower === 'utf8' || lower === 'iso-8859-1' || lower === 'iso_8859-1' || lower === 'latin1' || lower === 'latin-1' || lower === 'us-ascii' || lower === 'ascii') {
    return 'windows-1252';
  }
  return lower;
}

const WIN1252_C1_MAP: Readonly<Record<number, string>> = {
  0x80: '\u20ac', 0x82: '\u201a', 0x83: '\u0192', 0x84: '\u201e', 0x85: '\u2026', 0x86: '\u2020', 0x87: '\u2021',
  0x88: '\u02c6', 0x89: '\u2030', 0x8a: '\u0160', 0x8b: '\u2039', 0x8c: '\u0152', 0x8e: '\u017d', 0x91: '\u2018',
  0x92: '\u2019', 0x93: '\u201c', 0x94: '\u201d', 0x95: '\u2022', 0x96: '\u2013', 0x97: '\u2014', 0x98: '\u02dc',
  0x99: '\u2122', 0x9a: '\u0161', 0x9b: '\u203a', 0x9c: '\u0153', 0x9e: '\u017e', 0x9f: '\u0178',
};

function fixSmallIcuWindows1252(s: string): string {
  return /[\u0080-\u009f]/.test(s)
    ? s.replace(/[\u0080-\u009f]/g, (ch) => WIN1252_C1_MAP[ch.charCodeAt(0)] ?? ch)
    : s;
}

export function decodeNonUtf8TextBytes(bytes: Uint8Array, contentType?: unknown): string | null {
  if (!isTextualWireContentType(contentType) || hasBinaryControlBytes(bytes)) {
    return null;
  }
  const ctStr = String(contentType);
  let label = '';
  const ctMatch = WIRE_CT_CHARSET_RE.exec(ctStr);
  if (ctMatch) {
    label = ctMatch[1] ?? ctMatch[2] ?? ctMatch[3] ?? '';
  }
  if (!label && (ctStr.toLowerCase().includes('html') || ctStr.toLowerCase().includes('xml'))) {
    const headLen = Math.min(bytes.byteLength, 2048);
    let asciiHead = '';
    for (let i = 0; i < headLen; i++) {
      const c = bytes[i]!;
      asciiHead += c >= 0x20 && c < 0x7f ? String.fromCharCode(c) : ' ';
    }
    const metaMatch = HTML_META_CHARSET_RE.exec(asciiHead);
    if (metaMatch?.[1]) {
      label = metaMatch[1];
    }
  }
  const normalized = normalizeTextDecoderLabel(label);
  try {
    const out = new TextDecoder(normalized, { fatal: false }).decode(bytes);
    return normalized === 'windows-1252' ? fixSmallIcuWindows1252(out) : out;
  } catch {
    try {
      return fixSmallIcuWindows1252(new TextDecoder('windows-1252', { fatal: false }).decode(bytes));
    } catch {
      return null;
    }
  }
}

export function decodeBase64TextWireBody(base64Body: unknown, contentType?: unknown): string | null {
  if (typeof base64Body !== 'string' || base64Body.length === 0 || !isTextualWireContentType(contentType)) {
    return null;
  }
  try {
    const binStr = atob(base64Body);
    const bytes = new Uint8Array(binStr.length);
    for (let i = 0; i < binStr.length; i++) {
      bytes[i] = binStr.charCodeAt(i);
    }
    try {
      if (!hasBinaryControlBytes(bytes)) {
        return new TextDecoder('utf-8', { fatal: true }).decode(bytes);
      }
      return null;
    } catch {
      return decodeNonUtf8TextBytes(bytes, contentType);
    }
  } catch {
    return null;
  }
}

function trimTrailingIncompleteUtf8(bytes: Uint8Array): Uint8Array {
  const n = bytes.byteLength;
  if (n === 0) return bytes;
  let i = n - 1;
  while (i >= 0 && n - i <= 3 && (bytes[i]! & 0xc0) === 0x80) {
    i--;
  }
  if (i < 0) return bytes;
  const b = bytes[i]!;
  let expectedLen = 1;
  if ((b & 0xe0) === 0xc0) expectedLen = 2;
  else if ((b & 0xf0) === 0xe0) expectedLen = 3;
  else if ((b & 0xf8) === 0xf0) expectedLen = 4;
  if (expectedLen > 1 && n - i < expectedLen) {
    return bytes.subarray(0, i);
  }
  return bytes;
}

export function encodeBodyForWire(
  bytes: Uint8Array,
  contentType?: string,
): { body: string; bodyEncoding: 'utf-8' | 'base64' } {
  try {
    const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
    return { body: text, bodyEncoding: 'utf-8' };
  } catch {
    if (contentType) {
      const decoded = decodeNonUtf8TextBytes(bytes, contentType);
      if (decoded !== null) {
        return { body: decoded, bodyEncoding: 'utf-8' };
      }
    }
    return { body: bytesToBase64(bytes), bodyEncoding: 'base64' };
  }
}

async function readBoundedBytes(
  body: ReadableStream<Uint8Array> | null,
  maxBytes: number,
  signal: AbortSignal,
): Promise<{ bytes: Uint8Array; truncated: boolean }> {
  if (!body) return { bytes: new Uint8Array(0), truncated: false };
  const reader = body.getReader();
  const onAbort = () => {
    reader.cancel('aborted').catch(() => undefined);
  };
  signal.addEventListener('abort', onAbort, { once: true });
  const chunks: Uint8Array[] = [];
  let total = 0;
  let truncated = false;
  try {
    for (;;) {
      if (signal.aborted) throw signal.reason ?? new Error('aborted');
      const { done, value } = await reader.read();
      if (done) break;
      if (value) {
        if (total + value.byteLength > maxBytes) {
          truncated = true;
          const keep = Math.max(0, maxBytes - total);
          if (keep > 0) {
            chunks.push(value.subarray(0, keep));
            total += keep;
          }
          await reader.cancel().catch(() => undefined);
          break;
        }
        chunks.push(value);
        total += value.byteLength;
      }
    }
  } finally {
    signal.removeEventListener('abort', onAbort);
  }
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.byteLength;
  }
  return { bytes: out, truncated };
}

const hubRobotsTtlCache = new Map<string, { entry: ParsedRobots; expiresAt: number }>();
const processHostLastFetchAt = new Map<string, number>();
const processHostLocks = new Map<string, Promise<void>>();

export function resetOverflowRobotsCacheForTests(): void {
  hubRobotsTtlCache.clear();
  processHostLastFetchAt.clear();
  processHostLocks.clear();
}

export async function acquireOverflowHostLock(host: string): Promise<() => void> {
  const prev = processHostLocks.get(host) ?? Promise.resolve();
  let release!: () => void;
  const current = new Promise<void>((resolve) => {
    release = resolve;
  });
  const chained = prev.then(() => current, () => current);
  processHostLocks.set(host, chained);
  await prev;
  return () => {
    release();
    if (processHostLocks.get(host) === chained) {
      processHostLocks.delete(host);
    }
  };
}

export function getProcessHostLastFetchAt(host: string): number | undefined {
  return processHostLastFetchAt.get(host);
}

export function recordProcessHostFetch(host: string, atMs: number): void {
  if (processHostLastFetchAt.size >= MAX_ROBOTS_CACHE_ENTRIES && !processHostLastFetchAt.has(host)) {
    const oldest = processHostLastFetchAt.keys().next().value;
    if (oldest !== undefined) processHostLastFetchAt.delete(oldest);
  }
  processHostLastFetchAt.set(host, atMs);
}

function readCachedHubRobots(cacheKey: string, now: number): ParsedRobots | undefined {
  const hit = hubRobotsTtlCache.get(cacheKey);
  if (!hit) return undefined;
  if (now >= hit.expiresAt) {
    hubRobotsTtlCache.delete(cacheKey);
    return undefined;
  }
  return hit.entry;
}

function storeCachedHubRobots(cacheKey: string, entry: ParsedRobots, now: number): void {
  if (entry.doNotCacheShared) return;
  if (entry.unreachable && (entry.cacheTtlMs ?? ROBOTS_UNREACHABLE_CACHE_MAX_MS) <= 0) return;
  const clampedTtl = entry.unreachable
    ? Math.min(ROBOTS_UNREACHABLE_CACHE_MAX_MS, Math.max(1_000, entry.cacheTtlMs ?? ROBOTS_UNREACHABLE_CACHE_MAX_MS))
    : Math.min(ROBOTS_CACHE_MAX_MS, Math.max(ROBOTS_CACHE_MIN_MS, entry.cacheTtlMs ?? ROBOTS_CACHE_DEFAULT_MS));
  hubRobotsTtlCache.delete(cacheKey);
  hubRobotsTtlCache.set(cacheKey, { entry, expiresAt: now + clampedTtl });
  while (hubRobotsTtlCache.size > MAX_ROBOTS_CACHE_ENTRIES) {
    const oldest = hubRobotsTtlCache.keys().next().value;
    if (oldest === undefined) break;
    hubRobotsTtlCache.delete(oldest);
  }
}

const AUTO_KIND_ACCEPTABLE_CT_RE =
  /^(?:text\/[a-z0-9.+-]+|application\/(?:[a-z0-9.+-]*\+)?(?:json|xml)|application\/(?:xhtml\+xml|rss\+xml|atom\+xml|x-ndjson|yaml|x-yaml|csv|javascript|ecmascript))(?:[;\s]|$)/i;

const OVERFLOW_VALID_HEADER_NAME_RE = /^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$/;
const OVERFLOW_FORBIDDEN_EXACT_HEADERS = new Set([
  'host',
  'user-agent',
  'authorization',
  'cookie',
  'cookie2',
  'set-cookie',
  'connection',
  'keep-alive',
  'proxy-authenticate',
  'proxy-authorization',
  'proxy-connection',
  'te',
  'trailer',
  'transfer-encoding',
  'upgrade',
  'content-length',
  'via',
  'forwarded',
  'signature',
  'signature-input',
  'signature-agent',
]);

function isForbiddenOverflowCustomHeader(lower: string): boolean {
  if (OVERFLOW_FORBIDDEN_EXACT_HEADERS.has(lower)) return true;
  return (
    lower.startsWith('proxy-') ||
    lower.startsWith('sec-') ||
    lower.startsWith('cf-') ||
    lower.startsWith('x-forwarded-') ||
    lower.startsWith('x-real-ip')
  );
}

function isPrintableAsciiHeaderValue(value: unknown): value is string {
  if (typeof value !== 'string') return false;
  if (!value.trim()) return false;
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code > 0x7e) return false;
  }
  return true;
}

function readCallerHeaderCaseInsensitive(
  hdrs: Record<string, unknown> | undefined,
  targetNameLower: string,
): string | undefined {
  if (!hdrs || typeof hdrs !== 'object' || Array.isArray(hdrs)) return undefined;
  for (const [k, v] of Object.entries(hdrs)) {
    if (k.toLowerCase() === targetNameLower && isPrintableAsciiHeaderValue(v)) {
      return v.trim();
    }
  }
  return undefined;
}

export async function fetchOverflowRobots(
  origin: string,
  userAgent: string,
  fetchFn: typeof fetch,
  budgetDeadlineAt: number,
  canonicalSelf = '',
): Promise<ParsedRobots> {
  const remMs = budgetDeadlineAt - Date.now();
  if (remMs <= 0) {
    return {
      unreachable: true,
      reason: 'robots_unreachable: request budget exhausted before robots.txt check',
      crawlDelayMs: 0,
      rules: [],
      cacheTtlMs: 0,
      doNotCacheShared: true,
    };
  }
  const callerBudgetConstrained = remMs < ROBOTS_TIMEOUT_MS;
  const hardTimeoutMs = Math.min(ROBOTS_TIMEOUT_MS, remMs);
  const controller = new AbortController();
  const signal = controller.signal;
  let timerId: ReturnType<typeof setTimeout> | undefined;
  let hardKillTimerId: ReturnType<typeof setTimeout> | undefined;
  const deadlinePromise = new Promise<never>((_, reject) => {
    timerId = setTimeout(() => {
      const err = new Error(`robots.txt timed out after ${hardTimeoutMs}ms`);
      controller.abort(err);
      // Give `readBoundedBytes` `reader.cancel()` one tick (`50ms`) to resolve partial `200` streams cleanly per RFC 9309,
      // then force-reject if an uncooperative `fetchFn` or custom stream ignores `signal` & `cancel()`.
      hardKillTimerId = setTimeout(() => reject(err), 50);
    }, hardTimeoutMs);
  });

  let currentRobotsHop = 0;
  const runRobotsFetch = async (): Promise<ParsedRobots> => {
    let curUrl = `${origin}/robots.txt`;
    let retriedTransient5xx = false;
    for (let hop = 0; hop <= MAX_REDIRECT_HOPS; hop++) {
      currentRobotsHop = hop;
      const parsedCur = new URL(curUrl);
      if (isDisallowedOverflowUrl(parsedCur, canonicalSelf)) {
        return {
          unreachable: true,
          reason: 'robots_unreachable: robots.txt disallowed redirect target',
          crawlDelayMs: 15_000,
          rules: [],
          cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
        };
      }
      let resp = await fetchFn(curUrl, {
        method: 'GET',
        headers: { 'user-agent': userAgent, accept: 'text/plain,*/*;q=0.8' },
        redirect: 'manual',
        signal,
      });
      // Polite single retry (250ms delay within the 10s total robots budget) on transient gateway 502/503/504 errors
      if (
        !retriedTransient5xx &&
        (resp.status === 502 || resp.status === 503 || resp.status === 504) &&
        !signal.aborted &&
        budgetDeadlineAt - Date.now() > 400
      ) {
        retriedTransient5xx = true;
        await resp.body?.cancel().catch(() => undefined);
        await new Promise<void>((resolve, reject) => {
          const retryTimer = setTimeout(() => {
            signal.removeEventListener('abort', onRetryAbort);
            resolve();
          }, 250);
          const onRetryAbort = () => {
            clearTimeout(retryTimer);
            reject(signal.reason ?? new Error('aborted'));
          };
          if (signal.aborted) {
            onRetryAbort();
            return;
          }
          signal.addEventListener('abort', onRetryAbort, { once: true });
        });
        resp = await fetchFn(curUrl, {
          method: 'GET',
          headers: { 'user-agent': userAgent, accept: 'text/plain,*/*;q=0.8' },
          redirect: 'manual',
          signal,
        });
      }
      if (resp.status >= 300 && resp.status < 400) {
        await resp.body?.cancel().catch(() => undefined);
        const loc = resp.headers.get('location')?.trim();
        if (!loc) {
          return {
            unreachable: true,
            reason: `robots_unreachable: robots.txt redirect failed (HTTP ${resp.status})`,
            crawlDelayMs: 15_000,
            rules: [],
            cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
          };
        }
        let nextUrl: URL;
        try {
          nextUrl = new URL(loc, curUrl);
        } catch {
          return {
            unreachable: true,
            reason: `robots_unreachable: robots.txt invalid redirect location (HTTP ${resp.status})`,
            crawlDelayMs: 15_000,
            rules: [],
            cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
          };
        }
        if (isDisallowedOverflowUrl(nextUrl, canonicalSelf)) {
          return {
            unreachable: true,
            reason: 'robots_unreachable: robots.txt disallowed redirect target',
            crawlDelayMs: 15_000,
            rules: [],
            cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
          };
        }
        if (hop === MAX_REDIRECT_HOPS) {
          // RFC 9309 §2.3.1.2: after 5 consecutive valid public https:// redirects, treat /robots.txt as unavailable (allow all).
          const ttlMs = parseRobotsCacheControlTtlMs(resp.headers.get('cache-control'));
          return { unreachable: false, crawlDelayMs: 0, rules: [], cacheTtlMs: ttlMs };
        }
        curUrl = nextUrl.toString();
        continue;
      }
      if (resp.status === 429 || resp.status >= 500) {
        await resp.body?.cancel().catch(() => undefined);
        return {
          unreachable: true,
          reason: `robots_unreachable: robots.txt returned HTTP ${resp.status} (disallow assumed per RFC 9309)`,
          crawlDelayMs: 15_000,
          rules: [],
          cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
        };
      }
      const isOriginRobotsUrl = curUrl === `${origin}/robots.txt`;
      if (resp.status >= 400 && resp.status < 500) {
        await resp.body?.cancel().catch(() => undefined);
        const ttlMs = parseRobotsCacheControlTtlMs(resp.headers.get('cache-control'));
        return {
          unreachable: false,
          crawlDelayMs: 0,
          rules: [],
          cacheTtlMs: ttlMs,
          ...(isOriginRobotsUrl ? { rawStatus: resp.status } : {}),
        };
      }
      if (resp.ok) {
        const { bytes } = await readBoundedBytes(resp.body, ROBOTS_MAX_BYTES, signal);
        const rawText = new TextDecoder('utf-8', { fatal: false }).decode(bytes);
        const parsed = parseOverflowRobotsTxt(rawText, userAgent);
        parsed.cacheTtlMs = parseRobotsCacheControlTtlMs(resp.headers.get('cache-control'));
        if (isOriginRobotsUrl && bytes.byteLength <= ROBOTS_RAW_CACHE_MAX_BYTES) {
          try {
            parsed.rawBody = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
            parsed.rawStatus = resp.status;
          } catch {
            // Not valid UTF-8: never served from cache; an explicit request fetches it normally.
          }
        }
        return parsed;
      }
      await resp.body?.cancel().catch(() => undefined);
      return {
        unreachable: true,
        reason: `robots_unreachable: robots.txt returned unexpected HTTP ${resp.status}`,
        crawlDelayMs: 15_000,
        rules: [],
        cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
      };
    }
    return { unreachable: false, crawlDelayMs: 0, rules: [], cacheTtlMs: ROBOTS_CACHE_DEFAULT_MS };
  };

  try {
    return await Promise.race([runRobotsFetch(), deadlinePromise]);
  } catch (e) {
    const rawMsg = scrubResolverIpFromError(e instanceof Error ? e.message : String(e));
    // Only report origin `dnsNotFound` when hop 0 (`${origin}/robots.txt`) fails DNS! When `/robots.txt` redirects (`301`/`302`)
    // to a broken/NXDOMAIN third-party host (`currentRobotsHop > 0`), RFC 9309 §2.3.1.4 requires `unreachable: true` (disallow all)!
    // Even on hop 0 `dnsNotFound`, keep `unreachable: true` so `isRobotsAllowed(parsed)` (e.g. external SPA fallback) NEVER allows!
    if (currentRobotsHop === 0 && isDnsNotFoundError(undefined, rawMsg)) {
      return {
        unreachable: true,
        dnsNotFound: true,
        reason: DNS_NOT_FOUND_MESSAGE,
        crawlDelayMs: 0,
        rules: [],
        cacheTtlMs: ROBOTS_UNREACHABLE_CACHE_MAX_MS,
      };
    }
    // Never poison global `hubRobotsTtlCache` when a caller's own short `maxSeconds` budget caused the abort/timeout!
    const abortedByShortCallerBudget = callerBudgetConstrained && (signal.aborted || Date.now() >= budgetDeadlineAt);
    return {
      unreachable: true,
      reason: `robots_unreachable: robots.txt unreachable (disallow assumed per RFC 9309): ${rawMsg}`,
      crawlDelayMs: abortedByShortCallerBudget ? 0 : 15_000,
      rules: [],
      cacheTtlMs: abortedByShortCallerBudget ? 0 : ROBOTS_UNREACHABLE_CACHE_MAX_MS,
      ...(abortedByShortCallerBudget ? { doNotCacheShared: true } : {}),
    };
  } finally {
    if (timerId !== undefined) clearTimeout(timerId);
    if (hardKillTimerId !== undefined) clearTimeout(hardKillTimerId);
  }
}

export interface OverflowDeps {
  fetchFn?: typeof fetch;
  useSharedRobotsCache?: boolean;
  sleepFn?: (ms: number) => Promise<void>;
  bypassAllowlist?: string[];
  trace?: Record<string, string>;
  onBotAuthSigned?: () => void;
  botAuth?: {
    privateKey: string;
    directoryUrl?: string;
  };
}

export async function cloudflareOverflowFetch(
  rawBody: string,
  userAgent: string,
  selfHost: string,
  deps: OverflowDeps = {},
): Promise<Response> {
  const fetchFn = deps.fetchFn ?? fetch;
  const useSharedRobotsCache = deps.useSharedRobotsCache ?? (deps.fetchFn === undefined);
  const sleepFn = deps.sleepFn ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const bypassAllowlist = deps.bypassAllowlist ?? [];
  let reportedBotAuthSigned = false;

  const started = Date.now();
  let call: {
    maxSeconds?: number;
    requests?: Array<{
      id?: string;
      url?: string;
      method?: string;
      requestBody?: string;
      contentType?: string;
      kind?: string;
      kindAuto?: boolean;
      accept?: string;
      acceptLanguage?: string;
      headers?: Record<string, unknown>;
      ifNoneMatch?: string;
      ifModifiedSince?: string;
      maxBytes?: number;
      allowTruncatedStream?: boolean;
      userAgentProfile?: string;
      minIntervalMs?: number;
      blockCrossOriginRedirects?: boolean;
    }>;
    options?: { includeBody?: boolean; maxBytes?: number; pauseMs?: number; timeoutMs?: number; respectRobots?: boolean; robots?: boolean };
  };
  try {
    call = JSON.parse(rawBody) as typeof call;
  } catch {
    return Response.json({ error: 'bad_json' }, { status: 400 });
  }

  const policy = validateCallRobotsPolicy(rawBody, bypassAllowlist);
  if (!policy.ok) {
    return Response.json({ error: policy.error, message: policy.message }, { status: 400 });
  }

  const maxSeconds = Math.min(300, Math.max(1, call.maxSeconds && call.maxSeconds > 0 ? call.maxSeconds : 60));
  const budgetDeadlineAt = started + maxSeconds * 1000;
  const perReqCapMs = Math.min(PER_REQ_TIMEOUT_MS, Math.max(500, call.options?.timeoutMs ?? PER_REQ_TIMEOUT_MS));

  const reqs = Array.isArray(call.requests) ? call.requests : [];
  const rawOptMaxBytes = call.options?.maxBytes;
  const maxBytes =
    typeof rawOptMaxBytes === 'number' && Number.isFinite(rawOptMaxBytes) && rawOptMaxBytes > 0
      ? Math.min(16 << 20, Math.max(1024, Math.floor(rawOptMaxBytes)))
      : 8 << 20;
  const includeBody = Boolean(call.options?.includeBody);
  const pauseMs = Math.min(30_000, Math.max(0, Math.floor(call.options?.pauseMs ?? 2000)));
  const callerWantsRobots = call.options?.respectRobots ?? call.options?.robots ?? true;
  const canonicalSelf = selfHost.toLowerCase().replace(/\.+$/, '');
  const uaCacheToken = canonicalProductToken(userAgent);

  const results: CrawlResultItem[] = [];
  const hostLastDone = new Map<string, number>();
  const robotsCache = new Map<string, ParsedRobots>();

  let aggregateBatchBytes = 0;
  for (const r of reqs) {
    const reqStart = Date.now();
    if (Date.now() >= budgetDeadlineAt) {
      results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'not_tried', problem: 'maxSeconds budget exhausted' });
      continue;
    }
    if (aggregateBatchBytes >= MAX_OVERFLOW_BATCH_BYTES) {
      results.push({
        id: r.id,
        url: r.url,
        kind: r.kind,
        status: 0,
        outcome: 'not_tried',
        problem: 'batch byte budget (18 MiB) exhausted',
      });
      continue;
    }

    const reqStartIdx = results.length;
    const reqTrace: RobotsBypassTraceStep[] = [];
    let curUrlStr = r.url ?? '';
    let finished = false;
    let transientRetried = false;

    for (let hop = 0; hop <= MAX_REDIRECT_HOPS; hop++) {
      let parsedUrl: URL;
      try {
        parsedUrl = new URL(curUrlStr);
      } catch {
        results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'error', problem: 'bad_url' });
        finished = true;
        break;
      }

      if (isDisallowedOverflowUrl(parsedUrl, canonicalSelf)) {
        const isRedirectSchemeDowngrade =
          hop > 0 &&
          parsedUrl.protocol === 'http:' &&
          !parsedUrl.username &&
          !parsedUrl.password &&
          (!parsedUrl.port || parsedUrl.port === '80') &&
          isSafePublicHostname(parsedUrl.hostname, canonicalSelf);
        results.push({
          id: r.id,
          url: r.url,
          kind: r.kind,
          status: 0,
          outcome: 'error',
          problem: isRedirectSchemeDowngrade ? SCHEME_DOWNGRADE_BLOCKED_INFO.message : 'disallowed_url',
          ...(hop > 0
            ? {
                blockedReason: isRedirectSchemeDowngrade ? 'scheme_downgrade' : 'ssrf',
                blocked: isRedirectSchemeDowngrade ? { ...SCHEME_DOWNGRADE_BLOCKED_INFO } : { ...SSRF_BLOCKED_INFO },
              }
            : {}),
        });
        finished = true;
        break;
      }

      const host = parsedUrl.hostname.toLowerCase().replace(/\.+$/, '');
      const hostPolicy = resolveAdapterPolicyForUrl(parsedUrl.toString());
      const effectiveUa = resolveUserAgentProfile(
        (hop === 0 ? r.userAgentProfile : undefined) ?? hostPolicy.userAgentProfile,
        userAgent,
      );
      const effectiveUaToken = canonicalProductToken(effectiveUa) || uaCacheToken;
      const reqMinIntervalMs =
        hop === 0 && typeof r.minIntervalMs === 'number' && Number.isFinite(r.minIntervalMs)
          ? Math.max(0, Math.floor(r.minIntervalMs))
          : 0;
      const policyMinIntervalMs = Math.max(hostPolicy.minIntervalMs ?? 0, reqMinIntervalMs);
      const enforceRobotsOnHop =
        Boolean(hostPolicy.strictRobots) || callerWantsRobots || !isHostInAllowlist(host, bypassAllowlist);
      const serializeHost = hostPolicy.maxConcurrent === 1 || policyMinIntervalMs > 0;

      let releaseHostLock: (() => void) | undefined;
      try {
        if (serializeHost) {
          releaseHostLock = await acquireOverflowHostLock(host);
        }

        let robotsEntry: ParsedRobots | undefined;
      if (enforceRobotsOnHop) {
        const batchRobotsKey = `${host}|${effectiveUaToken}`;
        robotsEntry = robotsCache.get(batchRobotsKey);
        if (!robotsEntry && useSharedRobotsCache) {
          robotsEntry = readCachedHubRobots(`${parsedUrl.origin.toLowerCase()}|${effectiveUaToken}`, Date.now());
          if (robotsEntry) robotsCache.set(batchRobotsKey, robotsEntry);
        }
        if (!robotsEntry) {
          robotsEntry = await fetchOverflowRobots(parsedUrl.origin, effectiveUa, fetchFn, budgetDeadlineAt, canonicalSelf);
          robotsCache.set(batchRobotsKey, robotsEntry);
          if (useSharedRobotsCache) {
            storeCachedHubRobots(`${parsedUrl.origin.toLowerCase()}|${effectiveUaToken}`, robotsEntry, Date.now());
          }
        }
        if (robotsEntry.dnsNotFound) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'dns_not_found',
            error: 'dns_not_found',
            retryable: false,
            message: DNS_NOT_FOUND_MESSAGE,
            problem: DNS_NOT_FOUND_MESSAGE,
            durationMs: Date.now() - reqStart,
          });
          finished = true;
          break;
        }
        const pathAndQuery = `${parsedUrl.pathname || '/'}${parsedUrl.search || ''}`;
        if (!isRobotsAllowed(robotsEntry, pathAndQuery)) {
          const outcome = robotsEntry.unreachable
            ? 'stop'
            : robotsEntry.disallowAiInput
              ? 'content_signal_disallowed'
              : r.kind === 'page' || r.kind === 'text'
                ? 'skip'
                : 'error';
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome,
            problem: robotsEntry.reason ?? `robots.txt disallowed ${parsedUrl.pathname || '/'}`,
            durationMs: Date.now() - reqStart,
          });
          finished = true;
          break;
        }
      } else {
        reqTrace.push({
          step: 'robots_bypass',
          outcome: 'robots_bypassed',
          host,
          source: 'robots_bypass_hosts',
          hop,
        });
      }

      // A plain GET for `/robots.txt` that this call already fetched for its own robots check is answered from that
      // response: no second request reaches the origin, so no pacing slot is spent on it.
      if (
        hop === 0 &&
        robotsEntry?.rawStatus !== undefined &&
        parsedUrl.pathname === '/robots.txt' &&
        !parsedUrl.search &&
        !(typeof r.method === 'string' && r.method.trim().toUpperCase() !== 'GET') &&
        !r.ifNoneMatch &&
        !r.ifModifiedSince &&
        !(r.headers && Object.keys(r.headers).length > 0)
      ) {
        const st = robotsEntry.rawStatus;
        const rawBytes = new TextEncoder().encode(robotsEntry.rawBody ?? '');
        const ok = st >= 200 && st < 300;
        const encoded = ok && includeBody ? encodeBodyForWire(rawBytes) : undefined;
        results.push({
          id: r.id,
          url: r.url,
          kind: r.kind,
          ...(r.kindAuto === true ? { kindAuto: true } : {}),
          status: st,
          outcome: ok ? 'ok' : st === 404 ? 'not_found' : st === 410 ? 'gone' : 'error',
          contentSource: 'robots-cache',
          bytes: ok ? rawBytes.byteLength : 0,
          truncated: false,
          durationMs: Date.now() - reqStart,
          ...(ok ? { contentType: 'text/plain; charset=utf-8' } : {}),
          ...(encoded ? { body: encoded.body, bodyEncoding: encoded.bodyEncoding } : {}),
        });
        finished = true;
        break;
      }

      const effectivePause = Math.max(pauseMs, robotsEntry?.crawlDelayMs ?? 0, policyMinIntervalMs);
      const batchPrevDone = hostLastDone.get(host);
      const procPrevDone = policyMinIntervalMs > 0 ? processHostLastFetchAt.get(host) : undefined;
      const prevDone =
        batchPrevDone !== undefined && procPrevDone !== undefined
          ? Math.max(batchPrevDone, procPrevDone)
          : (batchPrevDone ?? procPrevDone);
      if (prevDone !== undefined && effectivePause > 0) {
        const wait = prevDone + effectivePause - Date.now();
        if (wait > 0) {
          if (Date.now() + wait > budgetDeadlineAt) {
            results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'not_tried', problem: 'maxSeconds budget exhausted' });
            finished = true;
            break;
          }
          await sleepFn(wait);
        }
      }

      const remainingBudget = budgetDeadlineAt - Date.now();
      if (remainingBudget <= 0) {
        results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'error', problem: 'maxSeconds budget exhausted' });
        finished = true;
        break;
      }

      try {
        const callerExplicitAccept =
          (isPrintableAsciiHeaderValue(r.accept) ? r.accept.trim() : undefined) ??
          readCallerHeaderCaseInsensitive(r.headers, 'accept');
        const acceptHeader = callerExplicitAccept
          ? callerExplicitAccept
          : r.kindAuto === true
            ? 'text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, application/json;q=0.8, application/xml;q=0.8, text/xml;q=0.8, text/plain;q=0.8, */*;q=0.7'
            : r.kind === 'feed' || r.kind === 'json'
              ? 'application/json'
              : MARKDOWN_FOR_AGENTS_ACCEPT;
        const callerAcceptLang =
          (isPrintableAsciiHeaderValue(r.acceptLanguage) ? r.acceptLanguage.trim() : undefined) ??
          readCallerHeaderCaseInsensitive(r.headers, 'accept-language');
        const callerIfNoneMatch = isPrintableAsciiHeaderValue(r.ifNoneMatch) ? r.ifNoneMatch.trim() : undefined;
        const callerIfModifiedSince = isPrintableAsciiHeaderValue(r.ifModifiedSince)
          ? r.ifModifiedSince.trim()
          : undefined;
        const callerContentType = isPrintableAsciiHeaderValue(r.contentType) ? r.contentType.trim() : undefined;
        const callerRange = readCallerHeaderCaseInsensitive(r.headers, 'range');
        const safeRedirectRange =
          callerRange && /^bytes=\d*-\d*(?:,\s*\d*-\d*)*$/i.test(callerRange) ? callerRange : undefined;

        let reqMethod = 'GET';
        let reqBody: string | undefined;
        if (hop === 0 && typeof r.method === 'string' && r.method.trim().toUpperCase() === 'POST') {
          reqMethod = 'POST';
          reqBody = typeof r.requestBody === 'string' ? r.requestBody : '';
        }

        let resp!: Response;
        let activeSignal!: AbortSignal;
        let cfMitigated: string | undefined;

        // 3-strikes adaptive backoff on non-challenge HTTP 429 responses + polite single transient GET/HEAD retry.
        let strike429 = 0;
        for (let attempt = 1; attempt <= 4; attempt++) {
          const strikeRemainingMs = budgetDeadlineAt - Date.now();
          if (strikeRemainingMs <= 0) {
            throw new Error('maxSeconds budget exhausted');
          }
          activeSignal = AbortSignal.timeout(Math.min(perReqCapMs, strikeRemainingMs));
          const headers = new Headers({
            'user-agent': effectiveUa,
            accept: acceptHeader,
          });
          // Defense-in-depth: never accept or forward session cookies on outbound crawler requests.
          headers.delete('cookie');
          headers.delete('cookie2');
          headers.delete('set-cookie');
          if (callerAcceptLang) {
            headers.set('accept-language', callerAcceptLang);
          }
          if (hop > 0 && safeRedirectRange) {
            headers.set('range', safeRedirectRange);
          }
          if (hop === 0) {
            if (callerIfNoneMatch) headers.set('if-none-match', callerIfNoneMatch);
            if (callerIfModifiedSince) headers.set('if-modified-since', callerIfModifiedSince);
            if (reqMethod === 'POST') {
              headers.set('content-type', callerContentType || 'application/json');
            }
            if (r.headers && typeof r.headers === 'object' && !Array.isArray(r.headers)) {
              let customCount = 0;
              let customBytes = 0;
              for (const [hk, hv] of Object.entries(r.headers)) {
                if (customCount >= 16) break;
                if (typeof hv !== 'string' || !OVERFLOW_VALID_HEADER_NAME_RE.test(hk)) continue;
                const lk = hk.toLowerCase();
                if (
                  lk === 'accept' ||
                  lk === 'accept-language' ||
                  lk === 'if-none-match' ||
                  lk === 'if-modified-since' ||
                  (lk === 'content-type' && reqMethod === 'POST') ||
                  isForbiddenOverflowCustomHeader(lk)
                ) {
                  continue;
                }
                let printable = true;
                for (let ci = 0; ci < hv.length; ci++) {
                  const code = hv.charCodeAt(ci);
                  if (code < 0x20 || code > 0x7e) {
                    printable = false;
                    break;
                  }
                }
                if (!printable) continue;
                customBytes += hk.length + hv.length;
                if (customBytes > 2048) break;
                headers.set(hk, hv);
                customCount++;
              }
            }
          }
          if (deps.botAuth?.privateKey) {
            try {
              const sigHdrs = await signOutboundBotHeaders({
                url: parsedUrl.toString(),
                method: reqMethod,
                privateKeyEncoded: deps.botAuth.privateKey,
                ...(deps.botAuth.directoryUrl ? { directoryUrl: deps.botAuth.directoryUrl } : {}),
              });
              for (const [sk, sv] of Object.entries(sigHdrs)) headers.set(sk, sv);
              if (!reportedBotAuthSigned) {
                reportedBotAuthSigned = true;
                deps.onBotAuthSigned?.();
                getActiveRequestTracer()?.setAttribute('bot_auth.signed', true);
              }
            } catch {
              // Non-fatal if optional bot signing key is invalid.
            }
          }

          try {
            resp = await fetchFn(parsedUrl.toString(), {
              method: reqMethod,
              headers,
              ...(reqBody !== undefined ? { body: reqBody } : {}),
              redirect: 'manual',
              signal: activeSignal,
            });
          } catch (fetchErr) {
            const errAtMs = Date.now();
            hostLastDone.set(host, errAtMs);
            if (policyMinIntervalMs > 0) recordProcessHostFetch(host, errAtMs);
            const rawFetchErrMsg = scrubResolverIpFromError(
              fetchErr instanceof Error ? fetchErr.message : String(fetchErr),
            );
            const retryWaitMs = Math.max(1_000, effectivePause);
            if (
              !transientRetried &&
              (reqMethod === 'GET' || reqMethod === 'HEAD') &&
              isRetryableTransientFetchError(fetchErr, rawFetchErrMsg) &&
              errAtMs + retryWaitMs + 500 <= budgetDeadlineAt
            ) {
              transientRetried = true;
              await sleepFn(retryWaitMs);
              const afterSleepMs = Date.now();
              hostLastDone.set(host, afterSleepMs);
              if (policyMinIntervalMs > 0) recordProcessHostFetch(host, afterSleepMs);
              continue;
            }
            throw fetchErr;
          }
          const doneAtMs = Date.now();
          hostLastDone.set(host, doneAtMs);
          if (policyMinIntervalMs > 0) recordProcessHostFetch(host, doneAtMs);
          cfMitigated = resp.headers.get('cf-mitigated') ?? undefined;

          if (resp.status === 429 && !cfMitigated && strike429 < 2) {
            strike429++;
            const hdrWaf = classifyWafAndChallenge({ status: 429, headers: resp.headers });
            if (!hdrWaf) {
              const now429 = Date.now();
              const exactRetryMs = parseExactRetryAfterMs(resp.headers.get('retry-after'), now429);
              const jitterMs = 250 + Math.floor(Math.random() * 501);
              const waitMs =
                exactRetryMs !== null && exactRetryMs > 0
                  ? exactRetryMs + jitterMs
                  : strike429 === 1
                    ? 4_000
                    : 10_000;
              if (now429 + waitMs + 1_500 < budgetDeadlineAt) {
                await resp.body?.cancel().catch(() => undefined);
                await sleepFn(waitMs);
                const afterSleepMs = Date.now();
                hostLastDone.set(host, afterSleepMs);
                if (policyMinIntervalMs > 0) recordProcessHostFetch(host, afterSleepMs);
                continue;
              }
            }
          }
          break;
        }

        const loc = resp.headers.get('location')?.trim();
        if (
          !cfMitigated &&
          loc &&
          (resp.status === 301 || resp.status === 302 || resp.status === 303 || resp.status === 307 || resp.status === 308)
        ) {
          await resp.body?.cancel().catch(() => undefined);
          let nextUrlObj: URL | null = null;
          try {
            nextUrlObj = new URL(loc, parsedUrl);
          } catch {
            nextUrlObj = null;
          }
          if (r.blockCrossOriginRedirects === true && nextUrlObj) {
            const nextHost = nextUrlObj.hostname.toLowerCase().replace(/\.+$/, '');
            if (nextHost !== host) {
              results.push({
                id: r.id,
                url: r.url,
                kind: r.kind,
                status: resp.status,
                outcome: 'error',
                problem: 'cross_origin_redirect_blocked',
                durationMs: Date.now() - reqStart,
              });
              finished = true;
              break;
            }
          }
          if (hop === MAX_REDIRECT_HOPS) {
            results.push({
              id: r.id,
              url: r.url,
              kind: r.kind,
              status: resp.status,
              outcome: 'error',
              problem: `more than ${MAX_REDIRECT_HOPS} redirects`,
              durationMs: Date.now() - reqStart,
            });
            finished = true;
            break;
          }
          curUrlStr = new URL(loc, parsedUrl).toString();
          continue;
        }

        const remainingBatchBytes = Math.max(0, MAX_OVERFLOW_BATCH_BYTES - aggregateBatchBytes);
        const reqMaxBytes =
          typeof r.maxBytes === 'number' && Number.isFinite(r.maxBytes) && r.maxBytes > 0
            ? Math.min(16 << 20, Math.max(1024, Math.floor(r.maxBytes)))
            : maxBytes;
        const perItemMaxBytes = Math.min(reqMaxBytes, remainingBatchBytes);
        const { bytes, truncated } = await readBoundedBytes(resp.body, perItemMaxBytes, activeSignal);
        aggregateBatchBytes += bytes.byteLength;

        const isPaymentRequired = resp.status === 402;
        const allowTruncated =
          Boolean(r.allowTruncatedStream) &&
          truncated &&
          resp.status >= 200 &&
          resp.status < 300;
        const decodedPreview =
          (!truncated || allowTruncated) && bytes.byteLength <= 98_304
            ? new TextDecoder('utf-8', { fatal: false }).decode(bytes)
            : '';
        if (resp.status === 403 && bytes.byteLength <= 512 && /^\s*forbidden redirect target:/i.test(decodedPreview)) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'blocked',
            blockedReason: 'ssrf',
            problem: SSRF_BLOCKED_INFO.message,
            blocked: { ...SSRF_BLOCKED_INFO },
            durationMs: Date.now() - reqStart,
          });
          finished = true;
          break;
        }
        const respCt = (resp.headers.get('content-type') ?? '').trim();
        const wafMatch =
          !truncated && !isPaymentRequired
            ? classifyWafAndChallenge({ status: resp.status, headers: resp.headers, rawBody: decodedPreview })
            : null;
        const bodyBytesForWire =
          allowTruncated && !hasBinaryControlBytes(bytes) ? trimTrailingIncompleteUtf8(bytes) : bytes;
        const encodedBody =
          isPaymentRequired
            ? !truncated && bytes.byteLength <= 65_536
              ? encodeBodyForWire(bytes, respCt)
              : undefined
            : includeBody && (!truncated || allowTruncated)
              ? encodeBodyForWire(bodyBytesForWire, respCt)
              : undefined;
        const isNotModified = resp.status === 304 && Boolean(callerIfNoneMatch || callerIfModifiedSince);
        const isAutoKindSkip =
          r.kindAuto === true &&
          resp.status >= 200 &&
          resp.status < 300 &&
          Boolean(respCt) &&
          !AUTO_KIND_ACCEPTABLE_CT_RE.test(respCt);
        // HTTP 402 MUST ALWAYS surface as `payment_required` (status 402) even if an untrusted origin sent an oversized `> maxBytes` body (`x402_7.mjs`)!
        const outcome = isPaymentRequired
          ? 'payment_required'
          : truncated && !allowTruncated
            ? 'error'
            : wafMatch || cfMitigated
              ? 'challenge'
              : isAutoKindSkip
                ? 'skip'
                : (resp.status >= 200 && resp.status < 300) || isNotModified
                  ? 'ok'
                  : resp.status === 404
                    ? 'not_found'
                    : resp.status === 410
                      ? 'gone'
                      : resp.status === 429
                      ? 'rate_limited'
                      : resp.status === 403 || resp.status === 503
                        ? 'stop'
                        : 'error';
        const paymentHeaders: Record<string, string> = {};
        if (isPaymentRequired) {
          for (const hName of ['payment-required', 'x-payment-required', 'www-authenticate']) {
            const hv = resp.headers.get(hName);
            if (hv) paymentHeaders[hName] = hv;
          }
        }
        const safeHeaders = filterSafeResponseHeaders(resp.headers);
        const contentSha256 =
          outcome === 'ok' && !isNotModified && !truncated
            ? overflowBytesToHex(await crypto.subtle.digest('SHA-256', bytes as unknown as BufferSource))
            : undefined;
        results.push({
          id: r.id,
          url: r.url,
          ...(curUrlStr !== r.url ? { finalUrl: curUrlStr } : {}),
          kind: r.kind,
          ...(r.kindAuto === true ? { kindAuto: true } : {}),
          status: resp.status,
          outcome,
          ...(outcome === 'rate_limited' ? { rateLimited: true } : {}),
          ...(wafMatch ? { problem: wafMatch.summary, waf: wafMatch } : {}),
          ...(isPaymentRequired && !wafMatch ? { problem: 'HTTP 402 Payment Required' } : {}),
          ...(outcome === 'rate_limited' && !wafMatch ? { problem: 'HTTP 429 Too Many Requests' } : {}),
          ...(isAutoKindSkip ? { problem: `Unsupported binary content-type "${respCt}" for auto-detected fetch` } : {}),
          ...(Object.keys(paymentHeaders).length > 0 ? { paymentHeaders } : {}),
          ...(safeHeaders ? { headers: safeHeaders } : {}),
          bytes: bytes.byteLength,
          truncated,
          durationMs: Date.now() - reqStart,
          contentType: respCt || undefined,
          etag: resp.headers.get('etag') ?? undefined,
          lastModified: resp.headers.get('last-modified') ?? undefined,
          retryAfter: resp.headers.get('retry-after') ?? undefined,
          ...(cfMitigated ? { cfMitigated } : {}),
          ...(contentSha256 ? { contentSha256 } : {}),
          ...(encodedBody ? { body: encodedBody.body, bodyEncoding: encodedBody.bodyEncoding } : {}),
        });
        finished = true;
        break;
      } catch (e) {
        const errAtMs = Date.now();
        hostLastDone.set(host, errAtMs);
        if (policyMinIntervalMs > 0) recordProcessHostFetch(host, errAtMs);
        const rawErrMsg = scrubResolverIpFromError(e instanceof Error ? e.message : String(e));
        if (isDnsNotFoundError(undefined, rawErrMsg)) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'dns_not_found',
            error: 'dns_not_found',
            retryable: false,
            message: DNS_NOT_FOUND_MESSAGE,
            problem: DNS_NOT_FOUND_MESSAGE,
            durationMs: Date.now() - reqStart,
          });
        } else if (isSsrfBlockedError(undefined, rawErrMsg)) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'blocked',
            problem: SSRF_BLOCKED_INFO.message,
            blocked: { ...SSRF_BLOCKED_INFO },
            durationMs: Date.now() - reqStart,
          });
        } else {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'error',
            problem: rawErrMsg,
            ...(transientRetried ? { transientRetried: true } : {}),
            durationMs: Date.now() - reqStart,
          });
        }
        finished = true;
        break;
      }
      } finally {
        releaseHostLock?.();
      }
    }

    if (!finished) {
      results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'error', problem: 'redirect loop' });
    }
    if (reqTrace.length > 0 && results.length > reqStartIdx) {
      results[reqStartIdx] = { ...results[reqStartIdx]!, trace: reqTrace };
    }
  }

  const activePackSeq = getActiveAdapterPackSeq();
  if (activePackSeq > 0) {
    for (let i = 0; i < results.length; i++) {
      results[i] = {
        ...results[i]!,
        trace: appendAdapterPackTrace(results[i]!.trace, activePackSeq),
      };
    }
  }

  let batchTrace: Array<Record<string, unknown>> = [];
  for (const item of results) {
    if (Array.isArray(item.trace)) {
      for (const st of item.trace as Array<Record<string, unknown>>) {
        batchTrace.push(st);
      }
    }
  }
  if (activePackSeq > 0) {
    batchTrace = appendAdapterPackTrace(batchTrace, activePackSeq);
  }
  const activeTracer = getActiveRequestTracer();
  if (activeTracer) {
    activeTracer.setAttribute('edgefetch.pack_seq', activePackSeq);
  }
  const bypassedHosts = extractRobotsBypassHostsFromTrace(batchTrace);
  if (bypassedHosts.length > 0 && activeTracer) {
    activeTracer.setAttribute('edgefetch.robots.bypassed', true);
    activeTracer.setAttribute('edgefetch.robots.bypass_host', bypassedHosts.join(','));
  }

  return Response.json({
    packSeq: activePackSeq,
    results,
    summary: recomputeSummary(results),
    durationMs: Date.now() - started,
    ...(batchTrace.length > 0 ? { trace: batchTrace } : {}),
  });
}
