/**
 * Web Bot Auth for the hub: the key directory at `/.well-known/http-message-signatures-directory` (RFC 9421, signed with
 * the hub's own key) and the bot document at `/.well-known/edgefetch-bot.json`. Nodes sign their own requests; see
 * `internal/botauth`. Go writes both documents; this file holds the key, hashes and signs.
 */
import { base64ToBytes, bytesToBase64, bytesToBase64Url, sha256Base64Url } from './bytes.ts';
import { callCoreWasm } from './wasm-bridge.ts';

export interface BotAuthEnv {
  BOT_SIGNING_PRIVATE_KEY?: string;
  BOT_SIGNING_PUBLIC_KEY?: string;
  BOT_CONTACT_URL?: string;
  BOT_KEY_NBF?: string;
  BOT_KEY_EXP?: string;
  USER_AGENT?: string;
}

const ED25519_PKCS8_PREFIX = new Uint8Array([
  0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06,
  0x03, 0x2b, 0x65, 0x70, 0x04, 0x22, 0x04, 0x20,
]);

/** The 32-byte seed in `BOT_SIGNING_PRIVATE_KEY`, or null if there is no usable key. */
export function botSigningSeed(encoded: string | undefined): Uint8Array | null {
  if (!encoded?.trim()) return null;
  try {
    const raw = base64ToBytes(encoded.trim());
    return raw.byteLength === 32 || raw.byteLength === 64 ? raw.slice(0, 32) : null;
  } catch {
    return null;
  }
}

/** True when `BOT_SIGNING_PUBLIC_KEY` decodes to a 32-byte Ed25519 public key. */
export function isValidBotPublicKey(encoded: string | undefined): boolean {
  if (!encoded?.trim()) return false;
  try {
    return base64ToBytes(encoded.trim()).byteLength === 32;
  } catch {
    return false;
  }
}

interface PublishedKey {
  x: string;
  kid: string;
}

interface HubKeys {
  /** The key that the hub signs with, or null if it has none. It comes first in `published`. */
  signer: CryptoKey | null;
  published: PublishedKey[];
}

async function hubKeys(env: BotAuthEnv): Promise<HubKeys> {
  const seed = botSigningSeed(env.BOT_SIGNING_PRIVATE_KEY);
  let signer: CryptoKey | null = null;
  let own = '';
  if (seed) {
    const pkcs8 = new Uint8Array([...ED25519_PKCS8_PREFIX, ...seed]);
    signer = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, true, ['sign']);
    own = ((await crypto.subtle.exportKey('jwk', signer)) as { x: string }).x;
  }
  const list = `${own},${env.BOT_SIGNING_PUBLIC_KEY ?? ''}`;
  const { keys } = callCoreWasm<{ keys: { x: string; thumbprintInput: string }[] }>('bot_keys', { list });
  return {
    signer,
    published: await Promise.all(keys.map(async ({ x, thumbprintInput }) => ({ x, kid: await sha256Base64Url(thumbprintInput) }))),
  };
}

/** The key directory, signed if the hub has a key of its own. */
async function keyDirectory(request: Request, url: URL, env: BotAuthEnv): Promise<Response> {
  const { signer, published } = await hubKeys(env);
  const { body, cacheControl, params, base } = callCoreWasm<{ body: string; cacheControl: string; params: string; base: string }>(
    'bot_directory',
    {
      keys: published,
      notBefore: env.BOT_KEY_NBF,
      expires: env.BOT_KEY_EXP,
      signAs: signer ? published[0]?.kid : '',
      authority: url.host,
      nonce: bytesToBase64(crypto.getRandomValues(new Uint8Array(32))),
      now: Date.now(),
    },
  );
  const headers = new Headers({
    'content-type': 'application/http-message-signatures-directory+json; charset=utf-8',
    'cache-control': cacheControl,
  });
  if (signer) {
    const text = new TextEncoder();
    const digest = await crypto.subtle.digest('SHA-256', text.encode(body));
    const signature = await crypto.subtle.sign({ name: 'Ed25519' }, signer, text.encode(base));
    headers.set('content-digest', `sha-256=:${bytesToBase64(new Uint8Array(digest))}:`);
    headers.set('signature-input', `sig1=${params}`);
    headers.set('signature', `sig1=:${bytesToBase64(new Uint8Array(signature))}:`);
  }
  return new Response(request.method === 'HEAD' ? null : body, { status: 200, headers });
}

/** Returns true when rawOrigin uses https, or http on a loopback host. */
export function isSecureOrLoopbackOrigin(rawOrigin: string): boolean {
  let u: URL;
  try {
    u = new URL(rawOrigin.trim());
  } catch {
    return false;
  }
  if (u.protocol === 'https:') return true;
  if (u.protocol !== 'http:') return false;
  const host = u.hostname.toLowerCase();
  return host === 'localhost' || host === '::1' || host === '[::1]' || /^127(?:\.\d{1,3}){3}$/.test(host);
}

/** Builds the `bot_auth` control frame sent over `/agent/ws` when the hub has a valid signing key and a secure/loopback origin. */
export function buildNodeBotAuthFrame(rawKey: string | undefined, hubOrigin: string): string | null {
  if (!isSecureOrLoopbackOrigin(hubOrigin)) return null;
  const seed = botSigningSeed(rawKey);
  if (!seed) return null;
  const u = new URL(hubOrigin.trim());
  return JSON.stringify({
    type: 'bot_auth',
    signingKey: bytesToBase64Url(seed),
    directoryUrl: `${u.origin}/.well-known/http-message-signatures-directory`,
  });
}

/** Builds the `bot_auth` frame that tells connected nodes to stop signing requests. */
export function buildNodeBotAuthClearFrame(): string {
  return JSON.stringify({ type: 'bot_auth', signingKey: '', directoryUrl: '' });
}

/** Handles public unauthenticated `/bot`, `/.well-known/http-message-signatures-directory`, and `/.well-known/edgefetch-bot.json` routes. */
export async function handleBotTransparencyRoutes(
  request: Request,
  url: URL,
  env: BotAuthEnv,
  version: string,
  robotsBypassHosts: () => Promise<string[]> = async () => [],
): Promise<Response | null> {
  if (request.method !== 'GET' && request.method !== 'HEAD') return null;
  if (url.pathname === '/.well-known/http-message-signatures-directory') return keyDirectory(request, url, env);

  if (url.pathname === '/.well-known/edgefetch-bot.json' || url.pathname === '/bot' || url.pathname === '/bot/') {
    const { signer, published } = await hubKeys(env);
    const out = callCoreWasm<{ document: object; html: string }>('bot_document', {
      version,
      userAgent: env.USER_AGENT,
      contact: env.BOT_CONTACT_URL,
      origin: url.origin,
      keyIds: published.map((k) => k.kid),
      selfSigned: signer !== null,
      exemptsHosts: (await robotsBypassHosts()).length > 0,
    });
    if (url.pathname === '/bot' || url.pathname === '/bot/') {
      return new Response(request.method === 'HEAD' ? null : out.html, {
        status: 200,
        headers: {
          'content-type': 'text/html; charset=utf-8',
          'x-content-type-options': 'nosniff',
          'cache-control': 'public, max-age=3600',
        },
      });
    }
    const body = JSON.stringify(out.document);
    return new Response(request.method === 'HEAD' ? null : body, {
      status: 200,
      headers: {
        'content-type': 'application/json; charset=utf-8',
        'cache-control': 'public, max-age=3600',
      },
    });
  }

  return null;
}
