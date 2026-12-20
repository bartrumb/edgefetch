/** Reads request bodies and other untrusted input within fixed limits. */
import { readCapped, TooLarge } from './bytes';
import { callCoreWasm } from './wasm-bridge';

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
  try {
    const bytes = await readCapped(request.body, maxBytes);
    return { ok: true, text: new TextDecoder().decode(bytes), byteLength: bytes.byteLength };
  } catch (err) {
    return { ok: false, error: err instanceof TooLarge ? 'too_large' : 'read_error' };
  }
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

/** What a caller's attempts are counted under, by address: an IPv6 customer's whole /64 counts as one. Decided in Go (internal/publichost). */
export const clientRateLimitKey = (address: string | null): string =>
  callCoreWasm<{ text: string }>('rate_limit_key', { text: address ?? '' }).text;
