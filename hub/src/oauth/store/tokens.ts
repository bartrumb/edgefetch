/** Access and refresh tokens: issuing a pair and looking tokens up. Rotation is in `token-rotation.ts`. */
import { settingsForRules } from '../../github-auth';
import { callCoreWasm } from '../../wasm-bridge';
import type { UserQuota } from '../rules';
import { OAuthQuotaExceededError, type OAuthStore, type OAuthTokenRecord } from '../types';
import { type LiveUserSqlRow, normalizeLiveUserRow, normalizeRoleForUser, type OAuthDb } from './schema';
import { findActiveRefreshToken, insertTokenPair, rotateRefreshToken } from './token-rotation';

export interface AccessTokenLookup {
  getAccessToken(tokenHash: string, now: number): OAuthTokenRecord | null;
}

interface PrepareTokenPairPlan {
  userId: string;
  userRole: 'owner' | 'member';
  scopesJson: string;
  quota: UserQuota;
  userGrantOffset: number;
  userTokenOffset: number;
}

interface TokenPairRoomPlan {
  trimUserUsed?: number;
  trimGlobalScope?: '' | 'open' | 'non_owner';
  trimGlobalLimit?: number;
  evictOwnerOldestGrant?: boolean;
  quotaError?: string;
}

export function tokenMethods(db: OAuthDb): Pick<
  OAuthStore,
  | 'putTokenPair'
  | 'getRefreshTokenLineageHint'
  | 'rotateRefreshToken'
> &
  AccessTokenLookup {
  const { ensureMultiUserColumns, sql } = db;

  return {
    putTokenPair(p) {
      ensureMultiUserColumns();
      const lookupUserId = p.userId ?? 'owner';
      const userRow = sql
        .exec<LiveUserSqlRow>(
          'SELECT role, admitted_via, github_id, github_login, promoted_by_owner_id FROM users WHERE user_id = ? AND COALESCE(disabled, 0) = 0 LIMIT 1',
          lookupUserId,
        )
        .toArray()[0];
      const prep = callCoreWasm<PrepareTokenPairPlan>('oauth_prepare_token_pair', {
        settings: settingsForRules(db.getGitHubAuthEnv()),
        userId: p.userId ?? '',
        userRole: p.userRole ?? '',
        scopes: p.scopes,
        user: normalizeLiveUserRow(lookupUserId, userRow),
      });
      const { userId, userRole, scopesJson, quota, userGrantOffset, userTokenOffset } = prep;
      sql.exec('DELETE FROM oauth_tokens WHERE expires_at <= ?', p.createdAt);
      sql.exec('DELETE FROM oauth_grant_rate_limits WHERE reset_at <= ?', p.createdAt);
      // Ensure at most 1 used marker per grant for this user before checking caps
      sql.exec(
        `DELETE FROM oauth_tokens
         WHERE user_id = ? AND (kind = 'refresh_used' OR used_at IS NOT NULL)
           AND token_hash NOT IN (
             SELECT MAX(token_hash) FROM oauth_tokens
              WHERE user_id = ? AND (kind = 'refresh_used' OR used_at IS NOT NULL)
              GROUP BY grant_id
           )`,
        userId,
        userId,
      );
      // Per-user active grant cap: evict ONLY oldest grants belonging to THIS user_id beyond userGrantCap - 1.
      sql.exec(
        `DELETE FROM oauth_tokens
         WHERE user_id = ?
           AND grant_id IN (
             SELECT grant_id FROM oauth_tokens
              WHERE user_id = ?
              GROUP BY grant_id
              ORDER BY MIN(created_at) DESC, MAX(ROWID) DESC
              LIMIT -1 OFFSET ?
           )`,
        userId,
        userId,
        userGrantOffset,
      );
      // If still above userTokenCap - 2, evict oldest used markers for THIS user first
      const curUserTokens =
        sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE user_id = ?', userId).toArray()[0]?.c ?? 0;
      const userRoom = callCoreWasm<TokenPairRoomPlan>('oauth_token_pair_room', { phase: 'user', quota, curUserTokens });
      if (userRoom.trimUserUsed) {
        sql.exec(
          `DELETE FROM oauth_tokens
           WHERE user_id = ?
             AND token_hash IN (
               SELECT token_hash FROM oauth_tokens
                WHERE user_id = ? AND (kind = 'refresh_used' OR used_at IS NOT NULL)
                ORDER BY COALESCE(used_at, created_at) ASC, ROWID ASC
                LIMIT ?
             )`,
          userId,
          userId,
          userRoom.trimUserUsed,
        );
      }
      sql.exec(
        `DELETE FROM oauth_tokens
         WHERE user_id = ?
           AND token_hash IN (
             SELECT token_hash FROM oauth_tokens
              WHERE user_id = ?
              ORDER BY created_at DESC, ROWID DESC
              LIMIT -1 OFFSET ?
           )`,
        userId,
        userId,
        userTokenOffset,
      );
      const totalTokens = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens').toArray()[0]?.c ?? 0;
      const globalRoom = callCoreWasm<TokenPairRoomPlan>('oauth_token_pair_room', { phase: 'global', quota, totalTokens });
      if (globalRoom.trimGlobalLimit) {
        if (globalRoom.trimGlobalScope === 'open') {
          // Open-admission accounts only trim stale used markers from open-admission accounts, never owner/allowlist tokens.
          sql.exec(
            `DELETE FROM oauth_tokens
             WHERE token_hash IN (
               SELECT ot.token_hash FROM oauth_tokens ot
                INNER JOIN users u ON u.user_id = ot.user_id
                WHERE ot.user_id != 'owner'
                  AND u.role != 'owner'
                  AND u.admitted_via = 'open'
                  AND (ot.kind = 'refresh_used' OR ot.used_at IS NOT NULL)
                ORDER BY COALESCE(ot.used_at, ot.created_at) ASC, ot.ROWID ASC
                LIMIT ?
             )`,
            globalRoom.trimGlobalLimit,
          );
        } else {
          // Evict stale used refresh markers from open/non-owner users first so used markers never block vetted grants
          sql.exec(
            `DELETE FROM oauth_tokens
             WHERE token_hash IN (
               SELECT ot.token_hash FROM oauth_tokens ot
                LEFT JOIN users u ON u.user_id = ot.user_id
                WHERE ot.user_id != 'owner'
                  AND COALESCE(u.role, ot.user_role) != 'owner'
                  AND (ot.kind = 'refresh_used' OR ot.used_at IS NOT NULL)
                ORDER BY (CASE WHEN u.admitted_via = 'open' THEN 0 ELSE 1 END) ASC,
                         COALESCE(ot.used_at, ot.created_at) ASC,
                         ot.ROWID ASC
                LIMIT ?
             )`,
            globalRoom.trimGlobalLimit,
          );
        }
        const afterTrimTotal = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens').toArray()[0]?.c ?? 0;
        const afterRoom = callCoreWasm<TokenPairRoomPlan>('oauth_token_pair_room', {
          phase: 'global_after',
          quota,
          totalTokens: afterTrimTotal,
        });
        if (afterRoom.quotaError) throw new OAuthQuotaExceededError(afterRoom.quotaError);
        if (afterRoom.evictOwnerOldestGrant) {
          sql.exec(
            `DELETE FROM oauth_tokens
             WHERE user_id = ?
               AND grant_id IN (
                 SELECT grant_id FROM oauth_tokens
                  WHERE user_id = ?
                  GROUP BY grant_id
                  ORDER BY MIN(created_at) ASC, MIN(ROWID) ASC
                  LIMIT 1
               )`,
            userId,
            userId,
          );
        }
      }
      sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', p.grantId);
      insertTokenPair(sql, { ...p, userId, userRole, scopesJson, counter: 0 });
    },
    getAccessToken(tokenHash, now) {
      ensureMultiUserColumns();
      const rows = sql
        .exec<{
          token_hash: string;
          grant_id: string;
          kind: string;
          client_id: string;
          client_name: string;
          scopes_json: string;
          resource: string;
          user_id?: string;
          user_role?: string;
          prev_access_hash?: string | null;
          prev_access_expires_at?: number | null;
          created_at: number;
          expires_at: number;
        }>("SELECT * FROM oauth_tokens WHERE kind = 'access' AND (token_hash = ? OR prev_access_hash = ?) LIMIT 1", tokenHash, tokenHash)
        .toArray();
      const r = rows[0];
      if (!r) return null;
      const isPrev = r.token_hash !== tokenHash && r.prev_access_hash === tokenHash;
      if (isPrev) {
        const prevExpires = Number(r.prev_access_expires_at ?? 0);
        if (r.expires_at <= now || prevExpires <= now) {
          sql.exec('UPDATE oauth_tokens SET prev_access_hash = NULL, prev_access_expires_at = NULL WHERE token_hash = ?', r.token_hash);
          return null;
        }
      } else if (r.expires_at <= now) {
        sql.exec('DELETE FROM oauth_tokens WHERE token_hash = ?', tokenHash);
        return null;
      }
      const userId = r.user_id || 'owner';
      return {
        grantId: r.grant_id,
        kind: 'access',
        clientId: r.client_id,
        clientName: r.client_name,
        scopes: JSON.parse(r.scopes_json) as string[],
        resource: r.resource,
        userId,
        userRole: normalizeRoleForUser(userId, r.user_role),
        createdAt: r.created_at,
        expiresAt: isPrev ? Number(r.prev_access_expires_at ?? r.expires_at) : r.expires_at,
      };
    },
    getRefreshTokenLineageHint: (refreshHash, now, confidentialClient) =>
      findActiveRefreshToken(db, refreshHash, now, confidentialClient),
    rotateRefreshToken: (params) => rotateRefreshToken(db, params),
  };
}
