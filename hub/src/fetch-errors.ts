/** Recognizes why a fetch failed from the outcome and message a node or `fetch` gives. */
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
