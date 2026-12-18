/** What a route gets to work with. Built once per request, in two steps: node routes run before the stores exist. */
import type { ActivityStore } from '../activity-log';
import { extractPrimaryHost } from '../agent-hub';
import type { ApiKeyVaultStore } from '../api-keys';
import type { Env } from '../env';
import { resolveSessionSecret } from '../github-auth';
import { type AskNode, createAskNode } from '../node-processing';
import { hubActivityProxy, hubApiKeyVaultStore, hubMcpVaultStore, hubOAuthStore } from '../hub-rpc-stores';
import type { McpVaultStore } from '../mcp-vault';
import type { OAuthStore } from '../oauth';
import { RequestTracer } from '../otel';
import { getEffectiveRobotsBypassHosts } from '../robots-bypass';
import { type AccessGate, createAccessGate } from './access';
import { createHubFetch, type ExecuteHubFetch } from './hub-fetch';
import { createShards, type Shards } from './shards';
import { createRequestTelemetry, type RequestTelemetry } from './telemetry';

/** Enough for the public routes and the routes that nodes call. */
export interface HubContext extends Shards, RequestTelemetry, AccessGate {
  request: Request;
  url: URL;
  /** The deployment's settings with the admin-managed provider keys laid over them. */
  env: Env;
  /** The deployment's settings alone. */
  deploymentEnv: Env;
  ctx: ExecutionContext | undefined;
  rootTracer: RequestTracer;
  resolveEffectiveBypassAllowlist: () => Promise<string[]>;
  executeHubFetch: ExecuteHubFetch;
}

/** For every route that serves a caller. */
export interface RouteContext extends HubContext {
  oauthStore: OAuthStore;
  vaultStore: McpVaultStore;
  apiKeyVaultStore: ApiKeyVaultStore | undefined;
  activity: ActivityStore;
  askNode: AskNode;
  safePublicFetch: typeof fetch;
  sessionSecret: ReturnType<typeof resolveSessionSecret>;
}

type RequestParams = Pick<HubContext, 'request' | 'url' | 'env' | 'deploymentEnv' | 'ctx'>;

export function createHubContext(params: RequestParams): HubContext {
  const { request, url, env, ctx } = params;
  const rootTracer = RequestTracer.fromRequest(request, { suppressWhenUnsampledHealth: true });
  const shards = createShards(env);
  const { hub } = shards;
  const telemetry = createRequestTelemetry({ env, ctx, rootTracer, hub });
  const resolveEffectiveBypassAllowlist = async (): Promise<string[]> =>
    getEffectiveRobotsBypassHosts({
      getHubSetting: async (k) => {
        if (!env.AGENT_HUB) return null;
        const stub = hub() as unknown as { getHubSetting?: (key: string) => Promise<string | null> };
        return typeof stub.getHubSetting === 'function' ? await stub.getHubSetting(k) : null;
      },
      ...(env.META ? { metaDb: env.META } : {}),
      envRaw: env.ROBOTS_BYPASS_HOSTS,
      ...(env.AGENT_HUB ? { cacheScope: env.AGENT_HUB as unknown as object } : {}),
    });
  const executeHubFetch = createHubFetch({
    request,
    env,
    ctx,
    hub,
    dispatchAcrossShards: shards.dispatchAcrossShards,
    trackedCtx: telemetry.trackedCtx,
    flushTracerWithTelemetry: telemetry.flushTracerWithTelemetry,
    resolveEffectiveBypassAllowlist,
  });
  const access = createAccessGate({ request, url, env, hub });
  return { ...params, rootTracer, ...shards, ...telemetry, resolveEffectiveBypassAllowlist, executeHubFetch, ...access };
}

export function withStores(base: HubContext): RouteContext {
  const { env, hub, trackedCtx } = base;
  const oauthStore = hubOAuthStore(hub);
  const vaultCacheScope =
    (env.AGENT_HUB as unknown as object | undefined) ??
    (env.META as unknown as object | undefined) ??
    (env as unknown as object);
  const vaultStore: McpVaultStore = env.AGENT_HUB
    ? hubMcpVaultStore(hub, vaultCacheScope)
    : {
        cacheScope: vaultCacheScope,
        listServers: () => [],
        getServer: () => null,
        upsertServer: () => undefined,
        deleteServer: () => false,
        putOAuthState: () => undefined,
        consumeOAuthState: () => null,
      };
  const apiKeyVaultStore: ApiKeyVaultStore | undefined = env.AGENT_HUB ? hubApiKeyVaultStore(hub) : undefined;
  const activity = hubActivityProxy(hub);
  const safePublicFetch = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch;
  const sessionSecret = resolveSessionSecret(env);
  const askNode = createAskNode({
    env,
    shardsFor: (u) => base.rotatedShardNames(extractPrimaryHost(u) ?? undefined).map((n) => base.hubShard(n)),
    robotsBypassHosts: base.resolveEffectiveBypassAllowlist,
    selfHost: base.url.hostname,
    keys: { apiKeys: apiKeyVaultStore, mcp: vaultStore },
    recordEvents: (events) => hub().recordHubEvents(events),
    waitUntil: trackedCtx ? (work) => trackedCtx.waitUntil(work) : undefined,
  });
  return { ...base, askNode, oauthStore, vaultStore, apiKeyVaultStore, activity, safePublicFetch, sessionSecret };
}
