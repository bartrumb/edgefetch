/** Hub user accounts. */
import type { HubUserRecord, OAuthStore, UserAdmissionMethod } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';
import { applyUserMutation } from './user-mutations';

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

const ADMISSIONS: readonly string[] = ['owner', 'allowlist_id', 'allowlist_login', 'org', 'open'] satisfies UserAdmissionMethod[];

function userFromRow(r: UserRow, counts?: TokenCounts): HubUserRecord {
  const stored = Number(counts?.total_rows ?? 0);
  return {
    userId: r.user_id,
    ...(r.github_id ? { githubId: r.github_id } : {}),
    githubLogin: r.github_login,
    ...(r.avatar_url ? { avatarUrl: r.avatar_url } : {}),
    role: normalizeRoleForUser(r.user_id, r.role),
    ...(r.promoted_by_owner_id ? { promotedByOwnerId: r.promoted_by_owner_id } : {}),
    sessionEpoch: Math.max(r.session_epoch ?? 1, 1),
    disabled: Number(r.disabled ?? 0) !== 0,
    ...(r.admitted_via && ADMISSIONS.includes(r.admitted_via) ? { admittedVia: r.admitted_via as UserAdmissionMethod } : {}),
    ...(r.admitted_org ? { admittedOrg: r.admitted_org } : {}),
    ...(r.encrypted_gh_token ? { encryptedGhToken: r.encrypted_gh_token } : {}),
    ...(typeof r.org_verified_at === 'number' ? { orgVerifiedAt: r.org_verified_at } : {}),
    createdAt: r.created_at,
    lastLoginAt: r.last_login_at,
    tokenCount: stored,
    storedTokenCount: stored,
    activeTokenCount: Number(counts?.active_rows ?? 0),
    usedTokenCount: Number(counts?.used_rows ?? 0),
    grantCount: Number(counts?.grant_count ?? 0),
  };
}

export function userMethods(db: OAuthDb): Pick<
  OAuthStore,
  | 'upsertUser'
  | 'getUser'
  | 'listUsers'
  | 'countUsers'
  | 'enforcePinnedFounderOwners'
> {
  const { ensureMultiUserColumns, demoteUnapprovedOwnersSqlite, sql } = db;

  return {
    upsertUser(user) {
      ensureMultiUserColumns();
      if (user.reconcilePinnedOwnerId) {
        demoteUnapprovedOwnersSqlite(user.reconcilePinnedOwnerId);
      } else {
        demoteUnapprovedOwnersSqlite();
      }
      return applyUserMutation(db, user, (userId) => this.getUser!(userId) as HubUserRecord | null);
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
    countUsers() {
      ensureMultiUserColumns();
      const row = sql
        .exec<{ c: number }>("SELECT COUNT(*) AS c FROM users WHERE user_id != 'owner'")
        .toArray()[0];
      return row?.c ?? 0;
    },
    enforcePinnedFounderOwners(pinnedOwnerId) {
      return demoteUnapprovedOwnersSqlite(pinnedOwnerId);
    },
  };
}
