/** Hub user accounts. What a change makes of a stored user is in Go (`internal/hubrules/userwrite.go`). */
import { callCoreWasm } from '../../wasm-bridge';
import { oauthLimits } from '../rules';
import type { HubUserRecord, OAuthStore, UserAdmissionMethod } from '../types';
import { normalizeRoleForUser, type OAuthDb, sqlInt, sqlOptInt, sqlStr } from './schema';

interface UserRow {
  user_id: string;
  github_id: string | null;
  github_login: string;
  avatar_url: string | null;
  role: string;
  promoted_by_owner_id?: string | null;
  session_epoch?: number;
  disabled?: number;
  admitted_via?: string | null;
  admitted_org?: string | null;
  encrypted_gh_token?: string | null;
  org_verified_at?: number | null;
  created_at: number;
  last_login_at: number;
}

interface TokenCounts {
  total_rows: number;
  active_rows: number;
  used_rows: number;
  grant_count: number;
}

function userFromRow(r: UserRow, counts?: TokenCounts): HubUserRecord {
  const stored = Number(counts?.total_rows ?? 0);
  const admissions = oauthLimits().admissionMethods;
  const userId = sqlStr(r.user_id);
  const githubId = sqlStr(r.github_id);
  const avatarUrl = sqlStr(r.avatar_url);
  const promotedBy = sqlStr(r.promoted_by_owner_id);
  const admittedVia = sqlStr(r.admitted_via);
  const admittedOrg = sqlStr(r.admitted_org);
  const encryptedGhToken = sqlStr(r.encrypted_gh_token);
  const orgVerifiedAt = sqlOptInt(r.org_verified_at);
  return {
    userId,
    ...(githubId ? { githubId } : {}),
    githubLogin: sqlStr(r.github_login),
    ...(avatarUrl ? { avatarUrl } : {}),
    role: normalizeRoleForUser(userId, sqlStr(r.role)),
    ...(promotedBy ? { promotedByOwnerId: promotedBy } : {}),
    sessionEpoch: Math.max(sqlInt(r.session_epoch, 1), 1),
    disabled: sqlInt(r.disabled, 0) !== 0,
    ...(admittedVia && admissions.includes(admittedVia) ? { admittedVia: admittedVia as UserAdmissionMethod } : {}),
    ...(admittedOrg ? { admittedOrg } : {}),
    ...(encryptedGhToken ? { encryptedGhToken } : {}),
    ...(orgVerifiedAt !== null ? { orgVerifiedAt } : {}),
    createdAt: sqlInt(r.created_at),
    lastLoginAt: sqlInt(r.last_login_at),
    tokenCount: stored,
    storedTokenCount: stored,
    activeTokenCount: Number(counts?.active_rows ?? 0),
    usedTokenCount: Number(counts?.used_rows ?? 0),
    grantCount: Number(counts?.grant_count ?? 0),
  };
}

const USER_COLUMNS = [
  'user_id', 'github_id', 'github_login', 'avatar_url', 'role', 'promoted_by_owner_id', 'session_epoch', 'disabled',
  'admitted_via', 'admitted_org', 'encrypted_gh_token', 'org_verified_at', 'created_at', 'last_login_at',
]; // prettier-ignore

/** Writes the whole row, here and in the copy in D1. */
export const USER_UPSERT_SQL = `INSERT INTO users (${USER_COLUMNS.join(', ')}) VALUES (${USER_COLUMNS.map(() => '?').join(', ')})
  ON CONFLICT(user_id) DO UPDATE SET ${USER_COLUMNS.filter((c) => c !== 'user_id' && c !== 'created_at')
    .map((c) => `${c} = excluded.${c}`)
    .join(', ')}`;

export function userValues(u: HubUserRecord): Array<string | number | null> {
  return [
    u.userId,
    u.githubId || null,
    u.githubLogin || u.userId,
    u.avatarUrl || null,
    u.role,
    u.promotedByOwnerId || null,
    u.sessionEpoch ?? 1,
    u.disabled ? 1 : 0,
    u.admittedVia || null,
    u.admittedOrg || null,
    u.encryptedGhToken || null,
    u.orgVerifiedAt ?? null,
    u.createdAt,
    u.lastLoginAt,
  ];
}

interface WrittenUser {
  /** Null if the change does not apply to the user as they are now. */
  user: HubUserRecord | null;
  reason?: HubUserRecord['disableFailedReason'];
  endAccess?: boolean;
  syncRole?: boolean;
  aborted?: HubUserRecord;
  evicted?: HubUserRecord[];
}

export function userMethods(db: OAuthDb): Pick<
  OAuthStore,
  | 'upsertUser'
  | 'getUser'
  | 'listUsers'
  | 'enforcePinnedFounderOwners'
> {
  const { ensureMultiUserColumns, demoteUnapprovedOwnersSqlite, sql } = db;
  const endAccess = (userId: string) => {
    sql.exec(
      'DELETE FROM oauth_grant_rate_limits WHERE grant_id IN (SELECT DISTINCT grant_id FROM oauth_tokens WHERE user_id = ?)',
      userId,
    );
    sql.exec('DELETE FROM oauth_tokens WHERE user_id = ?', userId);
    sql.exec('DELETE FROM oauth_codes WHERE user_id = ?', userId);
  };

  return {
    upsertUser(change) {
      ensureMultiUserColumns();
      demoteUnapprovedOwnersSqlite(change.reconcilePinnedOwnerId);
      const { userId } = change;
      const row = sql.exec<UserRow>('SELECT * FROM users WHERE user_id = ? LIMIT 1', userId).toArray()[0];
      const stored = row ? userFromRow(row) : null;
      const holders =
        change.mutationKind === 'founder_heal'
          ? sql
              .exec<UserRow>(
                `SELECT * FROM users WHERE user_id != ? AND (LOWER(github_login) = LOWER(?) OR github_id = ?)`,
                userId,
                change.githubLogin ?? userId,
                change.githubId ?? '',
              )
              .toArray()
              .map((r) => userFromRow(r))
          : [];
      const written = callCoreWasm<WrittenUser>('write_user', { change, stored, holders });
      if (!written.user) {
        return written.aborted!;
      }
      for (const u of written.evicted ?? []) {
        sql.exec(USER_UPSERT_SQL, ...userValues(u));
        endAccess(u.userId);
      }
      sql.exec(USER_UPSERT_SQL, ...userValues(written.user));
      if (written.endAccess) endAccess(userId);
      else if (written.syncRole) {
        sql.exec('UPDATE oauth_tokens SET user_role = ? WHERE user_id = ?', written.user.role, userId);
        sql.exec('UPDATE oauth_codes SET user_role = ? WHERE user_id = ?', written.user.role, userId);
      }
      return this.getUser(userId) as HubUserRecord;
    },
    getUser(userId) {
      ensureMultiUserColumns();
      demoteUnapprovedOwnersSqlite();
      const r = sql
        .exec<UserRow>('SELECT * FROM users WHERE user_id = ? LIMIT 1', userId)
        .toArray()[0];
      if (!r) return null;
      const tokStats = sql
        .exec<TokenCounts>(
          `SELECT COUNT(*) AS total_rows,
                  COALESCE(SUM(CASE WHEN kind IN ('access', 'refresh') AND used_at IS NULL THEN 1 ELSE 0 END), 0) AS active_rows,
                  COALESCE(SUM(CASE WHEN kind = 'refresh_used' OR used_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS used_rows,
                  COUNT(DISTINCT grant_id) AS grant_count
             FROM oauth_tokens
            WHERE user_id = ?`,
          r.user_id,
        )
        .toArray()[0];
      return userFromRow(r, tokStats);
    },
    listUsers() {
      ensureMultiUserColumns();
      demoteUnapprovedOwnersSqlite();
      const counts = sql
        .exec<TokenCounts & { user_id: string }>(
          `SELECT user_id,
                  COUNT(*) AS total_rows,
                  COALESCE(SUM(CASE WHEN kind IN ('access', 'refresh') AND used_at IS NULL THEN 1 ELSE 0 END), 0) AS active_rows,
                  COALESCE(SUM(CASE WHEN kind = 'refresh_used' OR used_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS used_rows,
                  COUNT(DISTINCT grant_id) AS grant_count
             FROM oauth_tokens
            GROUP BY user_id`,
        )
        .toArray();
      const countsByUser = new Map(counts.map((c) => [c.user_id || 'owner', c]));
      return sql
        .exec<UserRow>(
          `SELECT user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
                  admitted_via, admitted_org, org_verified_at, created_at, last_login_at
           FROM users WHERE COALESCE(disabled, 0) = 0 ORDER BY last_login_at DESC LIMIT 500`,
        )
        .toArray()
        .map((r) => userFromRow(r, countsByUser.get(r.user_id)));
    },
    enforcePinnedFounderOwners(pinnedOwnerId) {
      return demoteUnapprovedOwnersSqlite(pinnedOwnerId);
    },
  };
}
