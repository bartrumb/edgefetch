/** The records and the store interface shared by the OAuth server, the admin sessions and the caller authorizer. */
import type { CallerKeyStoreMethods } from '../caller-keys';

export const MCP_SCOPES = ['crawl:read', 'crawl:fetch'] as const;
export const SUPPORTED_MCP_SCOPES = ['crawl:read', 'crawl:fetch', 'mcp:call'] as const;
export type McpScope = (typeof SUPPORTED_MCP_SCOPES)[number];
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
  mutationKind?: UserMutationKind;
  expectedSessionEpoch?: number;
  expectedRole?: UserRole;
  reconcilePinnedOwnerId?: string;
  callerIsImmutableFounder?: boolean;
  configuredFounderUserId?: string | null;
  allowAlreadyDisabled?: boolean;
  disableFailedReason?: 'not_found' | 'already_disabled' | 'owner_protected' | 'founder_protected';
  mutationAborted?: boolean;
}

export type OAuthAdmissionQuotaTier = 'owner' | 'allowlist' | 'open';

export class OAuthQuotaExceededError extends Error {
  readonly status = 429;
  readonly code = 'user_quota_exceeded';
  constructor(message = 'OAuth token quota exceeded; revoke unused grants before minting new tokens') {
    super(message);
    this.name = 'OAuthQuotaExceededError';
  }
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

export interface RotateRefreshParams {
  refreshHash: string;
  clientId: string;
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

export interface OAuthStore extends Partial<CallerKeyStoreMethods> {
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
  getAccessToken(tokenHash: string, now: number): Promise<OAuthTokenRecord | null> | OAuthTokenRecord | null;
  consumeRefreshToken(tokenHash: string, now: number): Promise<OAuthTokenRecord | null> | OAuthTokenRecord | null;
  getRefreshTokenLineageHint?(
    refreshHash: string,
    now: number,
  ): Promise<{ grantId: string; rotationCounter: number } | null> | { grantId: string; rotationCounter: number } | null;
  rotateRefreshToken(params: RotateRefreshParams): Promise<RotateRefreshResult> | RotateRefreshResult;
  listGrants(now: number, userId?: string): Promise<OAuthGrantSummary[]> | OAuthGrantSummary[];
  revokeGrant(grantId: string, userId?: string): Promise<boolean> | boolean;
  revokeByTokenHash(tokenHash: string): Promise<void> | void;
  upsertUser?(user: HubUserRecord): Promise<HubUserRecord> | HubUserRecord;
  getUser?(userId: string): Promise<HubUserRecord | null> | HubUserRecord | null;
  listUsers?(): Promise<HubUserRecord[]> | HubUserRecord[];
  countUsers?(): Promise<number> | number;
  updateUserRole?(userId: string, role: UserRole, promotedByOwnerId?: string | null): Promise<boolean> | boolean;
  enforcePinnedFounderOwners?(pinnedOwnerId: string): Promise<number> | number;
  resolveMcpAccessToken?(params: {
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
