/** The dashboard's state poll and the user list. */
import { queryHostGapRadar } from '../gap-radar';
import { type PublicMcpServerSummary, toPublicMcpServerSummary, validateVaultMasterKey } from '../mcp-vault';
import type { AdminSessionContext } from './context';
import { adminJson } from './http';

/** Members get their own grants and connectors; fleet, events and users are owner-only. */
export async function handleState(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, session, userId } = c;

  if (path === '/admin/api/state' && request.method === 'GET') {
    const state = await deps.getState();
    const viewer = {
      userId: session.userId,
      role: session.role,
      ...(session.githubLogin ? { githubLogin: session.githubLogin } : {}),
      ...(session.avatarUrl ? { avatarUrl: session.avatarUrl } : {}),
    };
    const mcpServers: PublicMcpServerSummary[] = deps.vaultStore
      ? (await deps.vaultStore.listServers(userId)).map(toPublicMcpServerSummary)
      : [];
    const vaultConfigured = validateVaultMasterKey(deps.vaultMasterKey).ok;
    if (session.role !== 'owner') {
      const ownGrants = (state.grants ?? []).filter((g) => (g.userId ?? 'owner') === session.userId);
      return adminJson(
        {
          viewer,
          userId,
          vaultConfigured,
          mcpServers,
          connected: state.connected,
          agents: [],
          affinities: [],
          grants: ownGrants,
          mcpClients: [],
          events: [],
          users: [],
        },
        200,
      );
    }
    const [rawUsers, updateStatus, devTelemetry, gapRadar, trackerList] = await Promise.all([
      state.users ? Promise.resolve(state.users) : Promise.resolve(deps.oauthStore.listUsers?.() ?? []),
      deps.getUpdateStatus ? deps.getUpdateStatus(state.agents).catch(() => undefined) : Promise.resolve(undefined),
      deps.getTelemetrySettings ? deps.getTelemetrySettings().catch(() => undefined) : Promise.resolve(undefined),
      deps.metaDb ? queryHostGapRadar({ metaDb: deps.metaDb, days: 7, limit: 10 }).catch(() => undefined) : Promise.resolve(undefined),
      deps.getTrackerListStatus ? deps.getTrackerListStatus().catch(() => undefined) : Promise.resolve(undefined),
    ]);
    const users = rawUsers.map(({ encryptedGhToken: _omitGhSecret, ...u }) => {
      const storedTokenCount = Number(u.storedTokenCount ?? u.tokenCount ?? 0);
      return {
        ...u,
        tokenCount: storedTokenCount,
        storedTokenCount,
        activeTokenCount: Number(u.activeTokenCount ?? 0),
        usedTokenCount: Number(u.usedTokenCount ?? 0),
        grantCount: Number(u.grantCount ?? 0),
      };
    });
    const totalStoredTokens = users.reduce((sum, u) => sum + u.storedTokenCount, 0);
    return adminJson(
      {
        ...state,
        viewer,
        users,
        totalStoredTokens,
        userId,
        vaultConfigured,
        mcpServers,
        ...(gapRadar ? { hostGaps: gapRadar.hosts } : {}),
        ...(updateStatus ? { updateStatus } : {}),
        ...(devTelemetry ? { devTelemetry } : {}),
        ...(trackerList ? { trackerList } : {}),
      },
      200,
    );
  }

  return null;
}

export async function handleUserList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/users' && request.method === 'GET') {
    if (session.role !== 'owner') {
      return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    }
    const rawUsers = await Promise.resolve(deps.oauthStore.listUsers?.() ?? []);
    const users = rawUsers.map(({ encryptedGhToken: _omitGhSecret, ...u }) => {
      const storedTokenCount = Number(u.storedTokenCount ?? u.tokenCount ?? 0);
      return {
        ...u,
        tokenCount: storedTokenCount,
        storedTokenCount,
        activeTokenCount: Number(u.activeTokenCount ?? 0),
        usedTokenCount: Number(u.usedTokenCount ?? 0),
        grantCount: Number(u.grantCount ?? 0),
      };
    });
    const totalStoredTokens = users.reduce((sum, u) => sum + u.storedTokenCount, 0);
    return adminJson({ ok: true, users, totalStoredTokens }, 200);
  }

  return null;
}
