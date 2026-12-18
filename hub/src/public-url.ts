/** Which addresses the hub accepts and fetches: public https hosts only. */
import { isPublicOrPrivateSuffix } from './psl';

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

function isNonPublicIpv4(a: number, b: number, c: number): boolean {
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
      return isNonPublicIpv4((hi >> 8) & 0xff, hi & 0xff, (lo >> 8) & 0xff) ? 'private_ip' : 'public_ip';
    }
    const mappedDot = /^::ffff:(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/i.exec(inner);
    if (mappedDot) {
      const [a, b, c, d] = [Number(mappedDot[1]), Number(mappedDot[2]), Number(mappedDot[3]), Number(mappedDot[4])];
      if (a <= 255 && b <= 255 && c <= 255 && d <= 255) {
        return isNonPublicIpv4(a, b, c) ? 'private_ip' : 'public_ip';
      }
    }
    return 'public_ip';
  }
  const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host);
  if (v4) {
    const [a, b, c, d] = [Number(v4[1]), Number(v4[2]), Number(v4[3]), Number(v4[4])];
    if (a <= 255 && b <= 255 && c <= 255 && d <= 255) {
      return isNonPublicIpv4(a, b, c) ? 'private_ip' : 'public_ip';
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

/** Checks an address a caller gave: https, port 443, a public host and no credentials. */
export function validatePublicHttpsUrl(raw: unknown, selfHost?: string): { ok: true; url: URL } | { ok: false; message: string } {
  if (typeof raw !== 'string' || !raw.trim()) {
    return { ok: false, message: 'url must be a non-empty https:// string' };
  }
  let u: URL;
  try {
    u = new URL(raw.trim());
  } catch {
    return { ok: false, message: `invalid URL: ${raw}` };
  }
  if (u.protocol !== 'https:' || (u.port && u.port !== '443') || u.username || u.password) {
    return { ok: false, message: 'only public https:// URLs on port 443 without credentials are permitted' };
  }
  if (!isSafePublicHostname(u.hostname, selfHost)) {
    return { ok: false, message: `disallowed hostname: ${u.hostname}` };
  }
  u.hash = '';
  return { ok: true, url: u };
}
