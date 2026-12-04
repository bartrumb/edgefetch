/**
 * Signed, Versioned Adapter Pack WebCrypto Verifier & Dark-Gated Loader (`hub/src/pack-verify.ts`).
 *
 * Enforces `docs/adapters/PACKS-RFC.md`:
 *  - Zero Go stdlib `crypto/*` in `edgefetch-core.wasm` (`<= 12.00 MiB` WASM linearMemory invariant):
 *    Ed25519 signature verification (`crypto.subtle.verify('Ed25519', ...)`), SHA-256 digest verification
 *    (`crypto.subtle.digest('SHA-256', ...)`), and bounded `<= 8 MiB` streaming gzip decompression
 *    (`DecompressionStream('gzip')`) run in thin WebCrypto platform glue BEFORE any JSON parsing or WASM call.
 *  - All manifest schema, M2/H7 host-claim, narrow-only baseline policy, prompt-injection & literal cap,
 *    match-capture diff, version/formatter, and atomic swap gates run in Go (`LoadVerifiedAdapterPackJSON`) via WASM.
 *  - Strictly DARK by default (`PACKS-RFC` §1): remote pack reads are disabled everywhere unless
 *    `EDGEFETCH_ENABLE_REMOTE_PACKS === 'true'` and `EDGEFETCH_DISABLE_REMOTE_PACKS` is not truthy.
 *  - Two-State Expiry Rule (`PACKS-RFC` §5.1): candidate packs already past `expiresAt` are rejected (`rejected_expired`),
 *    whereas an already-active pack passing `expiresAt` later keeps serving with zero cliff outage while reporting
 *    `packExpired: true` + `adapter_pack_expired` warning/OTel alert.
 */

import type { CompiledManifestBundle } from './extractors/declarative';
import {
  resetRegisteredDeclarativeAdaptersToBaseline,
  swapRegisteredDeclarativeAdaptersFromPack,
} from './extractors/registry';
import { getActiveRequestTracer } from './otel';
import { decodeBase64UrlBytes, resolvePackSigningKey } from './pack-keys';
import type { TrackerBucketLike } from './tracker-list';
import { callCoreWasm, callCoreWasmPackLoad, setWasmReactorInitHook } from './wasm-bridge';

export const MAX_ADAPTER_PACK_PAYLOAD_BYTES = 8 * 1024 * 1024; // 8 MiB uncompressed compiled.json cap
export const MAX_ADAPTER_PACK_ENVELOPE_BYTES = 64 * 1024; // 64 KiB .sig.json envelope cap
export const ADAPTER_PACK_EXPIRED_ALERT_EVENT = 'adapter_pack_expired';

export interface PackSignature {
  kid: string;
  alg: string;
  sig: string;
}

export interface ApprovedHostMatchChange {
  host: string;
  oldAdapterId: string;
  newAdapterId: string;
}

export interface PackEnvelope {
  schemaVersion: number;
  packVersion: string;
  packSeq: number;
  gitTag: string;
  issuedAt: string;
  expiresAt: string;
  minEngineVersion: string;
  maxDslVersion: number;
  requiredFormatters: string[];
  approvedHostMatchChanges: ApprovedHostMatchChange[];
  payloadSha256: string;
  payloadBytes: number;
  signatures: PackSignature[];
}

export interface PackLoadResult {
  ok: boolean;
  status: string;
  packSeq: number;
  activePackSeq: number;
  packVersion?: string;
  reason?: string;
  missingFormatters?: string[];
  hostMatchDiffs?: ApprovedHostMatchChange[];
}

export interface AdapterPackStatus {
  packSeq: number;
  packVersion?: string;
  gitTag?: string;
  issuedAt?: string;
  expiresAt?: string;
  packExpired: boolean;
  alertEvent?: string;
  remotePacksEnabled: boolean;
  highestSeenPackSeq: number;
  manifestCount: number;
}

export interface PackEnvFlags {
  EDGEFETCH_ENABLE_REMOTE_PACKS?: string;
  EDGEFETCH_DISABLE_REMOTE_PACKS?: string;
}

export interface RemotePackPointer {
  packSeq: number;
  payloadSha256: string;
  payloadUrl: string;
  signatureUrl: string;
}

interface ActiveJsPackRecord {
  envelope: PackEnvelope;
  verifiedJsonBytes: Uint8Array;
  expiresAtMs: number;
  manifestCount: number;
  warnedExpired: boolean;
  testNarrowingBaselineManifests?: CompiledManifestBundle['manifests'];
}

export interface PackLoadOptions {
  now?: Date | string;
  engineVersion?: string;
  env?: PackEnvFlags;
  /**
   * Test-only: the baseline Go's narrow-only and match-capture gates compare this load against, in place of the
   * embedded compiled.json (`extract.SetPackNarrowingBaselineForTests`). Lets the frozen cross-language
   * `pack_vectors.json` activate in the hub exactly as it does in Go.
   */
  testNarrowingBaselineManifests?: CompiledManifestBundle['manifests'];
}

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();

const ALLOWED_ENVELOPE_KEYS = new Set([
  'schemaVersion',
  'packVersion',
  'packSeq',
  'gitTag',
  'issuedAt',
  'expiresAt',
  'minEngineVersion',
  'maxDslVersion',
  'requiredFormatters',
  'approvedHostMatchChanges',
  'payloadSha256',
  'payloadBytes',
  'signatures',
]);

const ALLOWED_SIGNATURE_KEYS = new Set(['kid', 'alg', 'sig']);
const ALLOWED_HOST_CHANGE_KEYS = new Set(['host', 'oldAdapterId', 'newAdapterId']);

let activeJsPack: ActiveJsPackRecord | null = null;
let highestSeenJsPackSeq = 0;
let packExpiredAlertHook: ((status: { packSeq: number; packVersion: string; expiresAt: string; alertEvent: string }) => void) | null =
  null;

function ensureWasmInitHookRegistered(): void {
  setWasmReactorInitHook(() => {
    if (!activeJsPack) {
      if (highestSeenJsPackSeq > 0) {
        callCoreWasm('reset_adapter_pack', {
          resetHighestSeq: false,
          setHighestSeq: highestSeenJsPackSeq,
        });
      }
      return;
    }
    // Re-hydrate the verified active pack onto a replacement reactor after an oversized-call eviction.
    // Pass `issuedAt` so an already-active pack that later crossed `expiresAt` continues serving without a cliff outage.
    callCoreWasmPackLoad<PackLoadResult>(
      {
        envelope: activeJsPack.envelope,
        nowRFC3339: activeJsPack.envelope.issuedAt,
        ...(activeJsPack.testNarrowingBaselineManifests
          ? { testNarrowingBaselineManifests: activeJsPack.testNarrowingBaselineManifests }
          : {}),
      },
      activeJsPack.verifiedJsonBytes,
    );
  });
}

export function setPackExpiredAlertHookForTests(
  fn: ((status: { packSeq: number; packVersion: string; expiresAt: string; alertEvent: string }) => void) | null,
): () => void {
  const prev = packExpiredAlertHook;
  packExpiredAlertHook = fn;
  return () => {
    packExpiredAlertHook = prev;
  };
}

export function isRemotePacksKillSwitchActive(env?: PackEnvFlags): boolean {
  const dis = String(env?.EDGEFETCH_DISABLE_REMOTE_PACKS ?? '')
    .trim()
    .toLowerCase();
  if (dis === '1' || dis === 'true' || dis === 'yes' || dis === 'on') {
    return true;
  }
  const en = String(env?.EDGEFETCH_ENABLE_REMOTE_PACKS ?? '')
    .trim()
    .toLowerCase();
  if (en === 'false' || en === '0' || en === 'no' || en === 'off') {
    return true;
  }
  return false;
}

/**
 * DARK DEFAULT (`PACKS-RFC` §1): remote adapter packs are disabled everywhere unless
 * `EDGEFETCH_ENABLE_REMOTE_PACKS === 'true'` AND kill-switch is not active.
 */
export function isRemoteAdapterPacksEnabled(env?: PackEnvFlags): boolean {
  if (isRemotePacksKillSwitchActive(env)) return false;
  return (
    String(env?.EDGEFETCH_ENABLE_REMOTE_PACKS ?? '')
      .trim()
      .toLowerCase() === 'true'
  );
}

function revertJsAndWasmPackToBaseline(): void {
  if (!activeJsPack) return;
  activeJsPack = null;
  resetRegisteredDeclarativeAdaptersToBaseline();
  callCoreWasm('reset_adapter_pack', { resetHighestSeq: false });
}

/**
 * Pure-JS zero-WASM-call read of the active adapter pack sequence (`0` when running embedded `compiled.json`).
 * Safe to invoke on cold/warm `GET /health` without starting the Go WASM runtime.
 */
export function getActiveAdapterPackSeq(env?: PackEnvFlags): number {
  if (isRemotePacksKillSwitchActive(env)) {
    if (activeJsPack) revertJsAndWasmPackToBaseline();
    return 0;
  }
  return activeJsPack ? activeJsPack.envelope.packSeq : 0;
}

/**
 * Appends an `{ step: "adapter_pack", hop: 0, packSeq }` provenance step to `rawTrace` when `packSeq > 0`
 * (deduplicating any existing `adapter_pack` step with the same `packSeq`), mirroring Go `crawl.AppendAdapterPackTraceStep`.
 */
export function appendAdapterPackTrace(
  rawTrace: unknown,
  packSeq: number,
): Array<Record<string, unknown>> {
  const out: Array<Record<string, unknown>> = [];
  const sawPackSeq = new Set<number>();
  if (Array.isArray(rawTrace)) {
    for (const item of rawTrace) {
      if (!item || typeof item !== 'object' || Array.isArray(item)) continue;
      const rec = item as Record<string, unknown>;
      if (rec.step === 'adapter_pack' && typeof rec.packSeq === 'number') {
        if (sawPackSeq.has(rec.packSeq)) continue;
        sawPackSeq.add(rec.packSeq);
      }
      out.push(rec);
    }
  }
  if (packSeq > 0 && !sawPackSeq.has(packSeq)) {
    out.push({ step: 'adapter_pack', hop: 0, packSeq });
  }
  return out;
}

/**
 * Pure-JS zero-WASM-call health snapshot enforcing the Two-State Expiry Rule (`PACKS-RFC` §5.1).
 */
export function getActiveAdapterPackHealthStatus(
  env?: PackEnvFlags,
  nowMs = Date.now(),
): { packSeq: number; packExpired: boolean; alertEvent?: string } {
  if (isRemotePacksKillSwitchActive(env)) {
    if (activeJsPack) revertJsAndWasmPackToBaseline();
    return { packSeq: 0, packExpired: false };
  }
  if (!activeJsPack) {
    return { packSeq: 0, packExpired: false };
  }
  const expired = nowMs >= activeJsPack.expiresAtMs;
  if (!expired) {
    return { packSeq: activeJsPack.envelope.packSeq, packExpired: false };
  }
  const alertPayload = {
    packSeq: activeJsPack.envelope.packSeq,
    packVersion: activeJsPack.envelope.packVersion,
    expiresAt: activeJsPack.envelope.expiresAt,
    alertEvent: ADAPTER_PACK_EXPIRED_ALERT_EVENT,
  };
  if (!activeJsPack.warnedExpired) {
    activeJsPack.warnedExpired = true;
    console.warn(
      JSON.stringify({
        event: ADAPTER_PACK_EXPIRED_ALERT_EVENT,
        packSeq: alertPayload.packSeq,
        packVersion: alertPayload.packVersion,
        expiresAt: alertPayload.expiresAt,
        action: 'continuing_to_serve_active_pack_until_refreshed',
      }),
    );
    if (packExpiredAlertHook) {
      packExpiredAlertHook(alertPayload);
    }
  }
  const tracer = getActiveRequestTracer();
  if (tracer) {
    tracer.setAttribute('edgefetch.pack_expired', true);
    tracer.setAttribute('edgefetch.alert', ADAPTER_PACK_EXPIRED_ALERT_EVENT);
  }
  return {
    packSeq: activeJsPack.envelope.packSeq,
    packExpired: true,
    alertEvent: ADAPTER_PACK_EXPIRED_ALERT_EVENT,
  };
}

/**
 * Queries full WASM `ActiveAdapterPackStatus` (including `highestSeenPackSeq` and `manifestCount`) and synchronizes
 * JS-side expiry alerting.
 */
export function queryWasmAdapterPackStatus(opts?: { now?: Date | string; env?: PackEnvFlags }): AdapterPackStatus {
  const nowDate =
    opts?.now instanceof Date ? opts.now : typeof opts?.now === 'string' && opts.now ? new Date(opts.now) : new Date();
  const nowRFC3339 = nowDate.toISOString().replace(/\.\d{3}Z$/, 'Z');
  const hasEnvOverrides = Boolean(
    opts?.env &&
      (opts.env.EDGEFETCH_DISABLE_REMOTE_PACKS !== undefined || opts.env.EDGEFETCH_ENABLE_REMOTE_PACKS !== undefined),
  );
  const st = callCoreWasm<AdapterPackStatus>('adapter_pack_status', {
    nowRFC3339,
    hasEnvOverrides,
    disableRemotePacks: opts?.env?.EDGEFETCH_DISABLE_REMOTE_PACKS ?? '',
    enableRemotePacks: opts?.env?.EDGEFETCH_ENABLE_REMOTE_PACKS ?? '',
  });
  getActiveAdapterPackHealthStatus(opts?.env, nowDate.getTime());
  return st;
}

/**
 * Resets both JS and WASM adapter pack state for deterministic unit tests.
 */
export function resetAdapterPackStateForTests(opts?: { resetHighestSeq?: boolean; setHighestSeq?: number }): void {
  activeJsPack = null;
  if (opts?.resetHighestSeq !== false) {
    highestSeenJsPackSeq = 0;
  }
  if (typeof opts?.setHighestSeq === 'number') {
    highestSeenJsPackSeq = opts.setHighestSeq;
  }
  resetRegisteredDeclarativeAdaptersToBaseline();
  callCoreWasm('reset_adapter_pack', {
    resetHighestSeq: opts?.resetHighestSeq !== false,
    ...(typeof opts?.setHighestSeq === 'number' ? { setHighestSeq: opts.setHighestSeq } : {}),
  });
}

function isSingleLinePrintableAscii(s: string, minLen: number, maxLen: number): boolean {
  if (typeof s !== 'string' || s.length < minLen || s.length > maxLen) return false;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x20 || c > 0x7e) return false;
  }
  return true;
}

function isStrictSemver3(raw: string): boolean {
  let s = String(raw ?? '').trim();
  if (s.startsWith('v')) s = s.slice(1);
  const plus = s.indexOf('+');
  if (plus >= 0) s = s.slice(0, plus);
  const dash = s.indexOf('-');
  if (dash >= 0) {
    const pre = s.slice(dash + 1);
    if (!pre || pre.length > 64 || !/^[0-9A-Za-z.-]+$/.test(pre)) return false;
    s = s.slice(0, dash);
  }
  const parts = s.split('.');
  if (parts.length !== 3) return false;
  return parts.every((p) => p.length >= 1 && p.length <= 6 && !(p.length > 1 && p.startsWith('0')) && /^\d+$/.test(p));
}

function isLowerHex64(s: string): boolean {
  return typeof s === 'string' && s.length === 64 && /^[0-9a-f]{64}$/.test(s);
}

function constantTimeEqualAscii(a: string, b: string): boolean {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) {
    diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  }
  return diff === 0;
}

export async function sha256HexBytes(bytes: Uint8Array): Promise<string> {
  const buf = await crypto.subtle.digest('SHA-256', bytes as unknown as BufferSource);
  const arr = new Uint8Array(buf);
  let hex = '';
  for (let i = 0; i < arr.byteLength; i++) {
    hex += arr[i]!.toString(16).padStart(2, '0');
  }
  return hex;
}

export async function hashRequiredFormatters(list: readonly string[]): Promise<string> {
  if (!list || list.length === 0) {
    return sha256HexBytes(new Uint8Array(0));
  }
  const cleaned: string[] = [];
  const seen = new Set<string>();
  for (const raw of list) {
    if (typeof raw !== 'string') throw new Error('requiredFormatters entry must be string');
    const s = raw.trim();
    if (!isSingleLinePrintableAscii(s, 1, 128) || /[\t\r\n]/.test(s)) {
      throw new Error(`Invalid requiredFormatter entry "${raw}"`);
    }
    if (seen.has(s)) {
      throw new Error(`Duplicate requiredFormatter entry "${s}"`);
    }
    seen.add(s);
    cleaned.push(s);
  }
  cleaned.sort();
  return sha256HexBytes(utf8Encoder.encode(cleaned.join('\n')));
}

export async function hashApprovedHostMatchChanges(list: readonly ApprovedHostMatchChange[]): Promise<string> {
  if (!list || list.length === 0) {
    return sha256HexBytes(new Uint8Array(0));
  }
  const cleaned: ApprovedHostMatchChange[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    const h = String(item.host ?? '')
      .trim()
      .toLowerCase()
      .replace(/\.$/, '');
    const oldId = String(item.oldAdapterId ?? '').trim();
    const newId = String(item.newAdapterId ?? '').trim();
    if (!isSingleLinePrintableAscii(h, 1, 253) || /[ \t\r\n]/.test(h)) {
      throw new Error(`Invalid approvedHostMatchChanges host "${item.host}"`);
    }
    if ((oldId !== '' && !isSingleLinePrintableAscii(oldId, 1, 64)) || /[ \t\r\n]/.test(oldId)) {
      throw new Error(`Invalid approvedHostMatchChanges oldAdapterId "${item.oldAdapterId}"`);
    }
    if ((newId !== '' && !isSingleLinePrintableAscii(newId, 1, 64)) || /[ \t\r\n]/.test(newId)) {
      throw new Error(`Invalid approvedHostMatchChanges newAdapterId "${item.newAdapterId}"`);
    }
    const key = `${h}\t${oldId}\t${newId}`;
    if (seen.has(key)) {
      throw new Error(`Duplicate approvedHostMatchChanges entry "${key}"`);
    }
    seen.add(key);
    cleaned.push({ host: h, oldAdapterId: oldId, newAdapterId: newId });
  }
  cleaned.sort((a, b) => {
    if (a.host !== b.host) return a.host < b.host ? -1 : 1;
    if (a.oldAdapterId !== b.oldAdapterId) return a.oldAdapterId < b.oldAdapterId ? -1 : 1;
    if (a.newAdapterId !== b.newAdapterId) return a.newAdapterId < b.newAdapterId ? -1 : 1;
    return 0;
  });
  const joined = cleaned.map((c) => `${c.host}\t${c.oldAdapterId}\t${c.newAdapterId}`).join('\n');
  return sha256HexBytes(utf8Encoder.encode(joined));
}

/**
 * Constructs the exact canonical ASCII preimage defined in `docs/adapters/PACKS-RFC.md` §3 (`BuildCanonicalSigningInput` in Go).
 */
export async function buildCanonicalSigningInput(env: PackEnvelope): Promise<Uint8Array> {
  if (env.schemaVersion !== 1) {
    throw new Error(`Unsupported schemaVersion ${String(env.schemaVersion)}`);
  }
  if (!Number.isSafeInteger(env.packSeq) || env.packSeq < 0) {
    throw new Error(`Invalid packSeq ${String(env.packSeq)}`);
  }
  if (!isSingleLinePrintableAscii(env.packVersion, 1, 64)) {
    throw new Error(`Invalid packVersion "${env.packVersion}"`);
  }
  if (!isSingleLinePrintableAscii(env.gitTag, 1, 128)) {
    throw new Error(`Invalid gitTag "${env.gitTag}"`);
  }
  if (!isSingleLinePrintableAscii(env.issuedAt, 10, 64) || !isSingleLinePrintableAscii(env.expiresAt, 10, 64)) {
    throw new Error('Invalid issuedAt/expiresAt');
  }
  if (!isStrictSemver3(env.minEngineVersion) || !isSingleLinePrintableAscii(env.minEngineVersion, 5, 32)) {
    throw new Error(`Invalid minEngineVersion "${env.minEngineVersion}"`);
  }
  if (!Number.isSafeInteger(env.maxDslVersion) || env.maxDslVersion < 0 || env.maxDslVersion > 0xffffffff) {
    throw new Error(`Invalid maxDslVersion ${String(env.maxDslVersion)}`);
  }
  if (!Number.isSafeInteger(env.payloadBytes) || env.payloadBytes < 0) {
    throw new Error(`Invalid payloadBytes ${String(env.payloadBytes)}`);
  }
  if (!isLowerHex64(env.payloadSha256)) {
    throw new Error('payloadSha256 must be 64 lowercase hex chars');
  }
  const reqFmtHash = await hashRequiredFormatters(env.requiredFormatters);
  const hostDiffHash = await hashApprovedHostMatchChanges(env.approvedHostMatchChanges);
  const preimage =
    `edgefetch-adapter-pack-v1\n` +
    `packSeq:${env.packSeq}\n` +
    `packVersion:${env.packVersion}\n` +
    `gitTag:${env.gitTag}\n` +
    `issuedAt:${env.issuedAt}\n` +
    `expiresAt:${env.expiresAt}\n` +
    `minEngineVersion:${env.minEngineVersion}\n` +
    `maxDslVersion:${env.maxDslVersion}\n` +
    `requiredFormattersSha256:${reqFmtHash}\n` +
    `approvedHostMatchChangesSha256:${hostDiffHash}\n` +
    `payloadBytes:${env.payloadBytes}\n` +
    `payloadSha256:${env.payloadSha256}\n`;
  return utf8Encoder.encode(preimage);
}

function hasOnlyAllowedKeys(obj: Record<string, unknown>, allowed: ReadonlySet<string>): boolean {
  for (const k of Object.keys(obj)) {
    if (!allowed.has(k)) return false;
  }
  return true;
}

function validateStrictJsonNumbersAndNoDuplicateKeys(text: string): boolean {
  // Walk JSON tokens outside strings to ensure:
  //  1. Every number token is a canonical base-10 non-negative integer (`0` or `[1-9][0-9]*`), rejecting `1042.0` / `1e3` / `-1`.
  //  2. No object contains duplicate keys.
  const stack: Array<{ isObj: boolean; expectKey: boolean; keys: Set<string> }> = [];
  let i = 0;
  const n = text.length;
  const skipWs = () => {
    while (i < n) {
      const c = text.charCodeAt(i);
      if (c === 0x20 || c === 0x09 || c === 0x0a || c === 0x0d) i++;
      else break;
    }
  };
  const readStr = (): string | null => {
    if (text.charCodeAt(i) !== 0x22) return null;
    const start = i;
    i++;
    while (i < n) {
      const c = text.charCodeAt(i);
      if (c === 0x5c) {
        i += 2;
        continue;
      }
      if (c === 0x22) {
        i++;
        try {
          return JSON.parse(text.slice(start, i)) as string;
        } catch {
          return null;
        }
      }
      i++;
    }
    return null;
  };
  while (i < n) {
    skipWs();
    if (i >= n) break;
    const c = text.charCodeAt(i);
    if (c === 0x7b) {
      stack.push({ isObj: true, expectKey: true, keys: new Set() });
      i++;
      continue;
    }
    if (c === 0x5b) {
      stack.push({ isObj: false, expectKey: false, keys: new Set() });
      i++;
      continue;
    }
    if (c === 0x7d || c === 0x5d) {
      if (stack.length === 0) return false;
      stack.pop();
      i++;
      continue;
    }
    if (c === 0x2c) {
      const top = stack[stack.length - 1];
      if (top?.isObj) top.expectKey = true;
      i++;
      continue;
    }
    if (c === 0x3a) {
      i++;
      continue;
    }
    if (c === 0x22) {
      const top = stack[stack.length - 1];
      const s = readStr();
      if (s === null) return false;
      if (top?.isObj && top.expectKey) {
        if (top.keys.has(s)) return false;
        top.keys.add(s);
        top.expectKey = false;
      }
      continue;
    }
    // Literals (`true`, `false`, `null`) or numbers
    const tokStart = i;
    while (i < n) {
      const ch = text.charCodeAt(i);
      if (ch === 0x20 || ch === 0x09 || ch === 0x0a || ch === 0x0d || ch === 0x2c || ch === 0x7d || ch === 0x5d || ch === 0x3a) {
        break;
      }
      i++;
    }
    const tok = text.slice(tokStart, i);
    if (tok === 'true' || tok === 'false' || tok === 'null') {
      continue;
    }
    if (!/^(0|[1-9][0-9]*)$/.test(tok)) {
      return false;
    }
  }
  return true;
}

export function decodePackEnvelope(rawSigJson: string | Uint8Array): {
  envelope?: PackEnvelope;
  status: string;
  ok: boolean;
  reason?: string;
} {
  const bytes = typeof rawSigJson === 'string' ? utf8Encoder.encode(rawSigJson) : rawSigJson;
  if (!bytes || bytes.byteLength === 0) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'Empty pack signature envelope' };
  }
  if (bytes.byteLength > MAX_ADAPTER_PACK_ENVELOPE_BYTES) {
    return {
      ok: false,
      status: 'rejected_invalid_envelope',
      reason: `Pack signature envelope (${bytes.byteLength} bytes) exceeds ${MAX_ADAPTER_PACK_ENVELOPE_BYTES} byte cap`,
    };
  }
  if (bytes.byteLength >= 3 && bytes[0] === 0xef && bytes[1] === 0xbb && bytes[2] === 0xbf) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'UTF-8 BOM is forbidden in pack signature envelope' };
  }
  let parsed: unknown;
  let trimmedText: string;
  try {
    const text = typeof rawSigJson === 'string' ? rawSigJson : utf8Decoder.decode(bytes);
    if (text.charCodeAt(0) === 0xfeff) {
      return { ok: false, status: 'rejected_invalid_envelope', reason: 'UTF-8 BOM is forbidden in pack signature envelope' };
    }
    trimmedText = text.trim();
    parsed = JSON.parse(trimmedText);
  } catch (err) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: `Invalid envelope JSON: ${String(err)}` };
  }
  if (!validateStrictJsonNumbersAndNoDuplicateKeys(trimmedText)) {
    return {
      ok: false,
      status: 'rejected_invalid_envelope',
      reason: 'Envelope JSON contains non-canonical integer tokens or duplicate keys',
    };
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'Envelope root must be an object' };
  }
  const obj = parsed as Record<string, unknown>;
  if (!hasOnlyAllowedKeys(obj, ALLOWED_ENVELOPE_KEYS)) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'Unknown field in pack signature envelope' };
  }
  if (obj.schemaVersion !== 1) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: `Unsupported schemaVersion ${String(obj.schemaVersion)}` };
  }
  if (
    typeof obj.packVersion !== 'string' ||
    typeof obj.gitTag !== 'string' ||
    typeof obj.issuedAt !== 'string' ||
    typeof obj.expiresAt !== 'string' ||
    typeof obj.minEngineVersion !== 'string' ||
    typeof obj.payloadSha256 !== 'string' ||
    typeof obj.packSeq !== 'number' ||
    !Number.isSafeInteger(obj.packSeq) ||
    obj.packSeq < 0 ||
    typeof obj.maxDslVersion !== 'number' ||
    !Number.isSafeInteger(obj.maxDslVersion) ||
    obj.maxDslVersion < 0 ||
    typeof obj.payloadBytes !== 'number' ||
    !Number.isSafeInteger(obj.payloadBytes) ||
    obj.payloadBytes < 0 ||
    !Array.isArray(obj.signatures) ||
    obj.signatures.length === 0 ||
    obj.signatures.length > 8
  ) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'Malformed pack envelope fields' };
  }
  const reqFmt = obj.requiredFormatters ?? [];
  const hostChanges = obj.approvedHostMatchChanges ?? [];
  if (
    !Array.isArray(reqFmt) ||
    !reqFmt.every((x) => typeof x === 'string' && x.trim() === x && isSingleLinePrintableAscii(x, 1, 128))
  ) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'Invalid requiredFormatters array' };
  }
  if (!Array.isArray(hostChanges)) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: 'Invalid approvedHostMatchChanges array' };
  }
  const cleanHostChanges: ApprovedHostMatchChange[] = [];
  for (const hc of hostChanges) {
    if (!hc || typeof hc !== 'object' || Array.isArray(hc)) {
      return { ok: false, status: 'rejected_invalid_envelope', reason: 'Invalid approvedHostMatchChanges item' };
    }
    const rec = hc as Record<string, unknown>;
    if (
      !hasOnlyAllowedKeys(rec, ALLOWED_HOST_CHANGE_KEYS) ||
      typeof rec.host !== 'string' ||
      typeof rec.oldAdapterId !== 'string' ||
      typeof rec.newAdapterId !== 'string'
    ) {
      return { ok: false, status: 'rejected_invalid_envelope', reason: 'Invalid approvedHostMatchChanges fields' };
    }
    cleanHostChanges.push({ host: rec.host, oldAdapterId: rec.oldAdapterId, newAdapterId: rec.newAdapterId });
  }
  const cleanSigs: PackSignature[] = [];
  for (const s of obj.signatures) {
    if (!s || typeof s !== 'object' || Array.isArray(s)) {
      return { ok: false, status: 'rejected_invalid_envelope', reason: 'Invalid signature entry' };
    }
    const rec = s as Record<string, unknown>;
    if (
      !hasOnlyAllowedKeys(rec, ALLOWED_SIGNATURE_KEYS) ||
      typeof rec.kid !== 'string' ||
      rec.kid.length === 0 ||
      typeof rec.alg !== 'string' ||
      rec.alg.length === 0 ||
      typeof rec.sig !== 'string' ||
      !/^[A-Za-z0-9_-]+$/.test(rec.sig)
    ) {
      return { ok: false, status: 'rejected_invalid_envelope', reason: 'Invalid signature fields' };
    }
    cleanSigs.push({ kid: rec.kid, alg: rec.alg, sig: rec.sig });
  }

  return {
    ok: true,
    status: '',
    envelope: {
      schemaVersion: 1,
      packVersion: obj.packVersion,
      packSeq: obj.packSeq,
      gitTag: obj.gitTag,
      issuedAt: obj.issuedAt,
      expiresAt: obj.expiresAt,
      minEngineVersion: obj.minEngineVersion,
      maxDslVersion: obj.maxDslVersion,
      requiredFormatters: reqFmt as string[],
      approvedHostMatchChanges: cleanHostChanges,
      payloadSha256: obj.payloadSha256,
      payloadBytes: obj.payloadBytes,
      signatures: cleanSigs,
    },
  };
}

/**
 * Verifies Ed25519 signatures over `buildCanonicalSigningInput(env)` using WebCrypto `crypto.subtle.verify('Ed25519', ...)`.
 */
export async function verifyPackEnvelopeSignatures(env: PackEnvelope): Promise<{
  matchedKid?: string;
  status: string;
  ok: boolean;
  reason?: string;
}> {
  let preimage: Uint8Array;
  try {
    preimage = await buildCanonicalSigningInput(env);
  } catch (err) {
    return { ok: false, status: 'rejected_invalid_envelope', reason: String(err) };
  }

  let sawKnownEligibleKey = false;
  for (const sigEntry of env.signatures) {
    if (sigEntry.alg !== 'Ed25519') continue;
    const resolved = resolvePackSigningKey(sigEntry.kid, env.packSeq);
    if (!resolved.ok || !resolved.key || !resolved.pubKeyBytes) continue;
    sawKnownEligibleKey = true;

    const sigBytes = decodeBase64UrlBytes(sigEntry.sig);
    if (!sigBytes || sigBytes.byteLength !== 64) continue;

    try {
      const cryptoKey = await crypto.subtle.importKey(
        'raw',
        resolved.pubKeyBytes as unknown as BufferSource,
        { name: 'Ed25519' },
        false,
        ['verify'],
      );
      const valid = await crypto.subtle.verify(
        'Ed25519',
        cryptoKey,
        sigBytes as unknown as BufferSource,
        preimage as unknown as BufferSource,
      );
      if (valid) {
        return { ok: true, status: '', matchedKid: resolved.key.kid };
      }
    } catch {
      // Fall through to remaining signatures or fail closed
    }
  }

  if (!sawKnownEligibleKey) {
    return {
      ok: false,
      status: 'rejected_unknown_kid',
      reason: 'No active unrevoked signing key in ring matched envelope signatures',
    };
  }
  return { ok: false, status: 'rejected_invalid_signature', reason: 'Ed25519 signature verification failed' };
}

/**
 * Streams gzip decompression via `DecompressionStream('gzip')` and aborts immediately when accumulated bytes
 * exceed `maxBytes` (`8 MiB`), preventing gzip-bomb OOMs inside a 128 MiB Worker isolate.
 */
export async function decompressPackGzipBounded(
  gzBytes: Uint8Array,
  maxBytes = MAX_ADAPTER_PACK_PAYLOAD_BYTES,
): Promise<{ raw?: Uint8Array; status: string; ok: boolean; reason?: string }> {
  if (!gzBytes || gzBytes.byteLength === 0) {
    return { ok: false, status: 'rejected_invalid_gzip', reason: 'Empty gzip payload' };
  }
  if (gzBytes.byteLength > maxBytes) {
    return {
      ok: false,
      status: 'rejected_oversized',
      reason: `Compressed pack (${gzBytes.byteLength} bytes) exceeds ${maxBytes} byte cap`,
    };
  }

  let reader: ReadableStreamDefaultReader<Uint8Array> | null = null;
  try {
    const stream = new Blob([gzBytes as unknown as BlobPart]).stream().pipeThrough(new DecompressionStream('gzip'));
    reader = stream.getReader();
    const chunks: Uint8Array[] = [];
    let total = 0;
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        total += value.byteLength;
        if (total > maxBytes) {
          await reader.cancel('exceeded_max_pack_bytes').catch(() => {});
          return {
            ok: false,
            status: 'rejected_oversized',
            reason: `Uncompressed pack stream exceeds ${maxBytes} byte cap`,
          };
        }
        chunks.push(value);
      }
    }
    const out = new Uint8Array(total);
    let offset = 0;
    for (const c of chunks) {
      out.set(c, offset);
      offset += c.byteLength;
    }
    return { ok: true, status: '', raw: out };
  } catch (err) {
    if (reader) {
      await reader.cancel().catch(() => {});
    }
    return { ok: false, status: 'rejected_invalid_gzip', reason: `Decompress gzip stream failed: ${String(err)}` };
  }
}

/**
 * Verifies Ed25519 signature, `<= 8 MiB` bounded gzip decompression, `payloadBytes`, and `payloadSha256`
 * BEFORE any JSON parsing of the decompressed payload (`PACKS-RFC` §3).
 */
export async function verifyPackGzipCryptographic(
  gzPayload: Uint8Array,
  rawSigJson: string | Uint8Array,
  envFlags?: PackEnvFlags,
): Promise<{ rawJson?: Uint8Array; envelope?: PackEnvelope; status: string; ok: boolean; reason?: string }> {
  if (isRemotePacksKillSwitchActive(envFlags)) {
    revertJsAndWasmPackToBaseline();
    return { ok: false, status: 'rejected_disabled', reason: 'Remote adapter packs are disabled by kill-switch' };
  }
  const dec = decodePackEnvelope(rawSigJson);
  if (!dec.ok || !dec.envelope) {
    return { ok: false, status: dec.status, reason: dec.reason };
  }
  const env = dec.envelope;

  const sigRes = await verifyPackEnvelopeSignatures(env);
  if (!sigRes.ok) {
    return { ok: false, envelope: env, status: sigRes.status, reason: sigRes.reason };
  }

  if (env.payloadBytes <= 0) {
    return {
      ok: false,
      envelope: env,
      status: 'rejected_invalid_envelope',
      reason: 'Envelope payloadBytes must be > 0',
    };
  }
  if (env.payloadBytes > MAX_ADAPTER_PACK_PAYLOAD_BYTES) {
    return {
      ok: false,
      envelope: env,
      status: 'rejected_oversized',
      reason: `Envelope payloadBytes (${env.payloadBytes}) exceeds ${MAX_ADAPTER_PACK_PAYLOAD_BYTES} byte cap`,
    };
  }

  const gzRes = await decompressPackGzipBounded(gzPayload, env.payloadBytes);
  if (!gzRes.ok || !gzRes.raw) {
    return { ok: false, envelope: env, status: gzRes.status, reason: gzRes.reason };
  }

  if (gzRes.raw.byteLength !== env.payloadBytes) {
    return {
      ok: false,
      envelope: env,
      status: 'rejected_tampered',
      reason: `Decompressed payload length ${gzRes.raw.byteLength} != signed payloadBytes ${env.payloadBytes}`,
    };
  }

  const actualHex = await sha256HexBytes(gzRes.raw);
  if (!constantTimeEqualAscii(actualHex, env.payloadSha256)) {
    return {
      ok: false,
      envelope: env,
      status: 'rejected_tampered',
      reason: `Payload SHA-256 mismatch (got ${actualHex}, signed ${env.payloadSha256})`,
    };
  }

  return { ok: true, status: '', rawJson: gzRes.raw, envelope: env };
}

function activateVerifiedPackInJsMirror(
  rawJsonBytes: Uint8Array,
  env: PackEnvelope,
  testNarrowingBaselineManifests?: CompiledManifestBundle['manifests'],
): void {
  const bundle = JSON.parse(utf8Decoder.decode(rawJsonBytes)) as CompiledManifestBundle;
  const manifests = Array.isArray(bundle.manifests) ? bundle.manifests : [];
  swapRegisteredDeclarativeAdaptersFromPack(manifests);
  if (env.packSeq > highestSeenJsPackSeq) {
    highestSeenJsPackSeq = env.packSeq;
  }
  activeJsPack = {
    envelope: env,
    verifiedJsonBytes: rawJsonBytes,
    expiresAtMs: Date.parse(env.expiresAt),
    manifestCount: manifests.length,
    warnedExpired: false,
    ...(testNarrowingBaselineManifests ? { testNarrowingBaselineManifests } : {}),
  };
  ensureWasmInitHookRegistered();
}

/**
 * Loads already-verified UTF-8 `compiled.json` bytes + `PackEnvelope` through Go's WASM `LoadVerifiedAdapterPackJSON`
 * (enforcing all 11 runtime gates) and synchronizes the JS adapter registry index on activation.
 */
export function loadVerifiedAdapterPackBytes(
  verifiedJsonBytes: Uint8Array,
  envelope: PackEnvelope,
  opts?: PackLoadOptions,
): PackLoadResult {
  if (isRemotePacksKillSwitchActive(opts?.env)) {
    revertJsAndWasmPackToBaseline();
    return {
      ok: false,
      status: 'rejected_disabled',
      packSeq: envelope.packSeq,
      activePackSeq: 0,
      packVersion: envelope.packVersion,
      reason: 'Remote adapter packs are disabled by kill-switch',
    };
  }
  const nowDate =
    opts?.now instanceof Date ? opts.now : typeof opts?.now === 'string' && opts.now ? new Date(opts.now) : new Date();
  const nowRFC3339 = nowDate.toISOString().replace(/\.\d{3}Z$/, 'Z');
  const hasEnvOverrides = Boolean(
    opts?.env &&
      (opts.env.EDGEFETCH_DISABLE_REMOTE_PACKS !== undefined || opts.env.EDGEFETCH_ENABLE_REMOTE_PACKS !== undefined),
  );
  const res = callCoreWasmPackLoad<PackLoadResult>(
    {
      envelope,
      nowRFC3339,
      ...(opts?.engineVersion ? { engineVersion: opts.engineVersion } : {}),
      hasEnvOverrides,
      disableRemotePacks: opts?.env?.EDGEFETCH_DISABLE_REMOTE_PACKS ?? '',
      enableRemotePacks: opts?.env?.EDGEFETCH_ENABLE_REMOTE_PACKS ?? '',
      ...(opts?.testNarrowingBaselineManifests
        ? { testNarrowingBaselineManifests: opts.testNarrowingBaselineManifests }
        : {}),
    },
    verifiedJsonBytes,
  );
  if (res.ok && res.status === 'activated') {
    activateVerifiedPackInJsMirror(verifiedJsonBytes, envelope, opts?.testNarrowingBaselineManifests);
  }
  return res;
}

/**
 * Full WebCrypto cryptographic verification (`verifyPackGzipCryptographic`) + Go WASM runtime validation & atomic swap.
 */
export async function verifyAndLoadAdapterPack(
  gzPayload: Uint8Array,
  rawSigJson: string | Uint8Array,
  opts?: PackLoadOptions,
): Promise<PackLoadResult> {
  const cryptoRes = await verifyPackGzipCryptographic(gzPayload, rawSigJson, opts?.env);
  if (!cryptoRes.ok || !cryptoRes.rawJson || !cryptoRes.envelope) {
    return {
      ok: false,
      status: cryptoRes.status,
      packSeq: cryptoRes.envelope?.packSeq ?? 0,
      activePackSeq: getActiveAdapterPackSeq(opts?.env),
      ...(cryptoRes.envelope?.packVersion ? { packVersion: cryptoRes.envelope.packVersion } : {}),
      ...(cryptoRes.reason ? { reason: cryptoRes.reason } : {}),
    };
  }
  return loadVerifiedAdapterPackBytes(cryptoRes.rawJson, cryptoRes.envelope, opts);
}

async function readResponseBoundedBytes(resp: Response, maxBytes: number): Promise<Uint8Array | null> {
  const cl = resp.headers.get('content-length');
  if (cl !== null && /^\d+$/.test(cl.trim())) {
    const declLen = Number(cl.trim());
    if (declLen > maxBytes) return null;
  }
  if (!resp.body) {
    const buf = new Uint8Array(await resp.arrayBuffer());
    return buf.byteLength <= maxBytes ? buf : null;
  }
  const reader = resp.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        total += value.byteLength;
        if (total > maxBytes) {
          await reader.cancel().catch(() => {});
          return null;
        }
        chunks.push(value);
      }
    }
  } finally {
    reader.releaseLock();
  }
  const out = new Uint8Array(total);
  let off = 0;
  for (const ch of chunks) {
    out.set(ch, off);
    off += ch.byteLength;
  }
  return out;
}

function parseValidatedRemotePointer(rawText: string): RemotePackPointer | null {
  const trimmed = rawText.trim();
  if (!trimmed || !validateStrictJsonNumbersAndNoDuplicateKeys(trimmed)) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
  const obj = parsed as Record<string, unknown>;
  const allowedPtr = new Set(['packSeq', 'payloadSha256', 'payloadUrl', 'signatureUrl']);
  if (!hasOnlyAllowedKeys(obj, allowedPtr)) return null;
  if (
    typeof obj.packSeq !== 'number' ||
    !Number.isSafeInteger(obj.packSeq) ||
    obj.packSeq < 0 ||
    typeof obj.payloadSha256 !== 'string' ||
    !isLowerHex64(obj.payloadSha256) ||
    typeof obj.payloadUrl !== 'string' ||
    !obj.payloadUrl ||
    typeof obj.signatureUrl !== 'string' ||
    !obj.signatureUrl
  ) {
    return null;
  }
  return {
    packSeq: obj.packSeq,
    payloadSha256: obj.payloadSha256,
    payloadUrl: obj.payloadUrl,
    signatureUrl: obj.signatureUrl,
  };
}

/**
 * DARK BY DEFAULT (`PACKS-RFC` §1):
 * Unless `EDGEFETCH_ENABLE_REMOTE_PACKS === 'true'` (and kill-switch is not active), performs ZERO R2 or HTTP reads
 * and returns `status: 'skipped_dark_default'`.
 */
export async function maybeSyncRemoteAdapterPack(
  env?: PackEnvFlags & {
    PACKS_BUCKET?: TrackerBucketLike;
    EDGEFETCH_REMOTE_PACK_POINTER_URL?: string;
    SAFE_PUBLIC_FETCH?: typeof fetch;
  },
  now?: Date,
): Promise<PackLoadResult> {
  if (isRemotePacksKillSwitchActive(env)) {
    revertJsAndWasmPackToBaseline();
    return {
      ok: false,
      status: 'rejected_disabled',
      packSeq: 0,
      activePackSeq: 0,
      reason: 'Remote adapter packs disabled by kill-switch',
    };
  }
  if (!isRemoteAdapterPacksEnabled(env)) {
    return {
      ok: false,
      status: 'skipped_dark_default',
      packSeq: 0,
      activePackSeq: getActiveAdapterPackSeq(env),
      reason: 'Remote adapter packs are disabled by default (EDGEFETCH_ENABLE_REMOTE_PACKS != true)',
    };
  }

  const activeSeq = getActiveAdapterPackSeq(env);

  if (env?.PACKS_BUCKET) {
    const ptrObj = await env.PACKS_BUCKET.get('packs/v1/latest.json');
    if (!ptrObj) {
      return { ok: false, status: 'fetch_failed', packSeq: 0, activePackSeq: activeSeq, reason: 'Missing packs/v1/latest.json' };
    }
    const ptrRaw = await ptrObj.text();
    if (utf8Encoder.encode(ptrRaw).byteLength > MAX_ADAPTER_PACK_ENVELOPE_BYTES) {
      return { ok: false, status: 'rejected_invalid_envelope', packSeq: 0, activePackSeq: activeSeq, reason: 'Pointer exceeds cap' };
    }
    const ptr = parseValidatedRemotePointer(ptrRaw);
    if (!ptr) {
      return { ok: false, status: 'rejected_invalid_envelope', packSeq: 0, activePackSeq: activeSeq, reason: 'Invalid pointer JSON' };
    }
    if (ptr.packSeq <= activeSeq) {
      return { ok: true, status: 'noop_up_to_date', packSeq: ptr.packSeq, activePackSeq: activeSeq };
    }
    const sigObj = await env.PACKS_BUCKET.get(ptr.signatureUrl);
    const gzObj = await env.PACKS_BUCKET.get(ptr.payloadUrl);
    if (!sigObj || !gzObj) {
      return { ok: false, status: 'fetch_failed', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Missing pack object in R2' };
    }
    const sigText = await sigObj.text();
    const decCheck = decodePackEnvelope(sigText);
    if (!decCheck.ok || !decCheck.envelope) {
      return { ok: false, status: decCheck.status, packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: decCheck.reason };
    }
    if (!constantTimeEqualAscii(ptr.payloadSha256, decCheck.envelope.payloadSha256) || decCheck.envelope.packSeq !== ptr.packSeq) {
      return { ok: false, status: 'rejected_tampered', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Pointer payloadSha256 mismatch' };
    }
    const gzBytes = new Uint8Array(await gzObj.arrayBuffer());
    if (gzBytes.byteLength > MAX_ADAPTER_PACK_PAYLOAD_BYTES) {
      return { ok: false, status: 'rejected_oversized', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'R2 pack exceeds cap' };
    }
    return verifyAndLoadAdapterPack(gzBytes, sigText, { now, env });
  }

  const ptrUrl = String(env?.EDGEFETCH_REMOTE_PACK_POINTER_URL ?? '').trim();
  if (!ptrUrl) {
    return { ok: false, status: 'fetch_failed', packSeq: 0, activePackSeq: activeSeq, reason: 'No remote pack source configured' };
  }
  let parsedPtrUrl: URL;
  try {
    parsedPtrUrl = new URL(ptrUrl);
  } catch {
    return { ok: false, status: 'fetch_failed', packSeq: 0, activePackSeq: activeSeq, reason: 'Invalid pointer URL' };
  }
  if (parsedPtrUrl.protocol !== 'https:' || parsedPtrUrl.username || parsedPtrUrl.password) {
    return { ok: false, status: 'fetch_failed', packSeq: 0, activePackSeq: activeSeq, reason: 'Pointer URL must be credential-free https://' };
  }
  const fetchFn = env?.SAFE_PUBLIC_FETCH ?? fetch;
  let ptrResp: Response;
  try {
    ptrResp = await fetchFn(parsedPtrUrl.toString(), { headers: { 'accept-encoding': 'identity' } });
  } catch (err) {
    return { ok: false, status: 'fetch_failed', packSeq: 0, activePackSeq: activeSeq, reason: String(err) };
  }
  if (!ptrResp.ok) {
    return { ok: false, status: 'fetch_failed', packSeq: 0, activePackSeq: activeSeq, reason: `Pointer HTTP ${ptrResp.status}` };
  }
  const ptrBytes = await readResponseBoundedBytes(ptrResp, MAX_ADAPTER_PACK_ENVELOPE_BYTES);
  if (!ptrBytes) {
    return { ok: false, status: 'rejected_invalid_envelope', packSeq: 0, activePackSeq: activeSeq, reason: 'Pointer response exceeded cap' };
  }
  const ptr = parseValidatedRemotePointer(utf8Decoder.decode(ptrBytes));
  if (!ptr) {
    return { ok: false, status: 'rejected_invalid_envelope', packSeq: 0, activePackSeq: activeSeq, reason: 'Invalid pointer JSON' };
  }
  if (ptr.packSeq <= activeSeq) {
    return { ok: true, status: 'noop_up_to_date', packSeq: ptr.packSeq, activePackSeq: activeSeq };
  }
  let sigUrl: URL;
  let gzUrl: URL;
  try {
    sigUrl = new URL(ptr.signatureUrl);
    gzUrl = new URL(ptr.payloadUrl);
  } catch {
    return { ok: false, status: 'fetch_failed', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Invalid artifact URL in pointer' };
  }
  if (
    sigUrl.protocol !== 'https:' ||
    gzUrl.protocol !== 'https:' ||
    sigUrl.username ||
    sigUrl.password ||
    gzUrl.username ||
    gzUrl.password
  ) {
    return { ok: false, status: 'fetch_failed', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Artifact URLs must be credential-free https://' };
  }
  let sigResp: Response;
  let gzResp: Response;
  try {
    [sigResp, gzResp] = await Promise.all([
      fetchFn(sigUrl.toString(), { headers: { 'accept-encoding': 'identity' } }),
      fetchFn(gzUrl.toString(), { headers: { 'accept-encoding': 'identity' } }),
    ]);
  } catch (err) {
    return { ok: false, status: 'fetch_failed', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: String(err) };
  }
  if (!sigResp.ok || !gzResp.ok) {
    return { ok: false, status: 'fetch_failed', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Artifact fetch failed' };
  }
  const sigBytes = await readResponseBoundedBytes(sigResp, MAX_ADAPTER_PACK_ENVELOPE_BYTES);
  if (!sigBytes) {
    return { ok: false, status: 'rejected_invalid_envelope', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Signature response exceeded cap' };
  }
  const decCheck = decodePackEnvelope(sigBytes);
  if (!decCheck.ok || !decCheck.envelope) {
    return { ok: false, status: decCheck.status, packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: decCheck.reason };
  }
  if (!constantTimeEqualAscii(ptr.payloadSha256, decCheck.envelope.payloadSha256) || decCheck.envelope.packSeq !== ptr.packSeq) {
    return { ok: false, status: 'rejected_tampered', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Pointer payloadSha256 mismatch' };
  }
  const gzBytes = await readResponseBoundedBytes(gzResp, MAX_ADAPTER_PACK_PAYLOAD_BYTES);
  if (!gzBytes) {
    return { ok: false, status: 'rejected_oversized', packSeq: ptr.packSeq, activePackSeq: activeSeq, reason: 'Pack payload exceeded cap' };
  }
  return verifyAndLoadAdapterPack(gzBytes, sigBytes, { now, env });
}
