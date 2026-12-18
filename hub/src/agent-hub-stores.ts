/** The SQLite tables behind one hub shard: cooldowns, host windows, sticky sites, host health and node counters. */
import {
  type AffinityStore,
  computeNextHostHealth,
  type CooldownStore,
  type HostHealthRecord,
  type HostHealthStore,
  type HostWindowStore,
  type SiteStatsStore,
} from './agent-hub';

const MAX_SQLITE_TRACKED_HOSTS = 512;

export const AGENT_HUB_SQLITE_SCHEMA = `
        CREATE TABLE IF NOT EXISTS site_cooldowns (
          host TEXT NOT NULL,
          site_id TEXT NOT NULL,
          expires_at INTEGER NOT NULL,
          PRIMARY KEY (host, site_id)
        );
        CREATE TABLE IF NOT EXISTS host_windows (
          host TEXT PRIMARY KEY,
          next_allowed_at INTEGER NOT NULL
        );
        CREATE TABLE IF NOT EXISTS host_affinities (
          host TEXT PRIMARY KEY,
          site_id TEXT NOT NULL,
          expires_at INTEGER NOT NULL
        );
        CREATE TABLE IF NOT EXISTS site_stats (
          site_id TEXT PRIMARY KEY,
          last_job_at INTEGER NOT NULL DEFAULT 0,
          jobs_ok INTEGER NOT NULL DEFAULT 0,
          jobs_err INTEGER NOT NULL DEFAULT 0,
          updated_at INTEGER NOT NULL DEFAULT 0
        );
        CREATE TABLE IF NOT EXISTS host_health (
          host TEXT PRIMARY KEY,
          ok_count INTEGER NOT NULL,
          rate_limit_count INTEGER NOT NULL,
          challenge_count INTEGER NOT NULL,
          error_5xx_count INTEGER NOT NULL,
          rate_limit_streak INTEGER NOT NULL,
          ewma_ttfb_ms INTEGER NOT NULL,
          recommended_pause_ms INTEGER NOT NULL,
          last_waf_vendor TEXT,
          updated_at INTEGER NOT NULL
        );
`;

/** Which node may not fetch which host for now, after a 429. */
export function createSqliteCooldownStore(sql: SqlStorage): CooldownStore {
  return {
    isCooledDown: (host, siteId, now) => {
      const rows = sql
        .exec<{ expires_at: number }>(
          'SELECT expires_at FROM site_cooldowns WHERE host = ? AND site_id = ?',
          host.toLowerCase(),
          siteId.toLowerCase(),
        )
        .toArray();
      const row = rows[0];
      if (!row) return false;
      if (row.expires_at <= now) {
        sql.exec('DELETE FROM site_cooldowns WHERE host = ? AND site_id = ?', host.toLowerCase(), siteId.toLowerCase());
        return false;
      }
      return true;
    },
    setCooldown: (host, siteId, expiresAt) => {
      sql.exec(
        'INSERT OR REPLACE INTO site_cooldowns (host, site_id, expires_at) VALUES (?, ?, ?)',
        host.toLowerCase(),
        siteId.toLowerCase(),
        expiresAt,
      );
    },
    clearSite: (siteId) => {
      sql.exec('DELETE FROM site_cooldowns WHERE site_id = ?', siteId.toLowerCase());
    },
    listPins: (now) => {
      sql.exec('DELETE FROM site_cooldowns WHERE expires_at <= ?', now);
      return sql
        .exec<{ host: string; site_id: string; expires_at: number }>(
          'SELECT host, site_id, expires_at FROM site_cooldowns ORDER BY host ASC, site_id ASC',
        )
        .toArray()
        .map((r) => ({ host: r.host, siteId: r.site_id, expiresAt: r.expires_at }));
    },
    clearAll: () => {
      sql.exec('DELETE FROM site_cooldowns');
    },
  };
}

/** When a host may next be fetched, by any node. */
export function createSqliteHostWindowStore(sql: SqlStorage, clock: () => number = Date.now): HostWindowStore {
  return {
    getNextAllowed: (host, now) => {
      const key = host.toLowerCase();
      const rows = sql
        .exec<{ next_allowed_at: number }>('SELECT next_allowed_at FROM host_windows WHERE host = ?', key)
        .toArray();
      const row = rows[0];
      if (!row) return 0;
      if (row.next_allowed_at <= now) {
        sql.exec('DELETE FROM host_windows WHERE host = ?', key);
        return 0;
      }
      return row.next_allowed_at;
    },
    setNextAllowed: (host, nextAllowedAt) => {
      const key = host.toLowerCase();
      sql.exec('DELETE FROM host_windows WHERE next_allowed_at <= ?', clock());
      const rows = sql
        .exec<{ next_allowed_at: number }>('SELECT next_allowed_at FROM host_windows WHERE host = ?', key)
        .toArray();
      if ((rows[0]?.next_allowed_at ?? 0) >= nextAllowedAt) return;
      sql.exec(
        'INSERT OR REPLACE INTO host_windows (host, next_allowed_at) VALUES (?, ?)',
        key,
        nextAllowedAt,
      );
      sql.exec(
        `DELETE FROM host_windows
         WHERE host IN (SELECT host FROM host_windows ORDER BY next_allowed_at DESC LIMIT -1 OFFSET ?)`,
        MAX_SQLITE_TRACKED_HOSTS,
      );
    },
    clearAll: () => {
      sql.exec('DELETE FROM host_windows');
    },
  };
}

/** Which node a host sticks to. */
export function createSqliteAffinityStore(sql: SqlStorage, clock: () => number = Date.now): AffinityStore {
  return {
    getStickySite: (host, now) => {
      const key = host.toLowerCase();
      const row = sql
        .exec<{ site_id: string; expires_at: number }>('SELECT site_id, expires_at FROM host_affinities WHERE host = ?', key)
        .toArray()[0];
      if (!row) return null;
      if (row.expires_at <= now) {
        sql.exec('DELETE FROM host_affinities WHERE host = ?', key);
        return null;
      }
      return row.site_id;
    },
    setStickyHost: (host, siteId, expiresAt) => {
      const key = host.toLowerCase();
      sql.exec('DELETE FROM host_affinities WHERE expires_at <= ?', clock());
      sql.exec(
        'INSERT OR REPLACE INTO host_affinities (host, site_id, expires_at) VALUES (?, ?, ?)',
        key,
        siteId.toLowerCase(),
        expiresAt,
      );
      sql.exec(
        `DELETE FROM host_affinities
         WHERE host IN (SELECT host FROM host_affinities ORDER BY expires_at DESC LIMIT -1 OFFSET ?)`,
        MAX_SQLITE_TRACKED_HOSTS,
      );
    },
    deleteStickyHost: (host) => {
      sql.exec('DELETE FROM host_affinities WHERE host = ?', host.toLowerCase());
    },
    clearSite: (siteId) => {
      sql.exec('DELETE FROM host_affinities WHERE site_id = ?', siteId.toLowerCase());
    },
    clearAll: () => {
      sql.exec('DELETE FROM host_affinities');
    },
  };
}

/** Outcome counters per host, and the pause they recommend. */
export function createSqliteHostHealthStore(sql: SqlStorage): HostHealthStore {
  return {
    recordOutcome: (params) => {
      const key = params.host.toLowerCase();
      if (!key) return;
      const row = sql
        .exec<{
          host: string;
          ok_count: number;
          rate_limit_count: number;
          challenge_count: number;
          error_5xx_count: number;
          rate_limit_streak: number;
          ewma_ttfb_ms: number;
          recommended_pause_ms: number;
          last_waf_vendor: string | null;
          updated_at: number;
        }>('SELECT * FROM host_health WHERE host = ?', key)
        .toArray()[0];
      const prev: HostHealthRecord | undefined = row
        ? {
            host: row.host,
            okCount: row.ok_count,
            rateLimit429Count: row.rate_limit_count,
            challengeCount: row.challenge_count,
            error5xxCount: row.error_5xx_count,
            rateLimitStreak: row.rate_limit_streak,
            ewmaTtfbMs: row.ewma_ttfb_ms,
            recommendedPauseMs: row.recommended_pause_ms,
            ...(row.last_waf_vendor ? { lastWafVendor: row.last_waf_vendor } : {}),
            updatedAt: row.updated_at,
          }
        : undefined;
      const next = computeNextHostHealth(prev, params);
      sql.exec(
        `INSERT OR REPLACE INTO host_health (
           host, ok_count, rate_limit_count, challenge_count, error_5xx_count,
           rate_limit_streak, ewma_ttfb_ms, recommended_pause_ms, last_waf_vendor, updated_at
         ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        next.host,
        next.okCount,
        next.rateLimit429Count,
        next.challengeCount,
        next.error5xxCount,
        next.rateLimitStreak,
        next.ewmaTtfbMs,
        next.recommendedPauseMs,
        next.lastWafVendor ?? null,
        next.updatedAt,
      );
      sql.exec(
        `DELETE FROM host_health
         WHERE host IN (SELECT host FROM host_health ORDER BY updated_at DESC LIMIT -1 OFFSET ?)`,
        MAX_SQLITE_TRACKED_HOSTS,
      );
    },
    getRecommendedPauseMs: (host) => {
      const row = sql
        .exec<{ recommended_pause_ms: number }>('SELECT recommended_pause_ms FROM host_health WHERE host = ?', host.toLowerCase())
        .toArray()[0];
      return row?.recommended_pause_ms ?? 0;
    },
    listHosts: (limit = 100) => {
      const cap = Math.max(1, Math.min(500, Math.floor(limit)));
      return sql
        .exec<{
          host: string;
          ok_count: number;
          rate_limit_count: number;
          challenge_count: number;
          error_5xx_count: number;
          rate_limit_streak: number;
          ewma_ttfb_ms: number;
          recommended_pause_ms: number;
          last_waf_vendor: string | null;
          updated_at: number;
        }>('SELECT * FROM host_health ORDER BY updated_at DESC LIMIT ?', cap)
        .toArray()
        .map((row) => ({
          host: row.host,
          okCount: row.ok_count,
          rateLimit429Count: row.rate_limit_count,
          challengeCount: row.challenge_count,
          error5xxCount: row.error_5xx_count,
          rateLimitStreak: row.rate_limit_streak,
          ewmaTtfbMs: row.ewma_ttfb_ms,
          recommendedPauseMs: row.recommended_pause_ms,
          ...(row.last_waf_vendor ? { lastWafVendor: row.last_waf_vendor } : {}),
          updatedAt: row.updated_at,
        }));
    },
    clearAll: () => {
      sql.exec('DELETE FROM host_health');
    },
  };
}

/** Job counters per node, kept across restarts. */
export function createSqliteSiteStatsStore(sql: SqlStorage, clock: () => number = Date.now): SiteStatsStore {
  let siteStatsWritesSincePrune = 0;
  return {
    getStats: (siteId) => {
      const key = siteId.trim().toLowerCase();
      if (!key) return null;
      const row = sql
        .exec<{ site_id: string; last_job_at: number; jobs_ok: number; jobs_err: number }>(
          'SELECT site_id, last_job_at, jobs_ok, jobs_err FROM site_stats WHERE site_id = ?',
          key,
        )
        .toArray()[0];
      return row ? { siteId: row.site_id, lastJobAt: row.last_job_at, jobsOk: row.jobs_ok, jobsErr: row.jobs_err } : null;
    },
    setStats: (record) => {
      const key = record.siteId.trim().toLowerCase();
      if (!key) return;
      sql.exec(
        `INSERT INTO site_stats (site_id, last_job_at, jobs_ok, jobs_err, updated_at)
         VALUES (?, ?, ?, ?, ?)
         ON CONFLICT(site_id) DO UPDATE SET
           last_job_at = MAX(site_stats.last_job_at, excluded.last_job_at),
           jobs_ok = MAX(site_stats.jobs_ok, excluded.jobs_ok),
           jobs_err = MAX(site_stats.jobs_err, excluded.jobs_err),
           updated_at = excluded.updated_at`,
        key,
        record.lastJobAt,
        record.jobsOk,
        record.jobsErr,
        clock(),
      );
      if (++siteStatsWritesSincePrune >= 64) {
        siteStatsWritesSincePrune = 0;
        sql.exec(
          `DELETE FROM site_stats
           WHERE site_id IN (SELECT site_id FROM site_stats ORDER BY updated_at DESC LIMIT -1 OFFSET ?)`,
          MAX_SQLITE_TRACKED_HOSTS,
        );
      }
    },
    clearAll: () => {
      siteStatsWritesSincePrune = 0;
      sql.exec('DELETE FROM site_stats');
    },
  };
}
