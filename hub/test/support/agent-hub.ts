// Test support: not part of the Worker.
import {
  type CooldownStore,
  type AffinityPin,
  parseExactRetryAfterMs,
  MAX_COOLDOWN_MS,
  DEFAULT_429_COOLDOWN_MS,
} from '../../src/agent-hub.ts';

 // 30m sliding host -> site affinity (prevents single-store IP rotation)
export const MIN_COOLDOWN_MS = 10_000;

export function createMemoryCooldownStore(): CooldownStore {
  const map = new Map<string, { host: string; siteId: string; expiresAt: number }>();
  const keyOf = (host: string, siteId: string) => `${host.toLowerCase()}|${siteId.toLowerCase()}`;
  return {
    isCooledDown(host, siteId, now) {
      const k = keyOf(host, siteId);
      const row = map.get(k);
      if (!row) return false;
      if (row.expiresAt <= now) {
        map.delete(k);
        return false;
      }
      return true;
    },
    setCooldown(host, siteId, expiresAt) {
      const h = host.toLowerCase();
      const s = siteId.toLowerCase();
      map.set(keyOf(h, s), { host: h, siteId: s, expiresAt });
    },
    clearSite(siteId) {
      const want = siteId.toLowerCase();
      for (const [k, v] of map.entries()) {
        if (v.siteId === want) map.delete(k);
      }
    },
    listPins(now) {
      const out: AffinityPin[] = [];
      for (const [k, row] of map.entries()) {
        if (row.expiresAt <= now) {
          map.delete(k);
        } else {
          out.push({ host: row.host, siteId: row.siteId, expiresAt: row.expiresAt });
        }
      }
      return out.sort((a, b) => a.host.localeCompare(b.host) || a.siteId.localeCompare(b.siteId));
    },
    clearAll() {
      map.clear();
    },
  };
}

export function parseRetryAfterCooldownMs(rawRetryAfter: unknown, now: number): number {
  const exact = parseExactRetryAfterMs(rawRetryAfter, now);
  if (exact !== null) {
    return Math.min(MAX_COOLDOWN_MS, Math.max(MIN_COOLDOWN_MS, exact));
  }
  return DEFAULT_429_COOLDOWN_MS;
}
