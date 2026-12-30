/**
 * The sites that cost the most browser time or fail the most, from the log of fetches in META (`GET /v1/hosts/gaps` and
 * the admin page). Go picks and describes them (`internal/hostgaps`).
 */
import { callCoreWasm } from './wasm-bridge';

export interface HostGapCandidate {
  host: string;
  totalFetches: number;
  browserFallbacks: number;
  browserSharePct: number;
  browserMsTotal: number;
  nonOkCount: number;
  avgDurationMs: number;
  lastSeenAt: number;
  hasAdapter: boolean;
  matchedAdapterId?: string;
  proposeCommand?: string;
}

export interface HostGapRadarResponse {
  ok: true;
  configured: boolean;
  windowDays: number;
  sinceMs: number;
  hosts: HostGapCandidate[];
  note?: string;
}

interface Asked {
  windowDays: number;
  sinceMs: number;
  mostRows: number;
  memberReply?: HostGapRadarResponse;
}

/** What the caller asks for, as Go reads it. The numbers may still be the text of a query string. */
const readAsked = (params: { days?: unknown; limit?: unknown; unadapted?: unknown; role?: string; hasMeta?: boolean; now?: number }): Asked =>
  callCoreWasm<Asked>('host_gaps_request', { ...params, nowMs: params.now ?? Date.now() });

/** The reply of a hub that has nothing to show. */
function noGaps(asked: Asked, configured: boolean, note: string): HostGapRadarResponse {
  return { ok: true, configured, windowDays: asked.windowDays, sinceMs: asked.sinceMs, hosts: [], note };
}

export async function queryHostGapRadar(params: {
  metaDb?: D1Database;
  days?: unknown;
  limit?: unknown;
  onlyUnadapted?: unknown;
  role?: string;
  now?: number;
}): Promise<HostGapRadarResponse> {
  const { metaDb, onlyUnadapted: unadapted, role, ...rest } = params;
  const asked = readAsked({ ...rest, unadapted, ...(role ? { role } : {}), hasMeta: Boolean(metaDb) });
  if (asked.memberReply) return asked.memberReply;
  if (!metaDb) return noGaps(asked, false, 'META D1 database is not configured on this Hub instance.');
  let rows: Array<Record<string, unknown>>;
  try {
    const { results } = await metaDb
      .prepare(
        `SELECT
           final_host AS host,
           COUNT(*) AS totalFetches,
           SUM(CASE WHEN request_id LIKE 'render-%' THEN 1 ELSE 0 END) AS browserFallbacks,
           SUM(CASE WHEN request_id LIKE 'render-%' THEN COALESCE(duration_ms, 0) ELSE 0 END) AS browserMsTotal,
           SUM(CASE WHEN outcome != 'ok' AND status NOT IN (404, 410) THEN 1 ELSE 0 END) AS nonOkCount,
           AVG(COALESCE(duration_ms, 0)) AS avgDurationMs,
           MAX(fetched_at) AS lastSeenAt
         FROM fetches
         WHERE fetched_at >= ?1 AND final_host != ''
         GROUP BY final_host
         HAVING browserFallbacks > 0 OR nonOkCount >= 2
         ORDER BY browserMsTotal DESC, browserFallbacks DESC, nonOkCount DESC, totalFetches DESC
         LIMIT ?2`,
      )
      .bind(asked.sinceMs, asked.mostRows)
      .all<Record<string, unknown>>();
    rows = results ?? [];
  } catch (err) {
    console.warn(JSON.stringify({ msg: 'edgefetch.gap_radar_query_failed', error: err instanceof Error ? err.message : String(err) }));
    return noGaps(asked, true, 'META D1 fetches table is empty or awaiting initial migration.');
  }
  const { hosts } = callCoreWasm<{ hosts: HostGapCandidate[] }>('host_gaps', { asked, hosts: rows });
  return { ok: true, configured: true, windowDays: asked.windowDays, sinceMs: asked.sinceMs, hosts };
}
