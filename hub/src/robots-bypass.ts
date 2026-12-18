/**
 * Owner-managed `robots_bypass_hosts` setting (`hub_settings` in `AgentHubDO` SQLite and/or `META` D1) — thin storage
 * and per-isolate cache glue.
 *
 * All validation, IDNA/punycode canonicalization, PSL / shared-hosting suffix rejection, startup+admin merging, and
 * host/call policy matching live in Go (`internal/mcpfed/robots_bypass.go`) behind the `robots_bypass_*` WASM ops.
 */
import type { EventDetailMap, HubEventInput } from './activity-log';
import { sanitizeDetails } from './activity-log';
import { callCoreWasm } from './wasm-bridge';

export const ROBOTS_BYPASS_SETTING_KEY = 'robots_bypass_hosts';
export const ROBOTS_BYPASS_CACHE_TTL_MS = 10_000;

export interface RobotsBypassView {
  hosts: string[];
  envHosts: string[];
  adminHosts: string[];
  effectiveHosts: string[];
  maxHosts: number;
  updatedAt?: number;
  updatedBy?: string;
}

/** Extracts unique canonical hostnames recorded in `trace` entries with `step === 'robots_bypass'`. */
export function extractRobotsBypassHostsFromTrace(trace: unknown): string[] {
  if (!Array.isArray(trace)) return [];
  const hosts: string[] = [];
  const seen = new Set<string>();
  for (const entry of trace) {
    if (!entry || typeof entry !== 'object') continue;
    const rec = entry as { step?: unknown; host?: unknown };
    if (rec.step === 'robots_bypass' && typeof rec.host === 'string' && rec.host.trim()) {
      const h = rec.host.trim().toLowerCase();
      if (!seen.has(h)) {
        seen.add(h);
        hosts.push(h);
      }
    }
  }
  return hosts;
}

export type RobotsBypassFailure = {
  ok: false;
  status: number;
  error: string;
  message: string;
};

export interface RobotsBypassStorageDeps {
  getHubSetting?: (key: string) => Promise<string | null>;
  setHubSetting?: (key: string, value: string) => Promise<void>;
  metaDb?: D1Database;
  envRaw?: string;
  cacheScope?: object | string;
}

const d1SettingsVerified = new WeakSet<object>();

async function ensureMetaSettingsTable(db: D1Database): Promise<void> {
  const key = db as unknown as object;
  if (d1SettingsVerified.has(key)) return;
  try {
    const stmt = db.prepare(
      'CREATE TABLE IF NOT EXISTS hub_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)',
    );
    if (typeof stmt.run === 'function') {
      await stmt.run();
    } else if (typeof stmt.bind === 'function') {
      await stmt.bind().run();
    }
    d1SettingsVerified.add(key);
  } catch {
    // Ignore if binding is read-only or mock without DDL support.
  }
}

async function readStoredSettingJson(deps: RobotsBypassStorageDeps): Promise<string | null> {
  if (typeof deps.getHubSetting === 'function') {
    try {
      const val = await deps.getHubSetting(ROBOTS_BYPASS_SETTING_KEY);
      if (typeof val === 'string' && val.trim() !== '') return val;
    } catch {
      // Fall through to metaDb if available.
    }
  }
  if (deps.metaDb) {
    try {
      await ensureMetaSettingsTable(deps.metaDb);
      const row = await deps.metaDb
        .prepare('SELECT value FROM hub_settings WHERE key = ?')
        .bind(ROBOTS_BYPASS_SETTING_KEY)
        .first<{ value?: string }>();
      if (typeof row?.value === 'string') return row.value;
    } catch {
      return null;
    }
  }
  return null;
}

async function writeStoredSettingJson(deps: RobotsBypassStorageDeps, jsonVal: string, now: number): Promise<boolean> {
  let wrote = false;
  if (typeof deps.setHubSetting === 'function') {
    await deps.setHubSetting(ROBOTS_BYPASS_SETTING_KEY, jsonVal);
    wrote = true;
  }
  if (deps.metaDb) {
    try {
      await ensureMetaSettingsTable(deps.metaDb);
      await deps.metaDb
        .prepare('INSERT OR REPLACE INTO hub_settings (key, value, updated_at) VALUES (?, ?, ?)')
        .bind(ROBOTS_BYPASS_SETTING_KEY, jsonVal, now)
        .run();
      wrote = true;
    } catch {
      if (!wrote) throw new Error('settings_save_failed');
    }
  }
  return wrote;
}

interface CacheEntry {
  expiresAt: number;
  envRaw: string;
  effectiveHosts: string[];
}

const effectiveCache = new Map<object | string, CacheEntry>();

export function invalidateRobotsBypassCache(): void {
  effectiveCache.clear();
}

export function hasRobotsBypassBackingStore(deps: RobotsBypassStorageDeps): boolean {
  return typeof deps.setHubSetting === 'function' || Boolean(deps.metaDb);
}

/**
 * Resolves the effective `robots_bypass_hosts` list (union of startup `ROBOTS_BYPASS_HOSTS` + dynamic Admin Console
 * hosts). Avoids starting the Go WASM engine when both startup env and stored settings are empty.
 */
export async function getEffectiveRobotsBypassHosts(
  deps: RobotsBypassStorageDeps,
  now = Date.now(),
): Promise<string[]> {
  const envRaw = (deps.envRaw ?? '').trim();
  const key = deps.cacheScope ?? (deps.metaDb as unknown as object | undefined) ?? 'default';
  const hit = effectiveCache.get(key);
  if (hit && hit.expiresAt > now && hit.envRaw === envRaw) {
    return hit.effectiveHosts;
  }
  const storedJson = (await readStoredSettingJson(deps)) ?? '';
  if (!envRaw && !storedJson.trim()) {
    effectiveCache.set(key, { expiresAt: now + ROBOTS_BYPASS_CACHE_TTL_MS, envRaw, effectiveHosts: [] });
    return [];
  }
  const merged = callCoreWasm<RobotsBypassView>('robots_bypass_merge', {
    envRaw,
    storedJson,
    allowPrivate: false,
  });
  const effectiveHosts = Array.isArray(merged.effectiveHosts) ? merged.effectiveHosts : [];
  effectiveCache.set(key, { expiresAt: now + ROBOTS_BYPASS_CACHE_TTL_MS, envRaw, effectiveHosts });
  return effectiveHosts;
}

/** Reads the full `RobotsBypassView` for `GET /admin/settings/robots-bypass`. */
export async function getRobotsBypassSettings(deps: RobotsBypassStorageDeps): Promise<RobotsBypassView> {
  const envRaw = (deps.envRaw ?? '').trim();
  const storedJson = (await readStoredSettingJson(deps)) ?? '';
  return callCoreWasm<RobotsBypassView>('robots_bypass_merge', {
    envRaw,
    storedJson,
    allowPrivate: false,
  });
}

/** Validates via Go WASM and persists dynamic `robots_bypass_hosts` for `PUT /admin/settings/robots-bypass`. */
export async function setRobotsBypassSettings(params: {
  deps: RobotsBypassStorageDeps;
  hosts: string[];
  actorUserId: string;
  now?: number;
}): Promise<{ ok: true; view: RobotsBypassView } | RobotsBypassFailure> {
  if (!hasRobotsBypassBackingStore(params.deps)) {
    return {
      ok: false,
      status: 501,
      error: 'settings_unavailable',
      message: 'Persistent hub settings storage is not configured on this worker.',
    };
  }
  const validated = callCoreWasm<{
    ok: boolean;
    hosts?: string[];
    status?: number;
    error?: string;
    message?: string;
  }>('robots_bypass_validate', {
    hosts: params.hosts,
    allowPrivate: false,
  });
  if (!validated.ok || !Array.isArray(validated.hosts)) {
    return {
      ok: false,
      status: validated.status ?? 400,
      error: validated.error ?? 'invalid_robots_bypass_host',
      message: validated.message ?? 'Invalid robots_bypass_hosts entry.',
    };
  }
  const now = params.now ?? Date.now();
  const actor = params.actorUserId.trim() || 'owner';
  const storedJson = JSON.stringify({
    hosts: validated.hosts,
    updatedAt: now,
    updatedBy: actor,
  });
  await writeStoredSettingJson(params.deps, storedJson, now);
  invalidateRobotsBypassCache();
  const view = callCoreWasm<RobotsBypassView>('robots_bypass_merge', {
    envRaw: (params.deps.envRaw ?? '').trim(),
    storedJson,
    allowPrivate: false,
  });
  const key = params.deps.cacheScope ?? (params.deps.metaDb as unknown as object | undefined) ?? 'default';
  effectiveCache.set(key, {
    expiresAt: now + ROBOTS_BYPASS_CACHE_TTL_MS,
    envRaw: (params.deps.envRaw ?? '').trim(),
    effectiveHosts: view.effectiveHosts,
  });
  return { ok: true, view };
}

export function buildRobotsBypassAuditEvent(
  params:
    | { action: 'updated'; actorUserId: string; adminHosts: string[]; effectiveCount: number }
    | { action: 'rejected'; actorUserId: string; error: string },
): HubEventInput {
  if (params.action === 'rejected') {
    const details: EventDetailMap = sanitizeDetails({ actor: params.actorUserId, error: params.error });
    return {
      level: 'warn',
      category: 'admin',
      event: 'robots_bypass_rejected',
      summary: `Rejected invalid robots_bypass_hosts update (${params.error})`,
      details,
    };
  }
  const details: EventDetailMap = sanitizeDetails({
    actor: params.actorUserId,
    adminCount: params.adminHosts.length,
    effectiveCount: params.effectiveCount,
    hosts: params.adminHosts.join(','),
  });
  return {
    level: 'warn',
    category: 'admin',
    event: 'robots_bypass_updated',
    summary: `Updated dynamic robots_bypass_hosts (${params.adminHosts.length} admin hosts, ${params.effectiveCount} effective)`,
    details,
  };
}

export function parseHostAllowlist(raw?: string): string[] {
  if (!raw?.trim()) return [];
  const merged = callCoreWasm<{ envHosts?: string[] }>('robots_bypass_merge', {
    envRaw: raw,
    storedJson: '',
    allowPrivate: false,
  });
  return Array.isArray(merged.envHosts) ? merged.envHosts : [];
}

export function isHostInAllowlist(host: string, allowlist: string[]): boolean {
  const h = host.trim();
  if (!h || allowlist.length === 0) return false;
  return callCoreWasm<{ allowed: boolean }>('robots_bypass_match', { host: h, allowlist }).allowed === true;
}

/** Validates a raw JSON call body against the owner's `ROBOTS_BYPASS_HOSTS` policy. */
export function validateCallRobotsPolicy(
  rawBody: string,
  bypassAllowlist: string[],
): { ok: true; bypassedHosts: string[] } | { ok: false; error: string; message: string } {
  if (!rawBody.includes('false')) {
    return { ok: true, bypassedHosts: [] };
  }
  const decision = callCoreWasm<{
    ok: boolean;
    error?: string;
    message?: string;
    bypassedHosts?: string[];
  }>('robots_bypass_check_call', {
    rawBody,
    allowlist: bypassAllowlist,
  });
  if (!decision.ok) {
    return {
      ok: false,
      error: decision.error ?? 'robots_required',
      message: decision.message ?? 'disabling robots.txt is not permitted',
    };
  }
  return {
    ok: true,
    bypassedHosts: Array.isArray(decision.bypassedHosts) ? decision.bypassedHosts : [],
  };
}
