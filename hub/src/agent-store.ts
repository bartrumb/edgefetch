/** Stored `/v1/agent` runs: in memory for this isolate, in D1 for the others. */
import { ensureTable } from './d1-schema';
import { askOnce } from './oauth/rules';
import { SizeCappedCache } from './size-capped-cache';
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
  candidateAdapters?: string[];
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
  /** Set only on artifact questions (`agentloop.Question`). */
  artifactId?: string;
  artifactChars?: number;
  outputTokens?: number;
  citations?: Array<{ quote: string; offset: number; line?: number }>;
  citationsDropped?: number;
}

const MAX_IN_MEMORY_AGENT_RUNS = 256;
const MAX_CANCELLED_AGENT_IDS = 512;
const inMemoryAgentRuns = new Map<string, AgentRunRecord>();
const cancelledAgentIds = new SizeCappedCache<true>(MAX_CANCELLED_AGENT_IDS);

export function formatAgentReply(
  record: AgentRunRecord,
  includeTrace = false,
): { out: Record<string, unknown>; httpStatus: number; webhookEvent: 'agent.completed' | 'agent.cancelled' | 'agent.failed' } {
  return callCoreWasm<{
    out: Record<string, unknown>;
    httpStatus: number;
    webhookEvent: 'agent.completed' | 'agent.cancelled' | 'agent.failed';
  }>('agent_format_response', {
    record,
    hasData: record.data !== undefined,
    includeTrace,
  });
}

export function formatPublicAgentResponse(record: AgentRunRecord, includeTrace = false): Record<string, unknown> {
  return formatAgentReply(record, includeTrace).out;
}

const agentRunsTable = (db: D1Database) =>
  ensureTable(db, 'agent_runs', {
    create: `CREATE TABLE IF NOT EXISTS agent_runs (
         id TEXT PRIMARY KEY,
         user_id TEXT NOT NULL DEFAULT 'owner',
         thread_id TEXT NOT NULL,
         status TEXT NOT NULL,
         record_json TEXT NOT NULL,
         created_at INTEGER NOT NULL,
         updated_at INTEGER NOT NULL,
         expires_at INTEGER NOT NULL
       )`,
    columns: [{ column: 'user_id', alterSql: "ALTER TABLE agent_runs ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" }],
  });

const isGoingOn = (status: AgentStatus): boolean => askOnce<{ active: boolean }>('agent_status', { status }).active;

function keepInMemory(record: AgentRunRecord): void {
  if (inMemoryAgentRuns.size >= MAX_IN_MEMORY_AGENT_RUNS && !inMemoryAgentRuns.has(record.id)) {
    const oldest = inMemoryAgentRuns.keys().next().value;
    if (oldest) inMemoryAgentRuns.delete(oldest);
  }
  inMemoryAgentRuns.set(record.id, record);
}

/**
 * Stores a run, unless its caller asked for nothing to be kept. Another Worker instance may have ended it meanwhile, most
 * likely by cancelling it. Then that stays as it is, and the run ends here too.
 */
export async function persistAgentRun(record: AgentRunRecord, metaDb?: D1Database): Promise<void> {
  if (record.zeroDataRetention) return;
  if (!metaDb) {
    keepInMemory(record);
    return;
  }
  await agentRunsTable(metaDb);
  const written = await metaDb
    .prepare(
      `INSERT INTO agent_runs (id, thread_id, status, record_json, created_at, updated_at, expires_at, user_id)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT (id) DO UPDATE SET status = excluded.status, record_json = excluded.record_json, updated_at = excluded.updated_at
       WHERE agent_runs.status IN ('queued', 'processing') OR agent_runs.status = excluded.status`,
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
      return null;
    });
  if (written?.meta?.changes === 0) {
    inMemoryAgentRuns.delete(record.id);
    stopAgentRun(record.id);
    // Sync terminal status from D1 (most commonly `cancelled` by another isolate) so callers do not fire completion webhooks.
    const existing = await metaDb
      .prepare('SELECT status FROM agent_runs WHERE id = ? LIMIT 1')
      .bind(record.id)
      .first<{ status: string }>()
      .catch(() => null);
    if (!existing || existing.status === 'cancelled') {
      record.status = 'cancelled';
      record.stopReason = 'cancelled';
    }
    return;
  }
  if (!isGoingOn(record.status)) keepInMemory(record);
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
  if (mem && mem.expiresAt > now && (!metaDb || !isGoingOn(mem.status))) return readable(mem);
  inMemoryAgentRuns.delete(agentId);
  if (!metaDb) return null;
  await agentRunsTable(metaDb);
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
  // One that goes on does so in another Worker instance, which only D1 has news of.
  if (!isGoingOn(parsed.status)) keepInMemory(parsed);
  return parsed;
}

export async function cancelAgentRun(
  agentId: string,
  metaDb?: D1Database,
  callerUserId?: string,
): Promise<{ ok: boolean; status: number; runStatus?: string; visibility?: 'private' }> {
  const existing = await loadAgentRun(agentId, metaDb, callerUserId);
  const { mutated, patch, reply } = callCoreWasm<{
    mutated: boolean;
    patch?: Partial<Pick<AgentRunRecord, 'status' | 'stopReason' | 'updatedAt' | 'finishedAt'>>;
    reply: { ok: boolean; status: number; runStatus?: string; visibility?: 'private' };
  }>('agent_cancel', {
    found: Boolean(existing),
    status: existing?.status ?? '',
    visibility: existing?.visibility ?? '',
    nowMs: Date.now(),
  });
  if (mutated && patch && existing) {
    stopAgentRun(agentId);
    Object.assign(existing, patch);
    await persistAgentRun(existing, metaDb);
  }
  return reply;
}

/** Ends a run of this isolate at its next step. */
export function stopAgentRun(agentId: string): void {
  cancelledAgentIds.set(agentId, true);
}

export function isAgentRunStopped(record: AgentRunRecord): boolean {
  return cancelledAgentIds.get(record.id) === true || record.status === 'cancelled';
}

export function forgetAgentRunStop(agentId: string): void {
  cancelledAgentIds.delete(agentId);
}
