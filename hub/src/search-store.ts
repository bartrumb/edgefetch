/** What web search keeps in D1: the providers' lists for a while, one row for each search, and the daily spend. */

import type { SearchBindings } from './web-search';

export interface ProviderSpend {
  provider: string;
  costUsd: number;
}

/** websearch.Summary */
export interface SearchSummary {
  mode: string;
  class?: string;
  cache: string;
  providers: unknown[];
  rerankModel?: string;
  rerankMs?: number;
  totalMs: number;
  costUsd: number;
  resultCount: number;
}

/** The operator's SEARCH_BUDGET_<PROVIDER>_USD_MONTH settings by provider ID. Go reads the numbers. */
export function searchMonthCaps(env: SearchBindings, providerIds: string[]): Record<string, string> {
  const vars = env as unknown as Record<string, string | undefined>;
  const caps = providerIds.map((id) => [id, vars[`SEARCH_BUDGET_${id.toUpperCase()}_USD_MONTH`]?.trim()] as const);
  return Object.fromEntries(caps.filter((cap): cap is [string, string] => Boolean(cap[1])));
}

const initializedSearchTelemetryDbs = new WeakSet<D1Database>();
async function ensureSearchTelemetryTables(metaDb: D1Database): Promise<void> {
  if (initializedSearchTelemetryDbs.has(metaDb)) return;
  await metaDb.batch([
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS search_events (
        ts INTEGER NOT NULL, query_hash TEXT NOT NULL, mode TEXT, class TEXT, cache TEXT, providers_json TEXT,
        rerank_model TEXT, rerank_ms INTEGER, total_ms INTEGER, cost_usd REAL, result_count INTEGER
      )`,
    ),
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_search_events_ts ON search_events(ts)'),
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS search_spend (
        day TEXT NOT NULL, provider TEXT NOT NULL, calls INTEGER NOT NULL, cost_usd REAL NOT NULL,
        PRIMARY KEY (day, provider)
      )`,
    ),
  ]);
  initializedSearchTelemetryDbs.add(metaDb);
}

let monthSpendCache: { month: string; at: number; spent: Record<string, number> } | null = null;

/** This month's spend by provider from D1 (cached 60 s per isolate); null when it cannot be read. */
export async function readMonthSpend(metaDb: D1Database | undefined, now: number): Promise<Record<string, number> | null> {
  if (!metaDb) return null;
  const month = new Date(now).toISOString().slice(0, 7);
  if (monthSpendCache && monthSpendCache.month === month && now - monthSpendCache.at < 60_000) return monthSpendCache.spent;
  try {
    await ensureSearchTelemetryTables(metaDb);
    const rows = await metaDb
      .prepare('SELECT provider, SUM(cost_usd) AS spent FROM search_spend WHERE day >= ? GROUP BY provider')
      .bind(`${month}-01`)
      .all<{ provider: string; spent: number }>();
    const spent: Record<string, number> = {};
    for (const r of rows.results ?? []) spent[r.provider] = Number(r.spent) || 0;
    monthSpendCache = { month, at: now, spent };
    return spent;
  } catch {
    return null;
  }
}

/** Search-provider spend per provider per day (owner endpoint GET /v1/search/spend). */
export async function readSearchSpend(
  metaDb: D1Database,
  days: number,
): Promise<Array<{ day: string; provider: string; calls: number; costUsd: number }>> {
  await ensureSearchTelemetryTables(metaDb);
  const since = new Date(Date.now() - (days - 1) * 86_400_000).toISOString().slice(0, 10);
  const rows = await metaDb
    .prepare('SELECT day, provider, calls, cost_usd FROM search_spend WHERE day >= ? ORDER BY day DESC, provider')
    .bind(since)
    .all<{ day: string; provider: string; calls: number; cost_usd: number }>();
  return (rows.results ?? []).map((r) => ({ day: r.day, provider: r.provider, calls: r.calls, costUsd: r.cost_usd }));
}

/** Adds the provider calls of a search to the daily spend, and stores its row (query hash only) unless it was private. */
export async function writeSearchTelemetry(
  metaDb: D1Database,
  spend: ProviderSpend[],
  summary: (SearchSummary & { queryHash: string }) | undefined,
): Promise<void> {
  try {
    await ensureSearchTelemetryTables(metaDb);
    const now = Date.now();
    const day = new Date(now).toISOString().slice(0, 10);
    const stmts: D1PreparedStatement[] = [];
    if (summary) {
      const insert = metaDb.prepare(
        `INSERT INTO search_events (ts, query_hash, mode, class, cache, providers_json, rerank_model, rerank_ms, total_ms, cost_usd, result_count)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      );
      const { queryHash, mode, cache, totalMs, costUsd, resultCount } = summary;
      stmts.push(
        insert.bind(now, queryHash, mode, summary.class ?? null, cache, JSON.stringify(summary.providers),
          summary.rerankModel ?? null, summary.rerankMs ?? null, totalMs, costUsd, resultCount),
      );
    }
    for (const c of spend) {
      stmts.push(
        metaDb
          .prepare(
            `INSERT INTO search_spend (day, provider, calls, cost_usd) VALUES (?, ?, 1, ?)
             ON CONFLICT(day, provider) DO UPDATE SET calls = calls + 1, cost_usd = cost_usd + excluded.cost_usd`,
          )
          .bind(day, c.provider, c.costUsd),
      );
    }
    if (stmts.length > 0) await metaDb.batch(stmts);
    for (const c of monthSpendCache ? spend : []) {
      monthSpendCache!.spent[c.provider] = (monthSpendCache!.spent[c.provider] ?? 0) + c.costUsd;
    }
  } catch {
    // Telemetry is best-effort and never fails a search.
  }
}

export function forgetMonthSpendForTests(): void {
  monthSpendCache = null;
}

const initializedSearchCacheDbs = new WeakSet<D1Database>();
let searchCacheWriteCounter = 0;

async function ensureSearchCacheTable(metaDb: D1Database): Promise<void> {
  if (initializedSearchCacheDbs.has(metaDb)) return;
  await metaDb.batch([
    metaDb.prepare(
      `CREATE TABLE IF NOT EXISTS search_cache (
        cache_key TEXT PRIMARY KEY,
        payload_json TEXT NOT NULL,
        created_at INTEGER NOT NULL,
        expires_at INTEGER NOT NULL
      )`,
    ),
    metaDb.prepare('CREATE INDEX IF NOT EXISTS idx_search_cache_expires ON search_cache(expires_at)'),
  ]);
  initializedSearchCacheDbs.add(metaDb);
}

/** One provider's cached list, if no older than maxAgeMs and not expired. */
export async function readCachedList(metaDb: D1Database, cacheKey: string, now: number, maxAgeMs: number): Promise<unknown[] | null> {
  try {
    await ensureSearchCacheTable(metaDb);
    const row = await metaDb
      .prepare('SELECT payload_json FROM search_cache WHERE cache_key = ? AND expires_at > ? AND created_at >= ? LIMIT 1')
      .bind(cacheKey, now, now - maxAgeMs)
      .first<{ payload_json: string }>();
    if (!row?.payload_json) return null;
    const parsed = JSON.parse(row.payload_json) as unknown;
    return Array.isArray(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

/** Stores one provider's list for ttlMs (the query class's lifetime from Go). */
export async function writeCachedList(metaDb: D1Database, cacheKey: string, items: unknown[], now: number, ttlMs: number): Promise<void> {
  if (ttlMs <= 0) return;
  try {
    await ensureSearchCacheTable(metaDb);
    const shouldPruneExpired = (++searchCacheWriteCounter & 15) === 1;
    const upsertStmt = metaDb
      .prepare(
        `INSERT INTO search_cache (cache_key, payload_json, created_at, expires_at)
         VALUES (?, ?, ?, ?)
         ON CONFLICT(cache_key) DO UPDATE SET
           payload_json = excluded.payload_json,
           created_at = excluded.created_at,
           expires_at = excluded.expires_at`,
      )
      .bind(cacheKey, JSON.stringify(items), now, now + ttlMs);
    if (shouldPruneExpired) {
      await metaDb.batch([metaDb.prepare('DELETE FROM search_cache WHERE expires_at <= ?').bind(now), upsertStmt]);
    } else {
      await upsertStmt.run();
    }
  } catch {
    // Cache persistence is best-effort and never fails a search call.
  }
}
