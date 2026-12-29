/** `/oauth` and `/admin`: what the two need from this request. Their own gates are in `../oauth` and `../admin`. */
import { handleAdminRoute } from '../admin';
import { DEV_TELEMETRY_SETTING_KEY, rememberDevTelemetrySetting, resolveDevTelemetryState } from '../dev-telemetry';
import { isGitHubAuthConfigured } from '../github-auth';
import type { HubSecretsStore } from '../hub-secrets';
import type { NodeTokenStore } from '../node-tokens';
import { handleOAuthRoute } from '../oauth';
import { type EventSink, writeAudit } from '../oauth/rules';
import { parseHostAllowlist } from '../robots-bypass';
import {
  buildTrackerListWsFrames,
  getTrackerListAdminStatus,
  refreshHubTrackerList,
} from '../tracker-list';
import { checkHubUpdateStatus, HUB_VERSION } from '../update-check';
import type { RouteContext } from './context';

export async function handleOAuth(c: RouteContext): Promise<Response | null> {
  const { request, url, oauthStore, env, sessionSecret, activity, safePublicFetch } = c;

  return await handleOAuthRoute(request, url, {
    store: oauthStore,
    ownerSecret: env.CALLER_TOKEN,
    ...(env.MCP_TOKEN ? { mcpToken: env.MCP_TOKEN } : {}),
    ...(sessionSecret ? { sessionSecret } : {}),
    githubAuthEnabled: isGitHubAuthConfigured(env),
    githubAuthEnv: env,
    serviceName: 'EdgeFetch Hub',
    redirectAllowlist: parseHostAllowlist(env.OAUTH_REDIRECT_ALLOWLIST),
    logRegisterRejections: /^(1|true|yes|on)$/i.test((env.EDGEFETCH_OAUTH_REGISTER_LOG ?? '').trim()),
    safePublicFetch,
    onEvent: (ev) => activity.recordEvent(ev),
  });
}

export async function handleAdmin(c: RouteContext): Promise<Response | null> {
  const {
    request, url, env, hub, shardNames, hubShard, deploymentEnv, accessPolicyStore, activity, vaultStore,
    apiKeyVaultStore, safePublicFetch, oauthStore, getMergedPortalState, executeHubFetch,
  } = c;
  const onEvent: EventSink = (ev) => activity.recordEvent(ev);

  return await handleAdminRoute(request, url, {
    ...(env.AGENT_HUB
      ? {
          hubSecretsStore: hub() as unknown as HubSecretsStore,
          syncBotAuth: async (effectiveKey: string | null) => {
            await Promise.all(
              shardNames.map((name) =>
                (hubShard(name) as unknown as { syncBotAuth(k: string | null): Promise<void> })
                  .syncBotAuth(effectiveKey)
                  .catch(() => undefined),
              ),
            );
          },
        }
      : {}),
    ...(env.AGENT_HUB
      ? {
          nodeTokenStore: hub() as unknown as NodeTokenStore,
          retireNodeSite: async (siteId: string, reason: string) => {
            await Promise.all(
              shardNames.map((name) =>
                (hubShard(name) as unknown as { retireNodeSite(s: string, r: string): Promise<number> })
                  .retireNodeSite(siteId, reason)
                  .catch(() => 0),
              ),
            );
          },
        }
      : {}),
    ...(env.AGENT_HUB ? { robotsBypassCacheScope: env.AGENT_HUB as unknown as object } : {}),
    ...(env.ROBOTS_BYPASS_HOSTS !== undefined ? { envRobotsBypassHosts: env.ROBOTS_BYPASS_HOSTS } : {}),
    secretsEnv: deploymentEnv as unknown as Record<string, unknown>,
    ...(() => {
      const store = accessPolicyStore();
      return store ? { accessPolicyStore: store } : {};
    })(),
    serviceName: 'EdgeFetch Hub',
    mcpSlug: 'edgefetch',
    ownerSecret: env.CALLER_TOKEN,
    githubAuthEnv: env,
    metaDb: env.META,
    vaultMasterKey: env.VAULT_MASTER_KEY,
    vaultStore,
    apiKeyVaultStore,
    safePublicFetch,
    ...(env.GLAMA_API_KEY ? { glamaApiKey: env.GLAMA_API_KEY } : {}),
    selfHost: url.hostname,
    oauthStore,
    onEvent,
    allowedTargets: ['auto', 'agent'],
    defaultTarget: 'auto',
    getState: () => getMergedPortalState(Date.now()),
    getUpdateStatus: (agents) =>
      checkHubUpdateStatus({
        currentVersion: HUB_VERSION,
        agents,
        env,
      }),
    getTrackerListStatus: async () => {
      const settingVal = await hub().getHubSetting('tracker_list').catch(() => null);
      return getTrackerListAdminStatus({
        bucket: env.ARTIFACTS ?? env.TRACKER_BUCKET,
        env,
        hubSettingValue: settingVal,
      });
    },
    refreshTrackerList: () => refreshTrackerList(c),
    getTelemetrySettings: async () =>
      resolveDevTelemetryState(env, await hub().getHubSetting(DEV_TELEMETRY_SETTING_KEY)),
    getHubSetting: (k) => hub().getHubSetting(k),
    setHubSetting: (k, v) => hub().setHubSetting(k, v),
    setTelemetryOptIn: async (enabled) => {
      const val = enabled ? '1' : '0';
      await hub().setHubSetting(DEV_TELEMETRY_SETTING_KEY, val);
      rememberDevTelemetrySetting(env, val);
      await writeAudit(onEvent, 'dev_telemetry_updated', { enabled });
      return resolveDevTelemetryState(env, val);
    },
    clearAffinities: (siteId) => hub().clearAffinities(siteId),
    clearEvents: () => hub().clearHubEvents(),
    revokeGrant: async (grantId, userId) => {
      const revoked = await hub().oauthRevokeGrant(grantId, userId);
      if (revoked) await writeAudit(onEvent, 'oauth_grant_revoked', { grantId, userId });
      return revoked;
    },
    executeFetch: ({ target, site, body }) => executeHubFetch(target, body, site, 'admin'),
  });
}

/** Downloads the tracker list if it is due, and sends it to the nodes of every shard. */
async function refreshTrackerList(c: RouteContext) {
  const { env, hub, safePublicFetch, url, shardNames, hubShard, activity } = c;

  const trackerBucket = env.ARTIFACTS ?? env.TRACKER_BUCKET;
  const settingVal = await hub().getHubSetting('tracker_list').catch(() => null);
  const refreshed = await refreshHubTrackerList({
    bucket: trackerBucket,
    fetchFn: safePublicFetch,
    env,
    hubSettingValue: settingVal,
    selfHost: url.hostname,
    publicOrigin: env.EDGEFETCH_PUBLIC_ORIGIN ?? url.origin,
  });
  if (refreshed.current && env.AGENT_HUB) {
    const frames = buildTrackerListWsFrames(refreshed.current);
    const { version } = refreshed.current.meta;
    await Promise.allSettled(shardNames.map((name) => hubShard(name).syncTrackerList(version, frames)));
  }
  if (refreshed.updated && refreshed.current) {
    const { version, hostCount } = refreshed.current.meta;
    await writeAudit((ev) => activity.recordEvent(ev), 'tracker_list_refreshed', { version, hostCount, source: 'admin_refresh' });
  }
  const trackerList = await getTrackerListAdminStatus({
    bucket: trackerBucket,
    env,
    hubSettingValue: settingVal,
  });
  return {
    ok: refreshed.ok,
    ...(refreshed.disabled ? { disabled: true } : {}),
    ...(refreshed.rateLimited ? { rateLimited: true } : {}),
    ...(refreshed.notModified ? { notModified: true } : {}),
    updated: refreshed.updated,
    ...(refreshed.reason ? { reason: refreshed.reason } : {}),
    trackerList,
  };
}
