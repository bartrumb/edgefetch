/**
 * Public-target URL guards & `robots.txt` fetching (`H-S4`, `A4`, `A5`).
 *
 * Security & Politeness Invariants:
 *  - robots.txt is parsed and matched by the Go engine (`internal/politeness`); an engine failure disallows the fetch.
 *  - `redirect: 'manual'` up to 5 hops: EVERY hop re-validates `https://` on port `443`, blocks credentials / IP literals /
 *    recursive self-hub hostnames, enforces per-host `pauseMs` / `Crawl-delay`, and re-checks `/robots.txt` BEFORE fetching.
 *  - Per-request (`30s`) AND total-call (`maxSeconds`) `AbortSignal` deadlines prevent hung streams from ignoring budgets.
 *  - `respectRobots: false` is rejected unless every target host matches the owner's explicit `ROBOTS_BYPASS_HOSTS` allowlist
 *    (empty/off by default) and emits a security event when used.
 */
import { isPublicOrPrivateSuffix } from './psl';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

export const ROBOTS_MAX_BYTES = 1024 * 1024; // 1 MiB >= RFC 9309 500 KiB minimum
const ROBOTS_TIMEOUT_MS = 10_000;
export const MAX_REDIRECT_HOPS = 5;
const MAX_TRACKED_HOSTS = 512;
const ROBOTS_CACHE_MIN_MS = 60_000;
const ROBOTS_CACHE_MAX_MS = 86_400_000;
const ROBOTS_CACHE_DEFAULT_MS = 3_600_000;
export const ROBOTS_UNREACHABLE_CACHE_MAX_MS = 10_000; // <= 10s negative cache ceiling on transient `robots_unreachable`
export const HTML_PAGE_ACCEPT = 'text/html,application/xhtml+xml;q=0.9,*/*;q=0.8';
export const MARKDOWN_FOR_AGENTS_ACCEPT =
  'text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, */*;q=0.7';

export interface ParsedRobots {
  unreachable: boolean;
  dnsNotFound?: boolean;
  reason?: string;
  crawlDelayMs: number;
  rules: Array<{ pattern: string; allow: boolean }>;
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

/** Parses robots.txt with the Go parser. Throws when the engine fails; callers treat that as unreachable. */
export function parseOverflowRobotsTxt(rawBody: string, userAgent = 'EdgeFetch/2.6.0'): ParsedRobots {
  const parsed = callCoreWasmRaw<{ rules: string; crawlDelayMs: number; disallowAiInput: boolean }>(
    'robots_parse',
    { userAgent },
    rawBody,
  );
  return {
    unreachable: false,
    ...(parsed.disallowAiInput ? { reason: 'content-signal: ai-input=no in robots.txt', disallowAiInput: true } : {}),
    crawlDelayMs: parsed.crawlDelayMs,
    rules: parsed.rules
      ? parsed.rules.split('\n').map((line) => ({ pattern: line.slice(1), allow: line.startsWith('+') }))
      : [],
  };
}

/** Evaluates a path against parsed rules with the Go matcher. Any engine failure means "not allowed". */
export function isRobotsAllowed(entry: ParsedRobots, rawPathAndQuery: string): boolean {
  if (entry.unreachable || entry.dnsNotFound || entry.disallowAiInput) return false;
  if (entry.rules.length === 0) return true;
  try {
    const rules = entry.rules.map((r) => (r.allow ? '+' : '-') + r.pattern).join('\n');
    return callCoreWasmRaw<{ allowed: boolean }>('robots_allowed', { path: rawPathAndQuery }, rules).allowed === true;
  } catch {
    return false;
  }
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

export function isDisallowedOverflowUrl(u: URL, canonicalSelf: string): boolean {
  return (
    u.protocol !== 'https:' ||
    Boolean(u.username || u.password) ||
    Boolean(u.port && u.port !== '443') ||
    !isSafePublicHostname(u.hostname, canonicalSelf)
  );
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

export function hasBinaryControlBytes(bytes: Uint8Array): boolean {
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

export async function readBoundedBytes(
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

const processHostLastFetchAt = new Map<string, number>();
const processHostLocks = new Map<string, Promise<void>>();

export function resetHostPacingForTests(): void {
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
  if (processHostLastFetchAt.size >= MAX_TRACKED_HOSTS && !processHostLastFetchAt.has(host)) {
    const oldest = processHostLastFetchAt.keys().next().value;
    if (oldest !== undefined) processHostLastFetchAt.delete(oldest);
  }
  processHostLastFetchAt.set(host, atMs);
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
