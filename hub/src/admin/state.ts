/** The dashboard's state poll and the user list. */
import { queryHostGapRadar } from '../gap-radar';
import { type PublicMcpServerSummary, toPublicMcpServerSummary, validateVaultMasterKey } from '../mcp-vault';
import type { HubUserRecord } from '../oauth';
import { oauthLimits } from '../oauth/rules';
import type { AdminSessionContext } from './context';
import { adminJson } from './http';

/** The users without their sealed GitHub token, and how many token rows they hold together. */
function listedUsers(rows: HubUserRecord[]) {
  const users = rows.map(({ encryptedGhToken: _omitGhSecret, ...u }) => ({ ...u, tokenCount: u.storedTokenCount ?? 0 }));
  return { users, totalStoredTokens: users.reduce((sum, u) => sum + u.tokenCount, 0) };
}

/** Members get their own grants and connectors; fleet, events and users are owner-only. */
export async function readState({ deps, session, userId }: AdminSessionContext): Promise<Response> {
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
  const { gapRadarDays, gapRadarLimit } = oauthLimits().adminPolicy;
  const warnStateErr = (label: string) => (err: unknown) => {
    console.warn(JSON.stringify({ msg: 'edgefetch.admin_state_partial_failed', section: label, error: err instanceof Error ? err.message : String(err) }));
    return undefined;
  };
  const [rawUsers, updateStatus, devTelemetry, gapRadar, trackerList] = await Promise.all([
    state.users ? Promise.resolve(state.users) : deps.oauthStore.listUsers(),
    deps.getUpdateStatus ? deps.getUpdateStatus(state.agents).catch(warnStateErr('updateStatus')) : Promise.resolve(undefined),
    deps.getTelemetrySettings ? deps.getTelemetrySettings().catch(warnStateErr('devTelemetry')) : Promise.resolve(undefined),
    deps.metaDb ? queryHostGapRadar({ metaDb: deps.metaDb, days: gapRadarDays, limit: gapRadarLimit }).catch(warnStateErr('gapRadar')) : Promise.resolve(undefined),
    deps.getTrackerListStatus ? deps.getTrackerListStatus().catch(warnStateErr('trackerList')) : Promise.resolve(undefined),
  ]);
  return adminJson(
    {
      ...state,
      viewer,
      ...listedUsers(rawUsers),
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

export async function listUsers({ deps }: AdminSessionContext): Promise<Response> {
  return adminJson({ ok: true, ...listedUsers(await deps.oauthStore.listUsers()) });
}
