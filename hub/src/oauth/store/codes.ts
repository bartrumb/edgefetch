/** Single-use authorization codes. */
import {
  AUTH_CODE_TTL_MS,
  MAX_OAUTH_CODES_GLOBAL,
  MAX_OAUTH_CODES_OPEN_GLOBAL,
  MAX_OAUTH_CODES_PER_OPEN_USER,
  MAX_OAUTH_CODES_PER_USER,
} from '../limits';
import { OAuthQuotaExceededError, type OAuthStore } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';

export function codeMethods(db: OAuthDb): Pick<OAuthStore, 'putCode' | 'consumeCode'> {
  const { ensureMultiUserColumns, classifySqliteAdmissionTier, sql } = db;

  return {
    putCode(code) {
      ensureMultiUserColumns();
      const userId = code.userId ?? 'owner';
      const userRole = normalizeRoleForUser(userId, code.userRole);
      const tier = classifySqliteAdmissionTier(userId);
      const perUserCodeCap = tier === 'open' ? MAX_OAUTH_CODES_PER_OPEN_USER : MAX_OAUTH_CODES_PER_USER;
      const globalCodeCap = tier === 'open' ? MAX_OAUTH_CODES_OPEN_GLOBAL : MAX_OAUTH_CODES_GLOBAL;
      sql.exec('DELETE FROM oauth_codes WHERE expires_at <= ?', code.expiresAt - AUTH_CODE_TTL_MS);
      // Per-user authorization code cap: evict ONLY this user's oldest pending codes beyond perUserCodeCap - 1.
      sql.exec(
        `DELETE FROM oauth_codes
         WHERE user_id = ?
           AND code_hash IN (
             SELECT code_hash FROM oauth_codes
              WHERE user_id = ?
              ORDER BY expires_at DESC, ROWID DESC
              LIMIT -1 OFFSET ?
           )`,
        userId,
        userId,
        perUserCodeCap - 1,
      );
      const totalCodes = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_codes').toArray()[0]?.c ?? 0;
      if (totalCodes >= globalCodeCap) {
        if (tier !== 'owner') {
          throw new OAuthQuotaExceededError('Global OAuth authorization code capacity reached; retry shortly');
        }
        sql.exec(
          `DELETE FROM oauth_codes
           WHERE code_hash IN (
             SELECT oc.code_hash FROM oauth_codes oc
              LEFT JOIN users u ON u.user_id = oc.user_id
              WHERE oc.user_id != 'owner' AND u.admitted_via = 'open' AND u.role != 'owner'
              ORDER BY oc.expires_at ASC, oc.ROWID ASC LIMIT 1
           )`,
        );
        const remCodes = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_codes').toArray()[0]?.c ?? 0;
        if (remCodes >= globalCodeCap) {
          sql.exec(
            `DELETE FROM oauth_codes
             WHERE user_id = ?
               AND code_hash IN (
                 SELECT code_hash FROM oauth_codes WHERE user_id = ? ORDER BY expires_at ASC, ROWID ASC LIMIT 1
               )`,
            userId,
            userId,
          );
        }
      }
      sql.exec(
        `INSERT OR REPLACE INTO oauth_codes
         (code_hash, client_id, client_name, redirect_uri, code_challenge, scopes_json, resource, user_id, user_role, expires_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        code.codeHash,
        code.clientId,
        code.clientName,
        code.redirectUri,
        code.codeChallenge,
        JSON.stringify(code.scopes),
        code.resource,
        userId,
        userRole,
        code.expiresAt,
      );
    },
    consumeCode(codeHash, now) {
      ensureMultiUserColumns();
      const rows = sql
        .exec<{
          code_hash: string;
          client_id: string;
          client_name: string;
          redirect_uri: string;
          code_challenge: string;
          scopes_json: string;
          resource: string;
          user_id?: string;
          user_role?: string;
          expires_at: number;
        }>('SELECT * FROM oauth_codes WHERE code_hash = ?', codeHash)
        .toArray();
      sql.exec('DELETE FROM oauth_codes WHERE code_hash = ? OR expires_at <= ?', codeHash, now);
      const r = rows[0];
      if (!r || r.expires_at <= now) return null;
      const userId = r.user_id || 'owner';
      return {
        codeHash: r.code_hash,
        clientId: r.client_id,
        clientName: r.client_name,
        redirectUri: r.redirect_uri,
        codeChallenge: r.code_challenge,
        scopes: JSON.parse(r.scopes_json) as string[],
        resource: r.resource,
        userId,
        userRole: normalizeRoleForUser(userId, r.user_role),
        expiresAt: r.expires_at,
      };
    },
  };
}
