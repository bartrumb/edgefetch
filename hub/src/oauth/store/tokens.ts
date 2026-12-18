/** Access and refresh tokens: issuing a pair and looking tokens up. Rotation is in `token-rotation.ts`. */
import {
  MAX_OAUTH_GRANTS_PER_OPEN_USER,
  MAX_OAUTH_GRANTS_PER_USER,
  MAX_OAUTH_TOKENS_GLOBAL,
  MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL,
  MAX_OAUTH_TOKENS_OPEN_GLOBAL,
  MAX_OAUTH_TOKENS_PER_OPEN_USER,
  MAX_OAUTH_TOKENS_PER_USER,
} from '../limits';
import { OAuthQuotaExceededError, type OAuthStore } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';
import { rotateRefreshToken } from './token-rotation';

export function tokenMethods(db: OAuthDb): Pick<
  OAuthStore,
  | 'putTokenPair'
  | 'getAccessToken'
  | 'consumeRefreshToken'
  | 'getRefreshTokenLineageHint'
  | 'rotateRefreshToken'
> {
  const { ensureMultiUserColumns, classifySqliteAdmissionTier, sql } = db;

  return {
    putTokenPair(p) {
      ensureMultiUserColumns();
      const userId = p.userId ?? 'owner';
      const userRole = normalizeRoleForUser(userId, p.userRole);
      const tier = classifySqliteAdmissionTier(userId);
      const isOwnerTier = tier === 'owner';
      const userGrantCap = tier === 'open' ? MAX_OAUTH_GRANTS_PER_OPEN_USER : MAX_OAUTH_GRANTS_PER_USER;
      const userTokenCap = tier === 'open' ? MAX_OAUTH_TOKENS_PER_OPEN_USER : MAX_OAUTH_TOKENS_PER_USER;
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
        userGrantCap - 1,
      );
      // If still above userTokenCap - 2, evict oldest used markers for THIS user first
      const curUserTokens =
        sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE user_id = ?', userId).toArray()[0]?.c ?? 0;
      if (curUserTokens + 2 > userTokenCap) {
        const excess = curUserTokens + 2 - userTokenCap;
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
          excess,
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
        userTokenCap - 2,
      );
      const totalTokens = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens').toArray()[0]?.c ?? 0;
      const effectiveGlobalCap =
        tier === 'owner'
          ? MAX_OAUTH_TOKENS_GLOBAL
          : tier === 'open'
            ? MAX_OAUTH_TOKENS_OPEN_GLOBAL
            : MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL;
      if (totalTokens + 2 > effectiveGlobalCap) {
        const needed = totalTokens + 2 - effectiveGlobalCap;
        if (tier === 'open') {
          // Open-admission accounts may ONLY trim stale used markers from open-admission accounts — NEVER touching owner/allowlist tokens!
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
            needed,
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
            needed,
          );
        }
        const afterTrimTotal = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens').toArray()[0]?.c ?? 0;
        if (afterTrimTotal + 2 > effectiveGlobalCap) {
          if (!isOwnerTier) {
            throw new OAuthQuotaExceededError();
          }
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
      const scopesJson = JSON.stringify(p.scopes);
      sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', p.grantId);
      sql.exec(
        `INSERT OR REPLACE INTO oauth_tokens
         (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, created_at, expires_at)
         VALUES (?, ?, 'access', ?, ?, ?, ?, ?, ?, NULL, 0, ?, ?)`,
        p.accessHash,
        p.grantId,
        p.clientId,
        p.clientName,
        scopesJson,
        p.resource,
        userId,
        userRole,
        p.createdAt,
        p.accessExpiresAt,
      );
      sql.exec(
        `INSERT OR REPLACE INTO oauth_tokens
         (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, created_at, expires_at)
         VALUES (?, ?, 'refresh', ?, ?, ?, ?, ?, ?, NULL, 0, ?, ?)`,
        p.refreshHash,
        p.grantId,
        p.clientId,
        p.clientName,
        scopesJson,
        p.resource,
        userId,
        userRole,
        p.createdAt,
        p.refreshExpiresAt,
      );
    },
    getAccessToken(tokenHash, now) {
      ensureMultiUserColumns();
      const rows = sql
        .exec<{
          grant_id: string;
          kind: string;
          client_id: string;
          client_name: string;
          scopes_json: string;
          resource: string;
          user_id?: string;
          user_role?: string;
          created_at: number;
          expires_at: number;
        }>("SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind = 'access'", tokenHash)
        .toArray();
      const r = rows[0];
      if (!r) return null;
      if (r.expires_at <= now) {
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
        expiresAt: r.expires_at,
      };
    },
    consumeRefreshToken(tokenHash, now) {
      ensureMultiUserColumns();
      const rows = sql
        .exec<{
          grant_id: string;
          kind: string;
          client_id: string;
          client_name: string;
          scopes_json: string;
          resource: string;
          user_id?: string;
          user_role?: string;
          created_at: number;
          expires_at: number;
        }>("SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh'", tokenHash)
        .toArray();
      const r = rows[0];
      if (!r) return null;
      // Rotate both previous access & refresh tokens under this grant before minting the fresh pair.
      sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', r.grant_id);
      if (r.expires_at <= now) return null;
      const userId = r.user_id || 'owner';
      return {
        grantId: r.grant_id,
        kind: 'refresh',
        clientId: r.client_id,
        clientName: r.client_name,
        scopes: JSON.parse(r.scopes_json) as string[],
        resource: r.resource,
        userId,
        userRole: normalizeRoleForUser(userId, r.user_role),
        createdAt: r.created_at,
        expiresAt: r.expires_at,
      };
    },
    getRefreshTokenLineageHint(refreshHash, now) {
      ensureMultiUserColumns();
      const row = sql
        .exec<{ grant_id: string; rotation_counter?: number; expires_at: number }>(
          "SELECT grant_id, rotation_counter, expires_at FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh' AND used_at IS NULL LIMIT 1",
          refreshHash,
        )
        .toArray()[0];
      if (!row || row.expires_at <= now || !row.grant_id) return null;
      return {
        grantId: row.grant_id,
        rotationCounter: Number(row.rotation_counter ?? 0),
      };
    },
    rotateRefreshToken: (params) => rotateRefreshToken(db, params),
  };
}
