/** The daily cron: fetch history and the tracker list. */
import type { Env } from './env';
import { hubShardNames } from './hub-shards';
import { pruneExpiredFetchHistory } from './ingest';
import {
  buildTrackerListWsFrames,
  isTrackerListDisabled,
  refreshHubTrackerList,
  resolveExtraNeverBlockHosts,
} from './tracker-list';

export async function runScheduled(env: Env): Promise<void> {
  if (env.META) {
    await pruneExpiredFetchHistory(env.META).catch(() => undefined);
  }
  const trackerBucket = env.ARTIFACTS ?? env.TRACKER_BUCKET;
  if (trackerBucket && !isTrackerListDisabled(env)) {
    const shardNames = hubShardNames(env.HUB_SHARDS);
    const hubShard = (name: string) => env.AGENT_HUB.get(env.AGENT_HUB.idFromName(name));
    const settingVal = env.AGENT_HUB ? await hubShard(shardNames[0]).getHubSetting('tracker_list').catch(() => null) : null;
    if (!isTrackerListDisabled(env, settingVal)) {
      const refreshed = await refreshHubTrackerList({
        bucket: trackerBucket,
        fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch,
        env,
        hubSettingValue: settingVal,
        publicOrigin: env.EDGEFETCH_PUBLIC_ORIGIN,
      }).catch(() => null);
      if (refreshed?.updated && refreshed.current && env.AGENT_HUB) {
        const extraAllow = resolveExtraNeverBlockHosts({ publicOrigin: env.EDGEFETCH_PUBLIC_ORIGIN });
        const frames = buildTrackerListWsFrames(refreshed.current, extraAllow);
        const { version } = refreshed.current.meta;
        await Promise.allSettled(shardNames.map((name) => hubShard(name).syncTrackerList(version, frames)));
      }
    }
  }
}
