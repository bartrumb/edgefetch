import {
  MAX_OAUTH_GRANTS_PER_OPEN_USER,
  MAX_OAUTH_GRANTS_PER_USER,
  MAX_OAUTH_TOKENS_GLOBAL,
  MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL,
  MAX_OAUTH_TOKENS_OPEN_GLOBAL,
  MAX_OAUTH_TOKENS_PER_OPEN_USER,
  MAX_OAUTH_TOKENS_PER_USER,
  MAX_REFRESH_ROTATIONS_PER_GRANT_WINDOW,
  REFRESH_RATE_LIMIT_WINDOW_MS,
} from '../limits';
import type { RotateRefreshParams, RotateRefreshResult, UserRole } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';

interface RefreshTokenRow {
  grant_id: string;
  kind: string;
  client_id: string;
  client_name: string;
  scopes_json: string;
  resource: string;
  user_id?: string;
  user_role?: string;
  used_at?: number | null;
  rotation_counter?: number;
  created_at: number;
  expires_at: number;
}

interface RotationTarget {
  row: RefreshTokenRow;
  userId: string;
  userRole: UserRole;
  /** The grant's refresh rate-limit window, if one is open. */
  rlRow: { count: number; reset_at: number } | undefined;
}

/**
 * Swaps a refresh token for a new pair. Every check runs before this grant is changed, and presenting a token that was
 * already rotated revokes the whole grant.
 */
export function rotateRefreshToken(db: OAuthDb, params: RotateRefreshParams): RotateRefreshResult {
  const { ensureMultiUserColumns, sql } = db;

  ensureMultiUserColumns();
  const rows = sql
    .exec<RefreshTokenRow>(
      "SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind IN ('refresh', 'refresh_used')",
      params.refreshHash,
    )
    .toArray();
  const r = rows[0];
  if (!r) return refuseUnknownToken(db, params);
  if (!r.grant_id || !r.grant_id.trim()) {
    sql.exec('DELETE FROM oauth_tokens WHERE token_hash = ?', params.refreshHash);
    return { ok: false, error: 'invalid_grant' };
  }
  if (r.expires_at <= params.now) {
    sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', r.grant_id);
    sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', r.grant_id);
    return { ok: false, error: 'invalid_grant' };
  }
  // Replay of an already-rotated refresh token immediately revokes the ENTIRE grant!
  if (r.kind === 'refresh_used' || (r.used_at !== null && r.used_at !== undefined)) {
    sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', r.grant_id);
    sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', r.grant_id);
    return {
      ok: false,
      error: 'invalid_grant',
      replayDetected: true,
      grantId: r.grant_id,
      clientId: r.client_id,
    };
  }
  // Verify client_id BEFORE mutating the grant or touching rate limits so a wrong client_id cannot burn a valid grant!
  if (!params.clientId || r.client_id !== params.clientId) {
    return { ok: false, error: 'invalid_grant' };
  }
  if (
    params.expectedRotationCounter !== undefined &&
    Number(r.rotation_counter ?? 0) !== params.expectedRotationCounter
  ) {
    return { ok: false, error: 'invalid_grant' };
  }

  const userId = r.user_id || 'owner';
  let userRole = normalizeRoleForUser(userId, r.user_role);
  if (userId !== 'owner') {
    const liveRow = sql
      .exec<{ role: string; disabled?: number }>('SELECT role, disabled FROM users WHERE user_id = ? LIMIT 1', userId)
      .toArray()[0];
    if (!liveRow || Number(liveRow.disabled ?? 0) !== 0) {
      sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', r.grant_id);
      sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', r.grant_id);
      return { ok: false, error: 'invalid_grant' };
    }
    userRole = normalizeRoleForUser(userId, liveRow.role);
  }

  // Per-grant refresh rate limit (max 6 rotations per 60s window)
  sql.exec('DELETE FROM oauth_grant_rate_limits WHERE reset_at <= ?', params.now);
  const rlRow = sql
    .exec<{ count: number; reset_at: number }>(
      'SELECT count, reset_at FROM oauth_grant_rate_limits WHERE grant_id = ?',
      r.grant_id,
    )
    .toArray()[0];
  if (rlRow && rlRow.reset_at > params.now && rlRow.count >= MAX_REFRESH_ROTATIONS_PER_GRANT_WINDOW) {
    return {
      ok: false,
      error: 'slow_down',
      retryAfterSec: Math.max(1, Math.ceil((rlRow.reset_at - params.now) / 1_000)),
      grantId: r.grant_id,
      clientId: r.client_id,
    };
  }

  const target: RotationTarget = { row: r, userId, userRole, rlRow };
  return makeRoomForPair(db, params, target) ?? writeRotatedPair(db, params, target);
}

/** A token with no row: either junk, or an old generation of a live grant, which is a replay. */
function refuseUnknownToken(db: OAuthDb, params: RotateRefreshParams): RotateRefreshResult {
  const { sql } = db;

  // Lineage replay check: if an authenticated older-generation refresh token (`gen < active.rotation_counter`)
  // whose used marker was replaced on a subsequent rotation is re-presented, revoke the entire grant!
  if (
    params.claimedGrantId &&
    typeof params.claimedGeneration === 'number' &&
    params.claimedGeneration >= 0 &&
    params.clientId
  ) {
    const activeGrant = sql
      .exec<{ client_id: string; expires_at: number; rotation_counter?: number }>(
        "SELECT client_id, expires_at, rotation_counter FROM oauth_tokens WHERE grant_id = ? AND kind = 'refresh' LIMIT 1",
        params.claimedGrantId,
      )
      .toArray()[0];
    if (
      activeGrant &&
      activeGrant.expires_at > params.now &&
      activeGrant.client_id === params.clientId &&
      params.claimedGeneration < Number(activeGrant.rotation_counter ?? 0)
    ) {
      sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', params.claimedGrantId);
      sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', params.claimedGrantId);
      return {
        ok: false,
        error: 'invalid_grant',
        replayDetected: true,
        grantId: params.claimedGrantId,
        clientId: params.clientId,
      };
    }
  }
  return { ok: false, error: 'invalid_grant' };
}

/** Enforces the per-user and global token caps before the grant is changed; returns the refusal, or null. */
function makeRoomForPair(db: OAuthDb, params: RotateRefreshParams, target: RotationTarget): RotateRefreshResult | null {
  const { sql, classifySqliteAdmissionTier } = db;

  const { row: r, userId } = target;

  // Prune expired tokens first, then enforce per-user & tier-scoped global caps BEFORE mutating this grant
  sql.exec('DELETE FROM oauth_tokens WHERE expires_at <= ?', params.now);
  const tier = classifySqliteAdmissionTier(userId);
  const isOwnerTier = tier === 'owner';
  const userGrantCap = tier === 'open' ? MAX_OAUTH_GRANTS_PER_OPEN_USER : MAX_OAUTH_GRANTS_PER_USER;
  const userTokenCap = tier === 'open' ? MAX_OAUTH_TOKENS_PER_OPEN_USER : MAX_OAUTH_TOKENS_PER_USER;

  let otherUserRows =
    sql
      .exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE user_id = ? AND grant_id != ?', userId, r.grant_id)
      .toArray()[0]?.c ?? 0;
  if (otherUserRows + 3 > userTokenCap) {
    const excess = otherUserRows + 3 - userTokenCap;
    sql.exec(
      `DELETE FROM oauth_tokens
       WHERE user_id = ? AND grant_id != ?
         AND token_hash IN (
           SELECT token_hash FROM oauth_tokens
            WHERE user_id = ? AND grant_id != ? AND (kind = 'refresh_used' OR used_at IS NOT NULL)
            ORDER BY COALESCE(used_at, created_at) ASC, ROWID ASC
            LIMIT ?
         )`,
      userId,
      r.grant_id,
      userId,
      r.grant_id,
      excess,
    );
    otherUserRows =
      sql
        .exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE user_id = ? AND grant_id != ?', userId, r.grant_id)
        .toArray()[0]?.c ?? 0;
  }
  const otherUserGrants =
    sql
      .exec<{ c: number }>(
        'SELECT COUNT(DISTINCT grant_id) AS c FROM oauth_tokens WHERE user_id = ? AND grant_id != ?',
        userId,
        r.grant_id,
      )
      .toArray()[0]?.c ?? 0;
  if (otherUserRows + 3 > userTokenCap || otherUserGrants + 1 > userGrantCap) {
    return {
      ok: false,
      error: 'user_quota_exceeded',
      message: 'Per-user OAuth token quota exceeded; revoke unused grants before rotating',
      grantId: r.grant_id,
      clientId: r.client_id,
    };
  }

  const effectiveGlobalCap =
    tier === 'owner'
      ? MAX_OAUTH_TOKENS_GLOBAL
      : tier === 'open'
        ? MAX_OAUTH_TOKENS_OPEN_GLOBAL
        : MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL;
  let totalOtherRows =
    sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE grant_id != ?', r.grant_id).toArray()[0]?.c ?? 0;
  if (totalOtherRows + 3 > effectiveGlobalCap) {
    const needed = totalOtherRows + 3 - effectiveGlobalCap;
    if (tier === 'open') {
      sql.exec(
        `DELETE FROM oauth_tokens
         WHERE grant_id != ?
           AND token_hash IN (
             SELECT ot.token_hash FROM oauth_tokens ot
              INNER JOIN users u ON u.user_id = ot.user_id
              WHERE ot.grant_id != ?
                AND ot.user_id != 'owner'
                AND u.role != 'owner'
                AND u.admitted_via = 'open'
                AND (ot.kind = 'refresh_used' OR ot.used_at IS NOT NULL)
              ORDER BY COALESCE(ot.used_at, ot.created_at) ASC, ot.ROWID ASC
              LIMIT ?
           )`,
        r.grant_id,
        r.grant_id,
        needed,
      );
    } else {
      sql.exec(
        `DELETE FROM oauth_tokens
         WHERE grant_id != ?
           AND token_hash IN (
             SELECT ot.token_hash FROM oauth_tokens ot
              LEFT JOIN users u ON u.user_id = ot.user_id
              WHERE ot.grant_id != ?
                AND ot.user_id != 'owner'
                AND COALESCE(u.role, ot.user_role) != 'owner'
                AND (ot.kind = 'refresh_used' OR ot.used_at IS NOT NULL)
              ORDER BY (CASE WHEN u.admitted_via = 'open' THEN 0 ELSE 1 END) ASC,
                       COALESCE(ot.used_at, ot.created_at) ASC,
                       ot.ROWID ASC
              LIMIT ?
           )`,
        r.grant_id,
        r.grant_id,
        needed,
      );
    }
    totalOtherRows =
      sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE grant_id != ?', r.grant_id).toArray()[0]?.c ?? 0;
    if (totalOtherRows + 3 > effectiveGlobalCap) {
      if (!isOwnerTier) {
        return {
          ok: false,
          error: 'user_quota_exceeded',
          message: 'Global OAuth token capacity reached; retry shortly',
          grantId: r.grant_id,
          clientId: r.client_id,
        };
      }
      sql.exec(
        `DELETE FROM oauth_tokens
         WHERE grant_id != ? AND user_id = ?
           AND token_hash IN (
             SELECT token_hash FROM oauth_tokens
              WHERE grant_id != ? AND user_id = ? AND (kind = 'refresh_used' OR used_at IS NOT NULL)
              ORDER BY COALESCE(used_at, created_at) ASC, ROWID ASC
              LIMIT ?
           )`,
        r.grant_id,
        userId,
        r.grant_id,
        userId,
        totalOtherRows + 3 - effectiveGlobalCap,
      );
    }
  }
  return null;
}

/** Counts the rotation, marks the old refresh token as used and writes the new pair. */
function writeRotatedPair(db: OAuthDb, params: RotateRefreshParams, target: RotationTarget): RotateRefreshResult {
  const { sql } = db;

  const { row: r, userId, userRole, rlRow } = target;

  const effectiveGrantId =
    params.upgradeLegacyGrantId && /^grant_[A-Za-z0-9_-]{8,40}$/.test(params.upgradeLegacyGrantId)
      ? params.upgradeLegacyGrantId
      : r.grant_id;
  const nextCounter = effectiveGrantId !== r.grant_id ? 1 : Number(r.rotation_counter ?? 0) + 1;

  // Record per-grant rate limit hit (migrating rate-limit row if legacy grant_id upgraded)
  if (effectiveGrantId !== r.grant_id) {
    sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', r.grant_id);
  }
  if (!rlRow || rlRow.reset_at <= params.now) {
    sql.exec(
      'INSERT OR REPLACE INTO oauth_grant_rate_limits (grant_id, count, reset_at) VALUES (?, 1, ?)',
      effectiveGrantId,
      params.now + REFRESH_RATE_LIMIT_WINDOW_MS,
    );
  } else {
    sql.exec(
      'INSERT OR REPLACE INTO oauth_grant_rate_limits (grant_id, count, reset_at) VALUES (?, ?, ?)',
      effectiveGrantId,
      rlRow.count + 1,
      rlRow.reset_at,
    );
  }

  // Delete ALL prior access & prior `refresh_used` markers for this grant so each grant holds
  // at most 1 active access + 1 active refresh + 1 `refresh_used` marker (`<= 3` rows O(1) forever)!
  sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ? AND token_hash != ?', r.grant_id, params.refreshHash);
  sql.exec(
    "UPDATE oauth_tokens SET grant_id = ?, kind = 'refresh_used', used_at = ?, expires_at = ? WHERE token_hash = ?",
    effectiveGrantId,
    params.now,
    Math.max(r.expires_at, params.refreshExpiresAt),
    params.refreshHash,
  );
  sql.exec(
    `INSERT OR REPLACE INTO oauth_tokens
     (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, created_at, expires_at)
     VALUES (?, ?, 'access', ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
    params.nextAccessHash,
    effectiveGrantId,
    r.client_id,
    r.client_name,
    r.scopes_json,
    r.resource,
    userId,
    userRole,
    nextCounter,
    r.created_at,
    params.accessExpiresAt,
  );
  sql.exec(
    `INSERT OR REPLACE INTO oauth_tokens
     (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, created_at, expires_at)
     VALUES (?, ?, 'refresh', ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
    params.nextRefreshHash,
    effectiveGrantId,
    r.client_id,
    r.client_name,
    r.scopes_json,
    r.resource,
    userId,
    userRole,
    nextCounter,
    r.created_at,
    params.refreshExpiresAt,
  );
  return {
    ok: true,
    grantId: effectiveGrantId,
    clientId: r.client_id,
    clientName: r.client_name,
    scopes: JSON.parse(r.scopes_json) as string[],
    resource: r.resource,
    userId,
    userRole,
    rotationCounter: nextCounter,
  };
}
