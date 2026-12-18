/** Reads request bodies and other untrusted input within fixed limits. */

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
 * Canonicalizes a client IP for brute-force lockout / rate-limiting:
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
