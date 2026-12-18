/** What the Worker gives the admin portal: stores, settings and callbacks. */
import type { AccessPolicyStore } from '../access-policy';
import type { HubEventInput, HubEventRecord, McpClientActivity } from '../activity-log';
import type { AffinityPin, AgentAttachment, FetchTarget } from '../agent-hub';
import type { ApiKeyVaultStore } from '../api-key-store';
import type { DevTelemetrySettingsView } from '../dev-telemetry';
import type { GitHubAuthEnv } from '../github-auth';
import type { HubSecretsStore } from '../hub-secrets';
import type { McpVaultStore } from '../mcp-vault';
import type { NodeTokenStore } from '../node-tokens';
import type { HubUserRecord, OAuthGrantSummary, OAuthStore } from '../oauth';
import type { TrackerListAdminStatus } from '../tracker-list';
import type { UpdateCheckStatus } from '../update-check';

export interface AdminPortalDeps {
  /** Dashboard-issued node tokens (AgentHubDO stub). Absent = node-token API returns 501. */
  nodeTokenStore?: NodeTokenStore;
  /** Closes a site's live node sockets on every shard (after its token is revoked or rotated). */
  retireNodeSite?: (siteId: string, reason: string) => Promise<void>;
  /** `hub_secrets` store (AgentHubDO stub). Absent = secrets API returns 501. */
  hubSecretsStore?: HubSecretsStore;
  /** Startup `ROBOTS_BYPASS_HOSTS` binding value (immutable env/add-on entries). */
  envRobotsBypassHosts?: string;
  /** Per-isolate cache scope key for dynamic `robots_bypass_hosts`. */
  robotsBypassCacheScope?: object | string;
  /** The DEPLOYMENT env (before the hub_secrets overlay) for secret status (`env` vs `override` vs `unset`). */
  secretsEnv?: Record<string, unknown>;
  /** `access_policies` + `mcp_server_shares` store (AgentHubDO stub). Absent = policy API returns 501. */
  accessPolicyStore?: AccessPolicyStore;
  /** Activity-log sink for `admin` category audit events (never carries secret values). */
  recordAdminEvent?: (ev: HubEventInput) => Promise<void> | void;
  serviceName: string;
  mcpSlug: string;
  sampleUrl?: string;
  publicOrigin?: string;
  ownerSecret?: string;
  githubAuthEnv?: GitHubAuthEnv;
  metaDb?: D1Database;
  vaultMasterKey?: string;
  vaultStore?: McpVaultStore;
  apiKeyVaultStore?: ApiKeyVaultStore;
  safePublicFetch?: typeof fetch;
  /** Glama MCP directory API key for the registry search (`GLAMA_API_KEY`); Glama is skipped without it. */
  glamaApiKey?: string;
  selfHost?: string;
  oauthStore: OAuthStore;
  allowedTargets: FetchTarget[];
  defaultTarget: FetchTarget;
  onEvent?: (ev: {
    level: 'info' | 'warn' | 'error';
    category: 'oauth';
    event: string;
    summary: string;
    details?: Record<string, unknown>;
  }) => Promise<void> | void;
  getState: () => Promise<{
    connected: number;
    distinctPublicIps?: number;
    agents: AgentAttachment[];
    affinities: AffinityPin[];
    grants: OAuthGrantSummary[];
    users?: HubUserRecord[];
    mcpClients?: McpClientActivity[];
    events?: HubEventRecord[];
  }>;
  clearAffinities: (siteId?: string) => Promise<void>;
  clearEvents?: () => Promise<void>;
  revokeGrant: (grantId: string, userId?: string) => Promise<boolean>;
  getUpdateStatus?: (agents: AgentAttachment[]) => Promise<UpdateCheckStatus>;
  getTrackerListStatus?: () => Promise<TrackerListAdminStatus | undefined>;
  refreshTrackerList?: () => Promise<{
    ok: boolean;
    disabled?: boolean;
    rateLimited?: boolean;
    notModified?: boolean;
    updated: boolean;
    reason?: string;
    trackerList: TrackerListAdminStatus;
  }>;
  getTelemetrySettings?: () => Promise<DevTelemetrySettingsView>;
  setTelemetryOptIn?: (enabled: boolean) => Promise<DevTelemetrySettingsView>;
  getHubSetting?: (key: string) => Promise<string | null>;
  setHubSetting?: (key: string, value: string) => Promise<void>;
  executeFetch: (params: {
    target: FetchTarget;
    site?: string;
    body: string;
  }) => Promise<{ status: number; via: string; bodyText: string }>;
}
