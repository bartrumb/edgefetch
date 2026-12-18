/**
 * Ed25519 Public Key Ring for Signed Adapter Packs (`hub/src/pack-keys.ts`).
 *
 * Mirrors `internal/extract/pack_keys.go` 1:1.
 *
 * DARK LAUNCH CONTRACT (`docs/adapters/PACKS-RFC.md` §1):
 * No production signing key exists yet. `PRODUCTION_PACK_KEYS` stays empty until pure-data route share
 * reaches >= 70% (Phase 2.3) and a maintainer explicitly approves generating a protected release key.
 */

export interface PackSigningKey {
  kid: string;
  alg: 'Ed25519' | string;
  publicKeyBase64Url: string;
  notBeforeSeq?: number;
  deprecatedAfterSeq?: number;
  revoked?: boolean;
}

export const PRODUCTION_PACK_KEYS: readonly PackSigningKey[] = [];

let testPackKeys: PackSigningKey[] | null = null;

/**
 * Decodes unpadded (or `=`-padded) RFC 4648 base64url into raw bytes, rejecting malformed characters or lengths.
 */
export function decodeBase64UrlBytes(encoded: string): Uint8Array | null {
  const trimmed = String(encoded ?? '')
    .trim()
    .replace(/=+$/, '');
  if (!trimmed || !/^[A-Za-z0-9_-]+$/.test(trimmed) || trimmed.length % 4 === 1) {
    return null;
  }
  const b64 = trimmed.replace(/-/g, '+').replace(/_/g, '/');
  const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
  try {
    const bin = atob(padded);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) {
      out[i] = bin.charCodeAt(i);
    }
    return out;
  } catch {
    return null;
  }
}

/**
 * Returns a copy of the active Ed25519 public key ring (empty during Phase 3 dark launch unless overridden in tests).
 */
export function getEffectiveAdapterPackKeys(): PackSigningKey[] {
  const src = testPackKeys ?? PRODUCTION_PACK_KEYS;
  return src.map((k) => ({ ...k }));
}

/**
 * Overrides the active adapter pack key ring for deterministic unit/vector tests and returns a restore callback.
 */
export function setAdapterPackKeysForTests(keys: readonly PackSigningKey[]): () => void {
  const prev = testPackKeys ? testPackKeys.map((k) => ({ ...k })) : null;
  testPackKeys = keys.map((k) => ({ ...k }));
  return () => {
    testPackKeys = prev;
  };
}

/**
 * Resolves a non-revoked Ed25519 `PackSigningKey` eligible to sign `packSeq`.
 * Returns `status: "rejected_unknown_kid"` when missing, revoked, wrong-alg, or outside its sequence window.
 */
export function resolvePackSigningKey(
  kid: string,
  packSeq: number,
): { key?: PackSigningKey; pubKeyBytes?: Uint8Array; status: string; ok: boolean } {
  const trimmedKid = String(kid ?? '').trim();
  if (!trimmedKid || !Number.isSafeInteger(packSeq) || packSeq < 0) {
    return { status: 'rejected_unknown_kid', ok: false };
  }
  for (const k of getEffectiveAdapterPackKeys()) {
    if (k.kid !== trimmedKid) continue;
    if (k.revoked || k.alg !== 'Ed25519') {
      return { status: 'rejected_unknown_kid', ok: false };
    }
    if (typeof k.notBeforeSeq === 'number' && k.notBeforeSeq > 0 && packSeq < k.notBeforeSeq) {
      return { status: 'rejected_unknown_kid', ok: false };
    }
    if (typeof k.deprecatedAfterSeq === 'number' && k.deprecatedAfterSeq > 0 && packSeq > k.deprecatedAfterSeq) {
      return { status: 'rejected_unknown_kid', ok: false };
    }
    const pubKeyBytes = decodeBase64UrlBytes(k.publicKeyBase64Url);
    if (!pubKeyBytes || pubKeyBytes.byteLength !== 32) {
      return { status: 'rejected_unknown_kid', ok: false };
    }
    return { key: k, pubKeyBytes, status: '', ok: true };
  }
  return { status: 'rejected_unknown_kid', ok: false };
}
