/** The OAuth tables, their column upgrades, and the two user checks that the store's parts share. */
import { settingsForRules, signInSettings } from '../../github-auth';
import { callCoreWasm } from '../../wasm-bridge';
import { callerAuthAls } from '../caller-context';
import type { UserQuota } from '../rules';
import type { SqlStorageLike, UserRole } from '../types';

export const OAUTH_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id TEXT PRIMARY KEY,
    client_name TEXT NOT NULL,
    redirect_uris_json TEXT NOT NULL,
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

/** What every part of the store works with. */
export interface OAuthDb {
  sql: SqlStorageLike;
  /** Creates the tables and adds missing columns, once; a no-op after it has succeeded. */
  ensureMultiUserColumns: () => void;
  /** How much of the storage the user may fill. */
  quotaFor: (userId: string) => UserQuota;
  /** Turns owners that the pinned founder did not approve back into members; returns how many. */
  demoteUnapprovedOwnersSqlite: (explicitPinnedOwnerId?: string | null) => number;
}

/** Opens the store's database: upgrades the schema and demotes unapproved owners before anything is read. */
export function openOAuthDb(sql: SqlStorageLike): OAuthDb {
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
        oauth_codes: readExistingCols('oauth_codes'),
        oauth_tokens: readExistingCols('oauth_tokens'),
        users: readExistingCols('users'),
      };
      const alterSpecs: Array<{ table: 'oauth_codes' | 'oauth_tokens' | 'users'; col: string; ddl: string }> = [
        { table: 'oauth_codes', col: 'user_id', ddl: "ALTER TABLE oauth_codes ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_codes', col: 'user_role', ddl: "ALTER TABLE oauth_codes ADD COLUMN user_role TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_tokens', col: 'user_id', ddl: "ALTER TABLE oauth_tokens ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_tokens', col: 'user_role', ddl: "ALTER TABLE oauth_tokens ADD COLUMN user_role TEXT NOT NULL DEFAULT 'owner'" },
        { table: 'oauth_tokens', col: 'used_at', ddl: 'ALTER TABLE oauth_tokens ADD COLUMN used_at INTEGER' },
        { table: 'oauth_tokens', col: 'rotation_counter', ddl: 'ALTER TABLE oauth_tokens ADD COLUMN rotation_counter INTEGER NOT NULL DEFAULT 0' },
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
      sql.exec('SELECT user_id FROM oauth_tokens LIMIT 1');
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
  const quotaFor = (userId: string): UserQuota => {
    const row = sql
      .exec<{ role?: string | null; admitted_via?: string | null; github_id?: string | null; github_login?: string | null }>(
        'SELECT role, admitted_via, github_id, github_login FROM users WHERE user_id = ? AND COALESCE(disabled, 0) = 0 LIMIT 1',
        userId,
      )
      .toArray()[0];
    const user = row && { userId, role: row.role, admittedVia: row.admitted_via, githubId: row.github_id, githubLogin: row.github_login };
    return callCoreWasm('user_quota', { settings: settingsForRules(callerAuthAls.getStore()?.githubAuthEnv), userId, user });
  };
  const demoteUnapprovedOwnersSqlite = (explicitPinnedOwnerId?: string | null): number => {
    ensureMultiUserColumns();
    const env = callerAuthAls.getStore()?.githubAuthEnv;
    const pinnedOwnerId = explicitPinnedOwnerId?.trim() || (env?.GITHUB_OWNER_ID ? signInSettings(env).ownerId : '');
    if (!pinnedOwnerId) return 0;
    const staleOwners = sql
      .exec<{ user_id: string }>(
        `SELECT user_id FROM users
          WHERE user_id != 'owner'
            AND role = 'owner'
            AND COALESCE(github_id, '') != ?
            AND COALESCE(promoted_by_owner_id, '') NOT IN (?, 'owner')`,
        pinnedOwnerId,
        pinnedOwnerId,
      )
      .toArray();
    if (staleOwners.length === 0) return 0;
    sql.exec(
      `UPDATE users
          SET role = 'member',
              promoted_by_owner_id = NULL,
              session_epoch = COALESCE(session_epoch, 1) + 1
        WHERE user_id != 'owner'
          AND role = 'owner'
          AND COALESCE(github_id, '') != ?
          AND COALESCE(promoted_by_owner_id, '') NOT IN (?, 'owner')`,
      pinnedOwnerId,
      pinnedOwnerId,
    );
    for (const row of staleOwners) {
      sql.exec("UPDATE oauth_tokens SET user_role = 'member' WHERE user_id = ?", row.user_id);
      sql.exec("UPDATE oauth_codes SET user_role = 'member' WHERE user_id = ?", row.user_id);
    }
    return staleOwners.length;
  };
  ensureMultiUserColumns();
  demoteUnapprovedOwnersSqlite();

  return { sql, ensureMultiUserColumns, quotaFor, demoteUnapprovedOwnersSqlite };
}
