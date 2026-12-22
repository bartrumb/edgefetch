/** SQLite storage for MCP connectors and for sign-ins that are under way. One Durable Object holds it for the hub. */
import {
  type McpVaultStore,
  type PendingMcpOAuthStateRow,
  type StoredMcpServerRow,
} from './mcp-vault';
import type { SqlStorageLike } from './oauth';
import { callCoreWasm, WasmInputBudgetExceededError } from './wasm-bridge';

export const MCP_VAULT_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS user_mcp_servers (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT 'owner',
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    remote_url TEXT NOT NULL,
    remote_origin TEXT NOT NULL,
    transport TEXT NOT NULL DEFAULT 'streamable-http',
    auth_type TEXT NOT NULL DEFAULT 'headers',
    encrypted_credentials TEXT,
    secret_version INTEGER NOT NULL DEFAULT 1,
    auth_summary_json TEXT NOT NULL DEFAULT '{}',
    domains_json TEXT NOT NULL DEFAULT '[]',
    auto_route_scrape INTEGER NOT NULL DEFAULT 0,
    trust_tier TEXT,
    untrusted INTEGER NOT NULL DEFAULT 0,
    source TEXT,
    cached_tools_json TEXT NOT NULL DEFAULT '[]',
    tool_count INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    last_verified_at INTEGER,
    last_error TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (user_id, slug)
  );
  CREATE INDEX IF NOT EXISTS idx_user_mcp_servers_user ON user_mcp_servers(user_id);
  CREATE TABLE IF NOT EXISTS mcp_oauth_states (
    state_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT 'owner',
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    remote_url TEXT NOT NULL,
    remote_origin TEXT NOT NULL,
    transport TEXT NOT NULL,
    domains_json TEXT NOT NULL,
    auto_route_scrape INTEGER NOT NULL DEFAULT 0,
    confirmed_auth_origin TEXT,
    encrypted_pkce_blob TEXT NOT NULL,
    expires_at INTEGER NOT NULL
  );
`;

/** For databases made before the schema had these columns. */
const COLUMNS_ADDED_LATER = [
  'user_mcp_servers ADD COLUMN auto_route_scrape INTEGER NOT NULL DEFAULT 0',
  'user_mcp_servers ADD COLUMN secret_version INTEGER NOT NULL DEFAULT 1',
  'user_mcp_servers ADD COLUMN trust_tier TEXT',
  'user_mcp_servers ADD COLUMN untrusted INTEGER NOT NULL DEFAULT 0',
  'user_mcp_servers ADD COLUMN source TEXT',
  'mcp_oauth_states ADD COLUMN auto_route_scrape INTEGER NOT NULL DEFAULT 0',
  'mcp_oauth_states ADD COLUMN confirmed_auth_origin TEXT',
];

const rowUtf8Encoder = new TextEncoder();
const MAX_NORMALIZE_BATCH_BYTES = 2 * 1024 * 1024;
const MAX_NORMALIZE_BATCH_ROWS = 16;

function normalizeBatchWithFallback(batch: Record<string, unknown>[]): StoredMcpServerRow[] {
  try {
    return callCoreWasm<{ rows: StoredMcpServerRow[] }>('mcp_vault_normalize_rows', { rows: batch }).rows;
  } catch (err) {
    if (!(err instanceof WasmInputBudgetExceededError)) throw err;
    const out: StoredMcpServerRow[] = [];
    for (const single of batch) {
      try {
        out.push(...callCoreWasm<{ rows: StoredMcpServerRow[] }>('mcp_vault_normalize_rows', { rows: [single] }).rows);
      } catch (singleErr) {
        if (!(singleErr instanceof WasmInputBudgetExceededError)) throw singleErr;
        const trimmed = { ...single, cached_tools_json: '[]', tool_count: 0 };
        out.push(...callCoreWasm<{ rows: StoredMcpServerRow[] }>('mcp_vault_normalize_rows', { rows: [trimmed] }).rows);
      }
    }
    return out;
  }
}

function normalizeStoredRows(rawRows: Record<string, unknown>[]): StoredMcpServerRow[] {
  if (rawRows.length === 0) return [];
  const encByIndex: Array<string | null> = new Array(rawRows.length);
  const out: StoredMcpServerRow[] = [];
  let batch: Record<string, unknown>[] = [];
  let batchIndices: number[] = [];
  let batchBytes = 0;

  const flush = () => {
    if (batch.length === 0) return;
    const normalized = normalizeBatchWithFallback(batch);
    for (let j = 0; j < normalized.length; j++) {
      const idx = batchIndices[j]!;
      normalized[j]!.encryptedCredentials = encByIndex[idx] ?? null;
      out.push(normalized[j]!);
    }
    batch = [];
    batchIndices = [];
    batchBytes = 0;
  };

  for (let i = 0; i < rawRows.length; i++) {
    const r = rawRows[i]!;
    encByIndex[i] = typeof r.encrypted_credentials === 'string' && r.encrypted_credentials.length > 0 ? r.encrypted_credentials : null;
    let stripped: Record<string, unknown> = { ...r, encrypted_credentials: null };
    let rowBytes = rowUtf8Encoder.encode(JSON.stringify(stripped)).byteLength;
    if (rowBytes > MAX_NORMALIZE_BATCH_BYTES) {
      stripped = { ...stripped, cached_tools_json: '[]', tool_count: 0 };
      rowBytes = rowUtf8Encoder.encode(JSON.stringify(stripped)).byteLength;
    }
    if (batch.length >= MAX_NORMALIZE_BATCH_ROWS || (batch.length > 0 && batchBytes + rowBytes > MAX_NORMALIZE_BATCH_BYTES)) {
      flush();
    }
    batch.push(stripped);
    batchIndices.push(i);
    batchBytes += rowBytes;
  }
  flush();
  return out;
}

export function createSqliteMcpVaultStore(sql: SqlStorageLike): McpVaultStore {
  let initialized = false;
  const ensureTables = () => {
    if (initialized) return;
    for (const statement of MCP_VAULT_SQLITE_SCHEMA.split(';')) {
      if (statement.trim()) sql.exec(statement);
    }
    for (const column of COLUMNS_ADDED_LATER) {
      try {
        sql.exec(`ALTER TABLE ${column}`);
      } catch {
        // The table already has it.
      }
    }
    initialized = true;
  };

  return {
    listServers(userId) {
      ensureTables();
      const uid = userId.trim() || 'owner';
      const rawRows = sql
        .exec<Record<string, unknown>>('SELECT * FROM user_mcp_servers WHERE user_id = ? ORDER BY updated_at DESC', uid)
        .toArray();
      return normalizeStoredRows(rawRows);
    },
    getServer(userId, slugOrId) {
      ensureTables();
      const lookup = callCoreWasm<{ ok: boolean; userId: string; needle: string }>('mcp_vault_lookup', { userId, slugOrId });
      if (!lookup.ok) return null;
      const direct = sql
        .exec<Record<string, unknown>>(
          'SELECT * FROM user_mcp_servers WHERE user_id = ? AND (LOWER(slug) = ? OR LOWER(id) = ?) LIMIT 1',
          lookup.userId,
          lookup.needle,
          lookup.needle,
        )
        .toArray();
      return normalizeStoredRows(direct)[0] ?? null;
    },
    upsertServer(row) {
      ensureTables();
      const prep = callCoreWasm<{
        ok: boolean;
        error?: string;
        userId: string;
        cleanSlug: string;
        secretVersion: number;
        safeToolCount: number;
        authSummaryJson: string;
        domainsJson: string;
        cachedToolsJson: string;
        evictOffset: number;
      }>('mcp_vault_prepare_upsert', { row });
      if (!prep.ok) throw new Error(prep.error ?? 'Invalid MCP connector row');
      const { userId: uid, cleanSlug, secretVersion, safeToolCount, authSummaryJson, domainsJson, cachedToolsJson, evictOffset } = prep;
      sql.exec(
        `DELETE FROM user_mcp_servers
         WHERE user_id = ? AND slug != ? AND id IN (
           SELECT id FROM user_mcp_servers WHERE user_id = ? ORDER BY updated_at DESC LIMIT -1 OFFSET ?
         )`,
        uid,
        cleanSlug,
        uid,
        evictOffset,
      );
      sql.exec(
        `INSERT INTO user_mcp_servers (
           id, user_id, slug, name, remote_url, remote_origin, transport, auth_type,
           encrypted_credentials, secret_version, auth_summary_json, domains_json, auto_route_scrape,
           trust_tier, untrusted, source, cached_tools_json,
           tool_count, enabled, last_verified_at, last_error, created_at, updated_at
         ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(user_id, slug) DO UPDATE SET
           name = excluded.name,
           remote_url = excluded.remote_url,
           remote_origin = excluded.remote_origin,
           transport = excluded.transport,
           auth_type = excluded.auth_type,
           encrypted_credentials = excluded.encrypted_credentials,
           secret_version = excluded.secret_version,
           auth_summary_json = excluded.auth_summary_json,
           domains_json = excluded.domains_json,
           auto_route_scrape = excluded.auto_route_scrape,
           trust_tier = excluded.trust_tier,
           untrusted = excluded.untrusted,
           source = excluded.source,
           cached_tools_json = excluded.cached_tools_json,
           tool_count = excluded.tool_count,
           enabled = excluded.enabled,
           last_verified_at = excluded.last_verified_at,
           last_error = excluded.last_error,
           updated_at = excluded.updated_at`,
        row.id,
        uid,
        cleanSlug,
        row.name,
        row.remoteUrl,
        row.remoteOrigin,
        row.transport,
        row.authType,
        row.encryptedCredentials,
        secretVersion,
        authSummaryJson,
        domainsJson,
        row.autoRouteScrape ? 1 : 0,
        row.trustTier ?? null,
        row.untrusted ? 1 : 0,
        row.source ?? null,
        cachedToolsJson,
        safeToolCount,
        row.enabled ? 1 : 0,
        row.lastVerifiedAt,
        row.lastError,
        row.createdAt,
        row.updatedAt,
      );
    },
    resealServerSecret(p) {
      ensureTables();
      const uid = p.userId.trim() || 'owner';
      if (!p.expectedEncryptedCredentials || typeof p.expectedEncryptedCredentials !== 'string') {
        return false;
      }
      const updated = sql
        .exec<{ id: string }>(
          `UPDATE user_mcp_servers
              SET encrypted_credentials = ?,
                  secret_version = ?,
                  updated_at = ?
            WHERE user_id = ? AND id = ? AND encrypted_credentials = ? AND secret_version <= ?
            RETURNING id`,
          p.encryptedCredentials,
          p.secretVersion,
          p.updatedAt,
          uid,
          p.id,
          p.expectedEncryptedCredentials,
          p.secretVersion,
        )
        .toArray();
      return updated.length > 0;
    },
    deleteServer(userId, slug) {
      ensureTables();
      const uid = userId.trim() || 'owner';
      const cleanSlug = slug.trim().toLowerCase();
      const existing = sql
        .exec<{ id: string }>('SELECT id FROM user_mcp_servers WHERE user_id = ? AND slug = ? LIMIT 1', uid, cleanSlug)
        .toArray()[0];
      if (!existing) return false;
      sql.exec('DELETE FROM user_mcp_servers WHERE user_id = ? AND slug = ?', uid, cleanSlug);
      return true;
    },
    putOAuthState(row) {
      ensureTables();
      const prep = callCoreWasm<{ userId: string; domainsJson: string; evictBefore: number; evictOffset: number }>(
        'mcp_vault_oauth_state',
        { mode: 'put', userId: row.userId, domains: row.domains, expiresAt: row.expiresAt },
      );
      sql.exec('DELETE FROM mcp_oauth_states WHERE expires_at <= ?', prep.evictBefore);
      sql.exec(
        `DELETE FROM mcp_oauth_states
         WHERE user_id = ? AND state_hash IN (
           SELECT state_hash FROM mcp_oauth_states WHERE user_id = ? ORDER BY expires_at DESC LIMIT -1 OFFSET ?
         )`,
        prep.userId,
        prep.userId,
        prep.evictOffset,
      );
      sql.exec(
        `INSERT OR REPLACE INTO mcp_oauth_states (
           state_hash, user_id, slug, name, remote_url, remote_origin, transport, domains_json, auto_route_scrape, confirmed_auth_origin, encrypted_pkce_blob, expires_at
         ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        row.stateHash,
        prep.userId,
        row.slug,
        row.name,
        row.remoteUrl,
        row.remoteOrigin,
        row.transport,
        prep.domainsJson,
        row.autoRouteScrape ? 1 : 0,
        row.confirmedAuthOrigin ?? null,
        row.encryptedPkceBlob,
        row.expiresAt,
      );
    },
    consumeOAuthState(stateHash, userId, now) {
      ensureTables();
      const uid = userId.trim() || 'owner';
      const rows = sql
        .exec<Record<string, unknown>>(
          'SELECT * FROM mcp_oauth_states WHERE state_hash = ? AND user_id = ? LIMIT 1',
          stateHash,
          uid,
        )
        .toArray();
      sql.exec('DELETE FROM mcp_oauth_states WHERE (state_hash = ? AND user_id = ?) OR expires_at <= ?', stateHash, uid, now);
      const r = rows[0];
      if (!r) return null;
      return callCoreWasm<{ row: PendingMcpOAuthStateRow | null }>('mcp_vault_oauth_state', {
        mode: 'consume',
        row: r,
        nowMs: now,
      }).row;
    },
  };
}
