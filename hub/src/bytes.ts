/** Hashes, base64 and size-capped reads: what the platform has, in the forms the hub uses. */

export function bytesToHex(data: ArrayBuffer | Uint8Array): string {
  const bytes = data instanceof Uint8Array ? data : new Uint8Array(data);
  let out = '';
  for (const b of bytes) out += b.toString(16).padStart(2, '0');
  return out;
}

const sha256 = (data: string | Uint8Array) =>
  crypto.subtle.digest('SHA-256', (typeof data === 'string' ? new TextEncoder().encode(data) : data) as BufferSource);

export const randomHex = (byteLength: number): string => bytesToHex(crypto.getRandomValues(new Uint8Array(byteLength)));

export async function sha256Hex(data: string | Uint8Array): Promise<string> {
  return bytesToHex(await sha256(data));
}

export async function sha256Base64Url(data: string): Promise<string> {
  return bytesToBase64Url(await sha256(data));
}

export function bytesToBase64(data: ArrayBuffer | Uint8Array): string {
  const bytes = data instanceof Uint8Array ? data : new Uint8Array(data);
  let binary = '';
  const step = 0x8000; // arguments one call can take
  for (let i = 0; i < bytes.length; i += step) binary += String.fromCharCode(...bytes.subarray(i, i + step));
  return btoa(binary);
}

/** The URL-safe alphabet, without padding. */
export function bytesToBase64Url(data: ArrayBuffer | Uint8Array): string {
  return bytesToBase64(data).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

/** Reads either base64 alphabet, padded or not. Throws when the text is not base64. */
export function base64ToBytes(text: string): Uint8Array<ArrayBuffer> {
  const binary = atob(text.replace(/-/g, '+').replace(/_/g, '/'));
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

/** A stored body as JSON can carry it: text when it is UTF-8, base64 otherwise. */
export function encodeBodyForWire(bytes: Uint8Array): { body: string; bodyEncoding: 'utf-8' | 'base64' } {
  try {
    // A leading UTF-8 BOM is part of the text; offsets in fetch_url and artifact sets count it.
    return { body: new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes), bodyEncoding: 'utf-8' };
  } catch {
    return { body: bytesToBase64(bytes), bodyEncoding: 'base64' };
  }
}

/** A body was longer than its reader allows. */
export class TooLarge extends Error {
  constructor(maxBytes: number) {
    super(`The body exceeds ${maxBytes} bytes`);
  }
}

/** Reads a stream to its end. Stops with TooLarge at the first byte over the limit, so memory stays bounded. */
export async function readCapped(stream: ReadableStream<Uint8Array> | null, maxBytes: number): Promise<Uint8Array<ArrayBuffer>> {
  if (!stream) return new Uint8Array(0);
  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > maxBytes) {
      // Not awaited: cancelling one branch of a cloned request waits for the other branch, which may never be read.
      void reader.cancel().catch(() => undefined);
      throw new TooLarge(maxBytes);
    }
    chunks.push(value);
  }
  const bytes = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    bytes.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return bytes;
}

/** Reads a response's body, and refuses one that declares itself too long without reading it. */
export async function readResponseCapped(response: Response, maxBytes: number): Promise<Uint8Array<ArrayBuffer>> {
  const declared = Number(response.headers.get('content-length')?.trim() || 0);
  if (!(declared >= 0 && declared <= maxBytes)) {
    void response.body?.cancel().catch(() => undefined);
    throw new TooLarge(maxBytes);
  }
  return readCapped(response.body, maxBytes);
}

export async function readTextCapped(response: Response, maxBytes: number): Promise<string> {
  return new TextDecoder().decode(await readResponseCapped(response, maxBytes));
}

export function gunzip(source: ReadableStream<Uint8Array> | Uint8Array): ReadableStream<Uint8Array> {
  const stream = source instanceof Uint8Array ? new Blob([source as BlobPart]).stream() : source;
  return stream.pipeThrough(new DecompressionStream('gzip') as unknown as TransformStream<Uint8Array, Uint8Array>);
}

export async function gzip(bytes: Uint8Array): Promise<Uint8Array<ArrayBuffer>> {
  const packer = new CompressionStream('gzip') as unknown as TransformStream<Uint8Array, Uint8Array>;
  return new Uint8Array(await new Response(new Blob([bytes as BlobPart]).stream().pipeThrough(packer)).arrayBuffer());
}
