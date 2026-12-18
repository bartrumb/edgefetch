/**
 * Stateless Streamable HTTP Model Context Protocol (MCP) server (`POST /mcp`, `GET /mcp`, `DELETE /mcp`, `OPTIONS /mcp`).
 *
 * - Dual-era MCP server speaking both modern `2026-07-28` (`server/discover`, per-request `_meta`, `Mcp-Method`/`Mcp-Name`
 *   validation, `resultType`, `CacheableResult`) and legacy `2025-11-25` / `2025-06-18` / `2025-03-26` / `2024-11-05`
 *   with zero external runtime dependencies.
 * - Authenticates via self-hosted OAuth 2.1 (`authorizeMcpRequest`, returning RFC 9728 `401 + WWW-Authenticate` and
 *   RFC 6750 `403 insufficient_scope` step-up challenges) OR direct `Bearer` / `x-api-key` token.
 * - Enforces `Origin` validation against DNS-rebinding / cross-origin attacks and per-tool OAuth scopes
 *   (`crawl:read` vs `crawl:fetch`).
 */
import mcpTools from '../../docs/mcp-tools.json';
import { redactUrlForLog, sanitizeDetails, type ActivityStore, type HubEventInput } from './activity-log';
import type { AffinityPin, AgentAttachment, FetchTarget } from './agent-hub';
import { SITE_ID_PATTERN } from './auth';
import { buildDetectOnlyResponseBody, classifyDetectOnly } from './detect-only';
import { filterSafeResponseHeaders } from './framework-detect';
import { analyzeUrlRedirect, buildBlockedInfo } from './blocked';
import { evaluateToolAccess, filterToolDefinitions, type AccessCallerContext, type AccessPolicyStore } from './access-policy';
import { authorizeMcpRequest, getActiveCallerAuthContext, isTrustedMcpBrowserOrigin, type OAuthStore } from './oauth';
import { formatFenceSafeUntrustedMcpEnvelope, sanitizeConnectorStructuredValue } from './mcp-federation';
import { parseAllowedMcpTools, resolveCallerUserId } from './mcp-vault';
import { getActiveRequestTracer, setActiveSpanAttribute, type RequestTracer } from './otel';
import { extractRobotsBypassHostsFromTrace } from './robots-bypass';
import {
  DNS_NOT_FOUND_MESSAGE,
  isDnsNotFoundError,
  isHostInAllowlist,
  isSchemeDowngradeError,
  isSsrfBlockedError,
  SCHEME_DOWNGRADE_BLOCKED_INFO,
  scrubResolverIpFromError,
  SSRF_BLOCKED_INFO,
  validatePublicHttpsTargetUrl,
  type TargetUrlRejectionReason,
} from './overflow';
import { readBodyTextCapped } from './safe-input';
import { callCoreWasm } from './wasm-bridge';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from './storage';
import { mcpServerIcons } from './favicon';
import { classifyWafAndChallenge, refineBlockedInfo } from './waf';
import { checkAndRecordWikipediaArticleQuota, parseWikipediaArticleUrl } from './wikipedia';

const MCP_CRAWLER_COOKIE_BLOCKED_TOOLS = new Set([
  'scrape',
  'extract',
  'crawl',
  'map',
  'fetch_url',
  'fetch_batch',
  'interact',
  'jobs',
  'catalog',
  'agent',
]);

const SUPPORTED_PROTOCOL_VERSIONS = ['2026-07-28', '2025-11-25', '2025-06-18', '2025-03-26', '2024-11-05'] as const;
const LEGACY_PROTOCOL_VERSIONS = ['2025-11-25', '2025-06-18', '2025-03-26', '2024-11-05'] as const;
const DEFAULT_PROTOCOL_VERSION = '2025-03-26';
const MCP_INSTRUCTIONS =
  'Choose the right tool for the task: (1) Use scrape to read a single web page, article, documentation page, PDF, or RSS/Atom feed as clean Markdown with metadata. (2) Use extract to retrieve query-ranked passages across 1 to 20 URLs at once. (3) Use search for open-web, news (topic="news"), and indexed collection discovery. (4) Use interact when a page requires live browser actions (click, fill, press, scroll, screenshots, or video transcripts). (5) Use fetch_url or fetch_batch ONLY for raw unparsed HTTP bytes and response headers on JSON/XML APIs or raw text files — never for HTML articles or web pages. (6) Use map to list a site\'s URLs, crawl for multi-page site indexing, search_collection to query saved collections, read_artifact to page through large stored outputs, search_artifact to find text, regex matches or JSON records inside one without paging it, jobs for structured job-board search and verification, catalog for full Shopify/WooCommerce product catalogs, find_extractors to look up built-in site/API adapters, agent for multi-step LLM-guided research and semantic JSON-Schema extraction, discover_mcps / query_mcp for federated MCP servers, and list_agents for crawler node health.';
const MAX_MCP_REQUEST_BYTES = 256 * 1024;
const MAX_BODY_PREVIEW_CHARS = 64 * 1024;
const DEFAULT_MCP_SCRAPE_MAX_CHARS = 100_000;
const MCP_INLINE_CAP_HINT =
  'Output capped at 40000 characters for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true.';

/** K1 (R7): the MCP inline output cap. The policy is Go `extract.ClampMCPInlineChars`; this only passes params. */
function clampMcpInlineChars(
  requested: number | undefined,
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
const DEFAULT_BATCH_PREVIEW_CHARS = 3 * 1024;
const MAX_BATCH_URLS = 25;

/** The Accept values a `kind: "text"` or `kind: "page"` request may carry. */
export const TEXT_ACCEPTS = [
  'text/html',
  'text/markdown',
  'application/xml',
  'text/xml',
  'application/rss+xml',
  'application/atom+xml',
  'application/json',
  'text/calendar',
  'text/plain',
] as const;

/**
 * The Accept for a text request that named none, from the URL's file type. Both Go crawlers refuse a text request
 * without one (`bad_kind`), and the MCP tools used to send none.
 */
const RAW_TEXT_FILE_EXT_RE =
  /\.(txt|md|markdown|mdx|vcf|vcard|csv|tsv|yaml|yml|toml|patch|diff|py|rs|go|ts|tsx|js|jsx|mjs|cjs|rb|java|kt|swift|c|h|cpp|hpp|cs|php|sh|bash|zsh|ps1|sql|proto|graphql|gql|lua|zig|tf|hcl|nix|prisma|css|scss|ini|conf|env)$/;

export function defaultTextAccept(url: string): (typeof TEXT_ACCEPTS)[number] {
  let host = '';
  let pathname = '';
  try {
    const parsed = new URL(url);
    host = parsed.hostname.toLowerCase();
    pathname = parsed.pathname.toLowerCase();
  } catch {
    return 'text/html';
  }
  if (/\.(xml|xml\.gz)$/.test(pathname) || pathname.includes('sitemap')) return 'application/xml';
  if (/\.(rss)$/.test(pathname) || /\/(?:rss|feed|feeds)(?:\/|$)/.test(pathname)) return 'application/rss+xml';
  if (/\.(atom)$/.test(pathname) || /\/atom(?:\/|$)/.test(pathname)) return 'application/atom+xml';
  if (/\.(json|webmanifest|jsonl|ndjson|ipynb)$/.test(pathname) || /(?:^|\/)api(?:\/|$)/.test(pathname)) return 'application/json';
  if (/\.ics$/.test(pathname)) return 'text/calendar';
  if (
    RAW_TEXT_FILE_EXT_RE.test(pathname) ||
    /\/(?:dockerfile|makefile)$/.test(pathname) ||
    host === 'raw.githubusercontent.com' ||
    host === 'gist.githubusercontent.com' ||
    pathname.includes('/-/raw/')
  ) {
    return 'text/plain';
  }
  return 'text/html';
}

/** Infers the best crawl `kind` (`page` | `text` | `json`) from a URL path/host when caller omits `kind`. */
export function inferKindForUrl(url: string): 'page' | 'text' | 'json' {
  let host = '';
  let pathname = '';
  try {
    const parsed = new URL(url);
    host = parsed.hostname.toLowerCase();
    pathname = parsed.pathname.toLowerCase();
  } catch {
    return 'page';
  }
  if (
    /\.(xml|xml\.gz|rss|atom|ics)$/.test(pathname) ||
    RAW_TEXT_FILE_EXT_RE.test(pathname) ||
    /\/(?:dockerfile|makefile)$/.test(pathname) ||
    /\/(?:rss|feed|feeds|atom)(?:\/|$)/.test(pathname) ||
    pathname.includes('sitemap')
  ) {
    return 'text';
  }
  if (
    /\.(json|webmanifest|jsonl|ndjson|ipynb)$/.test(pathname) ||
    pathname.startsWith('/.well-known/') ||
    // A REST-shaped API path: `/api` as the FIRST segment (`/api/items`) or a versioned `/api/v<N>` anywhere. A bare
    // `/api/` deeper in the path is usually docs (`/docs/Web/API/fetch`, `/durable-objects/api/sqlite-storage-api/`):
    // guessing `json` there fails HTML with "not JSON" and, as an `error` on `kind: json`, stops that host's queue.
    (!/\.(?:html?|xhtml|php|asp|aspx)$/.test(pathname) && /^\/api(?:\/|$)|\/api\/v\d+(?:\/|$)/.test(pathname)) ||
    host === 'registry.npmjs.org' ||
    host === 'api.github.com' ||
    (host === 'pypi.org' && /\/json\/?$/.test(pathname))
  ) {
    return 'json';
  }
  if (
    host === 'raw.githubusercontent.com' ||
    host === 'gist.githubusercontent.com' ||
    pathname.includes('/-/raw/')
  ) {
    return 'text';
  }
  return 'page';
}

/** The Accept to send with one request, or an error for one the crawlers would refuse. */
export function textAcceptFor(kind: string, url: string, requested: unknown): { ok: true; accept?: string } | { ok: false; error: string } {
  if (kind === 'text') {
    if (requested === undefined || requested === null || requested === '') return { ok: true, accept: defaultTextAccept(url) };
    if (typeof requested === 'string' && (TEXT_ACCEPTS as readonly string[]).includes(requested)) return { ok: true, accept: requested };
    return { ok: false, error: `accept must be one of ${TEXT_ACCEPTS.join(', ')}` };
  }
  if (kind === 'page') {
    if (requested === undefined || requested === null || requested === '') return { ok: true };
    if (typeof requested === 'string' && (TEXT_ACCEPTS as readonly string[]).includes(requested)) return { ok: true, accept: requested };
    return { ok: false, error: `accept must be one of ${TEXT_ACCEPTS.join(', ')}` };
  }
  return { ok: true };
}

interface JsonRpcRequest {
  jsonrpc?: string;
  id?: string | number | null;
  method?: string;
  params?: Record<string, unknown>;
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
  listFleet: () => Promise<{
    connected: number;
    agents: AgentAttachment[];
    affinities: AffinityPin[];
  }>;
  executeFetch: (params: {
    target: FetchTarget;
    site?: string;
    body: string;
    principal?: string;
    /** false: store artifacts but don't hydrate bodies back from R2 into the reply (caller set includeBody: false). */
    hydrateInline?: boolean;
  }) => Promise<McpExecuteFetchResult>;
  readArtifact?: (params: {
    blobSha256: string;
    retention?: 'transient' | 'stored';
    format?: 'raw' | 'markdown';
    visibility?: 'public' | 'private';
    offset?: number;
    limit?: number;
    userId?: string;
  }) => Promise<{ ok: true; page: Record<string, unknown> } | { ok: false; status: number; via?: string; error: string; message?: string }>;
  searchArtifact?: (params: {
    blobSha256: string;
    retention?: 'transient' | 'stored';
    format?: 'raw' | 'markdown';
    visibility?: 'public' | 'private';
    userId?: string;
    /** The caller's unvalidated tool arguments; the Go scanner validates them. */
    args: Record<string, unknown>;
  }) => Promise<{ ok: true; result: Record<string, unknown> } | { ok: false; status: number; via?: string; error: string; message?: string }>;
  executeScrape?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeExtract?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeInteract?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeMap?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeCrawl?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeSearch?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
    /** The caller's OAuth scopes: search fetches caller-chosen sites only with crawl:fetch (executeSearchCall allowLiveFetch). */
    scopes?: readonly string[];
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeJobs?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeCatalog?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeCompany?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeSalaries?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeAgent?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  discoverMcps?: (params: {
    query?: string;
    remoteOnly?: boolean;
    limit?: number;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  executeQueryMcp?: (params: {
    args: Record<string, unknown>;
    principal?: string;
    userId?: string;
  }) => Promise<{ status: number; body: Record<string, unknown> }>;
  findExtractors?: (params: {
    query: string;
    category?: string;
    limit?: number;
  }) => Array<Record<string, unknown>>;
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

/** First MCP revision whose Implementation object defines `icons` (2025-11-25). ISO dates compare as strings. */
const MCP_ICONS_MIN_PROTOCOL_VERSION = '2025-11-25';

/** MCP Implementation object; `icons` only for revisions that define it, so older clients see the shape they expect. */
function mcpServerInfo(deps: McpServerDeps, withIcons: boolean): Record<string, unknown> {
  const info: Record<string, unknown> = { name: deps.serverName, version: deps.serverVersion };
  if (withIcons && deps.publicOrigin) info.icons = mcpServerIcons(deps.publicOrigin);
  return info;
}

function isAllowedMcpOrigin(
  originHeader: string | null,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): boolean {
  return isTrustedMcpBrowserOrigin(originHeader, selfOrigin, extraAllowedHosts);
}

function mcpCorsHeaders(
  request: Request,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): Record<string, string> {
  const originHeader = request.headers.get('origin');
  if (!originHeader || !isAllowedMcpOrigin(originHeader, selfOrigin, extraAllowedHosts)) return {};
  return {
    'access-control-allow-origin': originHeader,
    'access-control-allow-methods': 'GET, POST, DELETE, OPTIONS',
    'access-control-allow-headers':
      'authorization, x-api-key, content-type, accept, mcp-protocol-version, mcp-method, mcp-name, mcp-session-id',
    'access-control-expose-headers': 'www-authenticate, mcp-protocol-version, mcp-session-id',
    vary: 'Origin',
  };
}

function jsonRpcError(id: string | number | null, code: number, message: string, data?: unknown) {
  return {
    jsonrpc: '2.0',
    id,
    error: data !== undefined ? { code, message, data } : { code, message },
  };
}

function jsonRpcResult(id: string | number | null, result: unknown) {
  return { jsonrpc: '2.0', id, result };
}

/** Decodes MCP Streamable HTTP `=?base64?...?=` header sentinel values (SEP-2243). */
function decodeMcpHeaderValue(raw: string): { ok: true; value: string } | { ok: false } {
  for (let i = 0; i < raw.length; i++) {
    const c = raw.charCodeAt(i);
    if (c !== 0x09 && (c < 0x20 || c > 0x7e)) return { ok: false };
  }
  if (raw.startsWith('=?base64?') && raw.endsWith('?=')) {
    const b64 = raw.slice('=?base64?'.length, -2);
    try {
      const bin = atob(b64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      return { ok: true, value: new TextDecoder('utf-8', { fatal: true }).decode(bytes) };
    } catch {
      return { ok: false };
    }
  }
  return { ok: true, value: raw };
}

function requiredScopeForTool(toolName: string): 'crawl:read' | 'crawl:fetch' | null {
  if (
    toolName === 'list_agents' ||
    toolName === 'read_artifact' ||
    toolName === 'search_artifact' ||
    toolName === 'search' ||
    toolName === 'search_collection' ||
    toolName === 'find_extractors' ||
    toolName === 'discover_mcps' ||
    toolName === 'query_mcp'
  ) {
    return 'crawl:read';
  }
  if (
    toolName === 'fetch_url' ||
    toolName === 'fetch_batch' ||
    toolName === 'scrape' ||
    toolName === 'extract' ||
    toolName === 'interact' ||
    toolName === 'map' ||
    toolName === 'crawl' ||
    toolName === 'jobs' ||
    toolName === 'catalog' ||
    toolName === 'company' ||
    toolName === 'salaries' ||
    toolName === 'agent'
  ) {
    return 'crawl:fetch';
  }
  return null;
}

function hasRequiredToolScope(scopes: string[], needed: 'crawl:read' | 'crawl:fetch' | null): boolean {
  if (!needed) return true;
  if (needed === 'crawl:read') {
    return scopes.includes('crawl:read') || scopes.includes('crawl:fetch') || scopes.includes('mcp:call');
  }
  return scopes.includes('crawl:fetch');
}

function validatePublicHttpsUrl(
  raw: unknown,
  selfHost?: string,
): { ok: true; url: string } | { ok: false; reason: TargetUrlRejectionReason; error: string } {
  const res = validatePublicHttpsTargetUrl(raw, selfHost);
  return res.ok ? { ok: true, url: res.normalized } : { ok: false, reason: res.reason, error: res.message };
}

/**
 * Strips private/residential HAOS WAN IPs (`publicIp`) and internal LAN socket tuples in `lastError` before returning
 * `list_agents` over the public `/mcp` surface (preserving private origin shielding while keeping `/admin` diagnostics).
 */
export function sanitizeFleetForMcp(fleet: {
  connected: number;
  trackerListVersion?: string | null;
  agents: AgentAttachment[];
  affinities: AffinityPin[];
}): {
  connected: number;
  trackerListVersion: string | null;
  agents: Array<Omit<AgentAttachment, 'publicIp'> & Record<string, unknown>>;
  affinities: Array<{ siteId: string; expiresAt: number }>;
  activeCooldownCount: number;
} {
  const safeAffinities = (fleet.affinities ?? []).map(({ siteId, expiresAt }) => ({ siteId, expiresAt }));
  return {
    connected: fleet.connected,
    trackerListVersion: typeof fleet.trackerListVersion === 'string' ? fleet.trackerListVersion : null,
    agents: (fleet.agents ?? []).map((agent) => {
      const {
        publicIp: _omitPublicIp,
        remoteAddr: _omitRemoteAddr,
        ip: _omitIp,
        ...rest
      } = agent as unknown as Record<string, unknown>;
      if (typeof rest.lastError === 'string' && rest.lastError) {
        rest.lastError = rest.lastError
          .replace(/\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b/g, '[redacted-ip]')
          .replace(/\[[0-9a-fA-F:]+\](?::\d+)?/g, '[redacted-ip]');
      }
      if (
        rest.browserSandbox === 'off' &&
        Array.isArray(rest.capabilities) &&
        rest.capabilities.includes('browser-v1')
      ) {
        rest.browserConfinement = 'container-mac+loopback-proxy';
      }
      return rest as Omit<AgentAttachment, 'publicIp'> & Record<string, unknown>;
    }),
    affinities: safeAffinities,
    activeCooldownCount: safeAffinities.length,
  };
}

export const DEFAULT_ALLOWED_TARGETS: readonly FetchTarget[] = ['auto', 'agent'];

export interface CanonicalMcpToolSchema {
  type: 'object';
  properties: Record<string, Record<string, unknown>>;
  required?: string[];
  additionalProperties?: boolean;
}

export interface CanonicalMcpToolDefinition {
  name: string;
  description: string;
  annotations: {
    title: string;
    readOnlyHint: boolean;
    destructiveHint: boolean;
    idempotentHint: boolean;
    openWorldHint: boolean;
  };
  inputSchema: CanonicalMcpToolSchema;
}

/** The tools in docs/mcp-tools.json, which both hubs serve, with the fetch targets this deployment allows. */
export function buildCanonicalMcpToolSchemas(options?: {
  allowedTargets?: readonly FetchTarget[];
  defaultTarget?: FetchTarget;
}): CanonicalMcpToolDefinition[] {
  const tools = structuredClone(mcpTools) as unknown as CanonicalMcpToolDefinition[];
  for (const { inputSchema } of tools) {
    if (!inputSchema.properties.target) continue;
    inputSchema.properties.target.enum = [...(options?.allowedTargets ?? DEFAULT_ALLOWED_TARGETS)];
    inputSchema.properties.target.default = options?.defaultTarget ?? 'auto';
  }
  return tools;
}

export const MCP_TOOL_SCHEMAS: Readonly<Record<string, CanonicalMcpToolSchema>> = Object.freeze(
  Object.fromEntries(buildCanonicalMcpToolSchemas().map((tool) => [tool.name, tool.inputSchema])),
);

function buildToolDefinitions(deps: McpServerDeps) {
  const allTools = buildCanonicalMcpToolSchemas({
    allowedTargets: deps.allowedTargets,
    defaultTarget: deps.defaultTarget,
  });
  return allTools
    .filter((t) => {
      if (t.name === 'scrape') return Boolean(deps.executeScrape);
      if (t.name === 'extract') return Boolean(deps.executeExtract);
      if (t.name === 'map') return Boolean(deps.executeMap);
      if (t.name === 'crawl') return Boolean(deps.executeCrawl);
      if (t.name === 'search') return Boolean(deps.executeSearch);
      if (t.name === 'search_collection') return Boolean(deps.searchCollection);
      if (t.name === 'interact') return Boolean(deps.executeInteract);
      if (t.name === 'read_artifact') return Boolean(deps.readArtifact);
      if (t.name === 'search_artifact') return Boolean(deps.searchArtifact);
      if (t.name === 'jobs') return Boolean(deps.executeJobs);
      if (t.name === 'catalog') return Boolean(deps.executeCatalog);
      if (t.name === 'company') return Boolean(deps.executeCompany);
      if (t.name === 'salaries') return Boolean(deps.executeSalaries);
      if (t.name === 'find_extractors') return Boolean(deps.findExtractors);
      if (t.name === 'agent') return Boolean(deps.executeAgent);
      if (t.name === 'discover_mcps') return Boolean(deps.discoverMcps);
      if (t.name === 'query_mcp') return Boolean(deps.executeQueryMcp);
      return true;
    })
    .map((t) => ({ ...t, title: t.annotations.title }));
}

/** The artifact ID, tier, format and visibility arguments shared by read_artifact and search_artifact. */
function artifactLookupFromArgs(
  args: Record<string, unknown>,
  userId: string | undefined,
): { rawId: string; lookup: Omit<Parameters<NonNullable<McpServerDeps['searchArtifact']>>[0], 'args'> } {
  const rawIdArg =
    typeof args.artifactId === 'string' && args.artifactId.trim()
      ? args.artifactId
      : typeof args.blobSha256 === 'string'
        ? args.blobSha256
        : '';
  const rawId = rawIdArg.trim();
  const retention = args.retention === 'stored' ? 'stored' : args.retention === 'transient' ? 'transient' : undefined;
  const format = args.format === 'markdown' ? 'markdown' : args.format === 'raw' ? 'raw' : undefined;
  const visibility = args.visibility === 'private' ? 'private' : args.visibility === 'public' ? 'public' : undefined;
  return {
    rawId,
    lookup: {
      blobSha256: rawId.toLowerCase(),
      ...(retention ? { retention } : {}),
      ...(format ? { format } : {}),
      ...(visibility ? { visibility } : {}),
      ...(userId !== undefined ? { userId } : {}),
    },
  };
}

/** Artifact errors as MCP clients see them: missing, expired and not-yours are one indistinguishable 404. */
function artifactFailureResult(out: { status: number; error: string; message?: string }) {
  const isMissing =
    out.error === 'artifact_not_found' || out.error === 'artifact_expired' || out.status === 404 || out.status === 410;
  const errBody = isMissing
    ? {
        ok: false,
        status: 404,
        via: 'hub',
        error: 'artifact_not_found',
        message: 'Artifact was not found or has expired.',
      }
    : {
        ok: false,
        status: out.status,
        via: 'hub',
        error: out.error,
        ...(out.message ? { message: out.message } : {}),
      };
  return { content: [{ type: 'text' as const, text: JSON.stringify(errBody, null, 2) }], isError: true };
}

function editDistance(a: string, b: string): number {
  const prev = Array.from({ length: b.length + 1 }, (_, j) => j);
  for (let i = 1; i <= a.length; i++) {
    let diag = prev[0]!;
    prev[0] = i;
    for (let j = 1; j <= b.length; j++) {
      const up = prev[j]!;
      prev[j] = Math.min(up + 1, prev[j - 1]! + 1, diag + (a[i - 1] === b[j - 1] ? 0 : 1));
      diag = up;
    }
  }
  return prev[b.length]!;
}

/**
 * Lists `tools/call` argument keys a closed (`additionalProperties: false`) tool schema does not declare, each with
 * the closest declared name when one is near (case-insensitive edit distance <= max(2, len/3)). The call still runs:
 * the result gains a warning so a misspelled option (`companies` for `company`) is not silently ignored.
 */
export function findUnknownToolArguments(
  schema: CanonicalMcpToolSchema | undefined,
  args: Record<string, unknown>,
): Array<{ name: string; suggestion?: string }> {
  if (!schema || schema.additionalProperties !== false) return [];
  const known = Object.keys(schema.properties ?? {});
  const out: Array<{ name: string; suggestion?: string }> = [];
  for (const name of Object.keys(args)) {
    if (Object.prototype.hasOwnProperty.call(schema.properties, name)) continue;
    const lower = name.toLowerCase();
    let best: { key: string; d: number } | undefined;
    for (const key of known) {
      const d = editDistance(lower, key.toLowerCase());
      if (!best || d < best.d) best = { key, d };
    }
    const limit = Math.max(2, Math.floor(name.length / 3));
    out.push(best && best.d <= limit ? { name, suggestion: best.key } : { name });
    if (out.length >= 16) break;
  }
  return out;
}

export function unknownToolArgumentsWarning(toolName: string, unknown: Array<{ name: string; suggestion?: string }>): string {
  const parts = unknown.map((u) => (u.suggestion ? `"${u.name}" (did you mean "${u.suggestion}"?)` : `"${u.name}"`));
  return `Warning: ${toolName} ignored unknown argument${unknown.length === 1 ? '' : 's'} ${parts.join(', ')}. See the tool's inputSchema for supported arguments.`;
}

/** Removes inline body fields from a fetch result (for `includeBody: false`), keeping `artifactId` and metadata. */
export function stripInlineBodyFields(item: Record<string, unknown>): Record<string, unknown> {
  const copy = { ...item };
  for (const key of ['body', 'bodyEncoding', 'bodyOriginalChars', 'bodyPreviewTruncated', 'bodyBase64', 'rawBody']) {
    delete copy[key];
  }
  return copy;
}

export function truncateResultBodies(
  parsed: Record<string, unknown>,
  inlineMaxChars = MAX_BODY_PREVIEW_CHARS,
  autoInferredKind = false,
): Record<string, unknown> {
  if (!Array.isArray(parsed.results)) return parsed;
  const outcomeDeltas = new Map<string, number>();
  const recordOutcomeShift = (fromOutcome: unknown, toOutcome: string) => {
    const prev = typeof fromOutcome === 'string' && fromOutcome ? fromOutcome : 'error';
    if (prev === toOutcome) return;
    outcomeDeltas.set(prev, (outcomeDeltas.get(prev) ?? 0) - 1);
    outcomeDeltas.set(toOutcome, (outcomeDeltas.get(toOutcome) ?? 0) + 1);
  };
  const results = parsed.results.map((item) => {
    if (!item || typeof item !== 'object') return item;
    const copy = { ...(item as Record<string, unknown>) };
    const origOutcome = copy.outcome;
    if (typeof copy.problem === 'string') {
      copy.problem = scrubResolverIpFromError(copy.problem);
    }
    if (copy.headers !== undefined) {
      const safeHdrs =
        copy.headers && typeof copy.headers === 'object' && !Array.isArray(copy.headers)
          ? filterSafeResponseHeaders(copy.headers as Record<string, string | undefined>)
          : undefined;
      if (safeHdrs) {
        copy.headers = safeHdrs;
      } else {
        delete copy.headers;
      }
    }
    const art = copy.artifact as { blobSha256?: string; retention?: string } | undefined;
    if (art?.blobSha256) {
      copy.artifactId = art.blobSha256;
    }

    // Normalize HTTP 404 to `not_found` while keeping HTTP 410 as `gone`.
    if (copy.status === 404 && (copy.outcome === 'gone' || copy.outcome === 'error')) {
      copy.outcome = 'not_found';
    }

    // Finding #3: HTTP 2xx body size truncation is a truncated success (`outcome: "ok", truncated: true`), not an error.
    if (
      copy.truncated === true &&
      copy.outcome === 'error' &&
      typeof copy.status === 'number' &&
      copy.status >= 200 &&
      copy.status < 300
    ) {
      copy.outcome = 'ok';
      delete copy.problem;
    }

    // When caller omitted `kind` (`autoInferredKind === true` or `copy.kindAuto === true`) and an extensionless URL returned HTTP 2xx with a valid
    // JSON/XML/RSS/Atom/text/Markdown/vCard/CSV payload and body, promote `kind="page"`/`"json"`/`"text"` skip to `ok` instead of failing the caller.
    if (
      (autoInferredKind || copy.kindAuto === true) &&
      copy.outcome === 'skip' &&
      typeof copy.status === 'number' &&
      copy.status >= 200 &&
      copy.status < 300 &&
      ((typeof copy.body === 'string' && copy.body.length > 0) || Boolean(art?.blobSha256)) &&
      typeof copy.contentType === 'string' &&
      /^(?:text\/|application\/(?:[a-z0-9.+-]*\+)?(?:json|xml)|application\/(?:xhtml\+xml|rss\+xml|atom\+xml|yaml|x-yaml|csv|javascript|x-ndjson))(?:[;\s]|$)/i.test(
        copy.contentType.trim(),
      )
    ) {
      copy.outcome = 'ok';
      delete copy.problem;
    }

    // An auto-detected `kind: "page"` request that actually returned JSON (e.g. an extensionless ATS API such as
    // `/posting-api/job-board/<org>`) is reported as `kind: "json"`. Only the response label changes: the request was
    // fetched as a page on purpose, since guessing `json` up front would turn HTML on api.* hosts into `skip`.
    if (
      (autoInferredKind || copy.kindAuto === true) &&
      copy.kind === 'page' &&
      copy.outcome === 'ok' &&
      typeof copy.contentType === 'string' &&
      /^application\/(?:[a-z0-9.+-]*\+)?json(?:[;\s]|$)/i.test(copy.contentType.trim())
    ) {
      copy.kind = 'json';
    }

    // Finding #5: Always explain why a response was skipped (e.g. non-HTML content-type on `kind: "page"`).
    if (copy.outcome === 'skip' && (!copy.problem || String(copy.problem).trim() === '')) {
      if (typeof copy.status === 'number' && copy.status >= 200 && copy.status < 300) {
        copy.problem = `non-HTML content-type "${String(copy.contentType || 'unknown')}" skipped for kind="page" (omit kind to auto-detect, or set kind="text" / "json")`;
      } else {
        copy.problem = `HTTP ${String(copy.status ?? 0)} skipped`;
      }
    }

    // P9 & P10: Flag material URL redirects (`redirected`, `filtersMayBeLost`) and attach structured `blocked` hints!
    if (typeof copy.url === 'string' && typeof copy.finalUrl === 'string' && copy.finalUrl) {
      const redir = analyzeUrlRedirect(copy.url, copy.finalUrl);
      if (redir.redirected) {
        copy.redirected = true;
        if (redir.redirectNote) copy.redirectNote = redir.redirectNote;
        if (redir.filtersMayBeLost) copy.filtersMayBeLost = true;
      }
    }
    const isSyntheticRedir403 =
      copy.status === 403 &&
      typeof copy.body === 'string' &&
      copy.body.length <= 512 &&
      /^\s*forbidden redirect target:/i.test(copy.body);
    if (copy.outcome !== 'ok' && isDnsNotFoundError(copy.outcome, copy.problem)) {
      copy.outcome = 'dns_not_found';
      copy.error = 'dns_not_found';
      copy.retryable = false;
      copy.message = DNS_NOT_FOUND_MESSAGE;
      copy.problem = typeof copy.problem === 'string' && copy.problem ? copy.problem : DNS_NOT_FOUND_MESSAGE;
      delete copy.blocked;
      delete copy.body;
    } else if (copy.outcome !== 'ok' && isSchemeDowngradeError(copy.outcome, copy.problem, copy.blockedReason)) {
      copy.outcome = 'blocked';
      copy.blockedReason = 'scheme_downgrade';
      copy.blocked = { ...SCHEME_DOWNGRADE_BLOCKED_INFO };
      copy.problem = SCHEME_DOWNGRADE_BLOCKED_INFO.message;
      delete copy.body;
      delete copy.artifact;
      delete copy.artifactId;
    } else if (isSyntheticRedir403 || (copy.outcome !== 'ok' && isSsrfBlockedError(copy.outcome, copy.problem, copy.blockedReason))) {
      copy.outcome = 'blocked';
      copy.status = 0;
      copy.blockedReason = 'ssrf';
      copy.blocked = { ...SSRF_BLOCKED_INFO };
      copy.problem = SSRF_BLOCKED_INFO.message;
      delete copy.body;
      delete copy.artifact;
      delete copy.artifactId;
    } else if (copy.outcome !== 'ok' && typeof copy.url === 'string') {
      if (!copy.waf && typeof copy.status === 'number' && copy.status !== 402 && copy.outcome !== 'payment_required') {
        const inferredWaf = classifyWafAndChallenge({
          status: copy.status,
          ...(typeof copy.body === 'string' && (!copy.bodyEncoding || copy.bodyEncoding === 'utf-8') ? { rawBody: copy.body } : {}),
        });
        if (inferredWaf) copy.waf = inferredWaf;
      }
      if ((copy.status === 429 || copy.outcome === 'rate_limited') && copy.outcome !== 'challenge' && !copy.waf) {
        copy.rateLimited = true;
      }
      const baseBlocked = buildBlockedInfo(copy.url, copy.outcome, copy.problem, copy.status, {
        headers:
          copy.paymentHeaders && typeof copy.paymentHeaders === 'object' && !Array.isArray(copy.paymentHeaders)
            ? (copy.paymentHeaders as Record<string, string | undefined>)
            : undefined,
        rawBody: typeof copy.body === 'string' && (!copy.bodyEncoding || copy.bodyEncoding === 'utf-8') ? copy.body : undefined,
      }) as Record<string, unknown> | null;
      const blocked = refineBlockedInfo({
        url: copy.url,
        outcome: copy.outcome,
        problem: copy.problem,
        status: copy.status,
        retryAfter: copy.retryAfter,
        baseBlocked,
      });
      if (blocked) copy.blocked = blocked;
      if (typeof copy.body === 'string' && copy.body.includes('cf-footer-ip')) {
        copy.body = copy.body.replace(/(<span\b[^>]*\bid=["']?cf-footer-ip["']?[^>]*>)[^<]{1,80}(<\/span>)/gi, '$1[redacted]$2');
      }
    }
    if (typeof copy.outcome === 'string' && copy.outcome !== origOutcome) {
      recordOutcomeShift(origOutcome, copy.outcome);
    }

    const set = copy.artifactSet as { id?: string; chars?: number } | undefined;
    if (set?.id && copy.truncated === true) {
      // The body is the start of a large download the hub keeps as an artifact set; offsets count in the whole text.
      copy.artifactId = set.id;
      if (typeof copy.body === 'string') copy.body = copy.body.slice(0, inlineMaxChars);
      copy.offset = 0;
      copy.nextOffset = typeof copy.body === 'string' ? copy.body.length : 0;
      copy.hasMore = true;
      copy.bodyOriginalChars = set.chars;
      copy.bodyPreviewTruncated = true;
    } else if (typeof copy.body === 'string' && copy.body.length > inlineMaxChars) {
      const totalChars = copy.body.length;
      copy.body = copy.body.slice(0, inlineMaxChars);
      copy.truncated = true;
      copy.offset = 0;
      copy.nextOffset = inlineMaxChars;
      copy.hasMore = true;
      copy.bodyOriginalChars = totalChars;
      copy.bodyPreviewTruncated = true;
    } else if (copy.bodyOmitted === true && art?.blobSha256) {
      copy.offset = 0;
      copy.nextOffset = 0;
      copy.hasMore = true;
    }
    return copy;
  });

  if (outcomeDeltas.size > 0 && parsed.summary && typeof parsed.summary === 'object') {
    const sumCopy = { ...(parsed.summary as Record<string, unknown>) };
    if (sumCopy.byOutcome && typeof sumCopy.byOutcome === 'object') {
      const byOut = { ...(sumCopy.byOutcome as Record<string, number>) };
      for (const [outKey, delta] of outcomeDeltas.entries()) {
        if (delta === 0) continue;
        const nextVal = Math.max(0, (byOut[outKey] ?? 0) + delta);
        if (nextVal === 0) delete byOut[outKey];
        else byOut[outKey] = nextVal;
      }
      sumCopy.byOutcome = byOut;
    }
    return { ...parsed, summary: sumCopy, results };
  }

  return { ...parsed, results };
}

function compactMcpScreenshotBody(body: Record<string, unknown>): Record<string, unknown> {
  const hasPageShotRef = typeof body.screenshotArtifactId === 'string' && Boolean(body.screenshotArtifactId);
  // Inline per-action screenshots are dropped only when every one has an R2 ref (same order), so none go missing.
  const hasActionShotRefs =
    Array.isArray(body.actionScreenshots) &&
    Array.isArray(body.actionScreenshotArtifacts) &&
    body.actionScreenshotArtifacts.length === body.actionScreenshots.length;
  if (!hasPageShotRef && !hasActionShotRefs) {
    return body;
  }
  const copy: Record<string, unknown> = { ...body };
  if (hasPageShotRef) {
    delete copy.screenshotBase64;
    delete copy.screenshot;
    if (!copy.screenshotNote) {
      copy.screenshotNote =
        'PNG screenshot stored as an R2 artifact; call read_artifact({ artifactId: screenshotArtifactId, format: "raw" }) on demand.';
    }
  }
  if (hasActionShotRefs) {
    delete copy.actionScreenshots;
    copy.actionScreenshotsNote =
      'Per-action screenshots stored as artifacts; call read_artifact({ artifactId: actionScreenshotArtifacts[i].artifactId, format: "raw" }) on demand.';
  }
  return copy;
}

async function handleToolCallInner(
  name: string,
  args: Record<string, unknown>,
  scopes: string[],
  principal: string,
  deps: McpServerDeps,
  userId = 'owner',
): Promise<{ content: Array<{ type: 'text'; text: string }>; structuredContent?: Record<string, unknown>; isError?: boolean }> {
  if (name === 'list_agents') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    try {
      const fleet = sanitizeFleetForMcp(await deps.listFleet());
      return {
        content: [{ type: 'text', text: JSON.stringify(fleet, null, 2) }],
      };
    } catch (e) {
      return {
        content: [{ type: 'text', text: JSON.stringify({ error: 'hub_unavailable', message: e instanceof Error ? e.message : 'Coordinator temporarily unavailable' }) }],
        isError: true,
      };
    }
  }

  if (name === 'fetch_url' || name === 'fetch_batch') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }

    const givenTarget = typeof args.target === 'string' ? args.target.trim().toLowerCase() : deps.defaultTarget;
    const rawTarget = (givenTarget === 'container' ? 'auto' : givenTarget) as FetchTarget;
    if (!deps.allowedTargets.includes(rawTarget)) {
      return {
        content: [{ type: 'text', text: `Unsupported target '${rawTarget}' (allowed: ${deps.allowedTargets.join(', ')})` }],
        isError: true,
      };
    }

    const rawSite = typeof args.site === 'string' ? args.site.trim().toLowerCase() : undefined;
    if (rawSite && !SITE_ID_PATTERN.test(rawSite)) {
      return { content: [{ type: 'text', text: `Invalid site ID '${rawSite}'` }], isError: true };
    }

    const wantsRobotsDisabled = args.respectRobots === false || args.robots === false;
    if (wantsRobotsDisabled) {
      const candidateUrls =
        name === 'fetch_url'
          ? typeof args.url === 'string' && args.url.trim()
            ? [args.url.trim()]
            : []
          : Array.isArray(args.urls)
            ? args.urls
                .map((u) => {
                  if (typeof u === 'string') return u.trim();
                  if (u && typeof u === 'object' && !Array.isArray(u) && typeof (u as { url?: unknown }).url === 'string') {
                    return ((u as { url: string }).url).trim();
                  }
                  return '';
                })
                .filter(Boolean)
            : [];
      const expectedLen = name === 'fetch_url' ? 1 : Array.isArray(args.urls) ? args.urls.length : 0;
      const bypassAllowlist = deps.getRobotsBypassAllowlist ? await deps.getRobotsBypassAllowlist() : [];
      if (
        expectedLen === 0 ||
        candidateUrls.length !== expectedLen ||
        bypassAllowlist.length === 0 ||
        !candidateUrls.every((u) => isHostInAllowlist(u, bypassAllowlist))
      ) {
        return { content: [{ type: 'text', text: 'Disabling robots.txt via MCP is not permitted.' }], isError: true };
      }
    }
    const topCookieReject = findCallerCookieRejection(args);
    if (topCookieReject.rejected) {
      return {
        content: [{ type: 'text', text: JSON.stringify(buildSessionCookieRejectedBody(sanitizeStorageUserId(userId) !== 'owner'), null, 2) }],
        isError: true,
      };
    }
    const explicitKind =
      args.kind === 'feed' || args.kind === 'json' || args.kind === 'text' || args.kind === 'page' ? args.kind : undefined;
    const respectRobots = !wantsRobotsDisabled;
    const includeBody = typeof args.includeBody === 'boolean' ? args.includeBody : name === 'fetch_url';

    if (
      (typeof args.ifNoneMatch === 'string' && /[\r\n\0]/.test(args.ifNoneMatch)) ||
      (typeof args.ifModifiedSince === 'string' && /[\r\n\0]/.test(args.ifModifiedSince))
    ) {
      return { content: [{ type: 'text', text: 'Invalid control characters in conditional header.' }], isError: true };
    }

    let requests: Array<Record<string, unknown>>;
    const preBlockedByIndex = new Map<number, Record<string, unknown>>();
    if (name === 'fetch_url') {
      const check = validatePublicHttpsUrl(args.url, deps.selfHost);
      if (!check.ok) {
        return {
          content: [
            {
              type: 'text',
              text: JSON.stringify(
                {
                  ok: false,
                  outcome: 'blocked',
                  error: check.reason,
                  retryable: false,
                  message: check.error,
                  blocked: {
                    reason: check.reason,
                    retryable: false,
                    message: check.error,
                  },
                },
                null,
                2,
              ),
            },
          ],
          isError: true,
        };
      }
      const kind = explicitKind ?? inferKindForUrl(check.url);
      const accept = textAcceptFor(kind, check.url, args.accept);
      if (!accept.ok) return { content: [{ type: 'text', text: accept.error }], isError: true };
      const detectOnlyHit = classifyDetectOnly(check.url);
      if (detectOnlyHit && !detectOnlyHit.allowJsonLdFallback) {
        return {
          content: [{ type: 'text', text: JSON.stringify(buildDetectOnlyResponseBody(detectOnlyHit), null, 2) }],
          isError: true,
        };
      }
      const singleWikiArt = parseWikipediaArticleUrl(check.url);
      if (singleWikiArt) {
        const wikiQuota = checkAndRecordWikipediaArticleQuota({
          callerKey: userId || principal,
          host: singleWikiArt.host,
        });
        if (!wikiQuota.allowed) {
          return {
            content: [{ type: 'text', text: JSON.stringify(wikiQuota.block, null, 2) }],
            isError: true,
          };
        }
      }
      requests = [
        {
          id: 'mcp-1',
          url: check.url,
          kind,
          ...(explicitKind === undefined ? { kindAuto: true } : {}),
          ...(accept.accept ? { accept: accept.accept } : {}),
          ...(typeof args.ifNoneMatch === 'string' && args.ifNoneMatch ? { ifNoneMatch: args.ifNoneMatch } : {}),
          ...(typeof args.ifModifiedSince === 'string' && args.ifModifiedSince ? { ifModifiedSince: args.ifModifiedSince } : {}),
        },
      ];
    } else {
      if (!Array.isArray(args.urls) || args.urls.length === 0 || args.urls.length > MAX_BATCH_URLS) {
        return { content: [{ type: 'text', text: `urls must contain 1 to ${MAX_BATCH_URLS} HTTPS URLs` }], isError: true };
      }
      requests = [];
      for (let i = 0; i < args.urls.length; i++) {
        const rawEntry = args.urls[i];
        const entryObj = rawEntry && typeof rawEntry === 'object' && !Array.isArray(rawEntry) ? (rawEntry as Record<string, unknown>) : null;
        const rawUrlVal = entryObj ? entryObj.url : rawEntry;
        const itemExplicitKind =
          entryObj && (entryObj.kind === 'feed' || entryObj.kind === 'json' || entryObj.kind === 'text' || entryObj.kind === 'page')
            ? entryObj.kind
            : explicitKind;
        const itemCookieReject = entryObj ? findCallerCookieRejection(entryObj) : { rejected: false };
        if (itemCookieReject.rejected) {
          preBlockedByIndex.set(i, {
            id: `mcp-${i + 1}`,
            url: typeof rawUrlVal === 'string' ? rawUrlVal : String(rawUrlVal ?? ''),
            status: 400,
            ...buildSessionCookieRejectedBody(sanitizeStorageUserId(userId) !== 'owner'),
          });
          continue;
        }
        const check = validatePublicHttpsUrl(rawUrlVal, deps.selfHost);
        if (!check.ok) {
          preBlockedByIndex.set(i, {
            id: `mcp-${i + 1}`,
            url: typeof rawUrlVal === 'string' ? rawUrlVal : String(rawUrlVal ?? ''),
            status: 0,
            outcome: 'blocked',
            blockedReason: check.reason,
            error: check.reason,
            retryable: false,
            message: check.error,
            problem: check.error,
            blocked: {
              reason: check.reason,
              retryable: false,
              message: check.error,
            },
          });
          continue;
        }
        const detectOnlyHit = classifyDetectOnly(check.url);
        if (detectOnlyHit && !detectOnlyHit.allowJsonLdFallback) {
          preBlockedByIndex.set(i, {
            id: `mcp-${i + 1}`,
            url: check.url,
            status: 422,
            ...buildDetectOnlyResponseBody(detectOnlyHit),
          });
          continue;
        }
        const kind = itemExplicitKind ?? inferKindForUrl(check.url);
        const accept = textAcceptFor(kind, check.url, entryObj?.accept ?? args.accept);
        if (!accept.ok) return { content: [{ type: 'text', text: accept.error }], isError: true };
        const wikiArt = parseWikipediaArticleUrl(check.url);
        if (wikiArt) {
          const wikiQuota = checkAndRecordWikipediaArticleQuota({
            callerKey: userId || principal,
            host: wikiArt.host,
          });
          if (!wikiQuota.allowed) {
            preBlockedByIndex.set(i, {
              id: `mcp-${i + 1}`,
              url: check.url,
              status: 429,
              ...wikiQuota.block,
            });
            continue;
          }
        }
        requests.push({
          id: `mcp-${i + 1}`,
          url: check.url,
          kind,
          ...(itemExplicitKind === undefined ? { kindAuto: true } : {}),
          ...(accept.accept ? { accept: accept.accept } : {}),
        });
      }
    }

    const requestedPauseMs =
      typeof args.pauseMs === 'number' && Number.isFinite(args.pauseMs)
        ? Math.min(30_000, Math.max(0, Math.floor(args.pauseMs)))
        : undefined;
    const effectivePauseMs = requestedPauseMs !== undefined ? Math.max(2_000, requestedPauseMs) : undefined;
    const pacingEchoFields =
      effectivePauseMs !== undefined
        ? {
            effectivePauseMs,
            ...(requestedPauseMs! < effectivePauseMs
              ? { politenessFloorNote: `Requested pauseMs (${requestedPauseMs}ms) was clamped to the per-host politeness floor (${effectivePauseMs}ms; edge nodes may also apply their configured site floor).` }
              : {}),
          }
        : {};

    if (name === 'fetch_batch' && requests.length === 0 && preBlockedByIndex.size > 0) {
      const onlyBlocked = [...preBlockedByIndex.entries()]
        .sort((a, b) => a[0] - b[0])
        .map(([, v]) => v);
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              {
                via: 'policy',
                httpStatus: 200,
                ...pacingEchoFields,
                results: onlyBlocked,
                summary: { total: onlyBlocked.length, byOutcome: { blocked: onlyBlocked.length } },
              },
              null,
              2,
            ),
          },
        ],
      };
    }

    // Finding #4 & #6: Never truncate the R2 artifact upload when a caller passes a small `maxBytes` preview cap!
    // Only forward `options.maxBytes` to the Go agent when the caller asks to RAISE Go's 8 MiB ceiling (up to 16 MiB).
    const requestedMaxBytes =
      typeof args.maxBytes === 'number' && Number.isFinite(args.maxBytes) ? Math.floor(args.maxBytes) : undefined;
    const requestedInline =
      name === 'fetch_batch'
        ? typeof args.previewBytes === 'number' && Number.isFinite(args.previewBytes)
          ? Math.max(256, Math.floor(args.previewBytes))
          : undefined
        : requestedMaxBytes !== undefined
          ? Math.max(256, requestedMaxBytes)
          : undefined;
    const inlineMaxChars = clampMcpInlineChars(
      requestedInline,
      name === 'fetch_batch' ? DEFAULT_BATCH_PREVIEW_CHARS : MAX_BODY_PREVIEW_CHARS,
      MAX_BODY_PREVIEW_CHARS,
      args.allowLarge,
    ).chars;

    // `includeBody: false` means "don't return bodies inline", not "don't keep them": the fetcher (Go node R2 sink and
    // the hub dispatch artifact policy) only stores an artifact when bodies are requested, so always request them and
    // instead skip inline R2 hydration and strip the body fields from the response. Results keep `artifactId` for
    // `read_artifact`, exactly as `fetch_url` does.
    const callPayload = {
      maxSeconds: 60,
      options: {
        includeBody: true,
        respectRobots,
        ...(name === 'fetch_batch' ? { concurrency: 4 } : {}),
        ...(requestedMaxBytes !== undefined && requestedMaxBytes > 8 * 1024 * 1024
          ? { maxBytes: Math.min(16 << 20, requestedMaxBytes) }
          : {}),
        ...(requestedPauseMs !== undefined ? { pauseMs: requestedPauseMs } : {}),
        ...(typeof args.pauseJitterMs === 'number'
          ? { pauseJitterMs: Math.min(15_000, Math.max(0, Math.floor(args.pauseJitterMs))) }
          : {}),
      },
      requests,
    };

    let res: McpExecuteFetchResult;
    try {
      res = await deps.executeFetch({
        target: rawTarget,
        ...(rawSite ? { site: rawSite } : {}),
        body: JSON.stringify(callPayload),
        principal,
        ...(includeBody ? {} : { hydrateInline: false }),
      });
    } catch (e) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify({
              error: 'hub_unavailable',
              message: e instanceof Error ? e.message : 'Coordinator temporarily unavailable',
            }),
          },
        ],
        isError: true,
      };
    }

    let formatted: unknown = res.bodyText;
    let singleDnsOrSsrfErr = false;
    try {
      const parsed = JSON.parse(res.bodyText) as Record<string, unknown>;
      const truncatedObj = truncateResultBodies(parsed, inlineMaxChars, explicitKind === undefined);
      if (!includeBody && Array.isArray(truncatedObj.results)) {
        truncatedObj.results = truncatedObj.results.map((item) => (item && typeof item === 'object' ? stripInlineBodyFields(item) : item));
      }
      if (name === 'fetch_batch' && preBlockedByIndex.size > 0 && Array.isArray(truncatedObj.results)) {
        const fetchedById = new Map<string, Record<string, unknown>>();
        for (const item of truncatedObj.results) {
          if (item && typeof item === 'object' && typeof (item as Record<string, unknown>).id === 'string') {
            fetchedById.set((item as Record<string, unknown>).id as string, item as Record<string, unknown>);
          }
        }
        const totalBatchLen = Array.isArray(args.urls) ? args.urls.length : truncatedObj.results.length + preBlockedByIndex.size;
        const mergedResults: Array<Record<string, unknown>> = [];
        for (let i = 0; i < totalBatchLen; i++) {
          const preBlocked = preBlockedByIndex.get(i);
          if (preBlocked) {
            mergedResults.push(preBlocked);
          } else {
            const found = fetchedById.get(`mcp-${i + 1}`);
            if (found) mergedResults.push(found);
          }
        }
        truncatedObj.results = mergedResults;
        const prevSum =
          truncatedObj.summary && typeof truncatedObj.summary === 'object'
            ? { ...(truncatedObj.summary as Record<string, unknown>) }
            : {};
        const prevByOut =
          prevSum.byOutcome && typeof prevSum.byOutcome === 'object'
            ? { ...(prevSum.byOutcome as Record<string, number>) }
            : {};
        prevByOut.blocked = (prevByOut.blocked ?? 0) + preBlockedByIndex.size;
        prevSum.total = mergedResults.length;
        prevSum.byOutcome = prevByOut;
        truncatedObj.summary = prevSum;
      }
      const firstItem =
        name === 'fetch_url' && Array.isArray(truncatedObj.results) && truncatedObj.results.length === 1
          ? (truncatedObj.results[0] as Record<string, unknown> | undefined)
          : undefined;
      const topDnsFields =
        firstItem?.outcome === 'dns_not_found'
          ? {
              ok: false,
              error: 'dns_not_found',
              retryable: false,
              message: DNS_NOT_FOUND_MESSAGE,
            }
          : firstItem?.outcome === 'blocked' && firstItem.blocked
            ? {
                ok: false,
                outcome: 'blocked',
                blocked: firstItem.blocked,
              }
            : firstItem?.outcome === 'skip' && firstItem.blocked
              ? {
                  blocked: firstItem.blocked,
                }
              : {};
      if (firstItem?.outcome === 'dns_not_found' || firstItem?.outcome === 'blocked') {
        singleDnsOrSsrfErr = true;
      }
      formatted = {
        ...topDnsFields,
        via: res.via,
        httpStatus: firstItem?.outcome === 'dns_not_found' ? 422 : res.status,
        ...pacingEchoFields,
        ...(res.stageTimingsMs ? { stageTimingsMs: res.stageTimingsMs } : {}),
        ...truncatedObj,
      };
      const mcpBypassHosts = extractRobotsBypassHostsFromTrace(
        truncatedObj.trace ??
          (Array.isArray(truncatedObj.results)
            ? truncatedObj.results.flatMap((it) =>
                it && typeof it === 'object' && Array.isArray((it as { trace?: unknown }).trace)
                  ? ((it as { trace: unknown[] }).trace)
                  : [],
              )
            : undefined),
      );
      if (mcpBypassHosts.length > 0) {
        setActiveSpanAttribute('edgefetch.robots.bypassed', true);
        setActiveSpanAttribute('edgefetch.robots.bypass_host', mcpBypassHosts.join(','));
      }
    } catch {
      formatted = {
        via: res.via,
        httpStatus: res.status,
        ...(res.stageTimingsMs ? { stageTimingsMs: res.stageTimingsMs } : {}),
        raw: res.bodyText.slice(0, inlineMaxChars),
      };
    }

    return {
      content: [{ type: 'text', text: JSON.stringify(formatted, null, 2) }],
      ...(res.status >= 400 || singleDnsOrSsrfErr ? { isError: true } : {}),
    };
  }

  if (name === 'read_artifact') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (!deps.readArtifact) {
      return { content: [{ type: 'text', text: 'Artifact storage is not configured on this hub.' }], isError: true };
    }
    const { rawId, lookup } = artifactLookupFromArgs(args, userId);
    const offset = typeof args.offset === 'number' ? Math.max(0, Math.floor(args.offset)) : 0;
    const { chars: limit, clamped: limitClamped } = clampMcpInlineChars(
      typeof args.limit === 'number' ? args.limit : undefined,
      MAX_BODY_PREVIEW_CHARS,
      262_144,
      args.allowLarge,
    );
    const out = await deps.readArtifact({
      ...lookup,
      offset,
      limit,
    });
    if (!out.ok) return artifactFailureResult(out);
    const page =
      limitClamped && out.page.nextOffset !== null && out.page.nextOffset !== undefined
        ? { ...out.page, artifactId: rawId, limitClamped: true, hint: MCP_INLINE_CAP_HINT }
        : out.page;
    return { content: [{ type: 'text', text: JSON.stringify(page, null, 2) }] };
  }

  if (name === 'search_artifact') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (!deps.searchArtifact) {
      return { content: [{ type: 'text', text: 'Artifact storage is not configured on this hub.' }], isError: true };
    }
    const out = await deps.searchArtifact({ ...artifactLookupFromArgs(args, userId).lookup, args });
    if (!out.ok) return artifactFailureResult(out);
    return { content: [{ type: 'text', text: JSON.stringify(out.result, null, 2) }] };
  }

  if (name === 'scrape') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    const cookieRejection = findCallerCookieRejection(args);
    if (cookieRejection.rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (args.respectRobots === false || args.robots === false) {
      const targetUrl = typeof args.url === 'string' ? args.url.trim() : '';
      const bypassAllowlist = deps.getRobotsBypassAllowlist ? await deps.getRobotsBypassAllowlist() : [];
      if (!targetUrl || bypassAllowlist.length === 0 || !isHostInAllowlist(targetUrl, bypassAllowlist)) {
        return { content: [{ type: 'text', text: 'Disabling robots.txt via MCP is not permitted.' }], isError: true };
      }
    }
    if (!deps.executeScrape) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'scrape_not_configured' }) }], isError: true };
    }
    const allowLarge = args.allowLarge === true;
    const { allowLarge: _allowLarge, ...scrapeArgsBase } = args;
    const scrapeArgs =
      args.maxChars === undefined
        ? {
            ...scrapeArgsBase,
            defaultMaxChars: clampMcpInlineChars(undefined, DEFAULT_MCP_SCRAPE_MAX_CHARS, 500_000, allowLarge).chars,
          }
        : {
            ...scrapeArgsBase,
            maxChars: clampMcpInlineChars(
              typeof args.maxChars === 'number' ? args.maxChars : undefined,
              DEFAULT_MCP_SCRAPE_MAX_CHARS,
              500_000,
              allowLarge,
            ).chars,
          };
    const res = await deps.executeScrape({ args: scrapeArgs, principal, userId });
    const scrapeBypassHosts = extractRobotsBypassHostsFromTrace((res.body as { trace?: unknown } | undefined)?.trace);
    if (scrapeBypassHosts.length > 0) {
      setActiveSpanAttribute('edgefetch.robots.bypassed', true);
      setActiveSpanAttribute('edgefetch.robots.bypass_host', scrapeBypassHosts.join(','));
    }
    return {
      content: [{ type: 'text', text: JSON.stringify(compactMcpScreenshotBody(res.body), null, 2) }],
      ...(res.status !== 200 ? { isError: true } : {}),
    };
  }

  if (name === 'extract') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    const cookieRejection = findCallerCookieRejection(args);
    if (cookieRejection.rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (args.respectRobots === false || args.robots === false) {
      const rawUrls = Array.isArray(args.urls) ? args.urls : [];
      const candidateUrls = rawUrls.map((u) => (typeof u === 'string' ? u.trim() : '')).filter(Boolean);
      const bypassAllowlist = deps.getRobotsBypassAllowlist ? await deps.getRobotsBypassAllowlist() : [];
      if (
        rawUrls.length === 0 ||
        candidateUrls.length !== rawUrls.length ||
        bypassAllowlist.length === 0 ||
        !candidateUrls.every((u) => isHostInAllowlist(u, bypassAllowlist))
      ) {
        return { content: [{ type: 'text', text: 'Disabling robots.txt via MCP is not permitted.' }], isError: true };
      }
    }
    if (!deps.executeExtract) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'extract_not_configured' }) }], isError: true };
    }
    const res = await deps.executeExtract({ args, principal, userId });
    const extractBypassHosts = extractRobotsBypassHostsFromTrace((res.body as { trace?: unknown } | undefined)?.trace);
    if (extractBypassHosts.length > 0) {
      setActiveSpanAttribute('edgefetch.robots.bypassed', true);
      setActiveSpanAttribute('edgefetch.robots.bypass_host', extractBypassHosts.join(','));
    }
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status !== 200 ? { isError: true } : {}),
    };
  }

  if (name === 'search_collection') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (!deps.searchCollection) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'search_not_configured' }) }], isError: true };
    }
    const collectionId = typeof args.collectionId === 'string' && args.collectionId.trim() ? args.collectionId.trim() : 'default';
    const query = typeof args.query === 'string' ? args.query : '';
    const limit = typeof args.limit === 'number' && Number.isFinite(args.limit) ? args.limit : 10;
    const visibility = args.visibility === 'private' ? 'private' : args.visibility === 'public' ? 'public' : undefined;
    const res = await deps.searchCollection({ collectionId, query, limit, userId, ...(visibility ? { visibility } : {}) });
    if (!res.ok) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: res.error }) }], isError: true };
    }
    return {
      content: [
        {
          type: 'text',
          text: JSON.stringify(
            { collectionId, ...(visibility === 'private' ? { visibility: 'private' as const } : {}), query, hits: res.hits },
            null,
            2,
          ),
        },
      ],
    };
  }

  if (name === 'interact') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    if (findCallerCookieRejection(args).rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (!deps.executeInteract) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'interact_not_configured' }) }], isError: true };
    }
    const res = await deps.executeInteract({ args, principal, userId });
    return {
      content: [{ type: 'text', text: JSON.stringify(compactMcpScreenshotBody(res.body), null, 2) }],
      ...(res.status !== 200 ? { isError: true } : {}),
    };
  }

  if (name === 'map') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    if (findCallerCookieRejection(args).rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (args.respectRobots === false || args.robots === false) {
      const targetUrl = typeof args.url === 'string' ? args.url.trim() : '';
      const bypassAllowlist = deps.getRobotsBypassAllowlist ? await deps.getRobotsBypassAllowlist() : [];
      if (!targetUrl || bypassAllowlist.length === 0 || !isHostInAllowlist(targetUrl, bypassAllowlist)) {
        return { content: [{ type: 'text', text: 'Disabling robots.txt via MCP is not permitted.' }], isError: true };
      }
    }
    if (!deps.executeMap) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'map_not_configured' }) }], isError: true };
    }
    const res = await deps.executeMap({ args, principal, userId });
    const mapBypassHosts = extractRobotsBypassHostsFromTrace((res.body as { trace?: unknown } | undefined)?.trace);
    if (mapBypassHosts.length > 0) {
      setActiveSpanAttribute('edgefetch.robots.bypassed', true);
      setActiveSpanAttribute('edgefetch.robots.bypass_host', mapBypassHosts.join(','));
    }
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status !== 200 ? { isError: true } : {}),
    };
  }

  if (name === 'crawl') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    if (findCallerCookieRejection(args).rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (
      (typeof args.crawlId !== 'string' || !args.crawlId.trim()) &&
      (args.respectRobots === false || args.robots === false)
    ) {
      const targetUrl = typeof args.url === 'string' ? args.url.trim() : '';
      const bypassAllowlist = deps.getRobotsBypassAllowlist ? await deps.getRobotsBypassAllowlist() : [];
      if (!targetUrl || bypassAllowlist.length === 0 || !isHostInAllowlist(targetUrl, bypassAllowlist)) {
        return { content: [{ type: 'text', text: 'Disabling robots.txt via MCP is not permitted.' }], isError: true };
      }
    }
    if (!deps.executeCrawl) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'crawl_not_configured' }) }], isError: true };
    }
    const res = await deps.executeCrawl({ args, principal, userId });
    const crawlBypassHosts = extractRobotsBypassHostsFromTrace((res.body as { trace?: unknown } | undefined)?.trace);
    if (crawlBypassHosts.length > 0) {
      setActiveSpanAttribute('edgefetch.robots.bypassed', true);
      setActiveSpanAttribute('edgefetch.robots.bypass_host', crawlBypassHosts.join(','));
    }
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status >= 400 ? { isError: true } : {}),
    };
  }

  if (name === 'search') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (findCallerCookieRejection(args).rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (!deps.executeSearch) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'search_not_configured' }) }], isError: true };
    }
    const res = await deps.executeSearch({ args, principal, userId, scopes });
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status !== 200 ? { isError: true } : {}),
    };
  }

  if (name === 'jobs') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    if (findCallerCookieRejection(args).rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (!deps.executeJobs) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'jobs_not_configured' }) }], isError: true };
    }
    const res = await deps.executeJobs({ args, principal, userId });
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status !== 200 ? { isError: true } : {}),
    };
  }

  if (name === 'catalog') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    const cookieRejection = findCallerCookieRejection(args);
    if (cookieRejection.rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (!deps.executeCatalog) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'catalog_not_configured' }) }], isError: true };
    }
    const res = await deps.executeCatalog({ args, principal, userId });
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status >= 400 ? { isError: true } : {}),
    };
  }

  if (name === 'company' || name === 'salaries') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    const exec = name === 'company' ? deps.executeCompany : deps.executeSalaries;
    if (!exec) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: `${name}_not_configured` }) }], isError: true };
    }
    const res = await exec({ args, principal, userId });
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status >= 400 ? { isError: true } : {}),
    };
  }

  if (name === 'find_extractors') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (!deps.findExtractors) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'extractors_not_configured' }) }], isError: true };
    }
    const q = typeof args.query === 'string' ? args.query : '';
    const cat = typeof args.category === 'string' ? args.category : undefined;
    const lim = typeof args.limit === 'number' ? args.limit : 10;
    const matches = deps.findExtractors({ query: q, ...(cat ? { category: cat } : {}), limit: lim });
    return {
      content: [{ type: 'text', text: JSON.stringify({ ok: true, count: matches.length, matches }, null, 2) }],
    };
  }

  if (name === 'agent') {
    if (!scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:fetch is required.' }], isError: true };
    }
    if (findCallerCookieRejection(args).rejected) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)),
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    if (!deps.executeAgent) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'agent_not_configured' }) }], isError: true };
    }
    const res = await deps.executeAgent({ args, principal, userId });
    return {
      content: [{ type: 'text', text: JSON.stringify(res.body, null, 2) }],
      ...(res.status >= 400 ? { isError: true } : {}),
    };
  }

  if (name === 'discover_mcps') {
    if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (!deps.discoverMcps) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'registry_not_configured' }) }], isError: true };
    }
    const query = typeof args.query === 'string' ? args.query : undefined;
    const remoteOnly = typeof args.remoteOnly === 'boolean' ? args.remoteOnly : false;
    const limit = typeof args.limit === 'number' && Number.isFinite(args.limit) ? args.limit : 20;
    const res = await deps.discoverMcps({ ...(query !== undefined ? { query } : {}), remoteOnly, limit });
    const upstreamUnsanitized = res.body.sanitized === false;
    const upstreamFullySanitized = res.body.fullySanitized !== false;
    const san = sanitizeConnectorStructuredValue(res.body);
    const sanObj =
      san.value && typeof san.value === 'object' && !Array.isArray(san.value)
        ? (san.value as Record<string, unknown>)
        : { data: san.value };
    const isSanitized = Boolean(!upstreamUnsanitized && san.sanitized);
    const isFullySanitized = Boolean(isSanitized && upstreamFullySanitized && san.fullySanitized);
    const payloadOut: Record<string, unknown> = {
      ...sanObj,
      sanitized: isSanitized,
      fullySanitized: isFullySanitized,
      promptInjection: {
        detected: san.detected,
        scrubbed: san.scrubbed,
        triggers: san.triggers,
      },
    };
    const wrappedText = formatFenceSafeUntrustedMcpEnvelope({
      tag: 'untrusted_mcp_output',
      attributes: { tool: 'discover_mcps' },
      content: JSON.stringify(payloadOut, null, 2),
    });
    return {
      content: [{ type: 'text', text: wrappedText }],
      structuredContent: payloadOut,
      ...(res.status >= 400 ? { isError: true } : {}),
    };
  }

  if (name === 'query_mcp') {
    const action = typeof args.action === 'string' ? args.action : 'list_connected';
    if (action === 'call_tool' || action === 'list_tools') {
      if (!scopes.includes('mcp:call')) {
        return {
          content: [
            {
              type: 'text',
              text: JSON.stringify(
                {
                  ok: false,
                  error: 'insufficient_scope',
                  message: `OAuth scope mcp:call is required for action="${action}"`,
                },
                null,
                2,
              ),
            },
          ],
          isError: true,
        };
      }
    } else if (!scopes.includes('crawl:read') && !scopes.includes('crawl:fetch') && !scopes.includes('mcp:call')) {
      return { content: [{ type: 'text', text: 'Insufficient OAuth scope: crawl:read is required.' }], isError: true };
    }
    if (!deps.executeQueryMcp) {
      return { content: [{ type: 'text', text: JSON.stringify({ error: 'mcp_federation_not_configured' }) }], isError: true };
    }
    const parsedAllowed = parseAllowedMcpTools(args.allowedMcpTools);
    if (!parsedAllowed.ok) {
      return {
        content: [
          {
            type: 'text',
            text: JSON.stringify(
              {
                ok: false,
                error: parsedAllowed.error,
                message: parsedAllowed.message,
              },
              null,
              2,
            ),
          },
        ],
        isError: true,
      };
    }
    const res = await deps.executeQueryMcp({ args, principal, userId });
    const prevPi =
      res.body.promptInjection && typeof res.body.promptInjection === 'object'
        ? (res.body.promptInjection as { detected?: boolean; scrubbed?: boolean; triggers?: unknown })
        : undefined;
    const prevTriggers = Array.isArray(prevPi?.triggers)
      ? prevPi!.triggers.filter((t): t is string => typeof t === 'string')
      : [];

    // M10-3: `executeFederatedMcpQuery` already sanitizes all connector output fields once and sets `res.body.sanitized`.
    // Only run `sanitizeConnectorStructuredValue` when a custom/mock `executeQueryMcp` returned an unsanitized body.
    let payloadOut: Record<string, unknown>;
    if (typeof res.body.sanitized === 'boolean') {
      const isSanitized = res.body.sanitized === true;
      const isFullySanitized = Boolean(isSanitized && res.body.fullySanitized !== false);
      payloadOut = {
        ...res.body,
        sanitized: isSanitized,
        fullySanitized: isFullySanitized,
        promptInjection: {
          detected: Boolean(prevPi?.detected),
          scrubbed: Boolean(prevPi?.scrubbed),
          triggers: prevTriggers,
        },
      };
    } else {
      const san = sanitizeConnectorStructuredValue(res.body);
      const sanObj =
        san.value && typeof san.value === 'object' && !Array.isArray(san.value)
          ? (san.value as Record<string, unknown>)
          : { data: san.value };
      const isSanitized = san.sanitized;
      const isFullySanitized = Boolean(isSanitized && san.fullySanitized);
      const mergedTriggers = [...new Set([...prevTriggers, ...san.triggers])];
      payloadOut = {
        ...sanObj,
        sanitized: isSanitized,
        fullySanitized: isFullySanitized,
        promptInjection: {
          detected: Boolean(prevPi?.detected || san.detected),
          scrubbed: Boolean(prevPi?.scrubbed || san.scrubbed),
          triggers: mergedTriggers,
        },
      };
    }
    const safeActionAttr = /^[a-z_]{1,24}$/i.test(action) ? action : undefined;
    const safeServerAttr =
      typeof payloadOut.server === 'string' && /^[a-z0-9_-]{1,48}$/i.test(payloadOut.server)
        ? payloadOut.server
        : undefined;
    const wrappedText = formatFenceSafeUntrustedMcpEnvelope({
      tag: 'untrusted_mcp_output',
      attributes: {
        tool: 'query_mcp',
        ...(safeActionAttr ? { action: safeActionAttr } : {}),
        ...(safeServerAttr ? { server: safeServerAttr } : {}),
      },
      content: JSON.stringify(payloadOut, null, 2),
    });
    return {
      content: [{ type: 'text', text: wrappedText }],
      structuredContent: payloadOut,
      ...(res.status >= 400 || payloadOut.ok === false || payloadOut.isError === true ? { isError: true } : {}),
    };
  }

  return { content: [{ type: 'text', text: `Unknown tool: ${name}` }], isError: true };
}

async function handleToolCall(
  name: string,
  args: Record<string, unknown>,
  scopes: string[],
  principal: string,
  deps: McpServerDeps,
  userId = 'owner',
): Promise<{ content: Array<{ type: 'text'; text: string }>; structuredContent?: Record<string, unknown>; isError?: boolean }> {
  try {
    return await handleToolCallInner(name, args, scopes, principal, deps, userId);
  } catch (err) {
    return {
      content: [
        {
          type: 'text',
          text: JSON.stringify({
            ok: false,
            error: 'tool_execution_error',
            message: err instanceof Error ? err.message : 'Unexpected tool execution failure',
          }),
        },
      ],
      isError: true,
    };
  }
}

/** Caller identity for tool policy: the request's auth context, else derived from the dispatch userId. */
function toolPolicyCaller(userId: string): AccessCallerContext {
  const active = getActiveCallerAuthContext();
  if (active && active.userId === userId) return { userId: active.userId, role: active.role };
  return { userId, role: userId === 'owner' ? 'owner' : 'member' };
}

async function dispatchRpcMessage(
  msg: JsonRpcRequest,
  scopes: string[],
  principal: string,
  userAgent: string,
  deps: McpServerDeps,
  isModern = false,
  userId = 'owner',
): Promise<{ body: Record<string, unknown>; status?: number; sseLeading?: Array<Record<string, unknown>> } | null> {
  const isNotification = msg.id === undefined;
  const id = msg.id ?? null;

  if (msg.jsonrpc !== '2.0' || typeof msg.method !== 'string') {
    return { body: jsonRpcError(id, -32600, 'Invalid JSON-RPC 2.0 request') };
  }

  if (isNotification || msg.method.startsWith('notifications/')) {
    return null;
  }

  const startedAt = Date.now();
  const authType = principal === 'owner_token' || principal === 'mcp_token' ? ('bearer_token' as const) : ('oauth' as const);
  const methodLabel =
    msg.method === 'tools/call' && typeof msg.params?.name === 'string'
      ? `tools/call:${msg.params.name}`
      : msg.method;

  const runActivity = (p: void | Promise<unknown> | undefined): Promise<void> => {
    if (!p || typeof (p as Promise<unknown>).then !== 'function') return Promise.resolve();
    const safe = (p as Promise<unknown>).catch(() => undefined).then(() => undefined);
    if (deps.scheduleBackground) {
      deps.scheduleBackground(safe);
      return Promise.resolve();
    }
    return safe;
  };

  const finishMcpTurn = async (event?: HubEventInput): Promise<void> => {
    if (!deps.activity) return;
    if (deps.activity.recordMcpTurn) {
      await runActivity(
        deps.activity.recordMcpTurn({
          principal,
          authType,
          userAgent,
          method: methodLabel,
          now: startedAt,
          ...(event ? { event } : {}),
        }),
      );
      return;
    }
    await runActivity(
      deps.activity.recordMcpCall({
        principal,
        authType,
        userAgent,
        method: methodLabel,
        now: startedAt,
      }),
    );
    if (event) {
      await runActivity(deps.activity.recordEvent(event));
    }
  };

  const modernMeta = isModern
    ? {
        resultType: 'complete' as const,
        _meta: {
          'io.modelcontextprotocol/serverInfo': mcpServerInfo(deps, true),
        },
      }
    : {};

  switch (msg.method) {
    case 'server/discover': {
      await finishMcpTurn();
      return {
        body: jsonRpcResult(id, {
          resultType: 'complete',
          supportedVersions: [...SUPPORTED_PROTOCOL_VERSIONS],
          capabilities: { tools: { listChanged: false } },
          _meta: {
            'io.modelcontextprotocol/serverInfo': mcpServerInfo(deps, true),
          },
          instructions: MCP_INSTRUCTIONS,
          ttlMs: 60_000,
          cacheScope: 'private',
        }),
      };
    }
    case 'subscriptions/listen': {
      // MCP 2026-07-28 change-notification stream. The hub's tool list is fixed per deployed version (it never changes
      // while a client is connected) and it advertises `listChanged: false`, so it honors no notification types: it
      // acknowledges with an empty `notifications` set, then ends the subscription gracefully with a `complete` result
      // (spec "Graceful Closure"), which tells the client not to reconnect. Before this, the method was unknown and
      // 2026-07-28 clients retried it with backoff on every connect (HTTP 404 bursts).
      await finishMcpTurn();
      const subscriptionMeta = { 'io.modelcontextprotocol/subscriptionId': id };
      return {
        sseLeading: [
          {
            jsonrpc: '2.0',
            method: 'notifications/subscriptions/acknowledged',
            params: { _meta: subscriptionMeta, notifications: {} },
          },
        ],
        body: jsonRpcResult(id, { resultType: 'complete', _meta: subscriptionMeta }),
      };
    }
    case 'initialize': {
      const clientProto = typeof msg.params?.protocolVersion === 'string' ? msg.params.protocolVersion : '';
      const clientInfo = (msg.params?.clientInfo ?? {}) as { name?: string; version?: string };
      const protocolVersion = (LEGACY_PROTOCOL_VERSIONS as readonly string[]).includes(clientProto)
        ? clientProto
        : DEFAULT_PROTOCOL_VERSION;
      await finishMcpTurn({
        level: 'info',
        category: 'mcp',
        event: 'mcp_initialize',
        summary: `MCP initialize from ${principal} (${clientInfo.name ?? userAgent}, proto ${protocolVersion})`,
        details: sanitizeDetails({ principal, authType, clientName: clientInfo.name ?? '', protocolVersion, userAgent }),
      });
      return {
        body: jsonRpcResult(id, {
          protocolVersion,
          capabilities: { tools: { listChanged: false } },
          serverInfo: mcpServerInfo(deps, protocolVersion >= MCP_ICONS_MIN_PROTOCOL_VERSION),
          instructions: MCP_INSTRUCTIONS,
        }),
      };
    }
    case 'ping':
    case 'logging/setLevel':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta }) };
    case 'resources/list':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta, resources: [] }) };
    case 'resources/templates/list':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta, resourceTemplates: [] }) };
    case 'prompts/list':
      await finishMcpTurn();
      return { body: jsonRpcResult(id, { ...modernMeta, prompts: [] }) };
    case 'tools/list':
      await finishMcpTurn({
        level: 'info',
        category: 'mcp',
        event: 'mcp_tools_list',
        summary: `MCP tools/list queried by ${principal}`,
        details: { principal, authType, userAgent },
      });
      return {
        body: jsonRpcResult(id, {
          ...modernMeta,
          tools: deps.accessPolicy
            ? await filterToolDefinitions(toolPolicyCaller(userId), buildToolDefinitions(deps), {
                store: deps.accessPolicy,
                ...(deps.accessPolicyCacheKey !== undefined ? { cacheKey: deps.accessPolicyCacheKey } : {}),
              })
            : buildToolDefinitions(deps),
          ...(isModern ? { ttlMs: 300_000, cacheScope: 'private' as const } : {}),
        }),
      };
    case 'tools/call': {
      const toolName = typeof msg.params?.name === 'string' ? msg.params.name : '';
      const rawArgs =
        msg.params?.arguments && typeof msg.params.arguments === 'object' && !Array.isArray(msg.params.arguments)
          ? (msg.params.arguments as Record<string, unknown>)
          : {};
      if (!toolName) {
        await finishMcpTurn();
        return { body: jsonRpcError(id, -32602, 'Missing tool name') };
      }
      // Access policy gate. Unknown tool names fall through to the normal "Unknown tool" result.
      if (deps.accessPolicy && buildToolDefinitions(deps).some((t) => t.name === toolName)) {
        const policyCaller = toolPolicyCaller(userId);
        let decision: { allowed: boolean; reason: string };
        try {
          decision = await evaluateToolAccess(policyCaller, toolName, {
            store: deps.accessPolicy,
            ...(deps.accessPolicyCacheKey !== undefined ? { cacheKey: deps.accessPolicyCacheKey } : {}),
          });
        } catch {
          decision = policyCaller.role === 'owner' ? { allowed: true, reason: 'owner_bypass' } : { allowed: false, reason: 'policy_unavailable' };
        }
        if (!decision.allowed) {
          await finishMcpTurn({
            level: 'warn',
            category: 'admin',
            event: 'access_denied_tool',
            summary: `Tool ${toolName} denied by access policy for ${policyCaller.userId}`,
            details: { userId: policyCaller.userId, tool: toolName, reason: decision.reason, principal },
          });
          return {
            status: 403,
            body: jsonRpcError(id, -32003, `Tool ${toolName} is not permitted by the hub access policy.`, {
              error: 'forbidden_by_policy',
              status: 403,
              tool: toolName,
              reason: decision.reason,
            }),
          };
        }
      }
      const activeTracer = deps.tracer ?? getActiveRequestTracer();
      const unknownArgs = findUnknownToolArguments(
        buildToolDefinitions(deps).find((t) => t.name === toolName)?.inputSchema,
        rawArgs,
      );
      const invokeTool = async () => {
        const res = await handleToolCall(toolName, rawArgs, scopes, principal, deps, userId);
        if (unknownArgs.length === 0) return res;
        return {
          ...res,
          content: [
            ...(Array.isArray(res.content) ? res.content : []),
            { type: 'text' as const, text: unknownToolArgumentsWarning(toolName, unknownArgs) },
          ],
        };
      };
      const out = activeTracer
        ? await activeTracer.withSpan(
            'edgefetch.mcp.tool',
            {
              kind: 1,
              attributes: {
                'rpc.system': 'jsonrpc',
                'rpc.method': 'tools/call',
                'mcp.tool.name': toolName,
                'mcp.auth.type': authType,
                'mcp.principal': principal,
                'mcp.protocol_version': isModern ? '2026-07-28' : DEFAULT_PROTOCOL_VERSION,
              },
            },
            async (span) => {
              const res = await invokeTool();
              const isErr = Boolean(res.isError);
              span.setAttribute('mcp.is_error', isErr);
              if (unknownArgs.length > 0) {
                span.setAttribute('mcp.unknown_arguments', unknownArgs.map((u) => u.name).join(',').slice(0, 256));
              }
              const firstTxt = Array.isArray(res.content) && typeof res.content[0]?.text === 'string' ? res.content[0].text : '';
              if (firstTxt.startsWith('{') && firstTxt.length <= 65_536) {
                try {
                  const parsedToolOut = JSON.parse(firstTxt) as Record<string, unknown>;
                  if (typeof parsedToolOut.status === 'number' && Number.isFinite(parsedToolOut.status)) {
                    span.setAttribute('http.response.status_code', Math.floor(parsedToolOut.status));
                  }
                  const outLabel =
                    typeof parsedToolOut.outcome === 'string'
                      ? parsedToolOut.outcome
                      : typeof parsedToolOut.error === 'string'
                        ? parsedToolOut.error
                        : undefined;
                  if (outLabel) span.setAttribute('edgefetch.outcome', outLabel.slice(0, 64));
                } catch {
                  // ignore non-JSON tool payloads
                }
              }
              if (isErr) span.setStatus(false, 'mcp_tool_error');
              return res;
            },
          )
        : await invokeTool();
      const safeLogArgs: Record<string, unknown> = {};
      if (typeof rawArgs.url === 'string') safeLogArgs.url = redactUrlForLog(rawArgs.url);
      if (Array.isArray(rawArgs.urls)) {
        safeLogArgs.urlCount = rawArgs.urls.length;
        safeLogArgs.urls = rawArgs.urls.slice(0, 5).map((u) => (typeof u === 'string' ? redactUrlForLog(u) : ''));
      }
      if (typeof rawArgs.kind === 'string') safeLogArgs.kind = rawArgs.kind;
      if (typeof rawArgs.target === 'string') safeLogArgs.target = rawArgs.target;
      if (typeof rawArgs.site === 'string') safeLogArgs.site = rawArgs.site;
      await finishMcpTurn({
        level: 'info',
        category: 'mcp',
        event: 'mcp_tool_call',
        summary: `MCP ${toolName} called by ${principal} (${Date.now() - startedAt}ms)`,
        details: sanitizeDetails({
          principal,
          authType,
          toolName,
          args: safeLogArgs,
          durationMs: Date.now() - startedAt,
          isError: Boolean(out.isError),
          ...(unknownArgs.length > 0 ? { unknownArguments: unknownArgs.map((u) => u.name).join(',').slice(0, 256) } : {}),
        }),
      });
      if (!Object.hasOwn(MCP_TOOL_SCHEMAS, toolName)) {
        // The hub keeps no per-session state, so a tool it lists keeps working across deploys. A name it does not
        // have usually comes from a client's tools/list cached before a deploy renamed or removed it (the hub
        // advertises listChanged: false), so tell the client to re-initialize instead of returning a bare result.
        return {
          body: jsonRpcError(
            id,
            -32602,
            `Unknown tool: ${toolName}. This hub does not provide it (its tools may have changed in a deploy); re-initialize the MCP session and call tools/list again.`,
            { error: 'unknown_tool', tool: toolName, reinitialize: true, tools: buildToolDefinitions(deps).map((t) => t.name) },
          ),
        };
      }
      return { body: jsonRpcResult(id, { ...modernMeta, ...out }) };
    }
    default:
      await finishMcpTurn();
      return {
        body: jsonRpcError(id, -32601, `Method not found: ${msg.method}`),
        ...(isModern ? { status: 404 } : {}),
      };
  }
}

/**
 * Validates MCP `2026-07-28` Streamable HTTP request metadata & header-body consistency (`SEP-2243` & `SEP-2575`)
 * when a modern request is detected, while allowing legacy (`<= 2025-11-25`) requests to pass unchanged.
 */
function validateRequestEra(
  request: Request,
  msg: JsonRpcRequest,
):
  | { ok: true; isModern: boolean; negotiatedVersion: string }
  | { ok: false; status: number; body: Record<string, unknown> } {
  const id = msg.id ?? null;
  const meta =
    msg.params && typeof msg.params._meta === 'object' && msg.params._meta !== null && !Array.isArray(msg.params._meta)
      ? (msg.params._meta as Record<string, unknown>)
      : null;
  const metaVersion = typeof meta?.['io.modelcontextprotocol/protocolVersion'] === 'string'
    ? (meta['io.modelcontextprotocol/protocolVersion'] as string)
    : null;
  const headerVersion = request.headers.get('mcp-protocol-version');

  const isLegacyHeader = headerVersion !== null && (LEGACY_PROTOCOL_VERSIONS as readonly string[]).includes(headerVersion);
  const entersModernValidation =
    metaVersion !== null ||
    msg.method === 'server/discover' ||
    (headerVersion !== null && !isLegacyHeader && msg.method !== 'initialize');

  if (!entersModernValidation) {
    return {
      ok: true,
      isModern: false,
      negotiatedVersion: isLegacyHeader ? headerVersion! : DEFAULT_PROTOCOL_VERSION,
    };
  }

  // `server/discover` without `_meta` or headers may still be probed leniently if neither is supplied,
  // but if HTTP headers/meta ARE supplied on HTTP transport, enforce SEP-2243 consistency.
  const effectiveVersion = metaVersion ?? headerVersion ?? '2026-07-28';
  if (metaVersion !== null || headerVersion !== null) {
    if (!headerVersion || (metaVersion !== null && headerVersion !== metaVersion)) {
      return {
        ok: false,
        status: 400,
        body: jsonRpcError(id, -32020, 'Header mismatch: MCP-Protocol-Version header must be present and match _meta protocolVersion'),
      };
    }
  }

  if (!(SUPPORTED_PROTOCOL_VERSIONS as readonly string[]).includes(effectiveVersion)) {
    return {
      ok: false,
      status: 400,
      body: jsonRpcError(id, -32022, 'Unsupported protocol version', {
        supported: [...SUPPORTED_PROTOCOL_VERSIONS],
        requested: effectiveVersion,
      }),
    };
  }

  const isModern = effectiveVersion === '2026-07-28';
  if (isModern && (metaVersion !== null || headerVersion === '2026-07-28')) {
    const mcpMethod = request.headers.get('mcp-method');
    if (!mcpMethod || mcpMethod !== msg.method) {
      return {
        ok: false,
        status: 400,
        body: jsonRpcError(id, -32020, `Header mismatch: Mcp-Method header must match body method '${msg.method ?? ''}'`),
      };
    }
    if (msg.method === 'tools/call') {
      const rawMcpName = request.headers.get('mcp-name');
      const bodyName = typeof msg.params?.name === 'string' ? msg.params.name : '';
      if (!rawMcpName) {
        return {
          ok: false,
          status: 400,
          body: jsonRpcError(id, -32020, 'Header mismatch: Mcp-Name header is required for tools/call'),
        };
      }
      const decoded = decodeMcpHeaderValue(rawMcpName);
      if (!decoded.ok || decoded.value !== bodyName) {
        return {
          ok: false,
          status: 400,
          body: jsonRpcError(id, -32020, 'Header mismatch: Mcp-Name header does not match params.name'),
        };
      }
    }
  }

  return { ok: true, isModern, negotiatedVersion: effectiveVersion };
}

/**
 * True for an MCP Streamable HTTP request sent to the site root instead of `/mcp`: a JSON POST (JSON-RPC), a GET that
 * only asks for an SSE stream, or a DELETE that ends an MCP session. Clients configured with the bare origin discover
 * OAuth via `/.well-known/*` (and the root resource already normalizes to `/mcp`), then send every MCP call to `/`.
 * Answering those with 401 made clients refresh tokens in a loop until `/oauth/token` rate-limited them, so the hub
 * serves them as `/mcp`. Browser GETs (HTML) and other root requests are unaffected.
 */
export function isMcpRootRequest(request: Request, url: URL): boolean {
  if (url.pathname !== '/') return false;
  const method = request.method.toUpperCase();
  if (method === 'POST') {
    return /^application\/json(?:\s*;|$)/i.test((request.headers.get('content-type') ?? '').trim());
  }
  if (method === 'GET') {
    const accept = (request.headers.get('accept') ?? '').toLowerCase();
    return accept.includes('text/event-stream') && !accept.includes('text/html');
  }
  if (method === 'DELETE') return request.headers.has('mcp-session-id');
  return false;
}

function isMcpRpcRequestPrivate(req: unknown, callerUserId: string): boolean {
  if (sanitizeStorageUserId(callerUserId) !== 'owner') return true;
  if (!req || typeof req !== 'object' || Array.isArray(req)) return false;
  const r = req as Record<string, unknown>;
  const params =
    r.params && typeof r.params === 'object' && !Array.isArray(r.params)
      ? (r.params as Record<string, unknown>)
      : null;
  const args =
    params?.arguments && typeof params.arguments === 'object' && !Array.isArray(params.arguments)
      ? params.arguments
      : null;
  return args ? isPrivateRequestPayload(args, callerUserId) : false;
}

function isMcpRpcResponsePrivate(body: Record<string, unknown>): boolean {
  const res =
    body.result && typeof body.result === 'object' && !Array.isArray(body.result)
      ? (body.result as Record<string, unknown>)
      : null;
  if (!res) return false;
  if (res.visibility === 'private') return true;
  const sc =
    res.structuredContent && typeof res.structuredContent === 'object' && !Array.isArray(res.structuredContent)
      ? (res.structuredContent as Record<string, unknown>)
      : null;
  if (sc?.visibility === 'private') return true;
  const content = Array.isArray(res.content) ? res.content : null;
  if (content && content[0] && typeof content[0] === 'object') {
    const txt = (content[0] as { text?: unknown }).text;
    if (typeof txt === 'string' && txt.includes('"visibility"')) {
      try {
        const parsedTxt = JSON.parse(txt) as { visibility?: unknown };
        if (parsedTxt?.visibility === 'private') return true;
      } catch {
        // ignore non-JSON tool output
      }
    }
  }
  return false;
}

export async function handleMcpRequest(request: Request, url: URL, deps: McpServerDeps): Promise<Response> {
  const origin = url.origin;
  const resolvedDeps: McpServerDeps = {
    ...deps,
    selfHost: deps.selfHost || url.hostname,
    publicOrigin: deps.publicOrigin || origin,
  };
  if (!isAllowedMcpOrigin(request.headers.get('origin'), origin, resolvedDeps.allowedOrigins)) {
    return Response.json({ error: 'forbidden_origin' }, { status: 403 });
  }

  const cors = mcpCorsHeaders(request, origin, resolvedDeps.allowedOrigins);
  if (request.method === 'OPTIONS') {
    return new Response(null, { status: 204, headers: cors });
  }

  const auth = await authorizeMcpRequest({
    request,
    origin,
    ownerSecret: resolvedDeps.ownerSecret,
    mcpToken: resolvedDeps.mcpToken,
    store: resolvedDeps.oauthStore,
    // MCP is also served at `/`, so the scope cannot come from the path.
    callerKeyScope: 'mcp',
  });
  if (!auth.ok) {
    return Response.json(
      auth.error === 'insufficient_scope'
        ? { error: 'insufficient_scope', message: 'This caller key does not have the mcp scope' }
        : { error: 'unauthorized', message: 'OAuth 2.1 or Bearer token required' },
      {
        status: auth.status,
        headers: {
          'cache-control': 'no-store',
          'www-authenticate': auth.wwwAuthenticate,
          ...cors,
        },
      },
    );
  }

  const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
  const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
  const callerCacheControl = isCallerPrivate ? 'private, no-store' : 'no-store';

  if (request.method === 'DELETE') {
    return new Response(null, { status: 204, headers: cors });
  }
  if (request.method === 'GET') {
    // Per MCP Streamable HTTP stateless specification: return 405 when standalone GET SSE is unused.
    return new Response(null, { status: 405, headers: { allow: 'POST, DELETE, OPTIONS', ...cors } });
  }
  if (request.method !== 'POST') {
    return Response.json({ error: 'method_not_allowed' }, { status: 405, headers: cors });
  }

  const cappedBody = await readBodyTextCapped(request, Math.min(MAX_MCP_REQUEST_BYTES, MAX_MCP_REQUEST_BYTES));
  if (!cappedBody.ok) {
    if (cappedBody.error === 'too_large') {
      return Response.json(jsonRpcError(null, -32600, 'MCP payload exceeds 256 KiB'), {
        status: 413,
        headers: { 'cache-control': callerCacheControl, ...cors },
      });
    }
    return Response.json(jsonRpcError(null, -32700, 'Parse error'), {
      status: 400,
      headers: { 'cache-control': callerCacheControl, ...cors },
    });
  }
  const rawText = cappedBody.text;

  let parsed: unknown;
  try {
    parsed = JSON.parse(rawText);
  } catch {
    return Response.json(jsonRpcError(null, -32700, 'Parse error'), {
      status: 400,
      headers: { 'cache-control': callerCacheControl, ...cors },
    });
  }

  const userAgent = request.headers.get('user-agent') ?? 'mcp-client';

  const inboundHasHttpCookie = hasInboundHttpCookieHeader(request);
  const buildMcpInboundCookieRejection = (id: unknown, isPriv: boolean) => {
    const rej = buildSessionCookieRejectedBody(isPriv);
    return {
      jsonrpc: '2.0',
      id: (id as string | number | null | undefined) ?? null,
      result: {
        content: [{ type: 'text', text: JSON.stringify(rej, null, 2) }],
        structuredContent: rej,
        isError: true,
      },
    };
  };

  if (Array.isArray(parsed)) {
    if (parsed.length === 0 || parsed.length > 20) {
      return Response.json(jsonRpcError(null, -32600, 'Invalid batch length'), {
        status: 400,
        headers: { 'cache-control': callerCacheControl, ...cors },
      });
    }
    let isPrivateBatchHttp = isCallerPrivate;
    const replies: Array<Record<string, unknown>> = [];
    for (const item of parsed) {
      if (isMcpRpcRequestPrivate(item, callerUserId)) isPrivateBatchHttp = true;
      const itemObj = (item ?? {}) as JsonRpcRequest;
      if (
        inboundHasHttpCookie &&
        itemObj.method === 'tools/call' &&
        typeof itemObj.params?.name === 'string' &&
        MCP_CRAWLER_COOKIE_BLOCKED_TOOLS.has(itemObj.params.name)
      ) {
        replies.push(buildMcpInboundCookieRejection(itemObj.id, isPrivateBatchHttp));
        continue;
      }
      const out = await dispatchRpcMessage(
        itemObj,
        auth.scopes,
        auth.principal,
        userAgent,
        resolvedDeps,
        false,
        callerUserId,
      );
      if (out) {
        if (isMcpRpcResponsePrivate(out.body)) isPrivateBatchHttp = true;
        replies.push(out.body);
      }
    }
    if (replies.length === 0) return new Response(null, { status: 202, headers: cors });
    return Response.json(replies, {
      status: 200,
      headers: {
        'cache-control': isPrivateBatchHttp ? 'private, no-store' : 'no-store',
        'mcp-protocol-version': DEFAULT_PROTOCOL_VERSION,
        ...cors,
      },
    });
  }

  const msg = (parsed ?? {}) as JsonRpcRequest;
  let isPrivateMcpHttp = isCallerPrivate || isMcpRpcRequestPrivate(msg, callerUserId);
  const era = validateRequestEra(request, msg);
  if (!era.ok) {
    return Response.json(era.body, {
      status: era.status,
      headers: { 'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store', ...cors },
    });
  }

  // RFC 6750 §3.1 + MCP 2026-07-28 Step-Up Authorization: challenge insufficient OAuth scopes with 403 + WWW-Authenticate.
  if (msg.method === 'tools/call' && typeof msg.params?.name === 'string') {
    const needed = requiredScopeForTool(msg.params.name);
    if (!hasRequiredToolScope(auth.scopes, needed) && needed) {
      const wwwAuth = `Bearer error="insufficient_scope", scope="${needed}", resource_metadata="${origin}/.well-known/oauth-protected-resource", error_description="OAuth scope ${needed} is required for ${msg.params.name}"`;
      return Response.json(jsonRpcError(msg.id ?? null, -32001, `Insufficient OAuth scope: ${needed} is required.`), {
        status: 403,
        headers: {
          'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
          'www-authenticate': wwwAuth,
          ...cors,
        },
      });
    }
    if (inboundHasHttpCookie && MCP_CRAWLER_COOKIE_BLOCKED_TOOLS.has(msg.params.name)) {
      return Response.json(buildMcpInboundCookieRejection(msg.id, isPrivateMcpHttp), {
        status: 200,
        headers: {
          'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
          'mcp-protocol-version': era.negotiatedVersion,
          ...cors,
        },
      });
    }
  }

  const single = await dispatchRpcMessage(msg, auth.scopes, auth.principal, userAgent, resolvedDeps, era.isModern, callerUserId);
  if (!single) {
    return new Response(null, { status: 202, headers: cors });
  }
  if (isMcpRpcResponsePrivate(single.body)) isPrivateMcpHttp = true;
  if (single.sseLeading) {
    // SSE response stream: the leading notifications (e.g. `notifications/subscriptions/acknowledged`), then the final
    // JSON-RPC response, which ends the stream.
    const events = [...single.sseLeading, single.body].map((m) => `event: message\ndata: ${JSON.stringify(m)}\n\n`).join('');
    return new Response(events, {
      status: 200,
      headers: {
        'content-type': 'text/event-stream; charset=utf-8',
        'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
        'x-accel-buffering': 'no',
        'mcp-protocol-version': era.negotiatedVersion,
        ...cors,
      },
    });
  }
  return Response.json(single.body, {
    status: single.status ?? 200,
    headers: {
      'cache-control': isPrivateMcpHttp ? 'private, no-store' : 'no-store',
      'mcp-protocol-version': era.negotiatedVersion,
      ...cors,
    },
  });
}
