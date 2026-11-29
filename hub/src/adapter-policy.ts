/**
 * Per-Adapter Politeness, User-Agent Profile, Host Pacing, and Cache TTL Policy (`hub/src/adapter-policy.ts`).
 *
 * Thin WASM bridge delegating policy resolution to Go (`internal/extract/policy.go`) while merging
 * test-only temporary runtime overrides from `hub/src/extractors/registry.ts`.
 */

import { findRegisteredAdapterById, findRegisteredAdapterPoliciesForHost } from './extractors/registry';
import { callCoreWasm } from './wasm-bridge';

export const DEFAULT_EDGEFETCH_UA = 'EdgeFetch/2.7 (bot@edgefetch.dev)';

export const USER_AGENT_PROFILES: Readonly<Record<string, string>> = {
  default: DEFAULT_EDGEFETCH_UA,
  'weather-gov': 'EdgeFetch/2.7 (bot@edgefetch.dev; weather-gov-client)',
  openstreetmap: 'EdgeFetch/2.7 (bot@edgefetch.dev; osm-polite-client)',
  'sec-edgar': 'EdgeFetch/2.7 (bot@edgefetch.dev; sec-edgar-client)',
  usajobs: 'EdgeFetch/2.7 (bot@edgefetch.dev; usajobs-client)',
  musicbrainz: 'EdgeFetch/2.7 (bot@edgefetch.dev; musicbrainz-client)',
};

export interface AdapterPolicy {
  adapterId?: string;
  userAgentProfile?: string;
  minIntervalMs?: number;
  maxCacheTtlMs?: number;
  maxConcurrent?: number;
  strictRobots?: boolean;
  maxFetchBytes?: number;
  allowTruncatedStream?: boolean;
}

export function isValidUserAgentHeaderValue(ua: string): boolean {
  if (!ua || ua.length > 256) return false;
  for (let i = 0; i < ua.length; i++) {
    const c = ua.charCodeAt(i);
    if (c < 0x20 || c > 0x7e) return false;
  }
  return true;
}

export function resolveUserAgentProfile(profile?: string, fallbackUa = DEFAULT_EDGEFETCH_UA): string {
  const res = callCoreWasm<{ userAgent?: string }>('resolve_user_agent_profile', {
    profile: typeof profile === 'string' ? profile : '',
    fallback: typeof fallbackUa === 'string' ? fallbackUa : DEFAULT_EDGEFETCH_UA,
  });
  return res.userAgent || DEFAULT_EDGEFETCH_UA;
}

export function resolveAdapterPolicyById(adapterId: string): AdapterPolicy {
  const id = typeof adapterId === 'string' ? adapterId.trim().toLowerCase() : '';
  if (!id) return {};
  const goPol = callCoreWasm<AdapterPolicy>('resolve_adapter_policy', { adapterId: id });
  const tempManifest = findRegisteredAdapterById(id);
  if (!tempManifest) return goPol;
  const merged: AdapterPolicy = {
    adapterId: goPol.adapterId || id,
    ...(goPol.userAgentProfile || tempManifest.userAgentProfile
      ? { userAgentProfile: goPol.userAgentProfile || tempManifest.userAgentProfile }
      : {}),
  };
  const minMs = Math.max(goPol.minIntervalMs ?? 0, tempManifest.minIntervalMs ?? 0);
  if (minMs > 0) merged.minIntervalMs = minMs;
  const ttlCaps = [goPol.maxCacheTtlMs, tempManifest.maxCacheTtlMs].filter(
    (v): v is number => typeof v === 'number' && v > 0,
  );
  if (ttlCaps.length > 0) merged.maxCacheTtlMs = Math.min(...ttlCaps);
  const concCaps = [goPol.maxConcurrent, tempManifest.maxConcurrent].filter(
    (v): v is number => typeof v === 'number' && v > 0,
  );
  if (concCaps.length > 0) merged.maxConcurrent = Math.min(...concCaps);
  if (goPol.strictRobots || tempManifest.strictRobots) merged.strictRobots = true;
  return merged;
}

export function resolveAdapterPolicyForUrl(urlStr: string): AdapterPolicy {
  const raw = typeof urlStr === 'string' ? urlStr.trim() : '';
  if (!raw) return {};
  let host = '';
  try {
    host = new URL(raw).hostname.toLowerCase().replace(/\.+$/, '');
  } catch {
    return {};
  }
  if (!host) return {};

  const merged: AdapterPolicy = callCoreWasm<AdapterPolicy>('resolve_adapter_policy', { url: raw });
  for (const cand of findRegisteredAdapterPoliciesForHost(host)) {
    if (!merged.adapterId) merged.adapterId = cand.adapterId;
    if (!merged.userAgentProfile && cand.userAgentProfile) merged.userAgentProfile = cand.userAgentProfile;
    if (typeof cand.minIntervalMs === 'number' && cand.minIntervalMs > 0) {
      merged.minIntervalMs = Math.max(merged.minIntervalMs ?? 0, cand.minIntervalMs);
    }
    if (typeof cand.maxCacheTtlMs === 'number' && cand.maxCacheTtlMs > 0) {
      merged.maxCacheTtlMs =
        merged.maxCacheTtlMs !== undefined ? Math.min(merged.maxCacheTtlMs, cand.maxCacheTtlMs) : cand.maxCacheTtlMs;
    }
    if (typeof cand.maxConcurrent === 'number' && cand.maxConcurrent > 0) {
      merged.maxConcurrent =
        merged.maxConcurrent !== undefined ? Math.min(merged.maxConcurrent, cand.maxConcurrent) : cand.maxConcurrent;
    }
    if (cand.strictRobots) {
      merged.strictRobots = true;
    }
  }
  return merged;
}

export function clampMaxAgeMsByPolicy(maxAgeMs: number, urlStr: string, adapterId?: string): number {
  const base = Number.isFinite(maxAgeMs) ? Math.max(0, Math.floor(maxAgeMs)) : 0;
  if (base === 0) return 0;
  const goRes = callCoreWasm<{ clampedMaxAgeMs?: number }>('resolve_adapter_policy', {
    url: urlStr,
    ...(adapterId ? { adapterId } : {}),
    maxAgeMs: base,
  });
  let out = typeof goRes.clampedMaxAgeMs === 'number' ? goRes.clampedMaxAgeMs : base;
  const urlPolicy = resolveAdapterPolicyForUrl(urlStr);
  const idPolicy = adapterId ? resolveAdapterPolicyById(adapterId) : {};
  const caps = [urlPolicy.maxCacheTtlMs, idPolicy.maxCacheTtlMs].filter(
    (v): v is number => typeof v === 'number' && v >= 0,
  );
  if (caps.length > 0) {
    out = Math.min(out, ...caps);
  }
  return out;
}
