/** SQLite storage for MCP connectors and for sign-ins that are under way. One Durable Object holds it for the hub. */
import {
  filterSafeCachedMcpTools,
  isValidMcpConnectorSlug,
  type MaskedAuthSummary,
  MCP_OAUTH_STATE_TTL_MS,
  type McpVaultStore,
  type StoredMcpServerRow,
} from './mcp-vault';
import type { SqlStorageLike } from './oauth';

const MAX_SERVERS_PER_USER = 64;
const MAX_PENDING_SIGN_INS_PER_USER = 16;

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

/** A stored JSON column, or null when it is empty or damaged. */
function parseJson(value: unknown): unknown {
  try {
    return typeof value === 'string' && value ? JSON.parse(value) : null;
  } catch {
    return null;
  }
}

function parseDomains(value: unknown): string[] {
  const domains = parseJson(value);
  return Array.isArray(domains) ? domains.filter((d): d is string => typeof d === 'string') : [];
}

function parseStoredRow(r: Record<string, unknown>): StoredMcpServerRow {
  const authSummary = parseJson(r.auth_summary_json) as MaskedAuthSummary | null;
  const cachedTools = filterSafeCachedMcpTools(parseJson(r.cached_tools_json));
  const rawTransport = String(r.transport ?? 'streamable-http');
  const rawAuthType = String(r.auth_type ?? 'headers');
  const rawSecretVer = Number(r.secret_version ?? 1);
  return {
    id: String(r.id),
    userId: String(r.user_id ?? 'owner'),
    slug: String(r.slug),
    name: String(r.name),
    remoteUrl: String(r.remote_url),
    remoteOrigin: String(r.remote_origin),
    transport: rawTransport === 'sse' ? 'sse' : 'streamable-http',
    authType: rawAuthType === 'oauth2' ? 'oauth2' : rawAuthType === 'none' ? 'none' : 'headers',
    encryptedCredentials: typeof r.encrypted_credentials === 'string' && r.encrypted_credentials ? r.encrypted_credentials : null,
    secretVersion: Number.isInteger(rawSecretVer) && rawSecretVer >= 1 ? rawSecretVer : 1,
    authSummary: authSummary ?? { authMode: 'none', headerNames: [], maskedBadge: 'Configured' },
    domains: parseDomains(r.domains_json),
    autoRouteScrape: Number(r.auto_route_scrape ?? 0) !== 0,
    ...(typeof r.trust_tier === 'string' && r.trust_tier ? { trustTier: r.trust_tier } : {}),
    ...(Number(r.untrusted ?? 0) !== 0 ? { untrusted: true } : {}),
    ...(typeof r.source === 'string' && r.source ? { source: r.source } : {}),
    cachedTools,
    toolCount: Number(r.tool_count ?? cachedTools.length),
    enabled: Number(r.enabled ?? 1) !== 0,
    lastVerifiedAt: typeof r.last_verified_at === 'number' ? r.last_verified_at : null,
    lastError: typeof r.last_error === 'string' && r.last_error ? r.last_error : null,
    createdAt: Number(r.created_at ?? 0),
    updatedAt: Number(r.updated_at ?? 0),
  };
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
      return sql
        .exec<Record<string, unknown>>('SELECT * FROM user_mcp_servers WHERE user_id = ? ORDER BY updated_at DESC', uid)
        .toArray()
        .map(parseStoredRow);
    },
    getServer(userId, slugOrId) {
      ensureTables();
      const uid = userId.trim() || 'owner';
      const needle = slugOrId.trim().toLowerCase();
      if (!needle || needle.includes('__')) return null;
      const direct = sql
        .exec<Record<string, unknown>>(
          'SELECT * FROM user_mcp_servers WHERE user_id = ? AND (LOWER(slug) = ? OR LOWER(id) = ?) LIMIT 1',
          uid,
          needle,
          needle,
        )
        .toArray()[0];
      return direct ? parseStoredRow(direct) : null;
    },
    upsertServer(row) {
      ensureTables();
      const uid = row.userId.trim() || 'owner';
      const cleanSlug = row.slug.trim().toLowerCase();
      if (!isValidMcpConnectorSlug(cleanSlug)) {
        throw new Error(`Invalid MCP connector slug "${row.slug}": must match /^[a-z0-9][a-z0-9_-]{0,47}$/ without "__"`);
      }
      const safeTools = filterSafeCachedMcpTools(row.cachedTools);
      const safeToolCount = Array.isArray(row.cachedTools) && row.cachedTools.length > 0 ? safeTools.length : row.toolCount;
      const secretVersion =
        typeof row.secretVersion === 'number' && Number.isInteger(row.secretVersion) && row.secretVersion >= 1
          ? row.secretVersion
          : 1;
      sql.exec(
        `DELETE FROM user_mcp_servers
         WHERE user_id = ? AND slug != ? AND id IN (
           SELECT id FROM user_mcp_servers WHERE user_id = ? ORDER BY updated_at DESC LIMIT -1 OFFSET ?
         )`,
        uid,
        cleanSlug,
        uid,
        MAX_SERVERS_PER_USER - 1,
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
        JSON.stringify(row.authSummary),
        JSON.stringify(row.domains),
        row.autoRouteScrape ? 1 : 0,
        row.trustTier ?? null,
        row.untrusted ? 1 : 0,
        row.source ?? null,
        JSON.stringify(safeTools),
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
      const uid = row.userId.trim() || 'owner';
      sql.exec('DELETE FROM mcp_oauth_states WHERE expires_at <= ?', row.expiresAt - MCP_OAUTH_STATE_TTL_MS);
      sql.exec(
        `DELETE FROM mcp_oauth_states
         WHERE user_id = ? AND state_hash IN (
           SELECT state_hash FROM mcp_oauth_states WHERE user_id = ? ORDER BY expires_at DESC LIMIT -1 OFFSET ?
         )`,
        uid,
        uid,
        MAX_PENDING_SIGN_INS_PER_USER - 1,
      );
      sql.exec(
        `INSERT OR REPLACE INTO mcp_oauth_states (
           state_hash, user_id, slug, name, remote_url, remote_origin, transport, domains_json, auto_route_scrape, confirmed_auth_origin, encrypted_pkce_blob, expires_at
         ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        row.stateHash,
        uid,
        row.slug,
        row.name,
        row.remoteUrl,
        row.remoteOrigin,
        row.transport,
        JSON.stringify(row.domains),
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
      if (!r || Number(r.expires_at ?? 0) <= now) return null;
      return {
        stateHash: String(r.state_hash),
        userId: String(r.user_id ?? 'owner'),
        slug: String(r.slug),
        name: String(r.name),
        remoteUrl: String(r.remote_url),
        remoteOrigin: String(r.remote_origin),
        transport: String(r.transport) === 'sse' ? 'sse' : 'streamable-http',
        domains: parseDomains(r.domains_json),
        autoRouteScrape: Number(r.auto_route_scrape ?? 0) !== 0,
        ...(typeof r.confirmed_auth_origin === 'string' && r.confirmed_auth_origin
          ? { confirmedAuthOrigin: r.confirmed_auth_origin }
          : {}),
        encryptedPkceBlob: String(r.encrypted_pkce_blob),
        expiresAt: Number(r.expires_at),
      };
    },
  };
}
