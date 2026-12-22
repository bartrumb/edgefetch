/** The hub's shards: reaching one, listing the nodes of all, and sending a fetch to one that can take it. */
import {
  type AffinityPin,
  type AgentAttachment,
  type AgentDispatchResult,
  type ArtifactDispatchPolicy,
  type FleetView,
  runFleetPlan,
} from '../agent-hub';
import type { Env } from '../env';
import { hubShardNames } from '../hub-shards';
import { callCoreWasm } from '../wasm-bridge';

let multiShardCursor = 0;

export type Shards = ReturnType<typeof createShards>;

export function createShards(env: Env) {
  const shardNames = hubShardNames(env.HUB_SHARDS);
  const hubShard = (name = shardNames[0]) => env.AGENT_HUB.get(env.AGENT_HUB.idFromName(name));
  const hub = () => hubShard();

  const rotatedShardNames = (hint?: string | { url?: string; body?: string }): string[] => {
    if (shardNames.length <= 1) return shardNames;
    const req: Record<string, unknown> = { shardSeq: multiShardCursor++, shards: shardNames };
    if (typeof hint === 'string') req.shardHint = hint;
    else if (hint?.url) req.shardHintUrl = hint.url;
    else if (hint?.body && hint.body.length <= 1 << 20) req.shardHintBody = hint.body;
    try {
      return runFleetPlan(req).shardOrder ?? shardNames;
    } catch {
      return shardNames;
    }
  };

  interface MergedShardResult {
    connected: number;
    distinctPublicIps: number;
    trackerListVersion: string | null;
    picks: Array<{ partIndex: number; agentIndex: number; lastJobAt: number; jobsOk: number; jobsErr: number }>;
    affinities?: AffinityPin[];
  }

  const mergeShardSnapshots = (parts: FleetView[], affinities?: AffinityPin[][]): { fleet: FleetView; affinities?: AffinityPin[] } => {
    const merged = callCoreWasm<MergedShardResult>('fleet_merge_shards', {
      parts: parts.map((p) => ({
        trackerListVersion: p.trackerListVersion,
        agents: p.agents.map((a) => ({
          siteId: a.siteId,
          publicIp: a.publicIp,
          connectedAt: a.connectedAt,
          lastJobAt: a.lastJobAt,
          jobsOk: a.jobsOk,
          jobsErr: a.jobsErr,
        })),
      })),
      ...(affinities ? { affinities } : {}),
    });
    const agents: AgentAttachment[] = merged.picks.map((pick) => {
      const base = parts[pick.partIndex]!.agents[pick.agentIndex]!;
      return { ...base, lastJobAt: pick.lastJobAt, jobsOk: pick.jobsOk, jobsErr: pick.jobsErr };
    });
    return {
      fleet: {
        connected: merged.connected,
        distinctPublicIps: merged.distinctPublicIps,
        trackerListVersion: merged.trackerListVersion ?? null,
        agents,
      },
      affinities: merged.affinities,
    };
  };

  const mergeAgentsAcrossShards = async () =>
    shardNames.length === 1
      ? hub().listAgents()
      : mergeShardSnapshots(await Promise.all(shardNames.map((n) => hubShard(n).listAgents()))).fleet;

  const getMergedPortalState = async (now: number) => {
    const primary = await hub().getPortalState(now);
    if (shardNames.length === 1) return primary;
    const extras = await Promise.all(
      shardNames.slice(1).map(async (sName) => ({ fleet: await hubShard(sName).listAgents(), affinities: await hubShard(sName).listAffinities() })),
    );
    const { fleet: mergedFleet, affinities } = mergeShardSnapshots(
      [primary, ...extras.map((e) => e.fleet)],
      [primary.affinities, ...extras.map((e) => e.affinities)],
    );
    return {
      ...primary,
      ...mergedFleet,
      affinities: affinities ?? [],
    };
  };

  const dispatchAcrossShards = async (
    rawBody: string,
    traceMap: Record<string, string>,
    preferredSite?: string,
    policy?: ArtifactDispatchPolicy,
    robotsBypassHosts?: string[],
  ): Promise<AgentDispatchResult> => {
    let lastRes: AgentDispatchResult | undefined;
    let lastErr: unknown;
    const ordered =
      shardNames.length > 1 && !preferredSite
        ? rotatedShardNames({ body: rawBody })
        : shardNames;
    for (const sName of ordered) {
      try {
        const out = await hubShard(sName).dispatchFetch(rawBody, traceMap, preferredSite, policy, robotsBypassHosts);
        if (out.ok || shardNames.length === 1 || out.error === 'bad_request' || out.error === 'too_large') {
          return out;
        }
        lastRes = out;
      } catch (err) {
        lastErr = err;
      }
    }
    if (lastRes) return lastRes;
    throw lastErr instanceof Error ? lastErr : new Error('hub_shard_unavailable');
  };

  return { shardNames, hubShard, hub, rotatedShardNames, mergeAgentsAcrossShards, getMergedPortalState, dispatchAcrossShards };
}
