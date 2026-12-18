// Test support: not part of the Worker.
import { type PackEnvFlags, getActiveAdapterPackHealthStatus } from '../../src/pack-verify.ts';
import { callCoreWasm } from '../../src/wasm-bridge';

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
