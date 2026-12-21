/** Stored `/v1/agent` runs: in memory for this isolate, in D1 for the others. */
import { callCoreWasm } from './wasm-bridge';

type AgentStatus = 'queued' | 'processing' | 'completed' | 'failed' | 'cancelled';

export interface AgentTraceSpan {
  sequence: number;
  spanId: string;
  kind: 'router' | 'tool_call' | 'llm_turn' | 'synthesis' | 'budget' | 'error';
  name: string;
  status: 'ok' | 'error' | 'skipped';
  startedAt: number;
  durationMs: number;
  input?: Record<string, unknown>;
  outputPreview?: unknown;
}

/** `agentloop.AgentRunRecord`. */
export interface AgentRunRecord {
  id: string;
  userId?: string;
  threadId: string;
  status: AgentStatus;
  stopReason?: 'completed' | 'budget_reached' | 'cancelled' | 'failed';
  prompt: string;
  urls: string[];
  strictConstrainToURLs: boolean;
  effort: 'low' | 'medium' | 'high';
  maxSteps: number;
  maxPages: number;
  stepsUsed: number;
  pagesRead: number;
  partial?: boolean;
  partialSchemaValid?: boolean;
  schemaValid?: boolean;
  zeroDataRetention: boolean;
  visibility?: 'public' | 'private';
  routedMcps?: string[];
  llmUsed: boolean;
  llmInfo?: Record<string, unknown>;
  routedAdapters: string[];
  sources: Array<{ url: string; title?: string; via?: string; extractorId?: string }>;
  data?: unknown;
  markdown?: string;
  error?: string;
  createdAt: number;
  updatedAt: number;
  finishedAt?: number;
  expiresAt: number;
  trace: AgentTraceSpan[];
  threadMemory?: string;
  /** Set only on artifact questions (`agent-artifact.ts`). */
  artifactId?: string;
  artifactChars?: number;
  outputTokens?: number;
  citations?: Array<{ quote: string; offset: number; line?: number }>;
  citationsDropped?: number;
}

const MAX_IN_MEMORY_AGENT_RUNS = 256;
const inMemoryAgentRuns = new Map<string, AgentRunRecord>();
const cancelledAgentIds = new Set<string>();
const migratedAgentDbs = new WeakSet<D1Database>();

export function formatPublicAgentResponse(record: AgentRunRecord, includeTrace = false): Record<string, unknown> {
  return callCoreWasm<{ out: Record<string, unknown> }>('agent_format_response', {
    record,
    hasData: record.data !== undefined,
    includeTrace,
  }).out;
}

async function ensureAgentRunsTable(metaDb: D1Database): Promise<void> {
  await metaDb
    .prepare(
      `CREATE TABLE IF NOT EXISTS agent_runs (
         id TEXT PRIMARY KEY,
         user_id TEXT NOT NULL DEFAULT 'owner',
         thread_id TEXT NOT NULL,
         status TEXT NOT NULL,
         record_json TEXT NOT NULL,
         created_at INTEGER NOT NULL,
         updated_at INTEGER NOT NULL,
         expires_at INTEGER NOT NULL
       )`,
    )
    .run()
    .catch(() => undefined);
  if (migratedAgentDbs.has(metaDb)) return;
  migratedAgentDbs.add(metaDb);
  const cols = await metaDb
    .prepare('PRAGMA table_info(agent_runs)')
    .all<{ name?: string }>()
    .catch(() => null);
  if (!Array.isArray(cols?.results) || !cols.results.some((c) => c?.name === 'user_id')) {
    await metaDb
      .prepare("ALTER TABLE agent_runs ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'")
      .run()
      .catch(() => undefined);
  }
}

/** Stores a run, unless its caller asked for nothing to be kept. */
export async function persistAgentRun(record: AgentRunRecord, metaDb?: D1Database): Promise<void> {
  if (record.zeroDataRetention) return;
  if (inMemoryAgentRuns.size >= MAX_IN_MEMORY_AGENT_RUNS && !inMemoryAgentRuns.has(record.id)) {
    const oldest = inMemoryAgentRuns.keys().next().value;
    if (oldest) inMemoryAgentRuns.delete(oldest);
  }
  inMemoryAgentRuns.set(record.id, record);
  if (!metaDb) return;
  await ensureAgentRunsTable(metaDb);
  await metaDb
    .prepare(
      `INSERT OR REPLACE INTO agent_runs (id, thread_id, status, record_json, created_at, updated_at, expires_at, user_id)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
    )
    .bind(
      record.id,
      record.threadId,
      record.status,
      JSON.stringify(record),
      record.createdAt,
      record.updatedAt,
      record.expiresAt,
      record.userId ?? 'owner',
    )
    .run()
    .catch((err: unknown) => {
      console.warn(JSON.stringify({ msg: 'edgefetch.agent_run_not_stored', error: err instanceof Error ? err.message : String(err) }));
    });
}

export async function loadAgentRun(agentId: string, metaDb?: D1Database, callerUserId?: string): Promise<AgentRunRecord | null> {
  const readable = (rec: AgentRunRecord): AgentRunRecord | null => {
    const { mayRead } = callCoreWasm<{ mayRead: boolean }>('agent_run_access', {
      owner: rec.userId, visibility: rec.visibility, caller: callerUserId ?? null,
    });
    return mayRead ? rec : null;
  };
  const now = Date.now();
  const mem = inMemoryAgentRuns.get(agentId);
  if (mem && mem.expiresAt > now) return readable(mem);
  inMemoryAgentRuns.delete(agentId);
  if (!metaDb) return null;
  await ensureAgentRunsTable(metaDb);
  const row = await metaDb
    .prepare('SELECT record_json, expires_at FROM agent_runs WHERE id = ? LIMIT 1')
    .bind(agentId)
    .first<{ record_json: string; expires_at: number }>()
    .catch(() => null);
  if (!row || row.expires_at <= now) return null;
  let parsed: AgentRunRecord;
  try {
    parsed = JSON.parse(row.record_json) as AgentRunRecord;
  } catch {
    return null;
  }
  if (!readable(parsed)) return null;
  inMemoryAgentRuns.set(agentId, parsed);
  return parsed;
}

export async function cancelAgentRun(
  agentId: string,
  metaDb?: D1Database,
  callerUserId?: string,
): Promise<{ ok: boolean; status: number; visibility?: 'private' }> {
  const existing = await loadAgentRun(agentId, metaDb, callerUserId);
  if (!existing) return { ok: false, status: 404 };
  if (existing.status === 'queued' || existing.status === 'processing') {
    stopAgentRun(agentId);
    existing.status = 'cancelled';
    existing.stopReason = 'cancelled';
    existing.updatedAt = Date.now();
    existing.finishedAt = existing.updatedAt;
    await persistAgentRun(existing, metaDb);
  }
  return { ok: true, status: 200, ...(existing.visibility === 'private' ? { visibility: 'private' as const } : {}) };
}

/** Ends a run of this isolate at its next step. */
export function stopAgentRun(agentId: string): void {
  cancelledAgentIds.add(agentId);
}

export function isAgentRunStopped(record: AgentRunRecord): boolean {
  return cancelledAgentIds.has(record.id) || record.status === 'cancelled';
}

export function forgetAgentRunStop(agentId: string): void {
  cancelledAgentIds.delete(agentId);
}
