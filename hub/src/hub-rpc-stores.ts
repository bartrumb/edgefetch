/** The hub's stores as seen from the Worker: each call is an RPC to the primary shard's `AgentHubDO`. */
import type { ActivityStore } from './activity-log';
import type { AgentHubDO } from './agent-hub-do';
import { type ApiKeyVaultStore, createApiKeyVaultStore } from './api-keys';
import type { McpVaultStore } from './mcp-vault';
import type { OAuthStore } from './oauth';

type Hub = () => DurableObjectStub<AgentHubDO>;

export function hubOAuthStore(hub: Hub): OAuthStore {
  return {
    putClient: (c) => hub().oauthPutClient(c),
    getClient: (id) => hub().oauthGetClient(id),
    putCode: (c) => hub().oauthPutCode(c),
    consumeCode: (h, now) => hub().oauthConsumeCode(h, now),
    putTokenPair: (p) => hub().oauthPutTokenPair(p),
    getAccessToken: (h, now) => hub().oauthGetAccessToken(h, now),
    consumeRefreshToken: (h, now) => hub().oauthConsumeRefreshToken(h, now),
    getRefreshTokenLineageHint: (h, now) => hub().oauthGetRefreshTokenLineageHint(h, now),
    rotateRefreshToken: (p) => hub().oauthRotateRefreshToken(p),
    listGrants: (now, userId) => hub().oauthListGrants(now, userId),
    revokeGrant: (id, userId) => hub().oauthRevokeGrant(id, userId),
    revokeByTokenHash: (h) => hub().oauthRevokeByTokenHash(h),
    createCallerKey: (k) => hub().oauthCreateCallerKey(k),
    listCallerKeys: () => hub().oauthListCallerKeys(),
    revokeCallerKey: (id, now, actor) => hub().oauthRevokeCallerKey(id, now, actor),
    renameCallerKey: (id, name, now, actor) => hub().oauthRenameCallerKey(id, name, now, actor),
    resolveCallerKey: (params) => hub().oauthResolveCallerKey(params),
    listCallerKeyEvents: (limit) => hub().oauthListCallerKeyEvents(limit),
    recordLegacyCallerTokenUse: (batch) => hub().oauthRecordLegacyCallerTokenUse(batch),
    listLegacyCallerTokenUsage: () => hub().oauthListLegacyCallerTokenUsage(),
    checkAuthLockout: (b, now, m) => hub().oauthCheckAuthLockout(b, now, m),
    recordAuthFailure: (b, now, w, m) => hub().oauthRecordAuthFailure(b, now, w, m),
    clearAuthFailures: (b) => hub().oauthClearAuthFailures(b),
    upsertUser: (u) => hub().oauthUpsertUser(u),
    getUser: (id) => hub().oauthGetUser(id),
    listUsers: () => hub().oauthListUsers(),
    countUsers: () => hub().oauthCountUsers(),
    updateUserRole: (id, role, promotedByOwnerId) => hub().oauthUpdateUserRole(id, role, promotedByOwnerId),
    resolveMcpAccessToken: (params) => hub().oauthResolveMcpAccessToken(params),
    enforcePinnedFounderOwners: (pinnedOwnerId) => hub().oauthEnforcePinnedFounderOwners(pinnedOwnerId),
  };
}

export function hubMcpVaultStore(hub: Hub, cacheScope?: object): McpVaultStore {
  return {
    ...(cacheScope ? { cacheScope } : {}),
    listServers: (userId) => hub().vaultListServers(userId),
    getServer: (userId, slugOrDomain) => hub().vaultGetServer(userId, slugOrDomain),
    upsertServer: (row) => hub().vaultUpsertServer(row),
    resealServerSecret: (params) => hub().vaultResealServerSecret(params),
    deleteServer: (userId, slug) => hub().vaultDeleteServer(userId, slug),
    putOAuthState: (row) => hub().vaultPutOAuthState(row),
    consumeOAuthState: (stateHash, userId, now) => hub().vaultConsumeOAuthState(stateHash, userId, now),
  };
}

export function hubApiKeyVaultStore(hub: Hub): ApiKeyVaultStore {
  return createApiKeyVaultStore({
    getEncryptedRow: (userId, provider) => hub().apiKeyGetEncryptedRow(userId, provider),
    putEncryptedRow: (row) => hub().apiKeyPutEncryptedRow(row),
    listUserKeys: (userId) => hub().apiKeyListUserKeys(userId),
    deleteUserKey: (userId, provider) => hub().apiKeyDeleteUserKey(userId, provider),
  });
}

/** Activity is best effort: a hub that cannot record an event never fails the request that caused it. */
export function hubActivityProxy(hub: Hub): ActivityStore {
  const bestEffort = (write: Promise<unknown>): Promise<void> =>
    write.then(
      () => undefined,
      () => undefined,
    );
  return {
    recordEvent: (ev) => bestEffort(hub().recordHubEvents([ev])),
    recordEvents: (evs) => bestEffort(hub().recordHubEvents(evs)),
    listEvents: async () => (await hub().getPortalState(Date.now())).events ?? [],
    clearEvents: () => bestEffort(hub().clearHubEvents()),
    recordMcpCall: (p) => bestEffort(hub().recordMcpCall(p)),
    recordMcpTurn: (p) => bestEffort(hub().recordMcpTurn(p)),
    listMcpClients: async () => (await hub().getPortalState(Date.now())).mcpClients ?? [],
  };
}
