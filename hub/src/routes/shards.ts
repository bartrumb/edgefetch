/** The hub's shards: reaching one, listing the nodes of all, and sending a fetch to one that can take it. */
import {
  type AffinityPin,
  type AgentAttachment,
  type AgentDispatchResult,
  type ArtifactDispatchPolicy,
  extractDistinctHostsFromBody,
  runFleetPlan,
} from '../agent-hub';
import type { Env } from '../env';

let multiShardCursor = 0;

export type Shards = ReturnType<typeof createShards>;

export function createShards(env: Env) {
  const shardNames = (env.HUB_SHARDS ?? 'global')
    .split(',')
    .map((s) => s.trim())
    .filter((s) => /^[a-z0-9_-]{1,32}$/i.test(s));
  if (shardNames.length === 0) shardNames.push('global');
  const hubShard = (name = shardNames[0]!) => env.AGENT_HUB.get(env.AGENT_HUB.idFromName(name));
  const hub = () => hubShard(shardNames[0]!);

  const rotatedShardNames = (hostHint?: string, preferredSite?: string): string[] =>
    shardNames.length <= 1 || preferredSite
      ? shardNames
      : (runFleetPlan({ shardHint: hostHint ?? '', shardSeq: multiShardCursor++, shards: shardNames }).shardOrder ?? shardNames);

  const combineShardAgentLists = (parts: Array<{ trackerListVersion: string | null; agents: AgentAttachment[] }>) => {
    const bySite = new Map<string, AgentAttachment>();
    let trackerListVersion: string | null = null;
    for (const p of parts) {
      if (!trackerListVersion && p.trackerListVersion) trackerListVersion = p.trackerListVersion;
      for (const a of p.agents) {
        const prev = bySite.get(a.siteId);
        if (!prev) bySite.set(a.siteId, a);
        else {
          const folded = runFleetPlan({ statsList: [prev, a] }).foldedStats;
          const newer = a.connectedAt >= prev.connectedAt ? a : prev;
          bySite.set(a.siteId, folded ? { ...newer, lastJobAt: folded.lastJobAt, jobsOk: folded.jobsOk, jobsErr: folded.jobsErr } : newer);
        }
      }
    }
    const agents = [...bySite.values()].sort((a, b) => a.siteId.localeCompare(b.siteId));
    return {
      connected: agents.length,
      distinctPublicIps: new Set(agents.map((a) => a.publicIp ?? `site:${a.siteId}`)).size,
      trackerListVersion,
      agents,
    };
  };

  const mergeAgentsAcrossShards = async () =>
    shardNames.length === 1 ? hub().listAgents() : combineShardAgentLists(await Promise.all(shardNames.map((n) => hubShard(n).listAgents())));

  const getMergedPortalState = async (now: number) => {
    const primary = await hub().getPortalState(now);
    if (shardNames.length === 1) return primary;
    const extras = await Promise.all(
      shardNames.slice(1).map(async (sName) => ({ fleet: await hubShard(sName).listAgents(), affinities: await hubShard(sName).listAffinities() })),
    );
    const mergedFleet = combineShardAgentLists([primary, ...extras.map((e) => e.fleet)]);
    const affByKey = new Map<string, AffinityPin>(primary.affinities.map((p) => [`${p.host}|${p.siteId}`, p]));
    for (const ex of extras) for (const pin of ex.affinities) if ((affByKey.get(`${pin.host}|${pin.siteId}`)?.expiresAt ?? 0) < pin.expiresAt) affByKey.set(`${pin.host}|${pin.siteId}`, pin);
    return {
      ...primary,
      ...mergedFleet,
      affinities: [...affByKey.values()].sort((a, b) => a.host.localeCompare(b.host) || a.siteId.localeCompare(b.siteId)),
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
        ? rotatedShardNames(extractDistinctHostsFromBody(rawBody)[0], preferredSite)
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
