/** `/oauth` and `/admin`: what the two need from this request. Their own gates are in `../oauth` and `../admin`. */
import { sanitizeDetails } from '../activity-log';
import { handleAdminRoute } from '../admin';
import { DEV_TELEMETRY_SETTING_KEY, resolveDevTelemetryState } from '../dev-telemetry';
import { isGitHubAuthConfigured } from '../github-auth';
import type { HubSecretsStore } from '../hub-secrets';
import type { NodeTokenStore } from '../node-tokens';
import { handleOAuthRoute } from '../oauth';
import { parseHostAllowlist } from '../robots-bypass';
import {
  buildTrackerListWsFrames,
  getTrackerListAdminStatus,
  refreshHubTrackerList,
  resolveExtraNeverBlockHosts,
} from '../tracker-list';
import { checkHubUpdateStatus, HUB_VERSION } from '../update-check';
import type { RouteContext } from './context';
import { ALLOWED_TARGETS } from './targets';
import { devTelemetrySettingCache } from './telemetry';

export async function handleOAuth(c: RouteContext): Promise<Response | null> {
  const { request, url, oauthStore, env, sessionSecret, activity } = c;

  return await handleOAuthRoute(request, url, {
    store: oauthStore,
    ownerSecret: env.CALLER_TOKEN,
    ...(env.MCP_TOKEN ? { mcpToken: env.MCP_TOKEN } : {}),
    ...(sessionSecret ? { sessionSecret } : {}),
    githubAuthEnabled: isGitHubAuthConfigured(env),
    githubAuthEnv: env,
    serviceName: 'EdgeFetch Hub',
    redirectAllowlist: parseHostAllowlist(env.OAUTH_REDIRECT_ALLOWLIST),
    onEvent: (ev) => activity.recordEvent({ ...ev, details: sanitizeDetails(ev.details) }),
  });
}

export async function handleAdmin(c: RouteContext): Promise<Response | null> {
  const {
    request, url, env, hub, shardNames, hubShard, deploymentEnv, accessPolicyStore, activity, vaultStore,
    apiKeyVaultStore, safePublicFetch, oauthStore, getMergedPortalState, executeHubFetch,
  } = c;

  return await handleAdminRoute(request, url, {
    ...(env.AGENT_HUB ? { hubSecretsStore: hub() as unknown as HubSecretsStore } : {}),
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
    recordAdminEvent: (ev) => activity.recordEvent({ ...ev, details: sanitizeDetails(ev.details) }),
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
    onEvent: (ev) => activity.recordEvent({ ...ev, details: sanitizeDetails(ev.details) }),
    allowedTargets: ALLOWED_TARGETS,
    defaultTarget: 'auto',
    getState: () => getMergedPortalState(Date.now()),
    getUpdateStatus: (agents) =>
      checkHubUpdateStatus({
        currentVersion: HUB_VERSION,
        agents,
        env,
      }),
    getTrackerListStatus: async () => {
      const stub = hub() as unknown as { getHubSetting?: (k: string) => Promise<string | null> };
      const settingVal =
        typeof stub.getHubSetting === 'function'
          ? await stub.getHubSetting('tracker_list').catch(() => null)
          : null;
      return getTrackerListAdminStatus({
        bucket: env.ARTIFACTS ?? env.TRACKER_BUCKET,
        env,
        hubSettingValue: settingVal,
      });
    },
    refreshTrackerList: () => refreshTrackerList(c),
    getTelemetrySettings: async () => {
      const stub = hub() as unknown as { getHubSetting?: (k: string) => Promise<string | null> };
      const dbSettingValue =
        typeof stub.getHubSetting === 'function' ? await stub.getHubSetting(DEV_TELEMETRY_SETTING_KEY) : null;
      return resolveDevTelemetryState({ env, dbSettingValue });
    },
    getHubSetting: async (k) => {
      const stub = hub() as unknown as { getHubSetting?: (key: string) => Promise<string | null> };
      return typeof stub.getHubSetting === 'function' ? await stub.getHubSetting(k) : null;
    },
    setHubSetting: async (k, v) => {
      const stub = hub() as unknown as { setHubSetting?: (key: string, val: string) => Promise<void> };
      if (typeof stub.setHubSetting === 'function') {
        await stub.setHubSetting(k, v);
      }
    },
    setTelemetryOptIn: async (enabled) => {
      const val = enabled ? '1' : '0';
      const stub = hub() as unknown as { setHubSetting?: (k: string, v: string) => Promise<void> };
      if (typeof stub.setHubSetting === 'function') {
        await stub.setHubSetting(DEV_TELEMETRY_SETTING_KEY, val);
      }
      const cacheKey = (env.AGENT_HUB as unknown as object | undefined) ?? null;
      if (cacheKey) {
        devTelemetrySettingCache.set(cacheKey, { value: val, expiresAt: Date.now() + 30_000 });
      }
      await activity.recordEvent({
        level: 'info',
        category: 'agent',
        event: 'dev_telemetry_updated',
        summary: `Opt-in dev error telemetry set to ${enabled ? 'ON' : 'OFF'} via /admin`,
        details: { enabled },
      });
      return resolveDevTelemetryState({ env, dbSettingValue: val });
    },
    clearAffinities: (siteId) => hub().clearAffinities(siteId),
    clearEvents: () => hub().clearHubEvents(),
    revokeGrant: async (grantId, userId) => {
      const revoked = await hub().oauthRevokeGrant(grantId, userId);
      if (revoked) {
        await activity.recordEvent({
          level: 'warn',
          category: 'oauth',
          event: 'oauth_grant_revoked',
          summary: `Revoked OAuth 2.1 grant ${grantId} from /admin`,
          details: { grantId, ...(userId ? { userId } : {}) },
        });
      }
      return revoked;
    },
    executeFetch: ({ target, site, body }) => executeHubFetch(target, body, site, 'admin'),
  });
}

/** Downloads the tracker list if it is due, and sends it to the nodes of every shard. */
async function refreshTrackerList(c: RouteContext) {
  const { env, hub, safePublicFetch, url, shardNames, hubShard, activity } = c;

  const trackerBucket = env.ARTIFACTS ?? env.TRACKER_BUCKET;
  const stub = hub() as unknown as { getHubSetting?: (k: string) => Promise<string | null> };
  const settingVal =
    typeof stub.getHubSetting === 'function'
      ? await stub.getHubSetting('tracker_list').catch(() => null)
      : null;
  const refreshed = await refreshHubTrackerList({
    bucket: trackerBucket,
    fetchFn: safePublicFetch,
    env,
    hubSettingValue: settingVal,
    selfHost: url.hostname,
    publicOrigin: env.EDGEFETCH_PUBLIC_ORIGIN ?? url.origin,
  });
  if (refreshed.current && env.AGENT_HUB) {
    const extraAllow = resolveExtraNeverBlockHosts({
      selfHost: url.hostname,
      publicOrigin: env.EDGEFETCH_PUBLIC_ORIGIN ?? url.origin,
    });
    const frames = buildTrackerListWsFrames(refreshed.current, extraAllow);
    await Promise.allSettled(
      shardNames.map((sName) => {
        const shardStub = hubShard(sName) as unknown as {
          syncTrackerList?: (v: string | null, f: string[]) => Promise<void>;
        };
        return typeof shardStub.syncTrackerList === 'function'
          ? shardStub.syncTrackerList(refreshed.current!.meta.version, frames)
          : Promise.resolve();
      }),
    );
  }
  if (refreshed.updated && refreshed.current) {
    await activity.recordEvent({
      level: 'info',
      category: 'agent',
      event: 'tracker_list_refreshed',
      summary: `Refreshed EasyPrivacy tracker list v${refreshed.current.meta.version} (${refreshed.current.meta.hostCount} hosts) via /admin`,
      details: {
        version: refreshed.current.meta.version,
        hostCount: refreshed.current.meta.hostCount,
        source: 'admin_refresh',
      },
    });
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
