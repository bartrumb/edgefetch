/** The parts of the hub that MCP tools use, and what a tool returns. */
import type { AccessPolicyStore } from './access-policy';
import type { ActivityStore } from './activity-log';
import type { AffinityPin, AgentAttachment, FetchTarget } from './agent-hub';
import type { OAuthStore } from './oauth';
import { setActiveSpanAttribute, type RequestTracer } from './otel';
import { bypassedHosts } from './robots-bypass';

export type ToolArgs = Record<string, unknown>;

export interface HubReply {
  status: number;
  body: Record<string, unknown>;
}

/** What a tool returns: a reply of the hub, or a text that is not JSON. */
export interface ToolOutcome {
  status?: number;
  failed?: boolean;
  text?: string;
  body?: Record<string, unknown>;
}

export type ToolExecutor = (params: { args: ToolArgs; principal: string; userId: string; scopes?: readonly string[] }) => Promise<HubReply>;

/** Marks the body of a reply that only its caller may see. */
export const markPrivate = (body: Record<string, unknown>, isPrivate: boolean): Record<string, unknown> =>
  isPrivate ? { ...body, visibility: 'private' } : body;

export type ArtifactFailure = { ok: false; status: number; via?: string; error: string; message?: string };

export interface ArtifactLookup {
  blobSha256: string;
  retention?: 'transient' | 'stored';
  format?: 'raw' | 'markdown' | 'image';
  visibility?: 'public' | 'private';
  userId?: string;
}

export interface McpExecuteFetchResult {
  status: number;
  via: string;
  bodyText: string;
  stageTimingsMs?: Record<string, number>;
}

export interface McpServerDeps {
  /** Hub access policy (tools/list filter + tools/call gate). Absent = no policy (default allow). */
  accessPolicy?: AccessPolicyStore;
  /** Snapshot cache key for `accessPolicy` (the AGENT_HUB binding object in production). */
  accessPolicyCacheKey?: string | object;
  serverName: string;
  serverVersion: string;
  ownerSecret?: string;
  mcpToken?: string;
  oauthStore: OAuthStore;
  activity?: ActivityStore;
  listFleet: () => Promise<{ connected: number; agents: AgentAttachment[]; affinities: AffinityPin[] }>;
  executeFetch: (params: {
    target: FetchTarget;
    site?: string;
    body: string;
    principal: string;
    userId: string;
    /** false: store artifacts but don't hydrate bodies back from R2 into the reply (caller set includeBody: false). */
    hydrateInline?: boolean;
  }) => Promise<McpExecuteFetchResult>;
  readArtifact?: (
    params: ArtifactLookup & { offset?: number; limit?: number },
  ) => Promise<{ ok: true; page: Record<string, unknown> } | ArtifactFailure>;
  /** `args` are the caller's unvalidated tool arguments; the Go scanner validates them. */
  searchArtifact?: (
    params: ArtifactLookup & { args: ToolArgs },
  ) => Promise<{ ok: true; result: Record<string, unknown> } | ArtifactFailure>;
  executeScrape?: ToolExecutor;
  executeExtract?: ToolExecutor;
  executeInteract?: ToolExecutor;
  executeMap?: ToolExecutor;
  executeCrawl?: ToolExecutor;
  executeSearch?: (params: {
    args: ToolArgs;
    principal: string;
    userId: string;
    /** Search reads sites that the caller chose only with `crawl:fetch`. */
    scopes: readonly string[];
  }) => Promise<HubReply>;
  executeJobs?: ToolExecutor;
  executeCatalog?: ToolExecutor;
  executeCompany?: ToolExecutor;
  executeSalaries?: ToolExecutor;
  executeAgent?: ToolExecutor;
  discoverMcps?: (params: { query?: string; remoteOnly?: boolean; limit?: number }) => Promise<HubReply>;
  executeQueryMcp?: ToolExecutor;
  findExtractors?: (params: { query: string; category?: string; limit?: number }) => Array<Record<string, unknown>>;
  searchCollection?: (params: {
    collectionId: string;
    query: string;
    limit?: number;
    userId?: string;
    visibility?: 'public' | 'private';
  }) => Promise<{ ok: true; hits: Array<Record<string, unknown>> } | { ok: false; status: number; error: string }>;
  scheduleBackground?: (promise: Promise<unknown>) => void;
  tracer?: RequestTracer;
  allowedOrigins?: readonly string[];
  selfHost?: string;
  /** Resolves effective owner-allowlisted `robots_bypass_hosts` when a caller passes `respectRobots: false`. */
  getRobotsBypassAllowlist?: () => Promise<string[]>;
  /** Hub public origin (set per request by handleMcpRequest); advertises the raven `/favicon.png` in serverInfo.icons. */
  publicOrigin?: string;
}

/** Notes in the trace for which sites robots.txt was ignored, with the owner's permission. */
export function recordRobotsBypass(trace: unknown): void {
  const hosts = bypassedHosts(trace);
  if (hosts.length === 0) return;
  setActiveSpanAttribute('edgefetch.robots.bypassed', true);
  setActiveSpanAttribute('edgefetch.robots.bypass_host', hosts.join(','));
}
