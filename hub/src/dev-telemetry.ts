/**
 * Opt-in error reports. They are off until the environment or the dashboard turns them on, and DO_NOT_TRACK keeps them
 * off whatever else is set. internal/errorreport decides what a report says: which part failed and how, and no address,
 * host name or message.
 */
import hubPkg from '../package.json';
import { hubShardNames } from './hub-shards';
import type { SqlStorageLike } from './oauth';
import type { OtlpSpanInput } from './otlp-export';
import { callCoreWasm } from './wasm-bridge';

const DEFAULT_ENDPOINT = 'https://telemetry.edgefetch.dev/v1/dev-errors';
export const DEV_TELEMETRY_SETTING_KEY = 'dev_error_telemetry';

export const HUB_SETTINGS_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS hub_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at INTEGER NOT NULL
  );
`;

export interface HubSettingsStore {
  getSetting(key: string): Promise<string | null>;
  setSetting(key: string, value: string, now?: number): Promise<void>;
}

export function createSqliteHubSettingsStore(sql: SqlStorageLike): HubSettingsStore {
  return {
    async getSetting(key) {
      const [row] = sql.exec<{ value: string }>('SELECT value FROM hub_settings WHERE key = ?', key).toArray();
      return row?.value ?? null;
    },
    async setSetting(key, value, now = Date.now()) {
      sql.exec('INSERT OR REPLACE INTO hub_settings (key, value, updated_at) VALUES (?, ?, ?)', key, value, now);
    },
  };
}

export interface DevTelemetryEnvConfig {
  EDGEFETCH_DEV_TELEMETRY?: string;
  EDGEFETCH_DEV_TELEMETRY_ENDPOINT?: string;
  EDGEFETCH_DEV_TELEMETRY_URL?: string;
  DO_NOT_TRACK?: string;
  SAFE_PUBLIC_FETCH?: typeof fetch;
  SAFE_FETCH?: typeof fetch;
}

export interface DevTelemetrySettingsView {
  enabled: boolean;
  source: 'default_off' | 'env' | 'admin_opt_in' | 'admin_opt_out' | 'do_not_track';
  doNotTrack: boolean;
  endpoint: string;
}

const isOneOf = (words: string[], value: string | null | undefined) => words.includes((value ?? '').trim().toLowerCase());
const isYes = (value: string | null | undefined) => isOneOf(['1', 'true', 'yes', 'on'], value);

/** Any value but an explicit no counts (https://consoledonottrack.com). */
export const isDoNotTrackEnabled = (value?: string | null): boolean => !isOneOf(['', '0', 'false', 'no', 'off', 'unset'], value);

const endpointOf = (env: DevTelemetryEnvConfig) =>
  env.EDGEFETCH_DEV_TELEMETRY_URL?.trim() || env.EDGEFETCH_DEV_TELEMETRY_ENDPOINT?.trim() || '';

/** `setting` is what the dashboard's switch saved. */
export function resolveDevTelemetryState(env: DevTelemetryEnvConfig, setting: string | null): DevTelemetrySettingsView {
  const state = (source: DevTelemetrySettingsView['source']) => ({
    enabled: source === 'admin_opt_in' || source === 'env',
    source,
    doNotTrack: source === 'do_not_track',
    endpoint: endpointOf(env) || DEFAULT_ENDPOINT,
  });
  if (isDoNotTrackEnabled(env.DO_NOT_TRACK)) return state('do_not_track');
  if (isYes(setting)) return state('admin_opt_in');
  if (isOneOf(['0', 'false', 'no', 'off'], setting)) return state('admin_opt_out');
  return state(isYes(env.EDGEFETCH_DEV_TELEMETRY) ? 'env' : 'default_off');
}

const SETTING_TTL_MS = 30_000;
const SETTINGS = new WeakMap<object, { value: string | null; expiresAt: number }>();

interface SettingsHub {
  AGENT_HUB?: { idFromName(name: string): unknown; get(id: unknown): { getHubSetting(key: string): Promise<string | null> } };
  HUB_SHARDS?: string;
}

/** Remembers the dashboard's switch, so that it counts at once on the isolate that saved it. */
export function rememberDevTelemetrySetting(env: object, value: string | null): void {
  const { AGENT_HUB: hub } = env as SettingsHub;
  if (hub) SETTINGS.set(hub, { value, expiresAt: Date.now() + SETTING_TTL_MS });
}

/** The dashboard's switch, or null when it was never used or the hub does not answer. */
async function settingOf(env: object): Promise<string | null> {
  const { AGENT_HUB: hub, HUB_SHARDS } = env as SettingsHub;
  if (!hub) return null;
  const known = SETTINGS.get(hub);
  if (known && known.expiresAt > Date.now()) return known.value;
  try {
    const value = await hub.get(hub.idFromName(hubShardNames(HUB_SHARDS)[0])).getHubSetting(DEV_TELEMETRY_SETTING_KEY);
    rememberDevTelemetrySetting(env, value);
    return value;
  } catch {
    return null;
  }
}

/** Whether opt-in error reporting is currently enabled by env or the dashboard switch. */
export async function isDevTelemetryEnabled(env: DevTelemetryEnvConfig): Promise<boolean> {
  if (isDoNotTrackEnabled(env.DO_NOT_TRACK)) return false;
  return resolveDevTelemetryState(env, await settingOf(env)).enabled;
}

const MAX_SENDING = 4;
let sending = 0;

/** Reports the failures among spans when error reports are on. It never throws. */
export async function flushDevErrorTelemetry(env: DevTelemetryEnvConfig, spans: OtlpSpanInput[], fetchFn?: typeof fetch): Promise<boolean> {
  if (isDoNotTrackEnabled(env.DO_NOT_TRACK) || spans.length === 0 || sending >= MAX_SENDING) return false;
  sending++;
  try {
    if (!resolveDevTelemetryState(env, await settingOf(env)).enabled) return false;
    const report = callCoreWasm<{ url: string; body: string }>('error_report', {
      endpoint: endpointOf(env),
      version: hubPkg.version,
      spans: spans.map(({ name, statusOk, errorMessage, attributes }) => ({ name, statusOk: statusOk !== false, errorMessage, attributes })),
    });
    if (!report.url || !report.body) return false;
    const send = fetchFn ?? env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch;
    const res = await send(report.url, {
      method: 'POST',
      redirect: 'manual',
      headers: { 'content-type': 'application/json' },
      body: report.body,
      signal: AbortSignal.timeout(2_500),
    });
    await res.body?.cancel().catch(() => undefined);
    return res.ok;
  } catch {
    return false;
  } finally {
    sending--;
  }
}
