/**
 * The activity log (`hub_events`, the newest entries of each kind) and the MCP clients seen (`mcp_activity`)
 * for `/admin` and single-pane-of-glass debugging.
 *
 * Kept free of `cloudflare:workers` imports so root `tsconfig.json` and Vitest exercise it in memory alongside
 * `createSqliteActivityStore` inside `AgentHubDO`.
 */
import type { SqlStorageLike } from './oauth';
import { callCoreWasm } from './wasm-bridge';

export type ActivityLevel = 'info' | 'warn' | 'error';
export type ActivityCategory = 'crawl' | 'mcp' | 'agent' | 'oauth' | 'failover' | 'admin';
export type EventDetailMap = Record<string, string | number | boolean | null>;

export interface HubEventInput {
  ts?: number;
  level: ActivityLevel;
  category: ActivityCategory;
  event: string;
  summary: string;
  /** Anything. The log keeps simple values, and the rest as JSON text. */
  details?: Record<string, unknown>;
}

export interface HubEventRecord {
  id: number;
  ts: number;
  level: ActivityLevel;
  category: ActivityCategory;
  event: string;
  summary: string;
  details: EventDetailMap;
}

export interface McpClientActivity {
  principal: string;
  authType: 'oauth' | 'bearer_token' | 'caller_key';
  userAgent: string;
  calls: number;
  lastMethod: string;
  lastSeenAt: number;
}

export interface McpTurnRecordInput {
  principal: string;
  authType: 'oauth' | 'bearer_token' | 'caller_key';
  userAgent: string;
  method: string;
  now?: number;
  bounded?: boolean;
  event?: HubEventInput;
}

export interface ActivityStore {
  recordEvent(input: HubEventInput): Promise<void> | void;
  recordEvents(inputs: HubEventInput[]): Promise<void> | void;
  listEvents(limit?: number): Promise<HubEventRecord[]> | HubEventRecord[];
  listPortalEvents(maxWarnError?: number, maxInfo?: number): Promise<HubEventRecord[]> | HubEventRecord[];
  clearEvents(): Promise<void> | void;
  recordMcpCall(params: {
    principal: string;
    authType: 'oauth' | 'bearer_token' | 'caller_key';
    userAgent: string;
    method: string;
    now?: number;
    bounded?: boolean;
  }): Promise<void> | void;
  recordMcpTurn(params: McpTurnRecordInput): Promise<void> | void;
  listMcpClients(): Promise<McpClientActivity[]> | McpClientActivity[];
}

export const ACTIVITY_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS hub_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ts INTEGER NOT NULL,
    level TEXT NOT NULL,
    category TEXT NOT NULL,
    event TEXT NOT NULL,
    summary TEXT NOT NULL,
    details_json TEXT NOT NULL
  );
  CREATE INDEX IF NOT EXISTS hub_events_level_id_idx ON hub_events(level, id DESC);
  CREATE TABLE IF NOT EXISTS mcp_activity (
    principal TEXT PRIMARY KEY,
    auth_type TEXT NOT NULL,
    user_agent TEXT NOT NULL,
    calls INTEGER NOT NULL,
    last_method TEXT NOT NULL,
    last_seen_at INTEGER NOT NULL
  );
  -- Hubs up to 2.9.7 stored caller keys as OAuth clients.
  UPDATE mcp_activity SET auth_type = 'caller_key' WHERE auth_type = 'oauth' AND principal LIKE 'key:%';
`;

interface EventRow extends Record<string, unknown> {
  id: number;
  ts: number;
  level: ActivityLevel;
  category: ActivityCategory;
  event: string;
  summary: string;
  details_json: string;
}

function readDetails(json: string): EventDetailMap {
  try {
    return (JSON.parse(json) as EventDetailMap | null) ?? {};
  } catch {
    return {}; // an old row that was cut off
  }
}

const WARNINGS = "level IN ('warn', 'error')";
const INFO = "level = 'info'";
// As in internal/hubevent.
const MAX_RING_EVENTS = 300;
const MAX_INFO_EVENTS = 200;
const MAX_WARNING_EVENTS = 150;
const MAX_BATCH_EVENTS = 25;

export function createSqliteActivityStore(sql: SqlStorageLike): ActivityStore {
  const clampLimit = (limit: number, maxLimit: number): number =>
    Number.isFinite(limit) ? Math.min(maxLimit, Math.max(1, Math.floor(limit))) : limit === Infinity ? maxLimit : 1;

  const toRecord = ({ details_json, ...row }: EventRow): HubEventRecord => ({ ...row, details: readDetails(details_json) });

  /** The newest entries of one kind. */
  const newest = (kind: string, limit: number, maxLimit: number): HubEventRecord[] =>
    sql
      .exec<EventRow>(
        `SELECT id, ts, level, category, event, summary, details_json FROM hub_events WHERE ${kind} ORDER BY id DESC LIMIT ?`,
        clampLimit(limit, maxLimit),
      )
      .toArray()
      .map(toRecord);

  /** Deletes what is older than the newest `limit` entries of one kind, so that neither kind pushes out the other. */
  const prune = (kind: string, limit: number) =>
    sql.exec(
      `DELETE FROM hub_events
       WHERE ${kind} AND id <= COALESCE((SELECT id FROM hub_events WHERE ${kind} ORDER BY id DESC LIMIT 1 OFFSET ?), 0)`,
      limit - 1,
    );

  /** Adds entries that Go wrote or bounded (`hubevent.Event.Bounded`). */
  const insert = (events: HubEventInput[], maxInfo = MAX_INFO_EVENTS, maxWarnings = MAX_WARNING_EVENTS) => {
    for (const { ts = Date.now(), level, category, event, summary, details = {} } of events) {
      sql.exec(
        `INSERT INTO hub_events (ts, level, category, event, summary, details_json)
         VALUES (?, ?, ?, ?, ?, ?)`,
        ts,
        level,
        category,
        event,
        summary,
        JSON.stringify(details),
      );
    }
    if (events.some(({ level }) => level === 'info')) prune(INFO, maxInfo);
    if (events.some(({ level }) => level !== 'info')) prune(WARNINGS, maxWarnings);
  };

  const store: ActivityStore = {
    recordEvent: (input) => store.recordEvents([input]),
    recordEvents(inputs) {
      if (inputs.length === 0) return;
      const batch = inputs.slice(0, MAX_BATCH_EVENTS);
      const { events, maxInfo, maxWarnings } = callCoreWasm<{
        events: HubEventInput[];
        maxInfo?: number;
        maxWarnings?: number;
      }>('hub_events_bound', { events: batch });
      insert(
        events.map((event, i) => ({ ...event, ts: batch[i]!.ts })),
        maxInfo ?? MAX_INFO_EVENTS,
        maxWarnings ?? MAX_WARNING_EVENTS,
      );
    },
    listEvents: (limit = 120) => newest('TRUE', limit, MAX_RING_EVENTS),
    listPortalEvents: (maxWarnError = 75, maxInfo = 75) =>
      sql
        .exec<EventRow>(
          `SELECT * FROM (SELECT id, ts, level, category, event, summary, details_json FROM hub_events WHERE ${WARNINGS} ORDER BY id DESC LIMIT ?)
           UNION ALL
           SELECT * FROM (SELECT id, ts, level, category, event, summary, details_json FROM hub_events WHERE ${INFO} ORDER BY id DESC LIMIT ?)
           ORDER BY id DESC`,
          clampLimit(maxWarnError, MAX_WARNING_EVENTS),
          clampLimit(maxInfo, MAX_INFO_EVENTS),
        )
        .toArray()
        .map(toRecord),
    clearEvents() {
      sql.exec('DELETE FROM hub_events');
    },
    recordMcpCall({ principal, authType, userAgent, method, now = Date.now(), bounded }) {
      const clean = bounded
        ? { principal, userAgent, method }
        : callCoreWasm<{ principal: string; userAgent: string; method: string }>('hub_mcp_activity_bound', {
            principal,
            userAgent,
            method,
          });
      sql.exec(
        `INSERT INTO mcp_activity (principal, auth_type, user_agent, calls, last_method, last_seen_at)
         VALUES (?, ?, ?, 1, ?, ?)
         ON CONFLICT(principal) DO UPDATE SET
           auth_type = excluded.auth_type,
           user_agent = excluded.user_agent,
           calls = mcp_activity.calls + 1,
           last_method = excluded.last_method,
           last_seen_at = excluded.last_seen_at`,
        clean.principal,
        authType,
        clean.userAgent,
        clean.method,
        now,
      );
    },
    recordMcpTurn(params) {
      store.recordMcpCall(params);
      // Go bounds these as it writes them, so that listing the tools takes no further call.
      if (params.event) insert([params.event]);
    },
    listMcpClients() {
      return sql
        .exec<{
          principal: string;
          auth_type: 'oauth' | 'bearer_token' | 'caller_key';
          user_agent: string;
          calls: number;
          last_method: string;
          last_seen_at: number;
        }>('SELECT principal, auth_type, user_agent, calls, last_method, last_seen_at FROM mcp_activity ORDER BY last_seen_at DESC LIMIT 50')
        .toArray()
        .map((r) => ({
          principal: r.principal,
          authType: r.auth_type,
          userAgent: r.user_agent,
          calls: r.calls,
          lastMethod: r.last_method,
          lastSeenAt: r.last_seen_at,
        }));
    },
  };
  return store;
}

/** The fields of a result that the log has. */
const LOGGED_FIELDS = ['id', 'url', 'kind', 'status', 'outcome', 'problem', 'bytes', 'durationMs', 'blockedTrackers', 'timing', 'trace'];

/** The entries for a node's reply to a fetch call, written in Go (internal/hubevent). */
export function replyEvents(call: { source: string; target: string; via: string; httpStatus: number }, replyText: string): HubEventInput[] {
  let results: unknown[] = [];
  try {
    const parsed = JSON.parse(replyText) as { results?: unknown } | null;
    if (Array.isArray(parsed?.results)) results = parsed.results;
  } catch {
    // An error page: the entry says only what the call came back with.
  }
  const logged = results.map((result) => {
    if (!result || typeof result !== 'object') return {};
    const rec = result as Record<string, unknown>;
    return Object.fromEntries(LOGGED_FIELDS.map((field) => [field, rec[field] ?? undefined]));
  });
  try {
    return callCoreWasm<{ events: HubEventInput[] }>('reply_events', { ...call, results: logged }).events ?? [];
  } catch {
    return callCoreWasm<{ events: HubEventInput[] }>('reply_events', { ...call, results: [] }).events ?? [];
  }
}
