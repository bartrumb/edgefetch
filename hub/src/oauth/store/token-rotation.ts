import { settingsForRules } from '../../github-auth';
import { callCoreWasm } from '../../wasm-bridge';
import { oauthLimits, type UserQuota } from '../rules';
import type { ActiveRefreshToken, RotateRefreshParams, RotateRefreshResult } from '../types';
import { type LiveUserSqlRow, normalizeLiveUserRow, type OAuthDb, sqlInt, sqlOptInt, sqlStr } from './schema';

interface RefreshTokenRow {
  token_hash?: unknown;
  grant_id: unknown;
  kind: unknown;
  client_id: unknown;
  client_name: unknown;
  scopes_json: unknown;
  resource: unknown;
  user_id?: unknown;
  user_role?: unknown;
  used_at?: unknown;
  rotation_counter?: unknown;
  created_at: unknown;
  expires_at: unknown;
}

function normalizeRefreshRow(r: RefreshTokenRow) {
  return {
    token_hash: sqlStr(r.token_hash),
    grant_id: sqlStr(r.grant_id),
    kind: sqlStr(r.kind),
    client_id: sqlStr(r.client_id),
    client_name: sqlStr(r.client_name),
    scopes_json: sqlStr(r.scopes_json),
    resource: sqlStr(r.resource),
    user_id: sqlStr(r.user_id),
    user_role: sqlStr(r.user_role),
    used_at: sqlOptInt(r.used_at),
    rotation_counter: sqlInt(r.rotation_counter),
    created_at: sqlInt(r.created_at),
    expires_at: sqlInt(r.expires_at),
  };
}

type NormalizedRefreshTokenRow = ReturnType<typeof normalizeRefreshRow>;

/** How often the grant was refreshed lately. Windows that are over are dropped. */
function refreshWindow(db: OAuthDb, grantId: string, now: number): { count: number; reset_at: number } | undefined {
  db.sql.exec('DELETE FROM oauth_grant_rate_limits WHERE reset_at <= ?', now);
  return db.sql
    .exec<{ count: number; reset_at: number }>('SELECT count, reset_at FROM oauth_grant_rate_limits WHERE grant_id = ?', grantId)
    .toArray()[0];
}

function endGrant(db: OAuthDb, grantId: string): void {
  db.sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ?', grantId);
  db.sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', grantId);
}

/** The grant of a refresh token that was not used yet (or inside the 30s grace window for confidential clients). */
export function findActiveRefreshToken(
  db: OAuthDb,
  refreshHash: string,
  now: number,
  confidentialClient = false,
): ActiveRefreshToken | null {
  db.ensureMultiUserColumns();
  const r = db.sql
    .exec<RefreshTokenRow>(
      confidentialClient
        ? "SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind IN ('refresh', 'refresh_used') LIMIT 1"
        : "SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh' AND used_at IS NULL LIMIT 1",
      refreshHash,
    )
    .toArray()[0];
  if (!r) return null;
  const row = normalizeRefreshRow(r);
  const nowInt = sqlInt(now);
  const window = row.grant_id ? refreshWindow(db, row.grant_id, nowInt) : undefined;
  let activeRefreshRow: ReturnType<typeof normalizeRefreshRow> | undefined;
  if (confidentialClient && (row.kind === 'refresh_used' || row.used_at !== null) && row.grant_id) {
    const ar = db.sql
      .exec<RefreshTokenRow>(
        "SELECT * FROM oauth_tokens WHERE grant_id = ? AND kind = 'refresh' AND used_at IS NULL LIMIT 1",
        row.grant_id,
      )
      .toArray()[0];
    if (ar) activeRefreshRow = normalizeRefreshRow(ar);
  }
  return callCoreWasm<{ active: ActiveRefreshToken | null }>('oauth_active_refresh', {
    row,
    ...(activeRefreshRow ? { activeRefreshRow } : {}),
    confidentialClient,
    now: nowInt,
    windowCount: sqlInt(window?.count),
    windowEnd: sqlInt(window?.reset_at),
  }).active;
}

interface PrepareRotationPlan {
  proceed: boolean;
  graceReplay?: boolean;
  endGrantId?: string;
  refusal?: RotateRefreshResult;
  userId?: string;
  userRole?: 'owner' | 'member';
  quota?: UserQuota;
  effectiveGrantId?: string;
  migratedGrant?: boolean;
  nextCounter?: number;
  nextRlCount?: number;
  nextRlResetAt?: number;
  usedRefreshExpiresAt?: number;
  result?: RotateRefreshResult;
}

interface RotationRoomPlan {
  trimUserUsed?: number;
  trimGlobalScope?: '' | 'open' | 'non_owner';
  trimGlobalLimit?: number;
  trimOwnerSelfUsed?: number;
  refusal?: RotateRefreshResult;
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
  const earlierRow =
    !r && params.claimedGrantId && params.claimedGeneration !== undefined
      ? sql
          .exec<RefreshTokenRow>("SELECT * FROM oauth_tokens WHERE grant_id = ? AND kind = 'refresh' LIMIT 1", params.claimedGrantId)
          .toArray()[0]
      : undefined;
  const normRow = r ? normalizeRefreshRow(r) : undefined;
  const normEarlier = earlierRow ? normalizeRefreshRow(earlierRow) : undefined;
  const nowInt = sqlInt(params.now);
  const grantIdForWindow = normRow?.grant_id || normEarlier?.grant_id;
  const rlRow = grantIdForWindow ? refreshWindow(db, grantIdForWindow, nowInt) : undefined;
  const rowUserId = normRow?.user_id || 'owner';
  const isUsed = Boolean(normRow && (normRow.kind === 'refresh_used' || normRow.used_at !== null));
  const activeRefreshRowRaw =
    params.confidentialClient && isUsed && normRow?.grant_id
      ? sql
          .exec<RefreshTokenRow>(
            "SELECT * FROM oauth_tokens WHERE grant_id = ? AND kind = 'refresh' AND used_at IS NULL LIMIT 1",
            normRow.grant_id,
          )
          .toArray()[0]
      : undefined;
  const normActiveRefresh = activeRefreshRowRaw ? normalizeRefreshRow(activeRefreshRowRaw) : undefined;
  const liveRow =
    normRow && (!isUsed || Boolean(params.confidentialClient && normActiveRefresh)) && rowUserId !== 'owner'
      ? sql
          .exec<LiveUserSqlRow>(
            'SELECT role, admitted_via, github_id, github_login, promoted_by_owner_id FROM users WHERE user_id = ? AND COALESCE(disabled, 0) = 0 LIMIT 1',
            rowUserId,
          )
          .toArray()[0]
      : undefined;
  const liveUser = normalizeLiveUserRow(rowUserId, liveRow);

  const plan = callCoreWasm<PrepareRotationPlan>('oauth_prepare_rotation', {
    settings: settingsForRules(db.getGitHubAuthEnv()),
    clientId: params.clientId,
    ...(params.confidentialClient ? { confidentialClient: true } : {}),
    now: nowInt,
    refreshExpiresAt: sqlInt(params.refreshExpiresAt),
    ...(params.expectedRotationCounter !== undefined ? { expectedRotationCounter: sqlInt(params.expectedRotationCounter) } : {}),
    ...(params.upgradeLegacyGrantId ? { upgradeLegacyGrantId: params.upgradeLegacyGrantId } : {}),
    ...(params.claimedGrantId ? { claimedGrantId: params.claimedGrantId } : {}),
    ...(params.claimedGeneration !== undefined ? { claimedGeneration: sqlInt(params.claimedGeneration) } : {}),
    ...(params.nextRefreshHash ? { nextRefreshHash: params.nextRefreshHash } : {}),
    ...(normRow ? { row: normRow } : {}),
    ...(normActiveRefresh ? { activeRefreshRow: normActiveRefresh } : {}),
    ...(normEarlier ? { earlierRow: normEarlier } : {}),
    ...(rlRow ? { rlRow: { count: sqlInt(rlRow.count), reset_at: sqlInt(rlRow.reset_at) } } : {}),
    liveUser,
  });
  if (plan.endGrantId) endGrant(db, plan.endGrantId);
  if (plan.graceReplay && plan.result?.ok) return plan.result;
  if (!plan.proceed || !normRow) return plan.refusal!;

  const roomRefusal = makeRoomForPair(db, params, normRow, plan.userId!, plan.quota!);
  if (roomRefusal) return roomRefusal;
  return writeRotatedPair(db, params, normRow, plan);
}

/** Enforces the per-user and global token caps before the grant is changed; returns the refusal, or null. */
function makeRoomForPair(
  db: OAuthDb,
  params: RotateRefreshParams,
  r: NormalizedRefreshTokenRow,
  userId: string,
  quota: UserQuota,
): RotateRefreshResult | null {
  const { sql } = db;

  // Prune expired tokens first, then enforce per-user & tier-scoped global caps BEFORE mutating this grant
  sql.exec('DELETE FROM oauth_tokens WHERE expires_at <= ?', params.now);

  let otherUserRows =
    sql
      .exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE user_id = ? AND grant_id != ?', userId, r.grant_id)
      .toArray()[0]?.c ?? 0;
  const userPlan = callCoreWasm<RotationRoomPlan>('oauth_rotation_room', {
    phase: 'user',
    quota,
    grantId: r.grant_id,
    clientId: r.client_id,
    otherUserRows,
  });
  if (userPlan.trimUserUsed) {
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
      userPlan.trimUserUsed,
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
  const userCheck = callCoreWasm<RotationRoomPlan>('oauth_rotation_room', {
    phase: 'user_check',
    quota,
    grantId: r.grant_id,
    clientId: r.client_id,
    otherUserRows,
    otherUserGrants,
  });
  if (userCheck.refusal) return userCheck.refusal;

  let totalOtherRows =
    sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE grant_id != ?', r.grant_id).toArray()[0]?.c ?? 0;
  const globalPlan = callCoreWasm<RotationRoomPlan>('oauth_rotation_room', {
    phase: 'global',
    quota,
    grantId: r.grant_id,
    clientId: r.client_id,
    totalOtherRows,
  });
  if (globalPlan.trimGlobalLimit) {
    if (globalPlan.trimGlobalScope === 'open') {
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
        globalPlan.trimGlobalLimit,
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
        globalPlan.trimGlobalLimit,
      );
    }
    totalOtherRows =
      sql.exec<{ c: number }>('SELECT COUNT(*) AS c FROM oauth_tokens WHERE grant_id != ?', r.grant_id).toArray()[0]?.c ?? 0;
    const afterPlan = callCoreWasm<RotationRoomPlan>('oauth_rotation_room', {
      phase: 'global_after',
      quota,
      grantId: r.grant_id,
      clientId: r.client_id,
      totalOtherRows,
    });
    if (afterPlan.refusal) return afterPlan.refusal;
    if (afterPlan.trimOwnerSelfUsed) {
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
        afterPlan.trimOwnerSelfUsed,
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
  prevAccessHash?: string | null;
  prevAccessExpiresAt?: number | null;
  createdAt: number;
}

export function insertTokenPair(sql: OAuthDb['sql'], p: TokenPairRows): void {
  const pair = [
    ['access', p.accessHash, p.accessExpiresAt, p.prevAccessHash ?? null, p.prevAccessExpiresAt ?? null],
    ['refresh', p.refreshHash, p.refreshExpiresAt, null, null],
  ] as const;
  for (const [kind, hash, expiresAt, prevAccessHash, prevAccessExpiresAt] of pair) {
    sql.exec(
      `INSERT OR REPLACE INTO oauth_tokens
       (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, prev_access_hash, prev_access_expires_at, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?)`,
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
      prevAccessHash,
      prevAccessExpiresAt,
      p.createdAt,
      expiresAt,
    );
  }
}

/** Counts the rotation, marks the old refresh token as used and writes the new pair (with 60s overlap on the prior access token). */
function writeRotatedPair(
  db: OAuthDb,
  params: RotateRefreshParams,
  r: NormalizedRefreshTokenRow,
  plan: PrepareRotationPlan,
): RotateRefreshResult {
  const { sql } = db;
  const effectiveGrantId = plan.effectiveGrantId!;

  // Capture unexpired prior access token so in-flight requests succeed during the 60s rotation overlap window.
  const prevAccess = sql
    .exec<{ token_hash: unknown; expires_at: unknown }>(
      "SELECT token_hash, expires_at FROM oauth_tokens WHERE grant_id = ? AND kind = 'access' LIMIT 1",
      r.grant_id,
    )
    .toArray()[0];
  const nowInt = sqlInt(params.now);
  const prevAccessExpires = prevAccess ? sqlInt(prevAccess.expires_at) : 0;
  const prevAccessHash = prevAccess && prevAccessExpires > nowInt ? sqlStr(prevAccess.token_hash) : null;
  const prevAccessExpiresAt = prevAccessHash
    ? Math.min(prevAccessExpires, nowInt + oauthLimits().accessOverlapGraceMs)
    : null;

  // Record per-grant rate limit hit (migrating rate-limit row if legacy grant_id upgraded)
  if (plan.migratedGrant) {
    sql.exec('DELETE FROM oauth_grant_rate_limits WHERE grant_id = ?', r.grant_id);
  }
  sql.exec(
    'INSERT OR REPLACE INTO oauth_grant_rate_limits (grant_id, count, reset_at) VALUES (?, ?, ?)',
    effectiveGrantId,
    plan.nextRlCount!,
    plan.nextRlResetAt!,
  );

  // Delete ALL prior access & prior `refresh_used` markers for this grant so each grant holds
  // at most 1 active access + 1 active refresh + 1 `refresh_used` marker (`<= 3` rows O(1)).
  sql.exec('DELETE FROM oauth_tokens WHERE grant_id = ? AND token_hash != ?', r.grant_id, params.refreshHash);
  sql.exec(
    "UPDATE oauth_tokens SET grant_id = ?, kind = 'refresh_used', used_at = ?, expires_at = ? WHERE token_hash = ?",
    effectiveGrantId,
    params.now,
    plan.usedRefreshExpiresAt!,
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
    userId: plan.userId!,
    userRole: plan.userRole!,
    counter: plan.nextCounter!,
    prevAccessHash,
    prevAccessExpiresAt,
    createdAt: r.created_at,
  });
  return plan.result!;
}
