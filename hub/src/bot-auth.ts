/**
 * IETF RFC 9421 HTTP Message Signatures (`web-bot-auth`) & Bot Transparency Directory (`hub/src/bot-auth.ts` — `R1`):
 *
 *  - `GET /.well-known/http-message-signatures-directory`: Serves the RFC 9421 / `draft-meunier-http-message-signatures-directory`
 *    Ed25519 JWKS public key directory (`content-type: application/http-message-signatures-directory+json`) with `"nbf"`
 *    key validity metadata AND cryptographic self-signatures (`Content-Digest`, `Signature-Input: directory=...`,
 *    `Signature: directory=:...:`) used by Cloudflare Verified Bots and origin servers.
 *  - `GET /.well-known/edgefetch-bot.json`: Machine-readable bot transparency manifest declaring `User-Agent`,
 *    strict RFC 9309 `robots.txt` compliance, anti-bot challenge halt policy, and operator contact URL.
 *  - Pure WebCrypto (`crypto.subtle` Ed25519 + SHA-256) key derivation, RFC 7638 JWK thumbprint (`kid`),
 *    outbound request signing (`signOutboundBotHeaders`), directory response signing (`signDirectoryResponse`),
 *    and cryptographic verification (`verifyBotRequestSignature` & `verifyDirectoryResponseSignature`).
 */

export const DEFAULT_BOT_KEY_NBF = 1_767_225_600; // 2026-01-01T00:00:00Z deterministic cache-friendly default

export interface PublicEd25519Jwk {
  kty: 'OKP';
  crv: 'Ed25519';
  kid: string;
  x: string;
  nbf: number;
  exp?: number;
}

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

export function toBase64Url(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]!);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export function toBase64Std(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]!);
  return btoa(bin);
}

export function fromFlexibleBase64(encoded: string): Uint8Array<ArrayBuffer> {
  const clean = encoded.trim().replace(/-/g, '+').replace(/_/g, '/');
  const padded = clean + '='.repeat((4 - (clean.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function resolveValidityBounds(env?: BotAuthEnv): { nbf: number; exp?: number } {
  const rawNbf = env?.BOT_KEY_NBF?.trim() ? Number(env.BOT_KEY_NBF.trim()) : NaN;
  const nbf = Number.isInteger(rawNbf) && rawNbf > 0 ? rawNbf : DEFAULT_BOT_KEY_NBF;
  const rawExp = env?.BOT_KEY_EXP?.trim() ? Number(env.BOT_KEY_EXP.trim()) : NaN;
  const exp = Number.isInteger(rawExp) && rawExp > nbf ? rawExp : undefined;
  return exp !== undefined ? { nbf, exp } : { nbf };
}

/**
 * Computes the RFC 7638 SHA-256 JWK Thumbprint (`kid`) of an Ed25519 public key (`{"crv":"Ed25519","kty":"OKP","x":"..."}`),
 * matching Go `botauth.ComputeJWKThumbprint` byte-for-byte. Per RFC 7638 §3.2, optional metadata members (`nbf`, `exp`)
 * are NEVER included in the canonical thumbprint input.
 */
export async function computeEd25519JwkThumbprint(pubKeyBytes: Uint8Array): Promise<string> {
  if (pubKeyBytes.byteLength !== 32) {
    throw new Error(`Expected 32-byte Ed25519 public key, got ${pubKeyBytes.byteLength}`);
  }
  const x = toBase64Url(pubKeyBytes);
  const canonical = `{"crv":"Ed25519","kty":"OKP","x":"${x}"}`;
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(canonical));
  return toBase64Url(new Uint8Array(digest));
}

export async function importEd25519Seed(
  seed32: Uint8Array,
  bounds: { nbf: number; exp?: number } = { nbf: DEFAULT_BOT_KEY_NBF },
): Promise<{ privateKey: CryptoKey; publicJwk: PublicEd25519Jwk }> {
  const pkcs8 = new Uint8Array(ED25519_PKCS8_PREFIX.length + 32);
  pkcs8.set(ED25519_PKCS8_PREFIX, 0);
  pkcs8.set(seed32, ED25519_PKCS8_PREFIX.length);
  const privateKey = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, true, ['sign']);
  const exportedJwk = (await crypto.subtle.exportKey('jwk', privateKey)) as { x?: string };
  if (!exportedJwk.x) {
    throw new Error('WebCrypto Ed25519 JWK export missing public coordinate x');
  }
  const pubBytes = fromFlexibleBase64(exportedJwk.x);
  const kid = await computeEd25519JwkThumbprint(pubBytes);
  return {
    privateKey,
    publicJwk: {
      kty: 'OKP',
      crv: 'Ed25519',
      kid,
      x: toBase64Url(pubBytes),
      nbf: bounds.nbf,
      ...(bounds.exp !== undefined ? { exp: bounds.exp } : {}),
    },
  };
}

/** Resolves the public Ed25519 JWK(s) configured on the Hub (`BOT_SIGNING_PUBLIC_KEY` and/or `BOT_SIGNING_PRIVATE_KEY`). */
export async function resolveConfiguredBotJwks(env: BotAuthEnv): Promise<PublicEd25519Jwk[]> {
  const seen = new Map<string, PublicEd25519Jwk>();
  const bounds = resolveValidityBounds(env);

  if (env.BOT_SIGNING_PRIVATE_KEY?.trim()) {
    try {
      const raw = fromFlexibleBase64(env.BOT_SIGNING_PRIVATE_KEY);
      const seed = raw.byteLength === 64 ? raw.subarray(0, 32) : raw;
      if (seed.byteLength === 32) {
        const { publicJwk } = await importEd25519Seed(seed, bounds);
        seen.set(publicJwk.kid, publicJwk);
      }
    } catch {
      // Ignore malformed env key so public endpoint degrades cleanly.
    }
  }

  if (env.BOT_SIGNING_PUBLIC_KEY?.trim()) {
    for (const part of env.BOT_SIGNING_PUBLIC_KEY.split(',')) {
      const trimmed = part.trim();
      if (!trimmed) continue;
      try {
        const pubBytes = fromFlexibleBase64(trimmed);
        if (pubBytes.byteLength === 32) {
          const kid = await computeEd25519JwkThumbprint(pubBytes);
          seen.set(kid, {
            kty: 'OKP',
            crv: 'Ed25519',
            kid,
            x: toBase64Url(pubBytes),
            nbf: bounds.nbf,
            ...(bounds.exp !== undefined ? { exp: bounds.exp } : {}),
          });
        }
      } catch {
        // Ignore invalid entry.
      }
    }
  }

  return [...seen.values()];
}

/** 32 random bytes as standard base64: the `nonce` signature parameter Cloudflare recommends. */
export function newNonce(): string {
  return toBase64Std(crypto.getRandomValues(new Uint8Array(32)));
}

/**
 * Signs a `/.well-known/http-message-signatures-directory` HTTP response in the form Cloudflare's Web Bot Auth
 * documentation shows:
 *  - `Content-Digest: sha-256=:<base64>:` (RFC 9530, sent but not covered)
 *  - `Signature-Input: sig1=("@authority";req);created=...;expires=...;keyid="<kid>";alg="ed25519";nonce="...";tag="http-message-signatures-directory"`
 *  - `Signature: sig1=:<base64>:`
 */
export async function signDirectoryResponse(params: {
  authority: string;
  body: string;
  privateKeyEncoded: string;
  nowMs?: number;
  ttlSeconds?: number;
}): Promise<Record<string, string>> {
  const raw = fromFlexibleBase64(params.privateKeyEncoded);
  const seed = raw.byteLength === 64 ? raw.subarray(0, 32) : raw;
  if (seed.byteLength !== 32) {
    throw new Error(`Invalid Ed25519 private key length: ${raw.byteLength}`);
  }
  const { privateKey, publicJwk } = await importEd25519Seed(seed);
  const bodyBytes = new TextEncoder().encode(params.body);
  const shaBuf = await crypto.subtle.digest('SHA-256', bodyBytes);
  const contentDigest = `sha-256=:${toBase64Std(new Uint8Array(shaBuf))}:`;

  const authority = params.authority.trim().toLowerCase();
  const created = Math.floor((params.nowMs ?? Date.now()) / 1_000);
  const expires = created + (params.ttlSeconds ?? 300);
  const sigParams = `("@authority";req);created=${created};expires=${expires};keyid="${publicJwk.kid}";alg="ed25519";nonce="${newNonce()}";tag="http-message-signatures-directory"`;
  const sigBase = [`"@authority";req: ${authority}`, `"@signature-params": ${sigParams}`].join('\n');

  const sigBuf = await crypto.subtle.sign({ name: 'Ed25519' }, privateKey, new TextEncoder().encode(sigBase));
  return {
    'content-digest': contentDigest,
    'signature-input': `sig1=${sigParams}`,
    signature: `sig1=:${toBase64Std(new Uint8Array(sigBuf))}:`,
  };
}

/** Handles public unauthenticated `/.well-known/http-message-signatures-directory` and `/.well-known/edgefetch-bot.json` routes. */
export async function handleBotTransparencyRoutes(
  request: Request,
  url: URL,
  env: BotAuthEnv,
  version: string,
  robotsBypassHosts: () => Promise<string[]> = async () => [],
): Promise<Response | null> {
  if (request.method !== 'GET' && request.method !== 'HEAD') return null;

  if (url.pathname === '/.well-known/http-message-signatures-directory') {
    const keys = await resolveConfiguredBotJwks(env);
    const body = JSON.stringify({ keys }, null, 2);
    const headers: Record<string, string> = {
      'content-type': 'application/http-message-signatures-directory+json; charset=utf-8',
      'cache-control': env.BOT_SIGNING_PRIVATE_KEY?.trim() ? 'public, max-age=240' : 'public, max-age=3600',
    };
    if (env.BOT_SIGNING_PRIVATE_KEY?.trim()) {
      try {
        const sigHeaders = await signDirectoryResponse({
          authority: url.host,
          body,
          privateKeyEncoded: env.BOT_SIGNING_PRIVATE_KEY.trim(),
        });
        Object.assign(headers, sigHeaders);
      } catch {
        // Degrade gracefully to unsigned JWKS if env private key is malformed.
      }
    }
    return new Response(request.method === 'HEAD' ? null : body, {
      status: 200,
      headers,
    });
  }

  if (url.pathname === '/.well-known/edgefetch-bot.json') {
    const keys = await resolveConfiguredBotJwks(env);
    const ua = env.USER_AGENT?.trim() || 'EdgeFetch (bot@edgefetch.dev)';
    const contact = env.BOT_CONTACT_URL?.trim() || 'https://github.com/bartrumb/edgefetch';
    const doc = {
      bot: 'EdgeFetch',
      version,
      category: 'user-triggered-agent-retrieval',
      userAgent: ua,
      operatorContact: contact,
      policies: {
        // The owner may exempt sites of their own (ROBOTS_BYPASS_HOSTS or /admin), and this page must say so.
        robotsTxt: (await robotsBypassHosts()).length > 0 ? 'rfc9309-except-hosts-exempted-by-operator' : 'strict-rfc9309',
        contentSignals: 'honored (ai-input)',
        crawlDelay: 'honored',
        retryAfter: 'honored',
        antiBotChallenges: 'halt-immediately-never-bypass',
        aiModelTraining: false,
      },
      webBotAuth: {
        rfc9421Supported: true,
        directorySelfSigned: Boolean(env.BOT_SIGNING_PRIVATE_KEY?.trim()),
        directoryUrl: `${url.origin}/.well-known/http-message-signatures-directory`,
        activeKeyIds: keys.map((k) => k.kid),
      },
    };
    return Response.json(doc, {
      status: 200,
      headers: { 'cache-control': 'public, max-age=3600' },
    });
  }

  return null;
}
