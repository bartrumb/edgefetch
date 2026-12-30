/** The records and the store interface shared by the OAuth server, the admin sessions and the caller authorizer. */
import type { CallerKeyStoreMethods } from '../caller-keys';
import { quotaRefusal } from './rules';

export type UserRole = 'owner' | 'member';

export type UserAdmissionMethod = 'owner' | 'allowlist_id' | 'allowlist_login' | 'org' | 'open';

export type UserMutationKind =
  | 'org_reverify'
  | 'org_revoke'
  | 'oauth_login_existing'
  | 'oauth_login_new'
  | 'founder_heal'
  | 'admin_disable'
  | 'admin_role'
  | 'demote_unapproved_owner';

export interface HubUserRecord {
  userId: string;
  githubId?: string;
  githubLogin?: string;
  avatarUrl?: string;
  role: UserRole;
  promotedByOwnerId?: string;
  sessionEpoch?: number;
  disabled?: boolean;
  admittedVia?: UserAdmissionMethod;
  admittedOrg?: string;
  encryptedGhToken?: string;
  orgVerifiedAt?: number;
  createdAt: number;
  lastLoginAt: number;
  tokenCount?: number;
  storedTokenCount?: number;
  activeTokenCount?: number;
  usedTokenCount?: number;
  grantCount?: number;
  /** With one of these, only the fields of that change are written; without, the whole record. */
  mutationKind?: UserMutationKind;
  expectedSessionEpoch?: number;
  expectedRole?: UserRole;
  /** The GitHub ID of the owner: before the change, owners that they did not approve become members. */
  reconcilePinnedOwnerId?: string;
  callerIsImmutableFounder?: boolean;
  configuredFounderUserId?: string | null;
  allowAlreadyDisabled?: boolean;
  disableFailedReason?: 'not_found' | 'already_disabled' | 'owner_protected' | 'founder_protected';
  mutationAborted?: boolean;
}

export type OAuthAdmissionQuotaTier = 'owner' | 'allowlist' | 'open';

export const OAUTH_QUOTA_EXCEEDED_PREFIX = '[OAUTH_QUOTA_EXCEEDED]';
export const DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC = 60;

export class OAuthQuotaExceededError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfterSec: number;
  constructor(message = '', retryAfterSec = DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC) {
    const refusal = quotaRefusal(message);
    const desc = (refusal.description ?? message).trim();
    const safeRetry =
      Number.isFinite(retryAfterSec) && retryAfterSec > 0 ? Math.floor(retryAfterSec) : DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC;
    const tagged = desc.startsWith(OAUTH_QUOTA_EXCEEDED_PREFIX)
      ? desc
      : `${OAUTH_QUOTA_EXCEEDED_PREFIX}${desc ? ` ${desc}` : ''}`;
    super(tagged);
    this.status = refusal.status;
    this.code = refusal.code;
    this.retryAfterSec = safeRetry;
    this.name = 'OAuthQuotaExceededError';
  }
}

export interface ParsedOAuthQuotaExceeded {
  message: string;
  retryAfterSec: number;
}

/**
 * Duck-typed detector for `OAuthQuotaExceededError`, safe across Durable Object RPC boundaries where `Error`
 * subclasses lose their prototype chain and `instanceof` fails.
 */
export function isOAuthQuotaExceededError(
  err: unknown,
): err is { name?: string; message?: string; retryAfterSec?: number } {
  if (!err || typeof err !== 'object') return false;
  if (err instanceof OAuthQuotaExceededError) return true;
  const rec = err as { name?: unknown; message?: unknown };
  if (rec.name === 'OAuthQuotaExceededError') return true;
  return typeof rec.message === 'string' && rec.message.startsWith(OAUTH_QUOTA_EXCEEDED_PREFIX);
}

/** Extracts clean description and bounded `retryAfterSec` (default `60`) from a local or DO-RPC-serialized quota error. */
export function parseOAuthQuotaExceededError(err: unknown): ParsedOAuthQuotaExceeded {
  const rec = (err && typeof err === 'object' ? err : {}) as { message?: unknown; retryAfterSec?: unknown };
  const rawMessage = typeof rec.message === 'string' ? rec.message : '';
  let message = rawMessage.startsWith(OAUTH_QUOTA_EXCEEDED_PREFIX)
    ? rawMessage.slice(OAUTH_QUOTA_EXCEEDED_PREFIX.length).trim()
    : rawMessage.trim();
  let retryAfterSec = DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC;
  const propRetry = Number(rec.retryAfterSec);
  if (Number.isFinite(propRetry) && propRetry > 0) {
    retryAfterSec = Math.floor(propRetry);
  } else {
    const match = /^\[retryAfter=(\d+)\]\s*/i.exec(message);
    if (match) {
      const parsed = Number(match[1]);
      if (Number.isFinite(parsed) && parsed > 0) retryAfterSec = Math.floor(parsed);
      message = message.slice(match[0].length).trim();
    }
  }
  return { message, retryAfterSec };
}

export interface AdminPrincipal {
  userId: string;
  role: UserRole;
  authMethod: 'github' | 'owner_token';
  csrf: string;
  epoch?: number;
  jti?: string;
  githubLogin?: string;
  avatarUrl?: string;
  expiresAt: number;
}

export interface OAuthClientRecord {
  clientId: string;
  clientName: string;
  redirectUris: string[];
  tokenEndpointAuthMethod?: 'none' | 'client_secret_post' | 'client_secret_basic';
  clientSecretHash?: string;
  createdAt: number;
}

export interface OAuthCodeRecord {
  codeHash: string;
  clientId: string;
  clientName: string;
  redirectUri: string;
  codeChallenge: string;
  scopes: string[];
  resource: string;
  userId?: string;
  userRole?: UserRole;
  expiresAt: number;
}

export interface OAuthTokenRecord {
  grantId: string;
  kind: 'access' | 'refresh';
  clientId: string;
  clientName: string;
  scopes: string[];
  resource: string;
  userId?: string;
  userRole?: UserRole;
  createdAt: number;
  expiresAt: number;
}

export interface OAuthGrantSummary {
  grantId: string;
  clientId: string;
  clientName: string;
  scopes: string[];
  userId?: string;
  userRole?: UserRole;
  createdAt: number;
  expiresAt: number;
}

export interface ActiveRefreshToken {
  grantId: string;
  rotationCounter: number;
  clientId: string;
  userId: string;
  limited: boolean;
  graceHit?: boolean;
}

export interface RotateRefreshParams {
  refreshHash: string;
  clientId: string;
  confidentialClient?: boolean;
  nextAccessHash: string;
  nextRefreshHash: string;
  now: number;
  accessExpiresAt: number;
  refreshExpiresAt: number;
  claimedGrantId?: string;
  claimedGeneration?: number;
  expectedRotationCounter?: number;
  upgradeLegacyGrantId?: string;
}

export type RotateRefreshResult =
  | {
      ok: true;
      graceHit?: boolean;
      grantId: string;
      clientId: string;
      clientName: string;
      scopes: string[];
      resource: string;
      userId: string;
      userRole: UserRole;
      rotationCounter: number;
    }
  | {
      ok: false;
      error: 'invalid_grant';
      replayDetected?: boolean;
      grantId?: string;
      clientId?: string;
    }
  | {
      ok: false;
      error: 'slow_down';
      retryAfterSec: number;
      grantId?: string;
      clientId?: string;
    }
  | {
      ok: false;
      error: 'user_quota_exceeded';
      message: string;
      grantId?: string;
      clientId?: string;
    };

export interface OAuthStore extends CallerKeyStoreMethods {
  putClient(client: OAuthClientRecord): Promise<void> | void;
  getClient(clientId: string): Promise<OAuthClientRecord | null> | OAuthClientRecord | null;
  putCode(code: OAuthCodeRecord): Promise<void> | void;
  consumeCode(codeHash: string, now: number): Promise<OAuthCodeRecord | null> | OAuthCodeRecord | null;
  putTokenPair(params: {
    grantId: string;
    accessHash: string;
    refreshHash: string;
    clientId: string;
    clientName: string;
    scopes: string[];
    resource: string;
    userId?: string;
    userRole?: UserRole;
    createdAt: number;
    accessExpiresAt: number;
    refreshExpiresAt: number;
  }): Promise<void> | void;
  /** The grant of a refresh token that was not used yet (or inside the confidential-client grace window). `limited`: it was refreshed too often lately. */
  getRefreshTokenLineageHint(
    refreshHash: string,
    now: number,
    confidentialClient?: boolean,
  ): Promise<ActiveRefreshToken | null> | ActiveRefreshToken | null;
  rotateRefreshToken(params: RotateRefreshParams): Promise<RotateRefreshResult> | RotateRefreshResult;
  listGrants(now: number, userId?: string): Promise<OAuthGrantSummary[]> | OAuthGrantSummary[];
  revokeGrant(grantId: string, userId?: string): Promise<boolean> | boolean;
  revokeByTokenHash(tokenHash: string): Promise<void> | void;
  findTokenClient?(tokenHash: string): Promise<{ grantId: string; clientId: string } | null> | { grantId: string; clientId: string } | null;
  upsertUser(user: HubUserRecord): Promise<HubUserRecord> | HubUserRecord;
  getUser(userId: string): Promise<HubUserRecord | null> | HubUserRecord | null;
  listUsers(): Promise<HubUserRecord[]> | HubUserRecord[];
  enforcePinnedFounderOwners(pinnedOwnerId: string): Promise<number> | number;
  resolveMcpAccessToken(params: {
    tokenHash: string;
    now: number;
    pinnedOwnerId?: string | null;
  }): Promise<{ token: OAuthTokenRecord | null; user: HubUserRecord | null }> | { token: OAuthTokenRecord | null; user: HubUserRecord | null };
  checkAuthLockout(
    bucket: string,
    now: number,
    maxFailures?: number,
  ): Promise<{ allowed: boolean; retryAfterSec: number }> | { allowed: boolean; retryAfterSec: number };
  recordAuthFailure(
    bucket: string,
    now: number,
    windowMs: number,
    maxFailures: number,
  ): Promise<{ allowed: boolean; retryAfterSec: number }> | { allowed: boolean; retryAfterSec: number };
  clearAuthFailures(bucket: string): Promise<void> | void;
}

export interface SqlStorageLike {
  exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]): { toArray(): T[] };
}
