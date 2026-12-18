/** One call of an MCP tool: what it carries, the parts of the hub it may use, and how its reply is built. */
import type { AccessPolicyStore } from './access-policy';
import type { ActivityStore } from './activity-log';
import type { AffinityPin, AgentAttachment, FetchTarget } from './agent-hub';
import type { OAuthStore } from './oauth';
import { setActiveSpanAttribute, type RequestTracer } from './otel';
import { extractRobotsBypassHostsFromTrace } from './robots-bypass';
import { callCoreWasm } from './wasm-bridge';

export const MAX_BODY_PREVIEW_CHARS = 64 * 1024;

export type ToolArgs = Record<string, unknown>;

export interface ToolReply {
  content: Array<{ type: 'text'; text: string }>;
  structuredContent?: Record<string, unknown>;
  isError?: boolean;
}

export interface HubReply {
  status: number;
  body: Record<string, unknown>;
}

export type ToolExecutor = (params: { args: ToolArgs; principal?: string; userId?: string }) => Promise<HubReply>;

export type ArtifactFailure = { ok: false; status: number; via?: string; error: string; message?: string };

export interface ArtifactLookup {
  blobSha256: string;
  retention?: 'transient' | 'stored';
  format?: 'raw' | 'markdown';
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
  allowedTargets: FetchTarget[];
  defaultTarget: FetchTarget;
  listFleet: () => Promise<{ connected: number; agents: AgentAttachment[]; affinities: AffinityPin[] }>;
  executeFetch: (params: {
    target: FetchTarget;
    site?: string;
    body: string;
    principal?: string;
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
    principal?: string;
    userId?: string;
    /** The caller's OAuth scopes: search fetches caller-chosen sites only with crawl:fetch. */
    scopes?: readonly string[];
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

export interface ToolCall {
  name: string;
  args: ToolArgs;
  scopes: string[];
  principal: string;
  userId: string;
  deps: McpServerDeps;
}

export function textReply(text: string, isError = false): ToolReply {
  return { content: [{ type: 'text', text }], ...(isError ? { isError: true } : {}) };
}

export function jsonReply(value: unknown, isError = false): ToolReply {
  return textReply(JSON.stringify(value, null, 2), isError);
}

export function hubUnavailable(e: unknown): ToolReply {
  return jsonReply({ error: 'hub_unavailable', message: e instanceof Error ? e.message : 'Coordinator temporarily unavailable' }, true);
}

/** The largest body to return inline; the rule is `extract.ClampMCPInlineChars` in Go. */
export function clampInlineChars(
  requested: unknown,
  fallback: number,
  hardMax: number,
  allowLarge: unknown,
): { chars: number; clamped: boolean } {
  return callCoreWasm<{ chars: number; clamped: boolean }>('mcp_clamp_inline_chars', {
    requested: typeof requested === 'number' && Number.isFinite(requested) ? Math.floor(requested) : 0,
    fallback,
    hardMax,
    allowLarge: allowLarge === true,
  });
}

/** Notes in the trace for which sites robots.txt was ignored, with the owner's permission. */
export function recordRobotsBypass(trace: unknown): void {
  const hosts = extractRobotsBypassHostsFromTrace(trace);
  if (hosts.length === 0) return;
  setActiveSpanAttribute('edgefetch.robots.bypassed', true);
  setActiveSpanAttribute('edgefetch.robots.bypass_host', hosts.join(','));
}
