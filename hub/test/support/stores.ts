// Test support: the hub's own SQLite stores, on databases that live in memory. Not part of the Worker.
import { DatabaseSync } from 'node:sqlite';
import { ACTIVITY_SQLITE_SCHEMA, type ActivityStore, createSqliteActivityStore } from '../../src/activity-log';
import { type AgentHubDeps, AgentHubEngine, type HostHealthRecord } from '../../src/agent-hub';
import {
  AGENT_HUB_SQLITE_SCHEMA,
  createSqliteAffinityStore,
  createSqliteCooldownStore,
  createSqliteHostHealthStore,
  createSqliteHostWindowStore,
  createSqliteSiteStatsStore,
} from '../../src/agent-hub-stores';
import { API_KEYS_VAULT_SQLITE_SCHEMA, type ApiKeyVaultStore, createSqliteApiKeyRows, withSealing } from '../../src/api-key-store';
import { type CallerKeyStoreMethods, createSqliteCallerKeyMethods } from '../../src/caller-keys';
import { createSqliteHubSettingsStore, HUB_SETTINGS_SQLITE_SCHEMA, type HubSettingsStore } from '../../src/dev-telemetry';
import { type McpVaultStore } from '../../src/mcp-vault';
import { createSqliteMcpVaultStore, MCP_VAULT_SQLITE_SCHEMA } from '../../src/mcp-vault-store';
import { createSqliteNodeTokenStore, type NodeTokenStore } from '../../src/node-tokens';
import { createSqliteOAuthStore, OAUTH_SQLITE_SCHEMA } from '../../src/oauth';
import type { OAuthStore, SqlStorageLike } from '../../src/oauth/types';

export type SqlValue = string | number | bigint | Uint8Array | null;

/** Refuses what Cloudflare's databases refuse, so that a missing value fails here as it would there. */
export function sqlBindings(values: unknown[]): SqlValue[] {
  return values.map((v) => {
    if (v === null || typeof v === 'number' || typeof v === 'bigint' || typeof v === 'string' || v instanceof Uint8Array) return v;
    if (v instanceof ArrayBuffer) return new Uint8Array(v);
    if (typeof v === 'boolean') return v ? 1 : 0;
    throw new TypeError(`SQL binding of type ${typeof v} is not supported`);
  });
}

/** `ctx.storage.sql` of a Durable Object, on a Node database. */
export function sqlStorage(db: DatabaseSync): SqlStorageLike {
  return {
    exec<T>(query: string, ...bindings: unknown[]) {
      if (bindings.length === 0 && /;\s*\S/.test(query)) {
        db.exec(query);
        return { toArray: () => [] as T[] };
      }
      const rows = db.prepare(query).all(...sqlBindings(bindings)) as T[];
      return { toArray: () => rows };
    },
  };
}

function memorySql(schema: string): SqlStorageLike {
  const db = new DatabaseSync(':memory:');
  db.exec(schema);
  return sqlStorage(db);
}

export const createMemoryOAuthStore = (): OAuthStore => createSqliteOAuthStore(memorySql(OAUTH_SQLITE_SCHEMA));
export const createMemoryCallerKeyMethods = (): CallerKeyStoreMethods => createSqliteCallerKeyMethods(memorySql(OAUTH_SQLITE_SCHEMA));
export const createMemoryMcpVaultStore = (): McpVaultStore => createSqliteMcpVaultStore(memorySql(MCP_VAULT_SQLITE_SCHEMA));
export const createMemoryActivityStore = (): ActivityStore => createSqliteActivityStore(memorySql(ACTIVITY_SQLITE_SCHEMA));
export const createMemoryApiKeyVaultStore = (): ApiKeyVaultStore => withSealing(createSqliteApiKeyRows(memorySql(API_KEYS_VAULT_SQLITE_SCHEMA)));
export const createMemoryHubSettingsStore = (): HubSettingsStore => createSqliteHubSettingsStore(memorySql(HUB_SETTINGS_SQLITE_SCHEMA));
export const createMemoryNodeTokenStore = (): NodeTokenStore => createSqliteNodeTokenStore(memorySql(''));

type HubStores = Pick<AgentHubDeps, 'cooldowns' | 'hostWindows' | 'affinities' | 'hostHealth' | 'siteStats'>;

/** The tables of one hub shard, as `AgentHubDO` builds them. */
function memoryHubStores(clock: () => number = Date.now): HubStores {
  const sql = memorySql(AGENT_HUB_SQLITE_SCHEMA) as unknown as SqlStorage;
  return {
    cooldowns: createSqliteCooldownStore(sql),
    hostWindows: createSqliteHostWindowStore(sql, clock),
    affinities: createSqliteAffinityStore(sql, clock),
    hostHealth: createSqliteHostHealthStore(sql),
    siteStats: createSqliteSiteStatsStore(sql, clock),
  };
}

export const createMemoryCooldownStore = () => memoryHubStores().cooldowns;
export const createMemoryHostWindowStore = (clock?: () => number) => memoryHubStores(clock).hostWindows;
export const createMemoryAffinityStore = (clock?: () => number) => memoryHubStores(clock).affinities;
export const createMemoryHostHealthStore = () => memoryHubStores().hostHealth;
export const createMemorySiteStatsStore = (clock?: () => number) => memoryHubStores(clock).siteStats;

/** What a hub remembers about a host, with nothing counted yet except what `seen` says. */
export const hostHealthRecord = (host: string, seen: Partial<HostHealthRecord> = {}): HostHealthRecord => ({
  host,
  okCount: 0,
  rateLimit429Count: 0,
  challengeCount: 0,
  error5xxCount: 0,
  rateLimitStreak: 0,
  ewmaTtfbMs: 0,
  recommendedPauseMs: 0,
  updatedAt: Date.now(),
  ...seen,
});

/**
 * The hub's dispatcher on stores of its own, unless the test passes the ones it wants to look into. With a clock of the
 * test's own, a pause ends at once.
 */
export const createTestHubEngine = (deps: Omit<AgentHubDeps, keyof HubStores> & Partial<HubStores>): AgentHubEngine =>
  new AgentHubEngine({ ...memoryHubStores(deps.now), ...(deps.now ? { sleep: async () => undefined } : {}), ...deps });
