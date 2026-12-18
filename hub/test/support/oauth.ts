// Test support: not part of the Worker.
import { resolvePinnedGitHubOwnerId, parseGitHubAllowlist, normalizeSignupMode } from '../../src/github-auth';
import { callerAuthAls } from '../../src/oauth/caller-context';
import {
  AUTH_CODE_TTL_MS,
  MAX_AUTH_FAILURE_BUCKETS,
  MAX_OAUTH_CODES_GLOBAL,
  MAX_OAUTH_CODES_OPEN_GLOBAL,
  MAX_OAUTH_CODES_PER_OPEN_USER,
  MAX_OAUTH_CODES_PER_USER,
  MAX_OAUTH_GRANTS_PER_OPEN_USER,
  MAX_OAUTH_GRANTS_PER_USER,
  MAX_OAUTH_TOKENS_GLOBAL,
  MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL,
  MAX_OAUTH_TOKENS_OPEN_GLOBAL,
  MAX_OAUTH_TOKENS_PER_OPEN_USER,
  MAX_OAUTH_TOKENS_PER_USER,
  MAX_REFRESH_ROTATIONS_PER_GRANT_WINDOW,
  RATE_LIMIT_MAX_FAILURES,
  REFRESH_RATE_LIMIT_WINDOW_MS,
} from '../../src/oauth/limits';
import { parseRequestedScopes } from '../../src/oauth/request-params';
import { normalizeRoleForUser } from '../../src/oauth/store/schema';
import {
  type HubUserRecord,
  type OAuthAdmissionQuotaTier,
  type OAuthClientRecord,
  type OAuthCodeRecord,
  type OAuthGrantSummary,
  OAuthQuotaExceededError,
  type OAuthStore,
  type OAuthTokenRecord,
  type UserRole,
} from '../../src/oauth/types';
import { createMemoryCallerKeyMethods } from './caller-keys.ts';

export function createMemoryOAuthStore(): OAuthStore {
  const clients = new Map<string, OAuthClientRecord>();
  const codes = new Map<string, OAuthCodeRecord>();
  const tokens = new Map<string, OAuthTokenRecord & { used?: boolean; usedAt?: number; rotationCounter?: number }>();
  const grantRefreshRateLimits = new Map<string, { count: number; resetAt: number }>();
  const users = new Map<string, HubUserRecord>();
  const failures = new Map<string, { count: number; resetAt: number }>();
  const adminRevocations = new Map<string, number>();

  const computeMemoryUserTokenStats = (targetUserId: string) => {
    let totalRows = 0;
    let activeRows = 0;
    let usedRows = 0;
    const grants = new Set<string>();
    for (const t of tokens.values()) {
      if ((t.userId ?? 'owner') !== targetUserId) continue;
      totalRows++;
      if (t.used) usedRows++;
      else activeRows++;
      grants.add(t.grantId);
    }
    return {
      tokenCount: totalRows,
      storedTokenCount: totalRows,
      activeTokenCount: activeRows,
      usedTokenCount: usedRows,
      grantCount: grants.size,
    };
  };

  const classifyMemoryAdmissionTier = (userId: string): OAuthAdmissionQuotaTier => {
    const ghEnv = callerAuthAls.getStore()?.githubAuthEnv;
    const pinnedFounderId = resolvePinnedGitHubOwnerId(ghEnv);
    if (userId === 'owner' || (pinnedFounderId !== null && userId === `gh_${pinnedFounderId}`)) {
      return 'owner';
    }
    const u = users.get(userId);
    if (u && !u.disabled) {
      if (u.role === 'owner' || u.admittedVia === 'owner') return 'owner';
      if (u.admittedVia === 'allowlist_id' || u.admittedVia === 'allowlist_login' || u.admittedVia === 'org') {
        return 'allowlist';
      }
      if (ghEnv) {
        const allow = parseGitHubAllowlist(ghEnv.GITHUB_ALLOWED_USERS);
        if (
          (u.githubId && allow.userIds.has(String(u.githubId))) ||
          (u.githubLogin && allow.users.has(u.githubLogin.toLowerCase()))
        ) {
          return 'allowlist';
        }
      }
      if (u.admittedVia === 'open') return 'open';
      if (ghEnv && normalizeSignupMode(ghEnv.SIGNUP_MODE) === 'open') return 'open';
      return 'allowlist';
    }
    if (ghEnv && normalizeSignupMode(ghEnv.SIGNUP_MODE) === 'open') {
      return 'open';
    }
    return 'allowlist';
  };

  return {
    putClient(c) {
      if (clients.size >= 500) {
        for (const id of clients.keys()) {
          const hasGrant = [...tokens.values()].some((t) => t.clientId === id && t.expiresAt > c.createdAt);
          const hasCode = [...codes.values()].some((cd) => cd.clientId === id && cd.expiresAt > c.createdAt);
          if (!hasGrant && !hasCode) {
            clients.delete(id);
            break;
          }
        }
      }
      clients.set(c.clientId, { ...c, redirectUris: [...c.redirectUris] });
    },
    getClient(clientId) {
      const c = clients.get(clientId);
      return c ? { ...c, redirectUris: [...c.redirectUris] } : null;
    },
    putCode(code) {
      const approxNow = code.expiresAt - AUTH_CODE_TTL_MS;
      for (const [k, v] of codes.entries()) {
        if (v.expiresAt <= approxNow) codes.delete(k);
      }
      const userId = code.userId ?? 'owner';
      const tier = classifyMemoryAdmissionTier(userId);
      const perUserCodeCap = tier === 'open' ? MAX_OAUTH_CODES_PER_OPEN_USER : MAX_OAUTH_CODES_PER_USER;
      const globalCodeCap = tier === 'open' ? MAX_OAUTH_CODES_OPEN_GLOBAL : MAX_OAUTH_CODES_GLOBAL;
      const userCodeKeys: string[] = [];
      for (const [k, v] of codes.entries()) {
        if ((v.userId ?? 'owner') === userId) userCodeKeys.push(k);
      }
      while (userCodeKeys.length >= perUserCodeCap) {
        const oldest = userCodeKeys.shift();
        if (oldest !== undefined) codes.delete(oldest);
      }
      if (codes.size >= globalCodeCap) {
        if (tier !== 'owner') {
          throw new OAuthQuotaExceededError('Global OAuth authorization code capacity reached; retry shortly');
        }
        let evicted = false;
        for (const [k, v] of codes.entries()) {
          if (classifyMemoryAdmissionTier(v.userId ?? 'owner') === 'open') {
            codes.delete(k);
            evicted = true;
            break;
          }
        }
        if (!evicted) {
          for (const [k, v] of codes.entries()) {
            if ((v.userId ?? 'owner') === userId) {
              codes.delete(k);
              break;
            }
          }
        }
      }
      codes.set(code.codeHash, {
        ...code,
        userId,
        userRole: normalizeRoleForUser(userId, code.userRole),
        scopes: [...code.scopes],
      });
    },
    consumeCode(codeHash, now) {
      const c = codes.get(codeHash);
      codes.delete(codeHash);
      if (!c || c.expiresAt <= now) return null;
      return c;
    },
    putTokenPair(p) {
      for (const [k, v] of tokens.entries()) {
        if (v.expiresAt <= p.createdAt) tokens.delete(k);
      }
      for (const [gid, rl] of grantRefreshRateLimits.entries()) {
        if (rl.resetAt <= p.createdAt) grantRefreshRateLimits.delete(gid);
      }
      const userId = p.userId ?? 'owner';
      const userRole = normalizeRoleForUser(userId, p.userRole);
      const tier = classifyMemoryAdmissionTier(userId);
      const isOwnerTier = tier === 'owner';
      const userGrantCap = tier === 'open' ? MAX_OAUTH_GRANTS_PER_OPEN_USER : MAX_OAUTH_GRANTS_PER_USER;
      const userTokenCap = tier === 'open' ? MAX_OAUTH_TOKENS_PER_OPEN_USER : MAX_OAUTH_TOKENS_PER_USER;
      const userGrantsInOrder: string[] = [];
      const seenUserGrants = new Set<string>();
      for (const [, v] of tokens.entries()) {
        if ((v.userId ?? 'owner') !== userId) continue;
        if (!seenUserGrants.has(v.grantId)) {
          seenUserGrants.add(v.grantId);
          userGrantsInOrder.push(v.grantId);
        }
      }
      while (userGrantsInOrder.length >= userGrantCap) {
        const oldestGrant = userGrantsInOrder.shift();
        if (oldestGrant === undefined) break;
        for (const [k, v] of tokens.entries()) {
          if ((v.userId ?? 'owner') === userId && v.grantId === oldestGrant) {
            tokens.delete(k);
          }
        }
      }
      const userTokenHashes: string[] = [];
      const userUsedHashes: string[] = [];
      for (const [k, v] of tokens.entries()) {
        if ((v.userId ?? 'owner') !== userId) continue;
        userTokenHashes.push(k);
        if (v.used) userUsedHashes.push(k);
      }
      while (userTokenHashes.length + 2 > userTokenCap && userUsedHashes.length > 0) {
        const oldestUsed = userUsedHashes.shift();
        if (oldestUsed !== undefined) {
          tokens.delete(oldestUsed);
          const idx = userTokenHashes.indexOf(oldestUsed);
          if (idx >= 0) userTokenHashes.splice(idx, 1);
        }
      }
      while (userTokenHashes.length + 2 > userTokenCap) {
        const oldest = userTokenHashes.shift();
        if (oldest !== undefined) tokens.delete(oldest);
      }
      const effectiveGlobalCap =
        tier === 'owner'
          ? MAX_OAUTH_TOKENS_GLOBAL
          : tier === 'open'
            ? MAX_OAUTH_TOKENS_OPEN_GLOBAL
            : MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL;
      if (tokens.size + 2 > effectiveGlobalCap) {
        for (const [k, v] of tokens.entries()) {
          if (tokens.size + 2 <= effectiveGlobalCap) break;
          const rowTier = classifyMemoryAdmissionTier(v.userId ?? 'owner');
          if (rowTier === 'open' && v.used) {
            tokens.delete(k);
          }
        }
        if (tier !== 'open' && tokens.size + 2 > effectiveGlobalCap) {
          for (const [k, v] of tokens.entries()) {
            if (tokens.size + 2 <= effectiveGlobalCap) break;
            if (classifyMemoryAdmissionTier(v.userId ?? 'owner') !== 'owner' && v.used) {
              tokens.delete(k);
            }
          }
        }
      }
      if (tokens.size + 2 > effectiveGlobalCap) {
        if (!isOwnerTier) {
          throw new OAuthQuotaExceededError();
        }
        let ownerOldestGrant: string | undefined;
        for (const v of tokens.values()) {
          if ((v.userId ?? 'owner') === userId) {
            ownerOldestGrant = v.grantId;
            break;
          }
        }
        if (ownerOldestGrant) {
          for (const [k, v] of tokens.entries()) {
            if ((v.userId ?? 'owner') === userId && v.grantId === ownerOldestGrant) {
              tokens.delete(k);
            }
          }
        }
      }
      for (const [k, v] of tokens.entries()) {
        if (v.grantId === p.grantId) tokens.delete(k);
      }
      tokens.set(p.accessHash, {
        grantId: p.grantId,
        kind: 'access',
        clientId: p.clientId,
        clientName: p.clientName,
        scopes: [...p.scopes],
        resource: p.resource,
        userId,
        userRole,
        rotationCounter: 0,
        createdAt: p.createdAt,
        expiresAt: p.accessExpiresAt,
      });
      tokens.set(p.refreshHash, {
        grantId: p.grantId,
        kind: 'refresh',
        clientId: p.clientId,
        clientName: p.clientName,
        scopes: [...p.scopes],
        resource: p.resource,
        userId,
        userRole,
        rotationCounter: 0,
        createdAt: p.createdAt,
        expiresAt: p.refreshExpiresAt,
      });
    },
    getAccessToken(tokenHash, now) {
      const t = tokens.get(tokenHash);
      if (!t || t.kind !== 'access') return null;
      if (t.expiresAt <= now) {
        tokens.delete(tokenHash);
        return null;
      }
      return { ...t, scopes: [...t.scopes] };
    },
    consumeRefreshToken(tokenHash, now) {
      const t = tokens.get(tokenHash);
      if (!t || t.kind !== 'refresh' || t.used) return null;
      tokens.delete(tokenHash);
      if (t.expiresAt <= now) return null;
      return { ...t, scopes: [...t.scopes] };
    },
    getRefreshTokenLineageHint(refreshHash, now) {
      const t = tokens.get(refreshHash);
      if (!t || t.kind !== 'refresh' || t.used || t.expiresAt <= now || !t.grantId) return null;
      return {
        grantId: t.grantId,
        rotationCounter: t.rotationCounter ?? 0,
      };
    },
    rotateRefreshToken(params) {
      const t = tokens.get(params.refreshHash);
      if (!t || t.kind !== 'refresh') {
        if (
          params.claimedGrantId &&
          typeof params.claimedGeneration === 'number' &&
          params.claimedGeneration >= 0 &&
          params.clientId
        ) {
          for (const row of tokens.values()) {
            if (
              row.grantId === params.claimedGrantId &&
              row.kind === 'refresh' &&
              !row.used &&
              row.expiresAt > params.now &&
              row.clientId === params.clientId &&
              params.claimedGeneration < (row.rotationCounter ?? 0)
            ) {
              for (const [h, delRow] of tokens.entries()) {
                if (delRow.grantId === params.claimedGrantId) tokens.delete(h);
              }
              grantRefreshRateLimits.delete(params.claimedGrantId);
              return {
                ok: false,
                error: 'invalid_grant',
                replayDetected: true,
                grantId: params.claimedGrantId,
                clientId: params.clientId,
              };
            }
          }
        }
        return { ok: false, error: 'invalid_grant' };
      }
      if (!t.grantId || !t.grantId.trim()) {
        tokens.delete(params.refreshHash);
        return { ok: false, error: 'invalid_grant' };
      }
      if (t.expiresAt <= params.now) {
        for (const [h, row] of tokens.entries()) if (row.grantId === t.grantId) tokens.delete(h);
        grantRefreshRateLimits.delete(t.grantId);
        return { ok: false, error: 'invalid_grant' };
      }
      if (t.used) {
        for (const [h, row] of tokens.entries()) if (row.grantId === t.grantId) tokens.delete(h);
        grantRefreshRateLimits.delete(t.grantId);
        return { ok: false, error: 'invalid_grant', replayDetected: true, grantId: t.grantId, clientId: t.clientId };
      }
      if (!params.clientId || t.clientId !== params.clientId) {
        return { ok: false, error: 'invalid_grant' };
      }
      if (
        params.expectedRotationCounter !== undefined &&
        (t.rotationCounter ?? 0) !== params.expectedRotationCounter
      ) {
        return { ok: false, error: 'invalid_grant' };
      }
      const userId = t.userId ?? 'owner';
      let userRole = normalizeRoleForUser(userId, t.userRole);
      if (userId !== 'owner') {
        const liveUser = users.get(userId);
        if (!liveUser || liveUser.disabled) {
          for (const [h, row] of tokens.entries()) if (row.grantId === t.grantId) tokens.delete(h);
          grantRefreshRateLimits.delete(t.grantId);
          return { ok: false, error: 'invalid_grant' };
        }
        userRole = normalizeRoleForUser(userId, liveUser.role);
      }

      for (const [gid, rl] of grantRefreshRateLimits.entries()) {
        if (rl.resetAt <= params.now) grantRefreshRateLimits.delete(gid);
      }
      const rlCur = grantRefreshRateLimits.get(t.grantId);
      if (rlCur && rlCur.resetAt > params.now && rlCur.count >= MAX_REFRESH_ROTATIONS_PER_GRANT_WINDOW) {
        return {
          ok: false,
          error: 'slow_down',
          retryAfterSec: Math.max(1, Math.ceil((rlCur.resetAt - params.now) / 1_000)),
          grantId: t.grantId,
          clientId: t.clientId,
        };
      }

      for (const [h, row] of tokens.entries()) {
        if (row.expiresAt <= params.now) tokens.delete(h);
      }
      const tier = classifyMemoryAdmissionTier(userId);
      const isOwnerTier = tier === 'owner';
      const userGrantCap = tier === 'open' ? MAX_OAUTH_GRANTS_PER_OPEN_USER : MAX_OAUTH_GRANTS_PER_USER;
      const userTokenCap = tier === 'open' ? MAX_OAUTH_TOKENS_PER_OPEN_USER : MAX_OAUTH_TOKENS_PER_USER;

      let otherUserRows = 0;
      const otherUserUsedHashes: string[] = [];
      const otherUserGrants = new Set<string>();
      for (const [h, row] of tokens.entries()) {
        if ((row.userId ?? 'owner') !== userId || row.grantId === t.grantId) continue;
        otherUserRows++;
        otherUserGrants.add(row.grantId);
        if (row.used) otherUserUsedHashes.push(h);
      }
      while (otherUserRows + 3 > userTokenCap && otherUserUsedHashes.length > 0) {
        const victim = otherUserUsedHashes.shift();
        if (victim !== undefined && tokens.delete(victim)) otherUserRows--;
      }
      if (otherUserRows + 3 > userTokenCap || otherUserGrants.size + 1 > userGrantCap) {
        return {
          ok: false,
          error: 'user_quota_exceeded',
          message: 'Per-user OAuth token quota exceeded; revoke unused grants before rotating',
          grantId: t.grantId,
          clientId: t.clientId,
        };
      }

      const effectiveGlobalCap =
        tier === 'owner'
          ? MAX_OAUTH_TOKENS_GLOBAL
          : tier === 'open'
            ? MAX_OAUTH_TOKENS_OPEN_GLOBAL
            : MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL;
      let totalOtherRows = 0;
      for (const row of tokens.values()) {
        if (row.grantId !== t.grantId) totalOtherRows++;
      }
      if (totalOtherRows + 3 > effectiveGlobalCap) {
        for (const [h, row] of tokens.entries()) {
          if (totalOtherRows + 3 <= effectiveGlobalCap) break;
          if (row.grantId !== t.grantId && classifyMemoryAdmissionTier(row.userId ?? 'owner') === 'open' && row.used) {
            tokens.delete(h);
            totalOtherRows--;
          }
        }
        if (tier !== 'open' && totalOtherRows + 3 > effectiveGlobalCap) {
          for (const [h, row] of tokens.entries()) {
            if (totalOtherRows + 3 <= effectiveGlobalCap) break;
            if (row.grantId !== t.grantId && classifyMemoryAdmissionTier(row.userId ?? 'owner') !== 'owner' && row.used) {
              tokens.delete(h);
              totalOtherRows--;
            }
          }
        }
        if (totalOtherRows + 3 > effectiveGlobalCap && !isOwnerTier) {
          return {
            ok: false,
            error: 'user_quota_exceeded',
            message: 'Global OAuth token capacity reached; retry shortly',
            grantId: t.grantId,
            clientId: t.clientId,
          };
        }
      }

      const effectiveGrantId =
        params.upgradeLegacyGrantId && /^grant_[A-Za-z0-9_-]{8,40}$/.test(params.upgradeLegacyGrantId)
          ? params.upgradeLegacyGrantId
          : t.grantId;
      const nextCounter = effectiveGrantId !== t.grantId ? 1 : (t.rotationCounter ?? 0) + 1;

      if (effectiveGrantId !== t.grantId) {
        grantRefreshRateLimits.delete(t.grantId);
      }
      if (!rlCur || rlCur.resetAt <= params.now) {
        grantRefreshRateLimits.set(effectiveGrantId, { count: 1, resetAt: params.now + REFRESH_RATE_LIMIT_WINDOW_MS });
      } else {
        grantRefreshRateLimits.set(effectiveGrantId, { count: rlCur.count + 1, resetAt: rlCur.resetAt });
      }

      // Delete ALL prior access & prior used refresh markers for this grant (`<= 3` rows O(1) per grant)
      for (const [h, row] of tokens.entries()) {
        if (row.grantId === t.grantId && h !== params.refreshHash) tokens.delete(h);
      }
      t.grantId = effectiveGrantId;
      t.used = true;
      t.usedAt = params.now;
      t.expiresAt = Math.max(t.expiresAt, params.refreshExpiresAt);
      tokens.set(params.nextAccessHash, {
        grantId: effectiveGrantId,
        kind: 'access',
        clientId: t.clientId,
        clientName: t.clientName,
        scopes: [...t.scopes],
        resource: t.resource,
        userId,
        userRole,
        rotationCounter: nextCounter,
        createdAt: t.createdAt,
        expiresAt: params.accessExpiresAt,
      });
      tokens.set(params.nextRefreshHash, {
        grantId: effectiveGrantId,
        kind: 'refresh',
        clientId: t.clientId,
        clientName: t.clientName,
        scopes: [...t.scopes],
        resource: t.resource,
        userId,
        userRole,
        rotationCounter: nextCounter,
        createdAt: t.createdAt,
        expiresAt: params.refreshExpiresAt,
      });
      return {
        ok: true,
        grantId: effectiveGrantId,
        clientId: t.clientId,
        clientName: t.clientName,
        scopes: [...t.scopes],
        resource: t.resource,
        userId,
        userRole,
        rotationCounter: nextCounter,
      };
    },
    listGrants(now, userId) {
      const byGrant = new Map<string, OAuthGrantSummary>();
      for (const [hash, t] of tokens.entries()) {
        if (t.expiresAt <= now) {
          tokens.delete(hash);
          continue;
        }
        if (t.used) continue;
        const rowUserId = t.userId ?? 'owner';
        if (userId && rowUserId !== userId) continue;
        const prev = byGrant.get(t.grantId);
        if (!prev || t.expiresAt > prev.expiresAt) {
          byGrant.set(t.grantId, {
            grantId: t.grantId,
            clientId: t.clientId,
            clientName: t.clientName,
            scopes: [...t.scopes],
            userId: rowUserId,
            userRole: normalizeRoleForUser(rowUserId, t.userRole),
            createdAt: t.createdAt,
            expiresAt: t.expiresAt,
          });
        }
      }
      return [...byGrant.values()].sort((a, b) => b.createdAt - a.createdAt);
    },
    revokeGrant(grantId, userId) {
      let removed = false;
      for (const [hash, t] of tokens.entries()) {
        if (t.grantId === grantId && (!userId || (t.userId ?? 'owner') === userId)) {
          tokens.delete(hash);
          removed = true;
        }
      }
      if (removed) grantRefreshRateLimits.delete(grantId);
      return removed;
    },
    ...createMemoryCallerKeyMethods(),
    revokeByTokenHash(tokenHash) {
      const t = tokens.get(tokenHash);
      if (!t) return;
      for (const [hash, row] of tokens.entries()) {
        if (row.grantId === t.grantId) tokens.delete(hash);
      }
      grantRefreshRateLimits.delete(t.grantId);
    },
    upsertUser(user) {
      const demoteMemoryUnapprovedOwners = (explicitPinned?: string | null): number => {
        const pinnedOwnerId =
          (explicitPinned && /^[1-9][0-9]{0,19}$/.test(explicitPinned.trim()) ? explicitPinned.trim() : null) ??
          resolvePinnedGitHubOwnerId(callerAuthAls.getStore()?.githubAuthEnv);
        if (!pinnedOwnerId) return 0;
        let count = 0;
        for (const u of users.values()) {
          if (
            u.userId !== 'owner' &&
            u.role === 'owner' &&
            String(u.githubId ?? '') !== pinnedOwnerId &&
            u.promotedByOwnerId !== pinnedOwnerId &&
            u.promotedByOwnerId !== 'owner'
          ) {
            u.role = 'member';
            delete u.promotedByOwnerId;
            u.sessionEpoch = (u.sessionEpoch ?? 1) + 1;
            for (const t of tokens.values()) {
              if ((t.userId ?? 'owner') === u.userId) t.userRole = 'member';
            }
            for (const cd of codes.values()) {
              if ((cd.userId ?? 'owner') === u.userId) cd.userRole = 'member';
            }
            count++;
          }
        }
        return count;
      };
      demoteMemoryUnapprovedOwners(user.reconcilePinnedOwnerId);

      const stripMeta = (u: HubUserRecord): HubUserRecord => {
        const {
          mutationKind: _mk,
          expectedSessionEpoch: _ee,
          expectedRole: _er,
          reconcilePinnedOwnerId: _rp,
          callerIsImmutableFounder: _cif,
          configuredFounderUserId: _cfu,
          allowAlreadyDisabled: _aad,
          disableFailedReason: _dfr,
          mutationAborted: _ma,
          ...clean
        } = u;
        return clean;
      };

      const prev = users.get(user.userId);
      if (user.mutationKind === 'org_reverify') {
        const expectedEpoch =
          typeof user.expectedSessionEpoch === 'number' && user.expectedSessionEpoch >= 1
            ? user.expectedSessionEpoch
            : (user.sessionEpoch ?? 1);
        const expectedRole: UserRole = user.expectedRole ?? user.role;
        if (!prev || prev.disabled || prev.role !== expectedRole || (prev.sessionEpoch ?? 1) !== expectedEpoch) {
          return { ...(prev ? { ...prev } : stripMeta(user)), mutationAborted: true };
        }
        prev.admittedVia = 'org';
        prev.admittedOrg = user.admittedOrg ? user.admittedOrg.toLowerCase() : undefined;
        prev.orgVerifiedAt = user.orgVerifiedAt;
        if (user.encryptedGhToken) prev.encryptedGhToken = user.encryptedGhToken;
        return { ...prev };
      }

      if (user.mutationKind === 'org_revoke') {
        const expectedEpoch =
          typeof user.expectedSessionEpoch === 'number' && user.expectedSessionEpoch >= 1
            ? user.expectedSessionEpoch
            : Math.max(1, (user.sessionEpoch ?? 2) - 1);
        if (!prev || prev.disabled || (prev.sessionEpoch ?? 1) !== expectedEpoch) {
          return { ...(prev ? { ...prev } : stripMeta(user)), mutationAborted: true };
        }
        prev.sessionEpoch = expectedEpoch + 1;
        delete prev.admittedVia;
        delete prev.admittedOrg;
        delete prev.encryptedGhToken;
        delete prev.orgVerifiedAt;
        return { ...prev };
      }

      if (user.mutationKind === 'founder_heal') {
        const pinnedId = (user.githubId ?? user.reconcilePinnedOwnerId ?? '').trim();
        const founderLoginLower = (user.githubLogin ?? user.userId).trim().toLowerCase();
        for (const sq of users.values()) {
          if (
            sq.userId !== user.userId &&
            ((sq.githubLogin ?? '').toLowerCase() === founderLoginLower ||
              (pinnedId && String(sq.githubId ?? '') === pinnedId))
          ) {
            sq.disabled = true;
            sq.role = 'member';
            delete sq.promotedByOwnerId;
            sq.sessionEpoch = (sq.sessionEpoch ?? 1) + 1;
            sq.githubLogin = `__evicted_${sq.userId}`;
            if (pinnedId && String(sq.githubId ?? '') === pinnedId) delete sq.githubId;
            delete sq.admittedVia;
            delete sq.admittedOrg;
            delete sq.encryptedGhToken;
            delete sq.orgVerifiedAt;
            for (const [h, t] of tokens.entries()) {
              if ((t.userId ?? 'owner') === sq.userId) tokens.delete(h);
            }
            for (const [ch, cd] of codes.entries()) {
              if ((cd.userId ?? 'owner') === sq.userId) codes.delete(ch);
            }
          }
        }
        if (pinnedId) demoteMemoryUnapprovedOwners(pinnedId);
        const nextEpoch = prev ? (prev.disabled ? (prev.sessionEpoch ?? 1) + 1 : (prev.sessionEpoch ?? 1)) : 1;
        const healed: HubUserRecord = {
          ...stripMeta(user),
          ...(pinnedId ? { githubId: pinnedId } : {}),
          role: 'owner',
          promotedByOwnerId: pinnedId || 'owner',
          sessionEpoch: nextEpoch,
          disabled: false,
          admittedVia: 'owner',
          createdAt: prev?.createdAt ?? user.createdAt,
          lastLoginAt: user.lastLoginAt,
        };
        delete healed.admittedOrg;
        users.set(user.userId, healed);
        for (const t of tokens.values()) {
          if ((t.userId ?? 'owner') === user.userId) t.userRole = 'owner';
        }
        for (const cd of codes.values()) {
          if ((cd.userId ?? 'owner') === user.userId) cd.userRole = 'owner';
        }
        return { ...healed };
      }

      if (user.mutationKind === 'oauth_login_existing') {
        if (!prev || prev.disabled) {
          return { ...(prev ? { ...prev } : stripMeta(user)), mutationAborted: true };
        }
        const updated: HubUserRecord = {
          ...prev,
          ...(user.githubId ? { githubId: user.githubId } : {}),
          githubLogin: user.githubLogin ?? prev.githubLogin,
          ...(user.avatarUrl ? { avatarUrl: user.avatarUrl } : {}),
          admittedVia: user.admittedVia,
          ...(user.admittedOrg ? { admittedOrg: user.admittedOrg.toLowerCase() } : {}),
          ...(user.encryptedGhToken ? { encryptedGhToken: user.encryptedGhToken } : {}),
          ...(user.orgVerifiedAt !== undefined ? { orgVerifiedAt: user.orgVerifiedAt } : {}),
          lastLoginAt: user.lastLoginAt,
        };
        if (!user.avatarUrl) delete updated.avatarUrl;
        if (!user.admittedOrg) delete updated.admittedOrg;
        if (!user.encryptedGhToken) delete updated.encryptedGhToken;
        if (user.orgVerifiedAt === undefined) delete updated.orgVerifiedAt;
        users.set(user.userId, updated);
        return { ...updated };
      }

      if (user.mutationKind === 'oauth_login_new') {
        if (prev) {
          if (prev.disabled) {
            return { ...prev, mutationAborted: true };
          }
          const updated: HubUserRecord = {
            ...prev,
            ...(user.githubId ? { githubId: user.githubId } : {}),
            githubLogin: user.githubLogin ?? prev.githubLogin,
            ...(user.avatarUrl ? { avatarUrl: user.avatarUrl } : {}),
            admittedVia: user.admittedVia,
            ...(user.admittedOrg ? { admittedOrg: user.admittedOrg.toLowerCase() } : {}),
            ...(user.encryptedGhToken ? { encryptedGhToken: user.encryptedGhToken } : {}),
            ...(user.orgVerifiedAt !== undefined ? { orgVerifiedAt: user.orgVerifiedAt } : {}),
            lastLoginAt: user.lastLoginAt,
          };
          users.set(user.userId, updated);
          return { ...updated };
        }
        const fresh: HubUserRecord = {
          ...stripMeta(user),
          role: 'member',
          sessionEpoch: 1,
          disabled: false,
          ...(user.admittedOrg ? { admittedOrg: user.admittedOrg.toLowerCase() } : {}),
        };
        delete fresh.promotedByOwnerId;
        users.set(user.userId, fresh);
        return { ...fresh };
      }

      if (user.mutationKind === 'admin_disable') {
        const resolvedPin = resolvePinnedGitHubOwnerId(callerAuthAls.getStore()?.githubAuthEnv);
        const founderUserId =
          user.configuredFounderUserId !== undefined
            ? (user.configuredFounderUserId ?? '')
            : resolvedPin
              ? `gh_${resolvedPin}`
              : '';
        if (user.userId === 'owner' || (founderUserId !== '' && user.userId === founderUserId)) {
          return {
            ...(prev ? { ...prev } : stripMeta(user)),
            mutationAborted: true,
            disableFailedReason: 'founder_protected',
          };
        }
        if (!prev) {
          return { ...stripMeta(user), disabled: true, mutationAborted: true, disableFailedReason: 'not_found' };
        }
        const callerIsFounder = user.callerIsImmutableFounder === true;
        if (!callerIsFounder && prev.role === 'owner') {
          return { ...prev, mutationAborted: true, disableFailedReason: 'owner_protected' };
        }
        if (prev.disabled) {
          if (user.allowAlreadyDisabled) {
            for (const [h, t] of tokens.entries()) {
              if ((t.userId ?? 'owner') === user.userId) {
                grantRefreshRateLimits.delete(t.grantId);
                tokens.delete(h);
              }
            }
            for (const [ch, cd] of codes.entries()) {
              if ((cd.userId ?? 'owner') === user.userId) codes.delete(ch);
            }
            return { ...prev, ...computeMemoryUserTokenStats(user.userId) };
          }
          return { ...prev, mutationAborted: true, disableFailedReason: 'already_disabled' };
        }
        prev.role = 'member';
        delete prev.promotedByOwnerId;
        prev.disabled = true;
        prev.sessionEpoch = (prev.sessionEpoch ?? 1) + 1;
        if (user.githubLogin) prev.githubLogin = user.githubLogin;
        delete prev.admittedVia;
        delete prev.admittedOrg;
        delete prev.encryptedGhToken;
        delete prev.orgVerifiedAt;
        for (const [h, t] of tokens.entries()) {
          if ((t.userId ?? 'owner') === user.userId) {
            grantRefreshRateLimits.delete(t.grantId);
            tokens.delete(h);
          }
        }
        for (const [ch, cd] of codes.entries()) {
          if ((cd.userId ?? 'owner') === user.userId) codes.delete(ch);
        }
        return { ...prev, ...computeMemoryUserTokenStats(user.userId) };
      }

      if (user.mutationKind === 'demote_unapproved_owner' || user.mutationKind === 'admin_role') {
        if (!prev || prev.disabled) {
          return { ...(prev ? { ...prev } : stripMeta(user)), mutationAborted: true };
        }
        const nextRole: UserRole = user.mutationKind === 'demote_unapproved_owner' ? 'member' : user.role;
        prev.role = nextRole;
        if (nextRole === 'owner' && user.promotedByOwnerId) {
          prev.promotedByOwnerId = user.promotedByOwnerId;
        } else {
          delete prev.promotedByOwnerId;
        }
        prev.sessionEpoch = (prev.sessionEpoch ?? 1) + 1;
        for (const t of tokens.values()) {
          if ((t.userId ?? 'owner') === user.userId) t.userRole = nextRole;
        }
        for (const cd of codes.values()) {
          if ((cd.userId ?? 'owner') === user.userId) cd.userRole = nextRole;
        }
        return { ...prev };
      }

      const isDisabled = Boolean(user.disabled);
      if (!isDisabled && prev?.disabled) {
        return { ...prev, mutationAborted: true };
      }
      const copy: HubUserRecord = {
        ...stripMeta(user),
        ...(user.admittedOrg ? { admittedOrg: user.admittedOrg.toLowerCase() } : {}),
        ...(isDisabled ? { encryptedGhToken: undefined } : {}),
        sessionEpoch:
          typeof user.sessionEpoch === 'number' && user.sessionEpoch >= 1
            ? user.sessionEpoch
            : (prev?.sessionEpoch ?? 1),
        disabled: isDisabled,
      };
      if (copy.role === 'owner' && !copy.promotedByOwnerId && prev?.promotedByOwnerId) {
        copy.promotedByOwnerId = prev.promotedByOwnerId;
      }
      if (isDisabled || copy.role !== 'owner') {
        delete copy.promotedByOwnerId;
      }
      if (isDisabled) {
        delete copy.encryptedGhToken;
      }
      users.set(user.userId, copy);
      if (copy.disabled) {
        for (const [h, t] of tokens.entries()) {
          if ((t.userId ?? 'owner') === user.userId) tokens.delete(h);
        }
        for (const [ch, cd] of codes.entries()) {
          if ((cd.userId ?? 'owner') === user.userId) codes.delete(ch);
        }
      }
      return { ...copy };
    },
    getUser(userId) {
      const pinnedOwnerId = resolvePinnedGitHubOwnerId(callerAuthAls.getStore()?.githubAuthEnv);
      if (pinnedOwnerId) {
        this.enforcePinnedFounderOwners?.(pinnedOwnerId);
      }
      const u = users.get(userId);
      return u ? { ...u, ...computeMemoryUserTokenStats(userId) } : null;
    },
    listUsers() {
      const pinnedOwnerId = resolvePinnedGitHubOwnerId(callerAuthAls.getStore()?.githubAuthEnv);
      if (pinnedOwnerId) {
        this.enforcePinnedFounderOwners?.(pinnedOwnerId);
      }
      return [...users.values()]
        .filter((u) => !u.disabled)
        .map(({ encryptedGhToken: _omitSecret, ...u }) => ({ ...u, ...computeMemoryUserTokenStats(u.userId) }))
        .sort((a, b) => b.lastLoginAt - a.lastLoginAt);
    },
    countUsers() {
      let c = 0;
      for (const k of users.keys()) {
        if (k !== 'owner') c++;
      }
      return c;
    },
    updateUserRole(userId, role, promotedByOwnerId) {
      if (userId === 'owner' && role !== 'owner') return false;
      const u = users.get(userId);
      if (!u || u.disabled) return false;
      u.role = role;
      if (role === 'owner' && promotedByOwnerId) {
        u.promotedByOwnerId = promotedByOwnerId;
      } else {
        delete u.promotedByOwnerId;
      }
      u.sessionEpoch = (u.sessionEpoch ?? 1) + 1;
      for (const t of tokens.values()) {
        if ((t.userId ?? 'owner') === userId) t.userRole = role;
      }
      for (const cd of codes.values()) {
        if ((cd.userId ?? 'owner') === userId) cd.userRole = role;
      }
      return true;
    },
    enforcePinnedFounderOwners(pinnedOwnerId) {
      if (!pinnedOwnerId || !/^[1-9][0-9]{0,19}$/.test(pinnedOwnerId.trim())) return 0;
      const cleanPin = pinnedOwnerId.trim();
      let count = 0;
      for (const u of users.values()) {
        if (
          u.userId !== 'owner' &&
          u.role === 'owner' &&
          String(u.githubId ?? '') !== cleanPin &&
          u.promotedByOwnerId !== cleanPin &&
          u.promotedByOwnerId !== 'owner'
        ) {
          u.role = 'member';
          delete u.promotedByOwnerId;
          u.sessionEpoch = (u.sessionEpoch ?? 1) + 1;
          for (const t of tokens.values()) {
            if ((t.userId ?? 'owner') === u.userId) t.userRole = 'member';
          }
          for (const cd of codes.values()) {
            if ((cd.userId ?? 'owner') === u.userId) cd.userRole = 'member';
          }
          count++;
        }
      }
      return count;
    },
    resolveMcpAccessToken(params) {
      const token = this.getAccessToken(params.tokenHash, params.now) as OAuthTokenRecord | null;
      if (!token) return { token: null, user: null };
      const uid = token.userId ?? 'owner';
      if (uid === 'owner') return { token, user: null };
      if (params.pinnedOwnerId) {
        this.enforcePinnedFounderOwners?.(params.pinnedOwnerId);
      }
      const user = (this.getUser!(uid) as HubUserRecord | null) ?? null;
      return { token, user };
    },
    checkAuthLockout(bucket, now, maxFailures = RATE_LIMIT_MAX_FAILURES) {
      if (bucket.startsWith('revoked_admin:')) {
        const exp = adminRevocations.get(bucket);
        if (exp === undefined || exp <= now) {
          if (exp !== undefined) adminRevocations.delete(bucket);
          return { allowed: true, retryAfterSec: 0 };
        }
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil((exp - now) / 1_000)) };
      }
      const cur = failures.get(bucket);
      if (!cur || cur.resetAt <= now) {
        if (cur) failures.delete(bucket);
        return { allowed: true, retryAfterSec: 0 };
      }
      if (cur.count >= maxFailures) {
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil((cur.resetAt - now) / 1_000)) };
      }
      return { allowed: true, retryAfterSec: 0 };
    },
    recordAuthFailure(bucket, now, windowMs, maxFailures) {
      if (bucket.startsWith('revoked_admin:')) {
        for (const [k, exp] of adminRevocations.entries()) {
          if (exp <= now) adminRevocations.delete(k);
        }
        while (adminRevocations.size >= 4096) {
          const oldest = adminRevocations.keys().next().value;
          if (oldest === undefined) break;
          adminRevocations.delete(oldest);
        }
        adminRevocations.set(bucket, now + windowMs);
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil(windowMs / 1_000)) };
      }
      for (const [b, v] of failures.entries()) {
        if (v.resetAt <= now) failures.delete(b);
      }
      const cur = failures.get(bucket);
      if (!cur) {
        if (failures.size >= MAX_AUTH_FAILURE_BUCKETS) {
          for (const [b, v] of failures.entries()) {
            if (v.count < maxFailures) {
              failures.delete(b);
              break;
            }
          }
        }
        failures.set(bucket, { count: 1, resetAt: now + windowMs });
        return { allowed: true, retryAfterSec: 0 };
      }
      cur.count++;
      if (cur.count > maxFailures) {
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil((cur.resetAt - now) / 1_000)) };
      }
      return { allowed: true, retryAfterSec: 0 };
    },
    clearAuthFailures(bucket) {
      if (bucket.startsWith('revoked_admin:')) {
        adminRevocations.delete(bucket);
        return;
      }
      failures.delete(bucket);
    },
  };
}

export function normalizeScopes(rawScope: string | null | undefined): string[] {
  const parsed = parseRequestedScopes(rawScope);
  return parsed.ok ? parsed.scopes : [];
}
