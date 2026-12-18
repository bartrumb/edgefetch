/**
 * Writes to a user row, one function per kind of change. Each re-reads the live row first, so a concurrent disable or
 * delete wins: the change is then reported back with `mutationAborted` instead of applied.
 */
import { resolvePinnedGitHubOwnerId } from '../../github-auth';
import { callerAuthAls } from '../caller-context';
import type { HubUserRecord, SqlStorageLike, UserRole } from '../types';
import { normalizeRoleForUser, type OAuthDb } from './schema';

interface UserMutation {
  sql: SqlStorageLike;
  user: HubUserRecord;
  readRawUser: (userId: string) => RawUserRow | null;
  getUser: (userId: string) => HubUserRecord | null;
  demoteUnapprovedOwnersSqlite: OAuthDb['demoteUnapprovedOwnersSqlite'];
  admittedViaVal: string | null;
  admittedOrgVal: string | null;
  orgVerifiedAtVal: number | null;
}

interface RawUserRow {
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

/** Applies `user.mutationKind`; without one, writes the whole record. */
export function applyUserMutation(
  db: OAuthDb,
  user: HubUserRecord,
  getUser: (userId: string) => HubUserRecord | null,
): HubUserRecord {
  const { sql, demoteUnapprovedOwnersSqlite } = db;

  const readRawUser = (uid: string) =>
    sql.exec<RawUserRow>('SELECT * FROM users WHERE user_id = ? LIMIT 1', uid).toArray()[0] ?? null;
  const admittedViaVal = user.admittedVia ?? null;
  const admittedOrgVal = user.admittedOrg ? user.admittedOrg.toLowerCase() : null;
  const orgVerifiedAtVal =
    typeof user.orgVerifiedAt === 'number' && Number.isFinite(user.orgVerifiedAt) ? user.orgVerifiedAt : null;
  const m: UserMutation = {
    sql,
    user,
    readRawUser,
    getUser,
    demoteUnapprovedOwnersSqlite,
    admittedViaVal,
    admittedOrgVal,
    orgVerifiedAtVal,
  };

  switch (user.mutationKind) {
    case 'org_reverify':
      return confirmOrgMembership(m);
    case 'org_revoke':
      return endOrgMembership(m);
    case 'founder_heal':
      return restoreFounder(m);
    case 'oauth_login_existing':
      return signInExistingUser(m);
    case 'oauth_login_new':
      return signInNewUser(m);
    case 'admin_disable':
      return disableUser(m);
    case 'demote_unapproved_owner':
    case 'admin_role':
      return changeRole(m);
    default:
      return saveUser(m);
  }
}

/** Records a fresh org check. Never inserts, and never touches role, disabled or session_epoch. */
function confirmOrgMembership(m: UserMutation): HubUserRecord {
  const { user, readRawUser, getUser, sql, admittedOrgVal, orgVerifiedAtVal } = m;

  const expectedEpoch =
    typeof user.expectedSessionEpoch === 'number' && user.expectedSessionEpoch >= 1
      ? user.expectedSessionEpoch
      : (user.sessionEpoch ?? 1);
  const expectedRole: UserRole = user.expectedRole ?? user.role;
  const before = readRawUser(user.userId);
  if (
    !before ||
    Number(before.disabled ?? 0) !== 0 ||
    normalizeRoleForUser(before.user_id, before.role) !== expectedRole ||
    (typeof before.session_epoch === 'number' && before.session_epoch >= 1 ? before.session_epoch : 1) !==
      expectedEpoch
  ) {
    const cur = getUser(user.userId);
    return {
      ...(cur ?? { ...user, sessionEpoch: expectedEpoch, disabled: Boolean(before?.disabled) }),
      mutationAborted: true,
    };
  }
  sql.exec(
    `UPDATE users
        SET admitted_via = 'org',
            admitted_org = ?,
            org_verified_at = ?,
            encrypted_gh_token = COALESCE(?, encrypted_gh_token)
      WHERE user_id = ?
        AND COALESCE(disabled, 0) = 0
        AND COALESCE(session_epoch, 1) = ?
        AND role = ?`,
    admittedOrgVal,
    orgVerifiedAtVal,
    user.encryptedGhToken ?? null,
    user.userId,
    expectedEpoch,
    expectedRole,
  );
  const stored = getUser(user.userId);
  if (
    !stored ||
    stored.disabled ||
    stored.role !== expectedRole ||
    (stored.sessionEpoch ?? 1) !== expectedEpoch
  ) {
    return {
      ...(stored ?? { ...user, sessionEpoch: expectedEpoch, disabled: true }),
      mutationAborted: true,
    };
  }
  return stored;
}

/** Signs out a user who left the org. Never inserts a deleted user, and never overwrites disabled or role. */
function endOrgMembership(m: UserMutation): HubUserRecord {
  const { user, readRawUser, getUser, sql } = m;

  const expectedEpoch =
    typeof user.expectedSessionEpoch === 'number' && user.expectedSessionEpoch >= 1
      ? user.expectedSessionEpoch
      : Math.max(1, (user.sessionEpoch ?? 2) - 1);
  const before = readRawUser(user.userId);
  if (
    !before ||
    Number(before.disabled ?? 0) !== 0 ||
    (typeof before.session_epoch === 'number' && before.session_epoch >= 1 ? before.session_epoch : 1) !==
      expectedEpoch
  ) {
    const cur = getUser(user.userId);
    return {
      ...(cur ?? { ...user, sessionEpoch: expectedEpoch, disabled: Boolean(before?.disabled) }),
      mutationAborted: true,
    };
  }
  sql.exec(
    `UPDATE users
        SET session_epoch = COALESCE(session_epoch, 1) + 1,
            admitted_via = NULL,
            admitted_org = NULL,
            encrypted_gh_token = NULL,
            org_verified_at = NULL
      WHERE user_id = ?
        AND COALESCE(disabled, 0) = 0
        AND COALESCE(session_epoch, 1) = ?`,
    user.userId,
    expectedEpoch,
  );
  const stored = getUser(user.userId);
  return stored ?? { ...user, mutationAborted: true };
}

/** Makes the pinned founder an owner again, first evicting any row that holds the founder's login or GitHub id. */
function restoreFounder(m: UserMutation): HubUserRecord {
  const { user, sql, demoteUnapprovedOwnersSqlite, readRawUser, orgVerifiedAtVal, getUser } = m;

  const pinnedId = (user.githubId ?? user.reconcilePinnedOwnerId ?? '').trim();
  const founderLogin = (user.githubLogin ?? user.userId).trim();
  const squatters = sql
    .exec<{ user_id: string }>(
      `SELECT user_id FROM users
        WHERE user_id != ?
          AND (LOWER(github_login) = LOWER(?) OR (? != '' AND COALESCE(github_id, '') = ?))`,
      user.userId,
      founderLogin,
      pinnedId,
      pinnedId,
    )
    .toArray();
  for (const sq of squatters) {
    sql.exec('DELETE FROM oauth_tokens WHERE user_id = ?', sq.user_id);
    sql.exec('DELETE FROM oauth_codes WHERE user_id = ?', sq.user_id);
    sql.exec(
      `UPDATE users
          SET disabled = 1,
              role = 'member',
              promoted_by_owner_id = NULL,
              session_epoch = COALESCE(session_epoch, 1) + 1,
              github_login = '__evicted_' || user_id,
              github_id = CASE WHEN ? != '' AND COALESCE(github_id, '') = ? THEN NULL ELSE github_id END,
              admitted_via = NULL,
              admitted_org = NULL,
              encrypted_gh_token = NULL,
              org_verified_at = NULL
        WHERE user_id = ?`,
      pinnedId,
      pinnedId,
      sq.user_id,
    );
  }
  if (pinnedId) {
    demoteUnapprovedOwnersSqlite(pinnedId);
  }
  const beforeFounder = readRawUser(user.userId);
  const nextFounderEpoch = beforeFounder
    ? Number(beforeFounder.disabled ?? 0) !== 0
      ? (beforeFounder.session_epoch ?? 1) + 1
      : (beforeFounder.session_epoch ?? 1)
    : 1;
  sql.exec(
    `INSERT INTO users (
       user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
       admitted_via, admitted_org, encrypted_gh_token, org_verified_at, created_at, last_login_at
     )
     VALUES (?, ?, ?, ?, 'owner', ?, ?, 0, 'owner', NULL, ?, ?, ?, ?)
     ON CONFLICT(user_id) DO UPDATE SET
       github_id = excluded.github_id,
       github_login = excluded.github_login,
       avatar_url = excluded.avatar_url,
       role = 'owner',
       promoted_by_owner_id = excluded.promoted_by_owner_id,
       session_epoch = excluded.session_epoch,
       disabled = 0,
       admitted_via = 'owner',
       admitted_org = NULL,
       encrypted_gh_token = excluded.encrypted_gh_token,
       org_verified_at = excluded.org_verified_at,
       last_login_at = excluded.last_login_at`,
    user.userId,
    pinnedId || null,
    founderLogin,
    user.avatarUrl ?? null,
    pinnedId || 'owner',
    nextFounderEpoch,
    user.encryptedGhToken ?? null,
    orgVerifiedAtVal,
    beforeFounder?.created_at ?? user.createdAt,
    user.lastLoginAt,
  );
  sql.exec("UPDATE oauth_tokens SET user_role = 'owner' WHERE user_id = ?", user.userId);
  sql.exec("UPDATE oauth_codes SET user_role = 'owner' WHERE user_id = ?", user.userId);
  return getUser(user.userId) ?? {
    ...user,
    role: 'owner',
    promotedByOwnerId: pinnedId || 'owner',
    disabled: false,
    sessionEpoch: nextFounderEpoch,
  };
}

/**
 * OAuth callback for a user we already have. Never inserts, so it cannot bring back a concurrently deleted user, and it
 * keeps the live role, promoted_by_owner_id and session_epoch.
 */
function signInExistingUser(m: UserMutation): HubUserRecord {
  const { readRawUser, user, getUser, sql, admittedViaVal, admittedOrgVal, orgVerifiedAtVal } = m;

  const live = readRawUser(user.userId);
  if (!live || Number(live.disabled ?? 0) !== 0) {
    const cur = getUser(user.userId);
    return {
      ...(cur ?? { ...user, disabled: true }),
      mutationAborted: true,
    };
  }
  sql.exec(
    `UPDATE users
        SET github_id = COALESCE(?, github_id),
            github_login = ?,
            avatar_url = ?,
            admitted_via = ?,
            admitted_org = ?,
            encrypted_gh_token = ?,
            org_verified_at = ?,
            last_login_at = ?
      WHERE user_id = ?
        AND COALESCE(disabled, 0) = 0`,
    user.githubId ?? null,
    user.githubLogin ?? user.userId,
    user.avatarUrl ?? null,
    admittedViaVal,
    admittedOrgVal,
    user.encryptedGhToken ?? null,
    orgVerifiedAtVal,
    user.lastLoginAt,
    user.userId,
  );
  const stored = getUser(user.userId);
  if (!stored || stored.disabled) {
    return { ...(stored ?? { ...user, disabled: true }), mutationAborted: true };
  }
  return stored;
}

/**
 * OAuth callback for a new user. If a row appeared meanwhile, a disabled one aborts the sign-in and an active one keeps
 * its role and session_epoch.
 */
function signInNewUser(m: UserMutation): HubUserRecord {
  const { readRawUser, user, getUser, sql, admittedViaVal, admittedOrgVal, orgVerifiedAtVal } = m;

  const live = readRawUser(user.userId);
  if (live && Number(live.disabled ?? 0) !== 0) {
    const cur = getUser(user.userId);
    return { ...(cur ?? { ...user, disabled: true }), mutationAborted: true };
  }
  sql.exec(
    `INSERT INTO users (
       user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
       admitted_via, admitted_org, encrypted_gh_token, org_verified_at, created_at, last_login_at
     )
     VALUES (?, ?, ?, ?, 'member', NULL, 1, 0, ?, ?, ?, ?, ?, ?)
     ON CONFLICT(user_id) DO UPDATE SET
       github_id = COALESCE(excluded.github_id, users.github_id),
       github_login = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.github_login ELSE users.github_login END,
       avatar_url = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.avatar_url ELSE users.avatar_url END,
       admitted_via = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.admitted_via ELSE users.admitted_via END,
       admitted_org = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.admitted_org ELSE users.admitted_org END,
       encrypted_gh_token = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.encrypted_gh_token ELSE users.encrypted_gh_token END,
       org_verified_at = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.org_verified_at ELSE users.org_verified_at END,
       last_login_at = CASE WHEN COALESCE(users.disabled, 0) = 0 THEN excluded.last_login_at ELSE users.last_login_at END`,
    user.userId,
    user.githubId ?? null,
    user.githubLogin ?? user.userId,
    user.avatarUrl ?? null,
    admittedViaVal,
    admittedOrgVal,
    user.encryptedGhToken ?? null,
    orgVerifiedAtVal,
    user.createdAt,
    user.lastLoginAt,
  );
  const stored = getUser(user.userId);
  if (!stored || stored.disabled) {
    return { ...(stored ?? { ...user, disabled: true }), mutationAborted: true };
  }
  return stored;
}

/** Disables a user and deletes their tokens and codes. The founder is protected, and other owners except from the founder. */
function disableUser(m: UserMutation): HubUserRecord {
  const { user, getUser, readRawUser, sql } = m;

  const resolvedPin = resolvePinnedGitHubOwnerId(callerAuthAls.getStore()?.githubAuthEnv);
  const founderUserId =
    user.configuredFounderUserId !== undefined
      ? (user.configuredFounderUserId ?? '')
      : resolvedPin
        ? `gh_${resolvedPin}`
        : '';
  if (user.userId === 'owner' || (founderUserId !== '' && user.userId === founderUserId)) {
    const cur = getUser(user.userId) ?? user;
    return { ...cur, mutationAborted: true, disableFailedReason: 'founder_protected' };
  }
  const live = readRawUser(user.userId);
  if (!live) {
    return { ...user, disabled: true, mutationAborted: true, disableFailedReason: 'not_found' };
  }
  const callerIsFounder = user.callerIsImmutableFounder === true;
  if (!callerIsFounder && normalizeRoleForUser(live.user_id, live.role) === 'owner') {
    const cur = getUser(user.userId) ?? { ...user, role: 'owner', disabled: false };
    return { ...cur, mutationAborted: true, disableFailedReason: 'owner_protected' };
  }
  if (Number(live.disabled ?? 0) !== 0) {
    if (user.allowAlreadyDisabled) {
      sql.exec(
        'DELETE FROM oauth_grant_rate_limits WHERE grant_id IN (SELECT DISTINCT grant_id FROM oauth_tokens WHERE user_id = ?)',
        user.userId,
      );
      sql.exec('DELETE FROM oauth_tokens WHERE user_id = ?', user.userId);
      sql.exec('DELETE FROM oauth_codes WHERE user_id = ?', user.userId);
      return getUser(user.userId) ?? { ...user, role: 'member', disabled: true };
    }
    const cur = getUser(user.userId) ?? { ...user, disabled: true };
    return { ...cur, mutationAborted: true, disableFailedReason: 'already_disabled' };
  }
  const updatedRows = sql
    .exec<{ user_id: string }>(
      `UPDATE users
          SET role = 'member',
              promoted_by_owner_id = NULL,
              disabled = 1,
              session_epoch = COALESCE(session_epoch, 1) + 1,
              github_login = COALESCE(?, github_login),
              admitted_via = NULL,
              admitted_org = NULL,
              encrypted_gh_token = NULL,
              org_verified_at = NULL
        WHERE user_id = ?
          AND user_id != 'owner'
          AND (? = '' OR user_id != ?)
          AND COALESCE(disabled, 0) = 0
          AND (? = 1 OR role != 'owner')
        RETURNING user_id`,
      user.githubLogin ?? null,
      user.userId,
      founderUserId,
      founderUserId,
      callerIsFounder ? 1 : 0,
    )
    .toArray();
  if (updatedRows.length === 0) {
    const after = readRawUser(user.userId);
    const cur = getUser(user.userId) ?? user;
    if (after && !callerIsFounder && normalizeRoleForUser(after.user_id, after.role) === 'owner') {
      return { ...cur, mutationAborted: true, disableFailedReason: 'owner_protected' };
    }
    return {
      ...cur,
      mutationAborted: true,
      disableFailedReason: after ? 'already_disabled' : 'not_found',
    };
  }
  sql.exec(
    'DELETE FROM oauth_grant_rate_limits WHERE grant_id IN (SELECT DISTINCT grant_id FROM oauth_tokens WHERE user_id = ?)',
    user.userId,
  );
  sql.exec('DELETE FROM oauth_tokens WHERE user_id = ?', user.userId);
  sql.exec('DELETE FROM oauth_codes WHERE user_id = ?', user.userId);
  return getUser(user.userId) ?? { ...user, role: 'member', disabled: true };
}

/** Sets the role, also on the tokens and codes already issued, and ends the open sessions. */
function changeRole(m: UserMutation): HubUserRecord {
  const { readRawUser, user, getUser, sql } = m;

  const live = readRawUser(user.userId);
  if (!live || Number(live.disabled ?? 0) !== 0) {
    const cur = getUser(user.userId);
    return { ...(cur ?? { ...user, disabled: true }), mutationAborted: true };
  }
  const nextRole: UserRole = user.mutationKind === 'demote_unapproved_owner' ? 'member' : user.role;
  const nextPromoted = nextRole === 'owner' ? (user.promotedByOwnerId ?? null) : null;
  sql.exec(
    `UPDATE users
        SET role = ?,
            promoted_by_owner_id = ?,
            session_epoch = COALESCE(session_epoch, 1) + 1
      WHERE user_id = ? AND COALESCE(disabled, 0) = 0`,
    nextRole,
    nextPromoted,
    user.userId,
  );
  sql.exec('UPDATE oauth_tokens SET user_role = ? WHERE user_id = ?', nextRole, user.userId);
  sql.exec('UPDATE oauth_codes SET user_role = ? WHERE user_id = ?', nextRole, user.userId);
  return getUser(user.userId) ?? { ...user, role: nextRole };
}

/** Writes the whole record. */
function saveUser(m: UserMutation): HubUserRecord {
  const { user, readRawUser, getUser, sql, admittedViaVal, admittedOrgVal, orgVerifiedAtVal } = m;

  const epoch =
    typeof user.sessionEpoch === 'number' && Number.isInteger(user.sessionEpoch) && user.sessionEpoch >= 1
      ? user.sessionEpoch
      : undefined;
  const disabledInt = user.disabled ? 1 : 0;
  // Default safety guard: never silently resurrect an already-disabled user unless `founder_heal` is used!
  if (disabledInt === 0) {
    const existingLive = readRawUser(user.userId);
    if (existingLive && Number(existingLive.disabled ?? 0) !== 0) {
      const cur = getUser(user.userId);
      return { ...(cur ?? { ...user, disabled: true }), mutationAborted: true };
    }
  }
  const encryptedGhTokenVal = disabledInt !== 0 ? null : (user.encryptedGhToken ?? null);
  const promotedByVal = disabledInt !== 0 || user.role !== 'owner' ? null : (user.promotedByOwnerId ?? null);
  if (epoch !== undefined) {
    sql.exec(
      `INSERT INTO users (
         user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
         admitted_via, admitted_org, encrypted_gh_token, org_verified_at, created_at, last_login_at
       )
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(user_id) DO UPDATE SET
         github_id = COALESCE(excluded.github_id, users.github_id),
         github_login = excluded.github_login,
         avatar_url = excluded.avatar_url,
         role = excluded.role,
         promoted_by_owner_id = COALESCE(excluded.promoted_by_owner_id, CASE WHEN excluded.role = 'owner' THEN users.promoted_by_owner_id ELSE NULL END),
         session_epoch = excluded.session_epoch,
         disabled = excluded.disabled,
         admitted_via = excluded.admitted_via,
         admitted_org = excluded.admitted_org,
         encrypted_gh_token = excluded.encrypted_gh_token,
         org_verified_at = excluded.org_verified_at,
         last_login_at = excluded.last_login_at`,
      user.userId,
      user.githubId ?? null,
      user.githubLogin ?? user.userId,
      user.avatarUrl ?? null,
      user.role,
      promotedByVal,
      epoch,
      disabledInt,
      admittedViaVal,
      admittedOrgVal,
      encryptedGhTokenVal,
      orgVerifiedAtVal,
      user.createdAt,
      user.lastLoginAt,
    );
  } else {
    sql.exec(
      `INSERT INTO users (
         user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled,
         admitted_via, admitted_org, encrypted_gh_token, org_verified_at, created_at, last_login_at
       )
       VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(user_id) DO UPDATE SET
         github_id = COALESCE(excluded.github_id, users.github_id),
         github_login = excluded.github_login,
         avatar_url = excluded.avatar_url,
         role = excluded.role,
         promoted_by_owner_id = COALESCE(excluded.promoted_by_owner_id, CASE WHEN excluded.role = 'owner' THEN users.promoted_by_owner_id ELSE NULL END),
         disabled = excluded.disabled,
         admitted_via = excluded.admitted_via,
         admitted_org = excluded.admitted_org,
         encrypted_gh_token = excluded.encrypted_gh_token,
         org_verified_at = excluded.org_verified_at,
         last_login_at = excluded.last_login_at`,
      user.userId,
      user.githubId ?? null,
      user.githubLogin ?? user.userId,
      user.avatarUrl ?? null,
      user.role,
      promotedByVal,
      disabledInt,
      admittedViaVal,
      admittedOrgVal,
      encryptedGhTokenVal,
      orgVerifiedAtVal,
      user.createdAt,
      user.lastLoginAt,
    );
  }
  if (disabledInt !== 0) {
    sql.exec('DELETE FROM oauth_tokens WHERE user_id = ?', user.userId);
    sql.exec('DELETE FROM oauth_codes WHERE user_id = ?', user.userId);
  }
  const stored = getUser(user.userId);
  return stored ?? { ...user, sessionEpoch: epoch ?? 1, disabled: Boolean(user.disabled) };
}
