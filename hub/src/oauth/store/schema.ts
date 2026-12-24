/** The OAuth tables, their column upgrades, and the user checks that the store's parts share. */
import type { GitHubAuthEnv } from '../../github-auth';
import { signInSettings } from '../../github-auth';
import { callCoreWasm } from '../../wasm-bridge';
import { callerAuthAls } from '../caller-context';
import type { SqlStorageLike, UserRole } from '../types';

export const OAUTH_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id TEXT PRIMARY KEY,
    client_name TEXT NOT NULL,
    redirect_uris_json TEXT NOT NULL,
    token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none',
    client_secret_hash TEXT,
    created_at INTEGER NOT NULL
  );
  CREATE TABLE IF NOT EXISTS oauth_codes (
    code_hash TEXT PRIMARY KEY,
    client_id TEXT NOT NULL,
    client_name TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    scopes_json TEXT NOT NULL,
    resource TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT 'owner',
    user_role TEXT NOT NULL DEFAULT 'owner',
    expires_at INTEGER NOT NULL
  );
  CREATE TABLE IF NOT EXISTS oauth_tokens (
    token_hash TEXT PRIMARY KEY,
    grant_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    client_id TEXT NOT NULL,
    client_name TEXT NOT NULL,
    scopes_json TEXT NOT NULL,
    resource TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT 'owner',
    user_role TEXT NOT NULL DEFAULT 'owner',
    used_at INTEGER,
    rotation_counter INTEGER NOT NULL DEFAULT 0,
    prev_access_hash TEXT,
    prev_access_expires_at INTEGER,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
  );
  CREATE TABLE IF NOT EXISTS oauth_grant_rate_limits (
    grant_id TEXT PRIMARY KEY,
    count INTEGER NOT NULL,
    reset_at INTEGER NOT NULL
  );
  CREATE TABLE IF NOT EXISTS users (
    user_id TEXT PRIMARY KEY,
    github_id TEXT,
    github_login TEXT NOT NULL,
    avatar_url TEXT,
    role TEXT NOT NULL DEFAULT 'member',
    promoted_by_owner_id TEXT,
    session_epoch INTEGER NOT NULL DEFAULT 1,
    disabled INTEGER NOT NULL DEFAULT 0,
    admitted_via TEXT,
    admitted_org TEXT,
    encrypted_gh_token TEXT,
    org_verified_at INTEGER,
    created_at INTEGER NOT NULL,
    last_login_at INTEGER NOT NULL
  );
  CREATE TABLE IF NOT EXISTS auth_failures (
    bucket TEXT PRIMARY KEY,
    count INTEGER NOT NULL,
    reset_at INTEGER NOT NULL
  );
  CREATE TABLE IF NOT EXISTS admin_revocations (
    key TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL
  );
`;

export function normalizeRoleForUser(userId: string, rawRole?: string | null): UserRole {
  if (rawRole === 'owner') return 'owner';
  if (rawRole === 'member') return 'member';
  return userId === 'owner' ? 'owner' : 'member';
}

/** Coerces a dynamically-typed SQLite cell into a strict string for Go WASM JSON unmarshaling. */
export function sqlStr(v: unknown): string {
  return v == null ? '' : String(v);
}

/** Coerces a dynamically-typed SQLite numeric cell or JS timestamp into a finite integer for Go int64 fields. */
export function sqlInt(v: unknown, fallback = 0): number {
  if (typeof v === 'number' && Number.isFinite(v)) return Math.trunc(v);
  if (typeof v === 'bigint') return Number(v);
  if (typeof v === 'string' && v.trim() !== '') {
    const n = Number(v);
    if (Number.isFinite(n)) return Math.trunc(n);
  }
  return fallback;
}

/** Coerces a nullable SQLite integer column into an integer or null for Go *int64 fields. */
export function sqlOptInt(v: unknown): number | null {
  return v == null || v === '' ? null : sqlInt(v, 0);
}

export interface LiveUserSqlRow {
  role?: unknown;
  admitted_via?: unknown;
  github_id?: unknown;
  github_login?: unknown;
  promoted_by_owner_id?: unknown;
}

/** Normalizes a partial users SQLite row into the exact camelCase/typed shape expected by Go hubrules.User. */
export function normalizeLiveUserRow(userId: string, r: LiveUserSqlRow | undefined) {
  if (!r) return null;
  const promotedBy = sqlStr(r.promoted_by_owner_id);
  return {
    userId,
    role: sqlStr(r.role),
    admittedVia: sqlStr(r.admitted_via),
    githubId: sqlStr(r.github_id),
    githubLogin: sqlStr(r.github_login),
    ...(promotedBy ? { promotedByOwnerId: promotedBy } : {}),
  };
}

/** What every part of the store works with. */
export interface OAuthDb {
  sql: SqlStorageLike;
  /** Returns the active request's GitHub auth env, falling back to the Durable Object env when called over DO RPC. */
  getGitHubAuthEnv: () => GitHubAuthEnv | undefined;
  /** Creates the tables and adds missing columns, once; a no-op after it has succeeded. */
  ensureMultiUserColumns: () => void;
  /** Turns owners that the pinned founder did not approve back into members; returns how many. */
  demoteUnapprovedOwnersSqlite: (explicitPinnedOwnerId?: string | null) => number;
}

/** Opens the store's database: upgrades the schema and demotes unapproved owners before anything is read. */
export function openOAuthDb(sql: SqlStorageLike, defaultGitHubAuthEnv?: GitHubAuthEnv): OAuthDb {
  const getGitHubAuthEnv = (): GitHubAuthEnv | undefined => callerAuthAls.getStore()?.githubAuthEnv ?? defaultGitHubAuthEnv;
  let multiUserMigrated = false;
  const ensureMultiUserColumns = () => {
    if (multiUserMigrated) return;
    try {
      sql.exec(OAUTH_SQLITE_SCHEMA);
      const readExistingCols = (tbl: string): Set<string> => {
        try {
          const rows = sql.exec<{ name?: string }>(`PRAGMA table_info(${tbl})`).toArray();
          return new Set(rows.map((r) => (typeof r?.name === 'string' ? r.name : '')).filter(Boolean));
        } catch {
          return new Set();
        }
      };
      const existingByTable: Record<string, Set<string>> = {
        oauth_clients: readExistingCols('oauth_clients'),
        oauth_codes: readExistingCols('oauth_codes'),
        oauth_tokens: readExistingCols('oauth_tokens'),
        users: readExistingCols('users'),
      };
      const alterSpecs: Array<{ table: 'oauth_clients' | 'oauth_codes' | 'oauth_tokens' | 'users'; col: string; ddl: string }> = [
        { table: 'oauth_clients', col: 'token_endpoint_auth_method', ddl: "ALTER TABLE oauth_clients ADD COLUMN token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none'" },
        { table: 'oauth_clients', col: 'client_secret_hash', ddl: 'ALTER TABLE oauth_clients ADD COLUMN client_secret_hash TEXT' },
        { table: 'oauth_codes', col: 'user_id', ddl: "ALTER TABLE oauth_codes ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_codes', col: 'user_role', ddl: "ALTER TABLE oauth_codes ADD COLUMN user_role TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_tokens', col: 'user_id', ddl: "ALTER TABLE oauth_tokens ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_tokens', col: 'user_role', ddl: "ALTER TABLE oauth_tokens ADD COLUMN user_role TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_tokens', col: 'used_at', ddl: 'ALTER TABLE oauth_tokens ADD COLUMN used_at INTEGER' },
        { table: 'oauth_tokens', col: 'rotation_counter', ddl: 'ALTER TABLE oauth_tokens ADD COLUMN rotation_counter INTEGER NOT NULL DEFAULT 0' },
        { table: 'oauth_tokens', col: 'prev_access_hash', ddl: 'ALTER TABLE oauth_tokens ADD COLUMN prev_access_hash TEXT' },
        { table: 'oauth_tokens', col: 'prev_access_expires_at', ddl: 'ALTER TABLE oauth_tokens ADD COLUMN prev_access_expires_at INTEGER' },
        { table: 'users', col: 'promoted_by_owner_id', ddl: 'ALTER TABLE users ADD COLUMN promoted_by_owner_id TEXT' },
        { table: 'users', col: 'session_epoch', ddl: 'ALTER TABLE users ADD COLUMN session_epoch INTEGER NOT NULL DEFAULT 1' },
        { table: 'users', col: 'disabled', ddl: 'ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0' },
        { table: 'users', col: 'admitted_via', ddl: 'ALTER TABLE users ADD COLUMN admitted_via TEXT' },
        { table: 'users', col: 'admitted_org', ddl: 'ALTER TABLE users ADD COLUMN admitted_org TEXT' },
        { table: 'users', col: 'encrypted_gh_token', ddl: 'ALTER TABLE users ADD COLUMN encrypted_gh_token TEXT' },
        { table: 'users', col: 'org_verified_at', ddl: 'ALTER TABLE users ADD COLUMN org_verified_at INTEGER' },
      ];
      for (const spec of alterSpecs) {
        if (existingByTable[spec.table]?.has(spec.col)) continue;
        try {
          sql.exec(spec.ddl);
        } catch {
          // Column already exists
        }
      }
      sql.exec('SELECT token_endpoint_auth_method, client_secret_hash FROM oauth_clients LIMIT 1');
      sql.exec('SELECT user_id, prev_access_hash, prev_access_expires_at FROM oauth_tokens LIMIT 1');
      // Purge any corrupted/pre-lineage refresh or access rows missing a valid non-empty grant_id on upgrade.
      sql.exec("DELETE FROM oauth_tokens WHERE grant_id IS NULL OR TRIM(grant_id) = ''");
      sql.exec(
        'SELECT promoted_by_owner_id, session_epoch, disabled, admitted_via, admitted_org, encrypted_gh_token, org_verified_at FROM users LIMIT 1',
      );
      multiUserMigrated = true;
    } catch {
      // Schema not yet initialized; will run on first query
    }
  };
  const demoteUnapprovedOwnersSqlite = (explicitPinnedOwnerId?: string | null): number => {
    ensureMultiUserColumns();
    const env = getGitHubAuthEnv();
    const pinnedOwnerId = explicitPinnedOwnerId?.trim() || (env?.GITHUB_OWNER_ID ? signInSettings(env).ownerId : '');
    if (!pinnedOwnerId) return 0;
    const staleOwners = sql
      .exec<{ user_id: string; github_id: string | null; role: string; promoted_by_owner_id?: string | null; session_epoch?: number }>(
        `SELECT user_id, github_id, role, promoted_by_owner_id, session_epoch FROM users
          WHERE user_id != 'owner'
            AND role = 'owner'
            AND COALESCE(github_id, '') != ?
            AND COALESCE(promoted_by_owner_id, '') NOT IN (?, 'owner')`,
        pinnedOwnerId,
        pinnedOwnerId,
      )
      .toArray();
    if (staleOwners.length === 0) return 0;
    const { demoted } = callCoreWasm<{ demoted: Array<{ userId: string; role: string; sessionEpoch: number }> }>(
      'demote_unapproved_owners',
      {
        pinnedOwnerId,
        owners: staleOwners.map((r) => ({
          userId: sqlStr(r.user_id),
          githubId: sqlStr(r.github_id),
          role: sqlStr(r.role),
          promotedByOwnerId: sqlStr(r.promoted_by_owner_id),
          sessionEpoch: sqlInt(r.session_epoch, 1),
        })),
      },
    );
    for (const u of demoted ?? []) {
      sql.exec('UPDATE users SET role = ?, promoted_by_owner_id = NULL, session_epoch = ? WHERE user_id = ?', u.role, u.sessionEpoch, u.userId);
      sql.exec('UPDATE oauth_tokens SET user_role = ? WHERE user_id = ?', u.role, u.userId);
      sql.exec('UPDATE oauth_codes SET user_role = ? WHERE user_id = ?', u.role, u.userId);
    }
    return demoted?.length ?? 0;
  };
  ensureMultiUserColumns();
  demoteUnapprovedOwnersSqlite();

  return { sql, getGitHubAuthEnv, ensureMultiUserColumns, demoteUnapprovedOwnersSqlite };
}
