/** Grants: the token pairs of one approval, listed and revoked together. */
import type { OAuthStore } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';

export function grantMethods(db: OAuthDb): Pick<OAuthStore, 'listGrants' | 'revokeGrant' | 'revokeByTokenHash' | 'findTokenClient'> {
  const { ensureMultiUserColumns, sql } = db;

  return {
    listGrants(now, userId) {
      ensureMultiUserColumns();
      sql.exec('DELETE FROM oauth_tokens WHERE expires_at <= ?', now);
      const rows = userId
        ? sql
            .exec<{
              grant_id: string;
              client_id: string;
              client_name: string;
              scopes_json: string;
              user_id: string;
              user_role: string;
              created_at: number;
              max_exp: number;
            }>(
              `SELECT grant_id, client_id, client_name, scopes_json, user_id, user_role, MIN(created_at) AS created_at, MAX(expires_at) AS max_exp
               FROM oauth_tokens
               WHERE kind IN ('access', 'refresh') AND user_id = ?
               GROUP BY grant_id
               ORDER BY created_at DESC`,
              userId,
            )
            .toArray()
        : sql
            .exec<{
              grant_id: string;
              client_id: string;
              client_name: string;
              scopes_json: string;
              user_id: string;
              user_role: string;
              created_at: number;
              max_exp: number;
            }>(
              `SELECT grant_id, client_id, client_name, scopes_json, user_id, user_role, MIN(created_at) AS created_at, MAX(expires_at) AS max_exp
               FROM oauth_tokens
               WHERE kind IN ('access', 'refresh')
               GROUP BY grant_id
               ORDER BY created_at DESC`,
            )
            .toArray();
      return rows.map((r) => {
        const uid = r.user_id || 'owner';
        return {
          grantId: r.grant_id,
          clientId: r.client_id,
          clientName: r.client_name,
          scopes: JSON.parse(r.scopes_json) as string[],
          userId: uid,
          userRole: normalizeRoleForUser(uid, r.user_role),
          createdAt: r.created_at,
          expiresAt: r.max_exp,
        };
      });
    },
    revokeGrant(grantId, userId) {
      ensureMultiUserColumns();
      if (userId) {
        const existing = sql
          .exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE grant_id = ? AND user_id = ?', grantId, userId)
          .toArray()[0];
        if (!existing || existing.c <= 0) return false;
        sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ? AND user_id = ?', grantId, userId);
        sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', grantId);
        return true;
      }
      const existing = sql
        .exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE grant_id = ?', grantId)
        .toArray()[0];
      sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', grantId);
      sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', grantId);
      return Boolean(existing && existing.c > 0);
    },
    revokeByTokenHash(tokenHash) {
      ensureMultiUserColumns();
      const row = sql
        .exec<{ grant_id: string }>(
          "SELECT grant_id FROM oauth_tokens WHERE token_hash = ? OR (kind = 'access' AND prev_access_hash = ?) LIMIT 1",
          tokenHash,
          tokenHash,
        )
        .toArray()[0];
      if (row?.grant_id) {
        sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', row.grant_id);
        sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', row.grant_id);
      }
    },
    findTokenClient(tokenHash) {
      ensureMultiUserColumns();
      const row = sql
        .exec<{ grant_id: string; client_id: string }>(
          "SELECT grant_id, client_id FROM oauth_tokens WHERE token_hash = ? OR (kind = 'access' AND prev_access_hash = ?) LIMIT 1",
          tokenHash,
          tokenHash,
        )
        .toArray()[0];
      return row?.grant_id ? { grantId: row.grant_id, clientId: row.client_id ?? '' } : null;
    },
  };
}
