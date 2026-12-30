/**
 * Owner-managed `robots_bypass_hosts` setting (`hub_settings` in `AgentHubDO` SQLite and/or `META` D1) — thin storage
 * and per-isolate cache glue.
 *
 * All validation, IDNA/punycode canonicalization, PSL / shared-hosting suffix rejection, startup+admin merging, and
 * host/call policy matching live in Go (`internal/mcpfed/robots_bypass.go`) behind the `robots_bypass_*` WASM ops.
 */
import type { HubEventInput } from './activity-log';
import { ensureTable } from './d1-schema';
import { callCoreWasm } from './wasm-bridge';

const ROBOTS_BYPASS_SETTING_KEY = 'robots_bypass_hosts';
const ROBOTS_BYPASS_CACHE_TTL_MS = 10_000;

export interface RobotsBypassView {
  hosts: string[];
  envHosts: string[];
  adminHosts: string[];
  effectiveHosts: string[];
  maxHosts: number;
  updatedAt?: number;
  updatedBy?: string;
}

/** The sites whose robots.txt was ignored with the owner's permission, as a trace tells. */
export function bypassedHosts(trace: unknown): string[] {
  if (!Array.isArray(trace) || trace.length === 0) return [];
  const projected: Array<{ step: string; host: string }> = [];
  for (const item of trace) {
    if (!item || typeof item !== 'object') continue;
    const { step, host } = item as { step?: unknown; host?: unknown };
    if (typeof step === 'string' && typeof host === 'string') {
      projected.push({ step, host });
    }
  }
  if (projected.length === 0) return [];
  try {
    return callCoreWasm<{ hosts?: string[] }>('robots_bypassed_hosts', { trace: projected }).hosts ?? [];
  } catch {
    return [];
  }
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

const CREATE_SETTINGS_TABLE =
  'CREATE TABLE IF NOT EXISTS hub_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)';

const hubSettingsTable = (db: D1Database) => ensureTable(db, 'hub_settings', { create: CREATE_SETTINGS_TABLE });

/** D1 has a copy, for a hub whose Durable Object lost its storage. A setting that cannot be read allows nothing. */
async function readStored({ getHubSetting, metaDb }: RobotsBypassStorageDeps): Promise<string> {
  try {
    const value = (await getHubSetting?.(ROBOTS_BYPASS_SETTING_KEY))?.trim();
    if (value || !metaDb) return value ?? '';
    await hubSettingsTable(metaDb);
    const row = await metaDb
      .prepare('SELECT value FROM hub_settings WHERE key = ?')
      .bind(ROBOTS_BYPASS_SETTING_KEY)
      .first<{ value?: string }>();
    return row?.value ?? '';
  } catch {
    return ''; // Not the copy instead: it can still have a site that was removed.
  }
}

async function writeStored({ setHubSetting, metaDb }: RobotsBypassStorageDeps, value: string, now: number): Promise<void> {
  await setHubSetting?.(ROBOTS_BYPASS_SETTING_KEY, value);
  if (!metaDb) return;
  try {
    await hubSettingsTable(metaDb);
    await metaDb
      .prepare('INSERT OR REPLACE INTO hub_settings (key, value, updated_at) VALUES (?, ?, ?)')
      .bind(ROBOTS_BYPASS_SETTING_KEY, value, now)
      .run();
  } catch {
    if (!setHubSetting) throw new Error('settings_save_failed');
  }
}

type EffectiveCacheEntry = { expiresAt: number; envRaw: string; hosts: string[] };
const MAX_STRING_CACHE_SCOPES = 32;
let effectiveObjectCache = new WeakMap<object, EffectiveCacheEntry>();
const effectiveStringCache = new Map<string, EffectiveCacheEntry>();

export function invalidateRobotsBypassCache(): void {
  effectiveObjectCache = new WeakMap();
  effectiveStringCache.clear();
}

function getEffectiveCache(scope: object | string): EffectiveCacheEntry | undefined {
  return typeof scope === 'string' ? effectiveStringCache.get(scope) : effectiveObjectCache.get(scope);
}

function setEffectiveCache(scope: object | string, entry: EffectiveCacheEntry): void {
  if (typeof scope === 'string') {
    effectiveStringCache.delete(scope);
    if (effectiveStringCache.size >= MAX_STRING_CACHE_SCOPES) {
      const oldest = effectiveStringCache.keys().next().value;
      if (oldest !== undefined) effectiveStringCache.delete(oldest);
    }
    effectiveStringCache.set(scope, entry);
  } else {
    effectiveObjectCache.set(scope, entry);
  }
}

const viewOf = (envRaw: string, storedJson: string) => callCoreWasm<RobotsBypassView>('robots_bypass_merge', { envRaw, storedJson });

/** The sites that may be read without robots.txt: those set at startup and those an owner added. */
export async function getEffectiveRobotsBypassHosts(deps: RobotsBypassStorageDeps, now = Date.now()): Promise<string[]> {
  const envRaw = (deps.envRaw ?? '').trim();
  const scope = deps.cacheScope ?? deps.metaDb ?? 'default';
  const hit = getEffectiveCache(scope);
  if (hit && hit.expiresAt > now && hit.envRaw === envRaw) return hit.hosts;
  const stored = await readStored(deps);
  // Most hubs have no such sites, and then the engine need not start.
  const hosts = envRaw || stored ? viewOf(envRaw, stored).effectiveHosts : [];
  setEffectiveCache(scope, { expiresAt: now + ROBOTS_BYPASS_CACHE_TTL_MS, envRaw, hosts });
  return hosts;
}

export const getRobotsBypassSettings = async (deps: RobotsBypassStorageDeps): Promise<RobotsBypassView> =>
  viewOf(deps.envRaw ?? '', await readStored(deps));

/** Checks and stores the sites that an owner adds. */
export async function setRobotsBypassSettings(params: {
  deps: RobotsBypassStorageDeps;
  hosts: string[];
  actorUserId: string;
}): Promise<{ ok: true; view: RobotsBypassView } | RobotsBypassFailure> {
  const { deps, hosts, actorUserId: actor } = params;
  if (!deps.setHubSetting && !deps.metaDb) {
    const message = 'Persistent hub settings storage is not configured on this worker.';
    return { ok: false, status: 501, error: 'settings_unavailable', message };
  }
  const nowMs = Date.now();
  const set = callCoreWasm<{ ok: true; storedJson: string; view: RobotsBypassView } | RobotsBypassFailure>('robots_bypass_set', {
    hosts,
    actor,
    envRaw: deps.envRaw ?? '',
    nowMs,
  });
  if (!set.ok) return set;
  await writeStored(deps, set.storedJson, nowMs);
  invalidateRobotsBypassCache();
  return { ok: true, view: set.view };
}

/** The log entry for a new list, or for one that was refused because of `problem`. */
export const robotsBypassEvent = (change: { actor: string; problem: string } | { actor: string; adminHosts: string[]; effective: number }) =>
  callCoreWasm<HubEventInput>('robots_bypass_event', change);


/** Whether a request may read its sites without robots.txt. Only the sites in `allowlist` may be. */
export function validateCallRobotsPolicy(
  rawBody: string,
  allowlist: string[],
): { ok: true; bypassedHosts: string[] } | { ok: false; error: string; message: string } {
  if (!rawBody.includes('false')) return { ok: true, bypassedHosts: [] };
  return callCoreWasm('robots_bypass_check_call', { rawBody, allowlist });
}
