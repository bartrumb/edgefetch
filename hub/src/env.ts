/** The Worker's bindings, variables and secrets. */
import type { AgentHubDO } from './agent-hub-do';
import type { BotAuthEnv } from './bot-auth';
import type { GitHubAuthEnv } from './github-auth';
import type { OtelEnvConfig } from './otel';
import type { OptionalStorageBindings } from './storage';
import type { TrackerBucketLike } from './tracker-list';

export interface Env extends OptionalStorageBindings, OtelEnvConfig, BotAuthEnv, GitHubAuthEnv {
  AGENT_HUB: DurableObjectNamespace<AgentHubDO>;
  HUB_SHARDS?: string;
  /** `on`: hand processing to connected nodes (docs/HUB-NODE-PROCESSING-PLAN.md). Off by default. */
  NODE_PROCESSING?: string;
  /** Startup switch: `1` logs why the hub refused a node (`edgefetch.agent_auth_rejected`). Off by default. */
  EDGEFETCH_AGENT_AUTH_LOG?: string;
  SAFE_FETCH?: typeof fetch;
  SAFE_PUBLIC_FETCH?: typeof fetch;
  CALLER_TOKEN?: string;
  /** Optional old caller token still accepted during a rotation; uses are logged as `caller_token_previous_used`. */
  CALLER_TOKEN_PREVIOUS?: string;
  VAULT_MASTER_KEY?: string;
  MCP_TOKEN?: string;
  AGENT_TOKEN?: string;
  AGENT_TOKENS?: string;
  USER_AGENT?: string;
  ROBOTS_BYPASS_HOSTS?: string;
  OAUTH_REDIRECT_ALLOWLIST?: string;
  SERPER_API_KEY?: string;
  BRAVE_API_KEY?: string;
  TAVILY_API_KEY?: string;
  SEARXNG_URL?: string;
  CLOUDFLARE_ACCOUNT_ID?: string;
  CLOUDFLARE_WEBSEARCH_API_TOKEN?: string;
  CLOUDFLARE_AI_GATEWAY_ID?: string;
  CLOUDFLARE_WEBSEARCH_PROVIDER?: string;
  CLOUDFLARE_WEBSEARCH_BYOK_ALIAS?: string;
  CERAMIC_API_KEY?: string;
  /** `off` stops re-emitting EdgeFetch tracer spans into Cloudflare native tracing (`cf-native-spans.ts`). */
  EDGEFETCH_CF_NATIVE_SPANS?: string;
  /** Google Maps Platform key for Places API (New) Text Search in the `company` tool (admin-managed secret). */
  GOOGLE_MAPS_API_KEY?: string;
  /**
   * Contact (a monitored mailbox) appended to the `company` tool's public-API User-Agent. SEC EDGAR (data.sec.gov)
   * requires a contact in the User-Agent; set it as a var. Unset keeps the default UA.
   */
  SEC_CONTACT?: string;
  /** Glama MCP directory API key; `discover_mcps` skips Glama without it (admin-managed secret). */
  GLAMA_API_KEY?: string;
  WEBHOOK_SECRET?: string;
  EDGEFETCH_PUBLIC_ORIGIN?: string;
  EDGEFETCH_DISABLE_UPDATE_CHECK?: string;
  EDGEFETCH_TRACKER_LIST?: string;
  /** `1` logs adapter outcomes worth looking at (see adapter-diagnostics.ts). Off by default. */
  EDGEFETCH_ADAPTER_DIAGNOSTICS?: string;
  TRACKER_BUCKET?: TrackerBucketLike;
  EDGEFETCH_ENABLE_REMOTE_PACKS?: string;
  EDGEFETCH_DISABLE_REMOTE_PACKS?: string;
  EDGEFETCH_REMOTE_PACK_POINTER_URL?: string;
  PACKS_BUCKET?: TrackerBucketLike;
  EDGEFETCH_DEV_TELEMETRY?: string;
  EDGEFETCH_DEV_TELEMETRY_ENDPOINT?: string;
  EDGEFETCH_DEV_TELEMETRY_URL?: string;
  DO_NOT_TRACK?: string;
}
