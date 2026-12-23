/** Single-use authorization codes. */
import { settingsForRules } from '../../github-auth';
import { callCoreWasm } from '../../wasm-bridge';
import { callerAuthAls } from '../caller-context';
import type { UserQuota } from '../rules';
import { OAuthQuotaExceededError, type OAuthCodeRecord, type OAuthStore } from '../types';
import { type LiveUserSqlRow, normalizeLiveUserRow, type OAuthDb, sqlInt, sqlStr } from './schema';

interface PrepareCodePlan {
  userId: string;
  userRole: 'owner' | 'member';
  scopesJson: string;
  quota: UserQuota;
  pruneExpiresAt: number;
  perUserOffset: number;
}

interface CodeRoomPlan {
  evictOpenCode?: boolean;
  evictOwnerCode?: boolean;
  quotaError?: string;
}

export function codeMethods(db: OAuthDb): Pick<OAuthStore, 'putCode' | 'consumeCode'> {
  const { ensureMultiUserColumns, sql } = db;

  return {
    putCode(code) {
      ensureMultiUserColumns();
      const lookupUserId = code.userId ?? 'owner';
      const userRow = sql
        .exec<LiveUserSqlRow>(
          'SELECT role, admitted_via, github_id, github_login, promoted_by_owner_id FROM users WHERE user_id = ? AND COALESCE(disabled, 0) = 0 LIMIT 1',
          lookupUserId,
        )
        .toArray()[0];
      const prep = callCoreWasm<PrepareCodePlan>('oauth_prepare_code', {
        settings: settingsForRules(callerAuthAls.getStore()?.githubAuthEnv),
        userId: code.userId ?? '',
        userRole: code.userRole ?? '',
        scopes: code.scopes,
        expiresAt: sqlInt(code.expiresAt),
        user: normalizeLiveUserRow(lookupUserId, userRow),
      });
      const { userId, userRole, scopesJson, quota, pruneExpiresAt, perUserOffset } = prep;
      sql.exec('DELETE FROM oauth_codes WHERE expires_at <= ?', pruneExpiresAt);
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
        perUserOffset,
      );
      const totalCodes = sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_codes').toArray()[0]?.c ?? 0;
      const room = callCoreWasm<CodeRoomPlan>('oauth_code_room', { quota, totalCodes, afterOpen: false });
      if (room.quotaError) throw new OAuthQuotaExceededError(room.quotaError);
      if (room.evictOpenCode) {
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
        const afterRoom = callCoreWasm<CodeRoomPlan>('oauth_code_room', { quota, totalCodes: remCodes, afterOpen: true });
        if (afterRoom.evictOwnerCode) {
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
        scopesJson,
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
      if (!r) return null;
      return callCoreWasm<{ code: OAuthCodeRecord | null }>('oauth_consume_code', {
        row: {
          code_hash: sqlStr(r.code_hash),
          client_id: sqlStr(r.client_id),
          client_name: sqlStr(r.client_name),
          redirect_uri: sqlStr(r.redirect_uri),
          code_challenge: sqlStr(r.code_challenge),
          scopes_json: sqlStr(r.scopes_json),
          resource: sqlStr(r.resource),
          user_id: sqlStr(r.user_id),
          user_role: sqlStr(r.user_role),
          expires_at: sqlInt(r.expires_at),
        },
        now: sqlInt(now),
      }).code;
    },
  };
}
