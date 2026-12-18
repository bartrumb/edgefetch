/** The daily cron: adapter packs, fetch history and the tracker list. */
import type { Env } from './env';
import { pruneExpiredFetchHistory } from './ingest';
import { isRemoteAdapterPacksEnabled, maybeSyncRemoteAdapterPack } from './pack-verify';
import {
  buildTrackerListWsFrames,
  isTrackerListDisabled,
  refreshHubTrackerList,
  resolveExtraNeverBlockHosts,
} from './tracker-list';

export async function runScheduled(env: Env): Promise<void> {
  // DARK BY DEFAULT (`PACKS-RFC` §1): zero R2/HTTP remote pack reads unless `EDGEFETCH_ENABLE_REMOTE_PACKS === 'true'`.
  if (isRemoteAdapterPacksEnabled(env)) {
    await maybeSyncRemoteAdapterPack(env).catch(() => null);
  }
  if (env.META) {
    await pruneExpiredFetchHistory(env.META).catch(() => undefined);
  }
  const trackerBucket = env.ARTIFACTS ?? env.TRACKER_BUCKET;
  if (trackerBucket && !isTrackerListDisabled(env)) {
    const shardNames = (env.HUB_SHARDS ?? 'global')
      .split(',')
      .map((s) => s.trim())
      .filter((s) => /^[a-z0-9_-]{1,32}$/i.test(s));
    if (shardNames.length === 0) shardNames.push('global');
    let settingVal: string | null = null;
    if (env.AGENT_HUB) {
      try {
        const primaryStub = env.AGENT_HUB.get(env.AGENT_HUB.idFromName(shardNames[0]!)) as unknown as {
          getHubSetting?: (k: string) => Promise<string | null>;
        };
        if (typeof primaryStub.getHubSetting === 'function') {
          settingVal = await primaryStub.getHubSetting('tracker_list');
        }
      } catch {
        settingVal = null;
      }
    }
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
        await Promise.allSettled(
          shardNames.map((sName) => {
            const stub = env.AGENT_HUB.get(env.AGENT_HUB.idFromName(sName)) as unknown as {
              syncTrackerList?: (v: string | null, f: string[]) => Promise<void>;
            };
            return typeof stub.syncTrackerList === 'function'
              ? stub.syncTrackerList(refreshed.current!.meta.version, frames)
              : Promise.resolve();
          }),
        );
      }
    }
  }
}
