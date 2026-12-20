/**
 * Standalone RFC 9421 Web Bot Auth test helpers for unbundled Node 22 E2E suites (`test/*.mjs`).
 * Independent of `hub/src/bot-auth.ts` and the Worker WASM bundle; uses standard WebCrypto only.
 */

export const DEFAULT_BOT_KEY_NBF = 1_767_225_600; // 2026-01-01T00:00:00Z deterministic cache-friendly default
export const BOT_DIRECTORY_PATH = '/.well-known/http-message-signatures-directory';

const ED25519_PKCS8_PREFIX = new Uint8Array([
  0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06,
  0x03, 0x2b, 0x65, 0x70, 0x04, 0x22, 0x04, 0x20,
]);

function bytesToBase64(data) {
  const bytes = data instanceof Uint8Array ? data : new Uint8Array(data);
  let binary = '';
  const step = 0x8000;
  for (let i = 0; i < bytes.length; i += step) {
    binary += String.fromCharCode(...bytes.subarray(i, i + step));
  }
  return btoa(binary);
}

function bytesToBase64Url(data) {
  return bytesToBase64(data).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function base64ToBytes(text) {
  const binary = atob(text.replace(/-/g, '+').replace(/_/g, '/'));
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

/** 32 random bytes as standard base64 for the RFC 9421 `nonce` parameter. */
export function newNonce() {
  return bytesToBase64(crypto.getRandomValues(new Uint8Array(32)));
}

/**
 * Computes the RFC 7638 SHA-256 JWK Thumbprint (`kid`) of a 32-byte Ed25519 public key,
 * matching Go `botauth.ComputeJWKThumbprint` byte-for-byte.
 */
export async function computeEd25519JwkThumbprint(pubKeyBytes) {
  if (pubKeyBytes.byteLength !== 32) {
    throw new Error(`Expected 32-byte Ed25519 public key, got ${pubKeyBytes.byteLength}`);
  }
  const x = bytesToBase64Url(pubKeyBytes);
  const canonical = `{"crv":"Ed25519","kty":"OKP","x":"${x}"}`;
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(canonical));
  return bytesToBase64Url(new Uint8Array(digest));
}

export async function importEd25519Seed(seed32, bounds = { nbf: DEFAULT_BOT_KEY_NBF }) {
  const pkcs8 = new Uint8Array(ED25519_PKCS8_PREFIX.length + 32);
  pkcs8.set(ED25519_PKCS8_PREFIX, 0);
  pkcs8.set(seed32, ED25519_PKCS8_PREFIX.length);
  const privateKey = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, true, ['sign']);
  const exportedJwk = await crypto.subtle.exportKey('jwk', privateKey);
  if (!exportedJwk.x) {
    throw new Error('WebCrypto Ed25519 JWK export missing public coordinate x');
  }
  const pubBytes = base64ToBytes(exportedJwk.x);
  const kid = await computeEd25519JwkThumbprint(pubBytes);
  return {
    privateKey,
    publicJwk: {
      kty: 'OKP',
      crv: 'Ed25519',
      kid,
      x: bytesToBase64Url(pubBytes),
      nbf: bounds.nbf,
      ...(bounds.exp !== undefined ? { exp: bounds.exp } : {}),
    },
  };
}

/** Mints a fresh Ed25519 keypair via WebCrypto for RFC 9421 Web Bot Auth. */
export async function generateBotAuthKeyPair(nowMs = Date.now()) {
  const kp = await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const privJwk = await crypto.subtle.exportKey('jwk', kp.privateKey);
  const pubBytes = base64ToBytes(privJwk.x);
  const kid = await computeEd25519JwkThumbprint(pubBytes);
  const x = bytesToBase64Url(pubBytes);
  const nbf = Math.floor(nowMs / 1_000);
  return {
    privateKeySeed: privJwk.d,
    publicKey: x,
    kid,
    jwk: { kty: 'OKP', crv: 'Ed25519', kid, x, nbf },
  };
}

/**
 * The `Signature-Agent` URI for a configured directory URL: its origin when the URL is the standard
 * `BOT_DIRECTORY_PATH` with no query, else the URL as given. Mirrors Go `botauth.SignatureAgentValue`.
 */
export function signatureAgentValue(directoryUrl) {
  const dir = directoryUrl.trim();
  let u;
  try {
    u = new URL(dir);
  } catch {
    return dir;
  }
  if (u.search || u.hash || u.pathname.replace(/\/$/, '') !== BOT_DIRECTORY_PATH) return dir;
  return `${u.protocol}//${u.host}`.toLowerCase();
}

/** Signs a `/.well-known/http-message-signatures-directory` HTTP response per draft-meunier. */
export async function signDirectoryResponse(params) {
  const raw = base64ToBytes(params.privateKeyEncoded);
  const seed = raw.byteLength === 64 ? raw.subarray(0, 32) : raw;
  if (seed.byteLength !== 32) {
    throw new Error(`Invalid Ed25519 private key length: ${raw.byteLength}`);
  }
  const { privateKey, publicJwk } = await importEd25519Seed(seed);
  const bodyBytes = new TextEncoder().encode(params.body);
  const shaBuf = await crypto.subtle.digest('SHA-256', bodyBytes);
  const contentDigest = `sha-256=:${bytesToBase64(new Uint8Array(shaBuf))}:`;

  const authority = params.authority.trim().toLowerCase();
  const created = Math.floor((params.nowMs ?? Date.now()) / 1_000);
  const expires = created + (params.ttlSeconds ?? 300);
  const sigParams = `("@authority";req);created=${created};expires=${expires};keyid="${publicJwk.kid}";alg="ed25519";nonce="${newNonce()}";tag="http-message-signatures-directory"`;
  const sigBase = [`"@authority";req: ${authority}`, `"@signature-params": ${sigParams}`].join('\n');

  const sigBuf = await crypto.subtle.sign({ name: 'Ed25519' }, privateKey, new TextEncoder().encode(sigBase));
  return {
    'content-digest': contentDigest,
    'signature-input': `sig1=${sigParams}`,
    signature: `sig1=:${bytesToBase64(new Uint8Array(sigBuf))}:`,
  };
}

/**
 * Verifies a `draft-meunier-http-message-signatures-directory` response signature, labelled `sig1` or (older hubs)
 * `directory`, covering `"@authority";req` and, in the older form, `content-digest`, which must then match the body.
 */
export async function verifyDirectoryResponseSignature(params) {
  const digestHdr = params.response.headers.get('content-digest')?.trim() ?? '';
  const inHdr = params.response.headers.get('signature-input')?.trim() ?? '';
  const sigHdr = params.response.headers.get('signature')?.trim() ?? '';
  const im = /^(?:directory|sig1)=(\(([^)]*)\)(?:;.*)?)$/.exec(inHdr);
  const sm = /^(?:directory|sig1)=:([A-Za-z0-9+/=]+):$/.exec(sigHdr);
  if (!im || !sm) {
    return { ok: false, reason: 'missing_or_malformed_directory_signature_headers' };
  }
  const sigParams = im[1];
  let coversDigest = false;
  for (const comp of im[2].trim().split(/\s+/).filter(Boolean)) {
    if (comp === '"content-digest"') coversDigest = true;
    else if (comp !== '"@authority";req') return { ok: false, reason: `unsupported_component:${comp}` };
  }
  if (coversDigest && !digestHdr) {
    return { ok: false, reason: 'missing_or_malformed_directory_signature_headers' };
  }
  if (!sigParams.includes('tag="http-message-signatures-directory"')) {
    return { ok: false, reason: 'missing_directory_tag' };
  }
  const nowUnix = Math.floor((params.nowMs ?? Date.now()) / 1_000);
  const createdMatch = /;created=(\d+)/.exec(sigParams);
  if (createdMatch && Number(createdMatch[1]) > nowUnix + 60) {
    return { ok: false, reason: 'created_in_future' };
  }
  const expiresMatch = /;expires=(\d+)/.exec(sigParams);
  if (expiresMatch && nowUnix > Number(expiresMatch[1])) {
    return { ok: false, reason: 'signature_expired' };
  }

  if (digestHdr) {
    const bodyBytes = new Uint8Array(await params.response.clone().arrayBuffer());
    const shaBuf = await crypto.subtle.digest('SHA-256', bodyBytes);
    const expectedDigest = `sha-256=:${bytesToBase64(new Uint8Array(shaBuf))}:`;
    if (digestHdr !== expectedDigest) {
      return { ok: false, reason: 'content_digest_mismatch' };
    }
  }

  const authority = new URL(params.requestUrl).host.toLowerCase();
  const sigBase = [
    `"@authority";req: ${authority}`,
    ...(coversDigest ? [`"content-digest": ${digestHdr}`] : []),
    `"@signature-params": ${sigParams}`,
  ].join('\n');

  try {
    const pubBytes = base64ToBytes(params.publicKeyB64Url);
    const cryptoPub = await crypto.subtle.importKey('raw', pubBytes, { name: 'Ed25519' }, false, ['verify']);
    const sigBytes = base64ToBytes(sm[1]);
    const valid = await crypto.subtle.verify({ name: 'Ed25519' }, cryptoPub, sigBytes, new TextEncoder().encode(sigBase));
    if (!valid) return { ok: false, reason: 'ed25519_verification_failed' };
    const kidMatch = /;keyid="([^"]+)"/.exec(sigParams);
    return { ok: true, ...(kidMatch?.[1] ? { kid: kidMatch[1] } : {}) };
  } catch (err) {
    return { ok: false, reason: err instanceof Error ? err.message : 'verify_error' };
  }
}

/**
 * Signs an outbound HTTP request (`Signature-Input`, `Signature`, and optional `Signature-Agent`) per IETF RFC 9421
 * (`tag="web-bot-auth"`, `alg="ed25519"`). Compatible byte-for-byte with Go `botauth.Signer.SignRequest`.
 */
export async function signOutboundBotHeaders(params) {
  const raw = base64ToBytes(params.privateKeyEncoded);
  const seed = raw.byteLength === 64 ? raw.subarray(0, 32) : raw;
  if (seed.byteLength !== 32) {
    throw new Error(`Invalid Ed25519 private key length: ${raw.byteLength}`);
  }
  const { privateKey, publicJwk } = await importEd25519Seed(seed);
  const parsedUrl = new URL(params.url);
  const authority = parsedUrl.host.toLowerCase();
  const method = (params.method || 'GET').toUpperCase();
  const targetUri = parsedUrl.toString();
  const created = Math.floor((params.nowMs ?? Date.now()) / 1_000);
  const expires = created + (params.ttlSeconds ?? 300);

  const comps = ['"@authority"', '"@method"', '"@target-uri"'];
  const baseLines = [
    `"@authority": ${authority}`,
    `"@method": ${method}`,
    `"@target-uri": ${targetUri}`,
  ];
  const outHeaders = {};

  const agent = params.directoryUrl?.trim() ? signatureAgentValue(params.directoryUrl) : '';
  if (agent) {
    const sigAgentVal = `"${agent}"`;
    outHeaders['signature-agent'] = sigAgentVal;
    comps.push('"signature-agent"');
    baseLines.push(`"signature-agent": ${sigAgentVal}`);
  }

  const sigParams = `(${comps.join(' ')});created=${created};expires=${expires};keyid="${publicJwk.kid}";alg="ed25519";nonce="${newNonce()}";tag="web-bot-auth"`;
  baseLines.push(`"@signature-params": ${sigParams}`);
  const sigBase = baseLines.join('\n');

  const sigBuf = await crypto.subtle.sign({ name: 'Ed25519' }, privateKey, new TextEncoder().encode(sigBase));
  outHeaders['signature-input'] = `sig1=${sigParams}`;
  outHeaders['signature'] = `sig1=:${bytesToBase64(new Uint8Array(sigBuf))}:`;
  return outHeaders;
}

/** Verifies an RFC 9421 `sig1` Ed25519 signature on a `Request` against a base64url 32-byte public key. */
export async function verifyBotRequestSignature(request, publicKeyB64Url, nowMs = Date.now()) {
  const inHdr = request.headers.get('signature-input')?.trim() ?? '';
  const sigHdr = request.headers.get('signature')?.trim() ?? '';
  const im = /^sig1=(\(([^)]*)\)(?:;.*)?)$/.exec(inHdr);
  const sm = /^sig1=:([A-Za-z0-9+/=]+):$/.exec(sigHdr);
  if (!im || !sm) return { ok: false, reason: 'missing_or_malformed_signature_headers' };

  const sigParams = im[1];
  const compList = im[2].trim().split(/\s+/).filter(Boolean);
  const nowUnix = Math.floor(nowMs / 1_000);

  const createdMatch = /;created=(\d+)/.exec(sigParams);
  if (createdMatch && Number(createdMatch[1]) > nowUnix + 60) {
    return { ok: false, reason: 'created_in_future' };
  }
  const expiresMatch = /;expires=(\d+)/.exec(sigParams);
  if (expiresMatch && nowUnix > Number(expiresMatch[1])) {
    return { ok: false, reason: 'signature_expired' };
  }
  const kidMatch = /;keyid="([^"]+)"/.exec(sigParams);

  const parsedUrl = new URL(request.url);
  const baseLines = [];
  for (const rawComp of compList) {
    const comp = rawComp.replace(/^"|"$/g, '');
    let val = '';
    if (comp === '@authority') val = parsedUrl.host.toLowerCase();
    else if (comp === '@method') val = (request.method || 'GET').toUpperCase();
    else if (comp === '@target-uri') val = parsedUrl.toString();
    else {
      val = request.headers.get(comp)?.trim() ?? '';
      if (!val) return { ok: false, reason: `missing_covered_header:${comp}` };
    }
    baseLines.push(`"${comp}": ${val}`);
  }
  baseLines.push(`"@signature-params": ${sigParams}`);
  const sigBase = baseLines.join('\n');

  try {
    const pubBytes = base64ToBytes(publicKeyB64Url);
    const cryptoPub = await crypto.subtle.importKey('raw', pubBytes, { name: 'Ed25519' }, false, ['verify']);
    const sigBytes = base64ToBytes(sm[1]);
    const valid = await crypto.subtle.verify({ name: 'Ed25519' }, cryptoPub, sigBytes, new TextEncoder().encode(sigBase));
    if (!valid) return { ok: false, reason: 'ed25519_verification_failed' };
    return { ok: true, ...(kidMatch?.[1] ? { kid: kidMatch[1] } : {}) };
  } catch (err) {
    return { ok: false, reason: err instanceof Error ? err.message : 'verify_error' };
  }
}
