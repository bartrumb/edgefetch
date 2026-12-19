/** Random tokens, HMAC, and signed data that travels through a browser. */
import { sameBytes } from '../auth';
import { base64ToBytes, bytesToBase64Url } from '../bytes';

export function randomUrlToken(byteLen = 32): string {
  const buf = new Uint8Array(byteLen);
  crypto.getRandomValues(buf);
  return bytesToBase64Url(buf);
}

export async function hmacSha256Base64Url(secret: string, message: string): Promise<string> {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey('raw', enc.encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const sig = await crypto.subtle.sign('HMAC', key, enc.encode(message));
  return bytesToBase64Url(new Uint8Array(sig));
}

/** Signs data that a browser brings back. Anyone can read it. */
export async function seal(secret: string, data: object): Promise<string> {
  const text = bytesToBase64Url(new TextEncoder().encode(JSON.stringify(data)));
  return `${text}.${await hmacSha256Base64Url(secret, text)}`;
}

/** Reads what `seal` made with this secret, unless its time is over. */
export async function unseal<T extends { exp: number }>(secret: string, sealed: string, now: number): Promise<T | null> {
  const dot = sealed.indexOf('.');
  const text = sealed.slice(0, Math.max(dot, 0));
  if (!text || !sameBytes(sealed.slice(dot + 1), await hmacSha256Base64Url(secret, text))) return null;
  const data = JSON.parse(new TextDecoder().decode(base64ToBytes(text))) as T;
  return data.exp > now ? data : null;
}
