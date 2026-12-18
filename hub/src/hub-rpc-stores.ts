/** The hub's stores as seen from the Worker: each call is an RPC to the primary shard's `AgentHubDO`. */
import type { ActivityStore } from './activity-log';
import type { AgentHubDO } from './agent-hub-do';
import { type ApiKeyVaultStore, createApiKeyVaultStore } from './api-keys';
import type { McpVaultStore } from './mcp-vault';
import type { OAuthStore } from './oauth';

export function hubOAuthStore(hub: () => DurableObjectStub<AgentHubDO>): OAuthStore {
  const enforcePinnedFounderOwnersWithFallback = async (pinnedOwnerId: string): Promise<number> => {
    const stub = hub() as unknown as Partial<AgentHubDO>;
    if (typeof stub.oauthEnforcePinnedFounderOwners === 'function') {
      return await stub.oauthEnforcePinnedFounderOwners(pinnedOwnerId);
    }
    const users = await hub().oauthListUsers();
    let demoted = 0;
    for (const u of users) {
      if (
        u.userId !== 'owner' &&
        u.role === 'owner' &&
        String(u.githubId ?? '') !== pinnedOwnerId &&
        u.promotedByOwnerId !== pinnedOwnerId &&
        u.promotedByOwnerId !== 'owner'
      ) {
        await hub().oauthUpsertUser({
          ...u,
          role: 'member',
          promotedByOwnerId: undefined,
          sessionEpoch: (u.sessionEpoch ?? 1) + 1,
          mutationKind: 'demote_unapproved_owner',
          reconcilePinnedOwnerId: pinnedOwnerId,
        });
        demoted++;
      }
    }
    return demoted;
  };

  return {
    putClient: (c) => hub().oauthPutClient(c),
    getClient: (id) => hub().oauthGetClient(id),
    putCode: (c) => hub().oauthPutCode(c),
    consumeCode: (h, now) => hub().oauthConsumeCode(h, now),
    putTokenPair: (p) => hub().oauthPutTokenPair(p),
    getAccessToken: (h, now) => hub().oauthGetAccessToken(h, now),
    consumeRefreshToken: (h, now) => hub().oauthConsumeRefreshToken(h, now),
    getRefreshTokenLineageHint: async (h, now) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.oauthGetRefreshTokenLineageHint === 'function') {
        return await stub.oauthGetRefreshTokenLineageHint(h, now);
      }
      return null;
    },
    rotateRefreshToken: (p) => hub().oauthRotateRefreshToken(p),
    listGrants: (now, userId) => hub().oauthListGrants(now, userId),
    revokeGrant: (id, userId) => hub().oauthRevokeGrant(id, userId),
    revokeByTokenHash: (h) => hub().oauthRevokeByTokenHash(h),
    // Guarded like resolveMcpAccessToken: a hub object without the caller-key RPCs simply has no named keys.
    createCallerKey: async (k) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.oauthCreateCallerKey !== 'function') throw new Error('caller_keys_unavailable');
      await stub.oauthCreateCallerKey(k);
    },
    listCallerKeys: async () => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.oauthListCallerKeys === 'function' ? await stub.oauthListCallerKeys() : [];
    },
    revokeCallerKey: async (id, now, actor) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.oauthRevokeCallerKey === 'function' ? await stub.oauthRevokeCallerKey(id, now, actor) : false;
    },
    renameCallerKey: async (id, name, now, actor) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.oauthRenameCallerKey === 'function' ? await stub.oauthRenameCallerKey(id, name, now, actor) : false;
    },
    resolveCallerKey: async (params) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.oauthResolveCallerKey === 'function' ? await stub.oauthResolveCallerKey(params) : { status: 'invalid' as const };
    },
    listCallerKeyEvents: async (limit) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.oauthListCallerKeyEvents === 'function' ? await stub.oauthListCallerKeyEvents(limit) : [];
    },
    recordLegacyCallerTokenUse: async (batch) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.oauthRecordLegacyCallerTokenUse === 'function') await stub.oauthRecordLegacyCallerTokenUse(batch);
    },
    listLegacyCallerTokenUsage: async () => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.oauthListLegacyCallerTokenUsage === 'function' ? await stub.oauthListLegacyCallerTokenUsage() : [];
    },
    checkAuthLockout: (b, now, m) => hub().oauthCheckAuthLockout(b, now, m),
    recordAuthFailure: (b, now, w, m) => hub().oauthRecordAuthFailure(b, now, w, m),
    clearAuthFailures: (b) => hub().oauthClearAuthFailures(b),
    upsertUser: (u) => hub().oauthUpsertUser(u),
    getUser: (id) => hub().oauthGetUser(id),
    listUsers: () => hub().oauthListUsers(),
    countUsers: () => hub().oauthCountUsers(),
    updateUserRole: (id, role, promotedByOwnerId) => hub().oauthUpdateUserRole(id, role, promotedByOwnerId),
    resolveMcpAccessToken: async (params) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.oauthResolveMcpAccessToken === 'function') {
        return await stub.oauthResolveMcpAccessToken(params);
      }
      const token = await hub().oauthGetAccessToken(params.tokenHash, params.now);
      if (!token) return { token: null, user: null };
      const uid = token.userId ?? 'owner';
      if (uid === 'owner') return { token, user: null };
      if (params.pinnedOwnerId) {
        await enforcePinnedFounderOwnersWithFallback(params.pinnedOwnerId);
      }
      const user = typeof stub.oauthGetUser === 'function' ? await stub.oauthGetUser(uid) : null;
      return { token, user };
    },
    enforcePinnedFounderOwners: enforcePinnedFounderOwnersWithFallback,
  };
}

export function hubMcpVaultStore(hub: () => DurableObjectStub<AgentHubDO>, cacheScope?: object): McpVaultStore {
  return {
    ...(cacheScope ? { cacheScope } : {}),
    listServers: async (userId) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.vaultListServers === 'function' ? await stub.vaultListServers(userId) : [];
    },
    getServer: async (userId, slugOrDomain) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.vaultGetServer === 'function' ? await stub.vaultGetServer(userId, slugOrDomain) : null;
    },
    upsertServer: async (row) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.vaultUpsertServer === 'function') await stub.vaultUpsertServer(row);
    },
    resealServerSecret: async (params) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.vaultResealServerSecret === 'function'
        ? await stub.vaultResealServerSecret(params)
        : false;
    },
    deleteServer: async (userId, slug) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.vaultDeleteServer === 'function' ? await stub.vaultDeleteServer(userId, slug) : false;
    },
    putOAuthState: async (row) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.vaultPutOAuthState === 'function') await stub.vaultPutOAuthState(row);
    },
    consumeOAuthState: async (stateHash, userId, now) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.vaultConsumeOAuthState === 'function'
        ? await stub.vaultConsumeOAuthState(stateHash, userId, now)
        : null;
    },
  };
}

export function hubApiKeyVaultStore(hub: () => DurableObjectStub<AgentHubDO>): ApiKeyVaultStore {
  return createApiKeyVaultStore({
    getEncryptedRow: async (userId, provider) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.apiKeyGetEncryptedRow === 'function'
        ? await stub.apiKeyGetEncryptedRow(userId, provider)
        : null;
    },
    putEncryptedRow: async (row) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.apiKeyPutEncryptedRow === 'function') await stub.apiKeyPutEncryptedRow(row);
    },
    listUserKeys: async (userId) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.apiKeyListUserKeys === 'function' ? await stub.apiKeyListUserKeys(userId) : [];
    },
    deleteUserKey: async (userId, provider) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      return typeof stub.apiKeyDeleteUserKey === 'function' ? await stub.apiKeyDeleteUserKey(userId, provider) : false;
    },
  });
}

export function hubActivityProxy(hub: () => DurableObjectStub<AgentHubDO>): ActivityStore {
  return {
    recordEvent: (ev) =>
      hub()
        .recordHubEvents([ev])
        .catch(() => undefined),
    listEvents: async () => (await hub().getPortalState(Date.now())).events ?? [],
    clearEvents: () =>
      hub()
        .clearHubEvents()
        .catch(() => undefined),
    recordMcpCall: (p) =>
      hub()
        .recordMcpCall(p)
        .catch(() => undefined),
    recordMcpTurn: (p) => {
      const stub = hub() as unknown as Partial<AgentHubDO>;
      if (typeof stub.recordMcpTurn === 'function') {
        return stub.recordMcpTurn(p).catch(() => undefined);
      }
      return hub()
        .recordMcpCall(p)
        .then(() => (p.event ? hub().recordHubEvents([p.event]) : undefined))
        .catch(() => undefined);
    },
    listMcpClients: async () => (await hub().getPortalState(Date.now())).mcpClients ?? [],
  };
}
