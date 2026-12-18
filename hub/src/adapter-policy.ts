/** How politely to treat a host, from its adapter: who to say we are, how often to ask, how long to keep an answer. Decided in Go. */
import { callCoreWasm } from './wasm-bridge';

export const DEFAULT_EDGEFETCH_UA = 'EdgeFetch/2.7 (bot@edgefetch.dev)';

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

export function resolveAdapterPolicyForUrl(url: string): AdapterPolicy {
  return callCoreWasm<AdapterPolicy>('resolve_adapter_policy', { url: String(url ?? '').trim() });
}
