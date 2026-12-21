import { checkRotation, oauthLimits, type RotationDecision } from '../rules';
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

/** How often the grant was refreshed lately. Windows that are over are dropped. */
function refreshWindow(db: OAuthDb, grantId: string, now: number): { count: number; reset_at: number } | undefined {
  db.sql.exec('DELETE FROM oauth_grant_rate_limits WHERE reset_at <= ?', now);
  return db.sql
    .exec<{ count: number; reset_at: number }>('SELECT count, reset_at FROM oauth_grant_rate_limits WHERE grant_id = ?', grantId)
    .toArray()[0];
}

function decide(
  db: OAuthDb,
  token: { grantId: string; clientId: string; expiresAt: number; used: boolean },
  clientId: string,
  now: number,
): RotationDecision & { window?: { count: number; reset_at: number } } {
  const window = refreshWindow(db, token.grantId, now);
  return {
    ...checkRotation({ clientId, now, token, windowCount: window?.count ?? 0, windowEnd: window?.reset_at ?? 0 }),
    ...(window ? { window } : {}),
  };
}

function endGrant(db: OAuthDb, grantId: string): void {
  db.sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', grantId);
  db.sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', grantId);
}

/** The grant of a refresh token that was not used yet, so that its user can be checked before the swap. */
export function findActiveRefreshToken(db: OAuthDb, refreshHash: string, now: number) {
  db.ensureMultiUserColumns();
  const r = db.sql
    .exec<RefreshTokenRow>("SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh' AND used_at IS NULL LIMIT 1", refreshHash)
    .toArray()[0];
  if (!r || r.expires_at <= now || !r.grant_id) return null;
  const token = { grantId: r.grant_id, clientId: r.client_id, expiresAt: r.expires_at, used: false };
  return {
    grantId: r.grant_id,
    rotationCounter: Number(r.rotation_counter ?? 0),
    clientId: r.client_id,
    userId: r.user_id || 'owner',
    limited: decide(db, token, r.client_id, now).action === 'slow_down',
  };
}

/** Swaps a refresh token for a new pair. Every check runs before the grant is changed. */
export function rotateRefreshToken(db: OAuthDb, params: RotateRefreshParams): RotateRefreshResult {
  const { ensureMultiUserColumns, sql } = db;

  ensureMultiUserColumns();
  const r = sql
    .exec<RefreshTokenRow>(
      "SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind IN ('refresh', 'refresh_used')",
      params.refreshHash,
    )
    .toArray()[0];
  const token = r
    ? { grantId: r.grant_id, clientId: r.client_id, expiresAt: r.expires_at, used: r.kind === 'refresh_used' || r.used_at != null }
    : earlierToken(db, params);
  if (!token?.grantId) return { ok: false, error: 'invalid_grant' };
  const { grantId, clientId } = token;
  const { action, retryAfterSec = 1, window } = decide(db, token, params.clientId, params.now);
  if (action === 'slow_down') return { ok: false, error: 'slow_down', retryAfterSec, grantId, clientId };
  if (action === 'expire' || action === 'revoke') endGrant(db, grantId);
  if (action === 'revoke') return { ok: false, error: 'invalid_grant', replayDetected: true, grantId, clientId };
  if (action !== 'rotate' || !r) return { ok: false, error: 'invalid_grant' };
  if (params.expectedRotationCounter !== undefined && Number(r.rotation_counter ?? 0) !== params.expectedRotationCounter) {
    return { ok: false, error: 'invalid_grant' };
  }

  const userId = r.user_id || 'owner';
  let userRole = normalizeRoleForUser(userId, r.user_role);
  if (userId !== 'owner') {
    // Somebody may have disabled the user since the Worker checked.
    const live = sql
      .exec<{ role: string }>('SELECT role FROM users WHERE user_id = ? AND COALESCE(disabled, 0) = 0 LIMIT 1', userId)
      .toArray()[0];
    if (!live) {
      endGrant(db, grantId);
      return { ok: false, error: 'invalid_grant' };
    }
    userRole = normalizeRoleForUser(userId, live.role);
  }
  const target: RotationTarget = { row: r, userId, userRole, rlRow: window };
  return makeRoomForPair(db, params, target) ?? writeRotatedPair(db, params, target);
}

/**
 * Only the last used token of a grant keeps its row. An older one is known by the grant and generation that it names,
 * which the Worker checked the signature of.
 */
function earlierToken(db: OAuthDb, params: RotateRefreshParams) {
  if (!params.claimedGrantId || params.claimedGeneration === undefined) return null;
  const active = db.sql
    .exec<RefreshTokenRow>("SELECT * FROM oauth_tokens WHERE grant_id = ? AND kind = 'refresh' LIMIT 1", params.claimedGrantId)
    .toArray()[0];
  if (!active || params.claimedGeneration >= Number(active.rotation_counter ?? 0)) return null;
  return { grantId: active.grant_id, clientId: active.client_id, expiresAt: active.expires_at, used: true };
}

/** Enforces the per-user and global token caps before the grant is changed; returns the refusal, or null. */
function makeRoomForPair(db: OAuthDb, params: RotateRefreshParams, target: RotationTarget): RotateRefreshResult | null {
  const { sql, quotaFor } = db;

  const { row: r, userId } = target;

  // Prune expired tokens first, then enforce per-user & tier-scoped global caps BEFORE mutating this grant
  sql.exec('DELETE FROM oauth_tokens WHERE expires_at <= ?', params.now);
  const { tier, grants: userGrantCap, tokens: userTokenCap, globalTokens: effectiveGlobalCap } = quotaFor(userId);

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
      if (tier !== 'owner') {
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

interface TokenPairRows {
  accessHash: string;
  accessExpiresAt: number;
  refreshHash: string;
  refreshExpiresAt: number;
  grantId: string;
  clientId: string;
  clientName: string;
  scopesJson: string;
  resource: string;
  userId: string;
  userRole: string;
  /** How often the grant was refreshed. */
  counter: number;
  createdAt: number;
}

export function insertTokenPair(sql: OAuthDb['sql'], p: TokenPairRows): void {
  const pair = [
    ['access', p.accessHash, p.accessExpiresAt],
    ['refresh', p.refreshHash, p.refreshExpiresAt],
  ] as const;
  for (const [kind, hash, expiresAt] of pair) {
    sql.exec(
      `INSERT OR REPLACE INTO oauth_tokens
       (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
      hash,
      p.grantId,
      kind,
      p.clientId,
      p.clientName,
      p.scopesJson,
      p.resource,
      p.userId,
      p.userRole,
      p.counter,
      p.createdAt,
      expiresAt,
    );
  }
}

/** Counts the rotation, marks the old refresh token as used and writes the new pair. */
function writeRotatedPair(db: OAuthDb, params: RotateRefreshParams, target: RotationTarget): RotateRefreshResult {
  const { sql } = db;

  const { row: r, userId, userRole, rlRow } = target;

  const effectiveGrantId = params.upgradeLegacyGrantId || r.grant_id;
  const nextCounter = effectiveGrantId !== r.grant_id ? 1 : Number(r.rotation_counter ?? 0) + 1;

  // Record per-grant rate limit hit (migrating rate-limit row if legacy grant_id upgraded)
  if (effectiveGrantId !== r.grant_id) {
    sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', r.grant_id);
  }
  if (!rlRow || rlRow.reset_at <= params.now) {
    sql.exec(
      'INSERT OR REPLACE INTO oauth_grant_rate_limits (grant_id, count, reset_at) VALUES (?, 1, ?)',
      effectiveGrantId,
      params.now + oauthLimits().rotationWindowMs,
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
  insertTokenPair(sql, {
    accessHash: params.nextAccessHash,
    accessExpiresAt: params.accessExpiresAt,
    refreshHash: params.nextRefreshHash,
    refreshExpiresAt: params.refreshExpiresAt,
    grantId: effectiveGrantId,
    clientId: r.client_id,
    clientName: r.client_name,
    scopesJson: r.scopes_json,
    resource: r.resource,
    userId,
    userRole,
    counter: nextCounter,
    createdAt: r.created_at,
  });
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
