/** The daily cron: fetch history and the tracker list. */
import type { Env } from './env';
import { hubShardNames } from './hub-shards';
import { pruneExpiredFetchHistory } from './ingest';
import { pruneExpiredCachedPhotos } from './photo-cache';
import {
  buildTrackerListWsFrames,
  isTrackerListDisabled,
  refreshHubTrackerList,
} from './tracker-list';

const PRUNE_BATCH_LIMIT = 500;
const MAX_PRUNE_BATCHES = 20;

export async function runScheduled(env: Env): Promise<void> {
  if (env.META) {
    for (let batch = 0; batch < MAX_PRUNE_BATCHES; batch++) {
      const deleted = await pruneExpiredFetchHistory(env.META, undefined, undefined, PRUNE_BATCH_LIMIT).catch(() => 0);
      if (deleted < PRUNE_BATCH_LIMIT) break;
    }
    await pruneExpiredCachedPhotos(env.META, env.ARTIFACTS).catch(() => 0);
  }
  const trackerBucket = env.ARTIFACTS ?? env.TRACKER_BUCKET;
  if (trackerBucket && !isTrackerListDisabled(env)) {
    const shardNames = hubShardNames(env.HUB_SHARDS);
    const hubShard = (name: string) => env.AGENT_HUB.get(env.AGENT_HUB.idFromName(name));
    const settingVal = env.AGENT_HUB ? await hubShard(shardNames[0]).getHubSetting('tracker_list').catch(() => null) : null;
    const refreshed = await refreshHubTrackerList({
      bucket: trackerBucket,
      fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch,
      env,
      hubSettingValue: settingVal,
      publicOrigin: env.EDGEFETCH_PUBLIC_ORIGIN,
    }).catch(() => null);
    if (refreshed?.updated && refreshed.current && env.AGENT_HUB) {
      const frames = buildTrackerListWsFrames(refreshed.current);
      const { version } = refreshed.current.meta;
      await Promise.allSettled(shardNames.map((name) => hubShard(name).syncTrackerList(version, frames)));
    }
  }
}
