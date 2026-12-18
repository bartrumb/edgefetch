/** Hub user accounts. */
import type { HubUserRecord, OAuthStore } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';
import { applyUserMutation } from './user-mutations';

export function userMethods(db: OAuthDb): Pick<
  OAuthStore,
  | 'upsertUser'
  | 'getUser'
  | 'listUsers'
  | 'countUsers'
  | 'updateUserRole'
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
        .exec<{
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
        }>('SELECT * FROM users WHERE user_id = ? LIMIT 1', userId)
        .toArray()[0];
      if (!r) return null;
      const tokStats = sql
        .exec<{ total_rows: number; active_rows: number; used_rows: number; grant_count: number }>(
          `SELECT COUNT(*) AS total_rows,
                  COALESCE(SUM(CASE WHEN kind IN ('access', 'refresh') AND used_at IS NULL THEN 1 ELSE 0 END), 0) AS active_rows,
                  COALESCE(SUM(CASE WHEN kind = 'refresh_used' OR used_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS used_rows,
                  COUNT(DISTINCT grant_id) AS grant_count
             FROM oauth_tokens
            WHERE user_id = ?`,
          r.user_id,
        )
        .toArray()[0];
      const totalRows = Number(tokStats?.total_rows ?? 0);
      const activeRows = Number(tokStats?.active_rows ?? 0);
      const usedRows = Number(tokStats?.used_rows ?? 0);
      const grantCount = Number(tokStats?.grant_count ?? 0);
      const validVia =
        r.admitted_via === 'owner' ||
        r.admitted_via === 'allowlist_id' ||
        r.admitted_via === 'allowlist_login' ||
        r.admitted_via === 'org' ||
        r.admitted_via === 'open'
          ? r.admitted_via
          : undefined;
      return {
        userId: r.user_id,
        ...(r.github_id ? { githubId: r.github_id } : {}),
        githubLogin: r.github_login,
        ...(r.avatar_url ? { avatarUrl: r.avatar_url } : {}),
        role: normalizeRoleForUser(r.user_id, r.role),
        ...(r.promoted_by_owner_id ? { promotedByOwnerId: r.promoted_by_owner_id } : {}),
        sessionEpoch: typeof r.session_epoch === 'number' && r.session_epoch >= 1 ? r.session_epoch : 1,
        disabled: Number(r.disabled ?? 0) !== 0,
        ...(validVia ? { admittedVia: validVia } : {}),
        ...(r.admitted_org ? { admittedOrg: r.admitted_org } : {}),
        ...(r.encrypted_gh_token ? { encryptedGhToken: r.encrypted_gh_token } : {}),
        ...(typeof r.org_verified_at === 'number' ? { orgVerifiedAt: r.org_verified_at } : {}),
        createdAt: r.created_at,
        lastLoginAt: r.last_login_at,
        tokenCount: totalRows,
        storedTokenCount: totalRows,
        activeTokenCount: activeRows,
        usedTokenCount: usedRows,
        grantCount,
      };
    },
    listUsers() {
      ensureMultiUserColumns();
      demoteUnapprovedOwnersSqlite();
      const countsByUser = new Map<
        string,
        { totalRows: number; activeRows: number; usedRows: number; grantCount: number }
      >();
      const tokRows = sql
        .exec<{ user_id: string; total_rows: number; active_rows: number; used_rows: number; grant_count: number }>(
          `SELECT user_id,
                  COUNT(*) AS total_rows,
                  COALESCE(SUM(CASE WHEN kind IN ('access', 'refresh') AND used_at IS NULL THEN 1 ELSE 0 END), 0) AS active_rows,
                  COALESCE(SUM(CASE WHEN kind = 'refresh_used' OR used_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS used_rows,
                  COUNT(DISTINCT grant_id) AS grant_count
             FROM oauth_tokens
            GROUP BY user_id`,
        )
        .toArray();
      for (const tr of tokRows) {
        countsByUser.set(tr.user_id || 'owner', {
          totalRows: Number(tr.total_rows ?? 0),
          activeRows: Number(tr.active_rows ?? 0),
          usedRows: Number(tr.used_rows ?? 0),
          grantCount: Number(tr.grant_count ?? 0),
        });
      }
      return sql
        .exec<{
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
          org_verified_at?: number | null;
          created_at: number;
          last_login_at: number;
        }>(
          `SELECT user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
                  admitted_via, admitted_org, org_verified_at, created_at, last_login_at
           FROM users WHERE COALESCE(disabled, 0) = 0 ORDER BY last_login_at DESC LIMIT 500`,
        )
        .toArray()
        .map((r) => {
          const validVia =
            r.admitted_via === 'owner' ||
            r.admitted_via === 'allowlist_id' ||
            r.admitted_via === 'allowlist_login' ||
            r.admitted_via === 'org' ||
            r.admitted_via === 'open'
              ? r.admitted_via
              : undefined;
          const stats = countsByUser.get(r.user_id) ?? { totalRows: 0, activeRows: 0, usedRows: 0, grantCount: 0 };
          return {
            userId: r.user_id,
            ...(r.github_id ? { githubId: r.github_id } : {}),
            githubLogin: r.github_login,
            ...(r.avatar_url ? { avatarUrl: r.avatar_url } : {}),
            role: normalizeRoleForUser(r.user_id, r.role),
            ...(r.promoted_by_owner_id ? { promotedByOwnerId: r.promoted_by_owner_id } : {}),
            sessionEpoch: typeof r.session_epoch === 'number' && r.session_epoch >= 1 ? r.session_epoch : 1,
            disabled: false,
            ...(validVia ? { admittedVia: validVia } : {}),
            ...(r.admitted_org ? { admittedOrg: r.admitted_org } : {}),
            ...(typeof r.org_verified_at === 'number' ? { orgVerifiedAt: r.org_verified_at } : {}),
            createdAt: r.created_at,
            lastLoginAt: r.last_login_at,
            tokenCount: stats.totalRows,
            storedTokenCount: stats.totalRows,
            activeTokenCount: stats.activeRows,
            usedTokenCount: stats.usedRows,
            grantCount: stats.grantCount,
          };
        });
    },
    countUsers() {
      ensureMultiUserColumns();
      const row = sql
        .exec<{ c: number }>("SELECT COUNT(*) AS c FROM users WHERE user_id != 'owner'")
        .toArray()[0];
      return row?.c ?? 0;
    },
    updateUserRole(userId, role, promotedByOwnerId) {
      ensureMultiUserColumns();
      if (userId === 'owner' && role !== 'owner') return false;
      const existing = sql
        .exec<{ c: number }>('SELECT COUNT(*) AS c FROM users WHERE user_id = ? AND COALESCE(disabled, 0) = 0', userId)
        .toArray()[0];
      if (!existing || existing.c <= 0) return false;
      const nextPromoted = role === 'owner' ? (promotedByOwnerId ?? null) : null;
      sql.exec(
        'UPDATE users SET role = ?, promoted_by_owner_id = ?, session_epoch = COALESCE(session_epoch, 1) + 1 WHERE user_id = ?',
        role,
        nextPromoted,
        userId,
      );
      sql.exec('UPDATE oauth_tokens SET user_role = ? WHERE user_id = ?', role, userId);
      sql.exec('UPDATE oauth_codes SET user_role = ? WHERE user_id = ?', role, userId);
      return true;
    },
    enforcePinnedFounderOwners(pinnedOwnerId) {
      return demoteUnapprovedOwnersSqlite(pinnedOwnerId);
    },
  };
}
