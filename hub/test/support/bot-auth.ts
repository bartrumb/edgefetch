// Test support: not part of the Worker.
import { base64ToBytes, bytesToBase64, bytesToBase64Url } from '../../src/bytes.ts';
import {
  type PublicEd25519Jwk,
  computeEd25519JwkThumbprint,
  importEd25519Seed,
  newNonce,
} from '../../src/bot-auth.ts';

/** Mints a fresh Ed25519 keypair via WebCrypto for RFC 9421 Web Bot Auth. */
export async function generateBotAuthKeyPair(nowMs = Date.now()): Promise<{
  privateKeySeed: string;
  publicKey: string;
  kid: string;
  jwk: PublicEd25519Jwk;
}> {
  const kp = (await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify'])) as CryptoKeyPair;
  const privJwk = (await crypto.subtle.exportKey('jwk', kp.privateKey)) as { d?: string; x?: string };
  const pubBytes = base64ToBytes(privJwk.x!);
  const kid = await computeEd25519JwkThumbprint(pubBytes);
  const x = bytesToBase64Url(pubBytes);
  const nbf = Math.floor(nowMs / 1_000);
  return {
    privateKeySeed: privJwk.d!,
    publicKey: x,
    kid,
    jwk: { kty: 'OKP', crv: 'Ed25519', kid, x, nbf },
  };
}

/** The well-known path a signature agent publishes its key directory at. */
export const BOT_DIRECTORY_PATH = '/.well-known/http-message-signatures-directory';

/**
 * The `Signature-Agent` URI for a configured directory URL: its origin when the URL is the standard
 * `BOT_DIRECTORY_PATH` with no query, else the URL as given. Mirrors Go `botauth.SignatureAgentValue`.
 */
export function signatureAgentValue(directoryUrl: string): string {
  const dir = directoryUrl.trim();
  let u: URL;
  try {
    u = new URL(dir);
  } catch {
    return dir;
  }
  if (u.search || u.hash || u.pathname.replace(/\/$/, '') !== BOT_DIRECTORY_PATH) return dir;
  return `${u.protocol}//${u.host}`.toLowerCase();
}

/**
 * Verifies a `draft-meunier-http-message-signatures-directory` response signature, labelled `sig1` or (older hubs)
 * `directory`, covering `"@authority";req` and, in the older form, `content-digest`, which must then match the body.
 */
export async function verifyDirectoryResponseSignature(params: {
  requestUrl: string;
  response: Response;
  publicKeyB64Url: string;
  nowMs?: number;
}): Promise<{ ok: boolean; kid?: string; reason?: string }> {
  const digestHdr = params.response.headers.get('content-digest')?.trim() ?? '';
  const inHdr = params.response.headers.get('signature-input')?.trim() ?? '';
  const sigHdr = params.response.headers.get('signature')?.trim() ?? '';
  const im = /^(?:directory|sig1)=(\(([^)]*)\)(?:;.*)?)$/.exec(inHdr);
  const sm = /^(?:directory|sig1)=:([A-Za-z0-9+/=]+):$/.exec(sigHdr);
  if (!im || !sm) {
    return { ok: false, reason: 'missing_or_malformed_directory_signature_headers' };
  }
  const sigParams = im[1]!;
  let coversDigest = false;
  for (const comp of im[2]!.trim().split(/\s+/).filter(Boolean)) {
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
    const sigBytes = base64ToBytes(sm[1]!);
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
export async function signOutboundBotHeaders(params: {
  url: string;
  method: string;
  privateKeyEncoded: string;
  directoryUrl?: string;
  nowMs?: number;
  ttlSeconds?: number;
}): Promise<Record<string, string>> {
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
  const outHeaders: Record<string, string> = {};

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
export async function verifyBotRequestSignature(
  request: Request,
  publicKeyB64Url: string,
  nowMs = Date.now(),
): Promise<{ ok: boolean; kid?: string; reason?: string }> {
  const inHdr = request.headers.get('signature-input')?.trim() ?? '';
  const sigHdr = request.headers.get('signature')?.trim() ?? '';
  const im = /^sig1=(\(([^)]*)\)(?:;.*)?)$/.exec(inHdr);
  const sm = /^sig1=:([A-Za-z0-9+/=]+):$/.exec(sigHdr);
  if (!im || !sm) return { ok: false, reason: 'missing_or_malformed_signature_headers' };

  const sigParams = im[1]!;
  const compList = im[2]!.trim().split(/\s+/).filter(Boolean);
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
  const baseLines: string[] = [];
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
    const sigBytes = base64ToBytes(sm[1]!);
    const valid = await crypto.subtle.verify({ name: 'Ed25519' }, cryptoPub, sigBytes, new TextEncoder().encode(sigBase));
    if (!valid) return { ok: false, reason: 'ed25519_verification_failed' };
    return { ok: true, ...(kidMatch?.[1] ? { kid: kidMatch[1] } : {}) };
  } catch (err) {
    return { ok: false, reason: err instanceof Error ? err.message : 'verify_error' };
  }
}
