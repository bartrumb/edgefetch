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
import { redactUrlForLog, sanitizeDetails, type ActivityStore, type HubEventInput } from './activity-log';
import type { AffinityPin, AgentAttachment, FetchTarget } from './agent-hub';
import { SITE_ID_PATTERN } from './auth';
import { buildDetectOnlyResponseBody, classifyDetectOnly } from './detect-only';
import { filterSafeResponseHeaders } from './framework-detect';
import { analyzeUrlRedirect, buildBlockedInfo } from './jobs';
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
const MCP_INLINE_CAP_DOC =
  'Inline text is capped at 40000 characters unless allowLarge:true; when capped the reply carries nextOffset and an artifactId to page with read_artifact.';
const MCP_INLINE_CAP_HINT =
  'Output capped at 40000 characters for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true.';
const ALLOW_LARGE_SCHEMA = {
  type: 'boolean',
  default: false,
  description: 'Return more than 40000 characters inline. Many MCP clients reject tool results over ~25K tokens.',
} as const;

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

export const inferRequestKind = inferKindForUrl;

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

export type McpHandlerOptions = McpServerDeps;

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

/**
 * Canonical single-source-of-truth definitions for all 17 EdgeFetch MCP tools.
 * Shared directly by `POST /mcp` (`tools/list`) and `GET /openapi.json` (`hub/src/openapi.ts`) so schemas never drift.
 */
export function buildCanonicalMcpToolSchemas(options?: {
  allowedTargets?: readonly FetchTarget[];
  defaultTarget?: FetchTarget;
}): CanonicalMcpToolDefinition[] {
  const allowedTargets = [...(options?.allowedTargets ?? DEFAULT_ALLOWED_TARGETS)];
  const defaultTarget = options?.defaultTarget ?? 'auto';
  return [
    {
      name: 'list_agents',
      description:
        'Returns connected crawler worker nodes, their capabilities (HTTP vs headless browser and PDF support), CPU architectures, job counts, and active host routing pins.',
      annotations: {
        title: 'List Connected Crawler Agents',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
      inputSchema: {
        type: 'object',
        properties: {},
        additionalProperties: false,
      },
    },
    {
      name: 'fetch_url',
      description:
        'Fetches a single public HTTPS URL and returns raw, unparsed HTTP body bytes, status code, safe response headers, and timing. Use this ONLY for JSON/XML APIs, raw data files, or HTTP header inspection — NEVER for HTML web pages or articles (use scrape for 1 page or extract for multiple pages instead). ' +
        MCP_INLINE_CAP_DOC,
      annotations: {
        title: 'Low-Level Raw HTTP Fetch (APIs/XML/Headers — Use scrape for Web Pages)',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          url: { type: 'string', description: 'Public https:// URL to fetch (port 443).' },
          kind: {
            type: 'string',
            enum: ['feed', 'json', 'page', 'text'],
            description:
              'Optional response kind ("json" for JSON APIs, "text" for XML/RSS/Markdown/plain text, "feed" for product JSON feeds, "page" for raw HTML). Omit to auto-detect from URL.',
          },
          accept: {
            type: 'string',
            enum: [...TEXT_ACCEPTS],
            description:
              'Optional Accept header media type override (defaults automatically based on the URL when omitted).',
          },
          target: {
            type: 'string',
            enum: allowedTargets,
            default: defaultTarget,
            description:
              'Execution route (every fetch runs on a connected crawler node: "auto" picks one, "agent" allows pinning one with site).',
          },
          site: {
            type: 'string',
            description: 'Optional worker site ID to pin when target="agent".',
          },
          respectRobots: { type: 'boolean', default: true, description: 'Respect /robots.txt Allow, Disallow, and Crawl-delay rules.' },
          robots: { type: 'boolean', description: 'Deprecated alias for respectRobots.' },
          includeBody: { type: 'boolean', default: true, description: 'Include the response body preview in tool output.' },
          maxBytes: {
            type: 'integer',
            minimum: 256,
            maximum: 16777216,
            description:
              'Maximum inline preview size in characters/bytes (256..16777216; inline is capped at 40000 unless allowLarge:true). Larger bodies return an artifactId readable via read_artifact.',
          },
          allowLarge: ALLOW_LARGE_SCHEMA,
          ifNoneMatch: { type: 'string', description: 'Optional ETag for conditional 304 Not Modified checks.' },
          ifModifiedSince: { type: 'string', description: 'Optional Last-Modified timestamp for conditional 304 checks.' },
        },
        required: ['url'],
        additionalProperties: false,
      },
    },
    {
      name: 'fetch_batch',
      description:
        'Fetches 1 to 25 public HTTPS URLs in one polite batch and returns per-URL HTTP status, outcome ("ok", "not_found" for 404, "gone" for 410, "dns_not_found", "blocked", or "rate_limited"), headers, and optional raw body previews. Use this for batch API/feed/status checks; prefer extract when you want clean readable passages from web pages. ' +
        MCP_INLINE_CAP_DOC,
      annotations: {
        title: 'Batch Fetch Public HTTPS URLs',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          urls: {
            type: 'array',
            items: { type: 'string' },
            minItems: 1,
            maxItems: MAX_BATCH_URLS,
            description: '1 to 25 public https:// URLs to fetch.',
          },
          kind: {
            type: 'string',
            enum: ['feed', 'json', 'page', 'text'],
            description: 'Optional kind applied to every URL; omit to auto-detect per URL.',
          },
          accept: {
            type: 'string',
            enum: [...TEXT_ACCEPTS],
            description: 'Optional Accept media type for text requests; omit to infer per URL.',
          },
          target: { type: 'string', enum: allowedTargets, default: defaultTarget },
          site: { type: 'string', description: 'Optional worker site ID when target="agent".' },
          pauseMs: { type: 'integer', minimum: 0, maximum: 30000, default: 1000, description: 'Minimum per-host pause in milliseconds.' },
          pauseJitterMs: { type: 'integer', minimum: 0, maximum: 15000, default: 500, description: 'Random positive jitter in milliseconds added to pauseMs.' },
          respectRobots: { type: 'boolean', default: true },
          robots: { type: 'boolean', description: 'Deprecated alias for respectRobots.' },
          includeBody: {
            type: 'boolean',
            default: false,
            description:
              'Set true to include truncated raw body previews per URL. Either way each successful result carries an artifactId for read_artifact.',
          },
          previewBytes: {
            type: 'integer',
            minimum: 256,
            maximum: 65536,
            default: DEFAULT_BATCH_PREVIEW_CHARS,
            description: 'Maximum inline body preview characters per URL when includeBody=true (default 3072; full body can be paged via read_artifact).',
          },
          allowLarge: ALLOW_LARGE_SCHEMA,
        },
        required: ['urls'],
        additionalProperties: false,
      },
    },
    {
      name: 'scrape',
      description:
        'Reads a single public HTTPS web page, PDF, RSS/Atom feed, OpenAPI spec, or Jupyter notebook and returns clean main-content Markdown plus structured metadata (title, wordCount, favicon, canonicalUrl, contentType, links, and images). Prefer scrape for reading 1 URL, extract for query-focused passages across multiple URLs, and interact when clicking or typing in a browser is required. ' +
        MCP_INLINE_CAP_DOC,
      annotations: {
        title: 'Scrape URL to Markdown & Metadata',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          url: { type: 'string', description: 'Public https:// URL to scrape.' },
          formats: {
            type: 'array',
            items: {
              anyOf: [
                {
                  type: 'string',
                  enum: [
                    'markdown',
                    'text',
                    'summary',
                    'product',
                    'rawBase64',
                    'html',
                    'rawHtml',
                    'links',
                    'images',
                    'branding',
                    'records',
                    'llmsTxt',
                    'screenshot',
                    'changes',
                    'changeTracking',
                    'json',
                  ],
                },
                {
                  type: 'object',
                  properties: {
                    type: { type: 'string', enum: ['json', 'attributes', 'screenshot', 'changeTracking'] },
                    prompt: { type: 'string', description: 'Optional extraction instruction when type="json" (requires an LLM provider).' },
                    schema: {
                      type: 'object',
                      description:
                        'Optional JSON Schema object when type="json". Without an LLM configured, schema extraction is structural/heuristic (matching JSON-LD, headings, definition lists, and key-value lines, setting unmatched fields to null); use the agent tool for semantic LLM extraction.',
                    },
                    selectors: {
                      type: 'array',
                      items: {
                        type: 'object',
                        properties: {
                          selector: { type: 'string' },
                          attribute: { type: 'string' },
                        },
                        required: ['selector', 'attribute'],
                      },
                    },
                    fullPage: { type: 'boolean' },
                    quality: { type: 'integer', minimum: 1, maximum: 100 },
                    modes: { type: 'array', items: { type: 'string' } },
                    tag: { type: 'string' },
                  },
                  required: ['type'],
                },
              ],
            },
            default: ['markdown'],
            description:
              'Desired output formats (e.g. ["markdown", "links"] or [{ type: "json", schema }]). "json" on a JSON response returns jsonText: the body as JSON (or the records matching jsonFilter as a JSON array), never Markdown; when too large it returns jsonArtifactId to page with read_artifact format "raw". Note: keyless { type: "json", schema } extraction is structural/heuristic; prefer agent for semantic extraction.',
          },
          renderMode: {
            type: 'string',
            enum: ['off', 'auto', 'always', 'browser'],
            default: 'auto',
            description:
              '"auto" (default) fetches static HTML first and only launches a headless browser on thin JavaScript-driven pages; "off" never uses a browser; "always" or "browser" forces headless browser rendering.',
          },
          waitForMs: { type: 'integer', minimum: 0, maximum: 15000, description: 'Extra JavaScript settle wait in milliseconds when rendering in a browser.' },
          waitSelector: { type: 'string', description: 'Optional CSS selector to wait for when rendering in a browser.' },
          maxPages: { type: 'integer', minimum: 1, maximum: 500, description: 'Maximum PDF pages to extract.' },
          ocr: {
            type: 'string',
            enum: ['auto', 'always', 'off'],
            default: 'auto',
            description: 'PDF OCR mode: "auto" runs OCR only on scanned/image-only PDFs; "always" forces OCR; "off" disables OCR.',
          },
          onlyMainContent: { type: 'boolean', default: true, description: 'Strip navigation, footer, and sidebar chrome to keep primary article content.' },
          includeTags: {
            type: 'array',
            items: { type: 'string' },
            description: 'Optional HTML tag, #id, or .class selectors (e.g. ["article", "#content"]) to keep exclusively. Heading-only matches automatically expand to include their section prose.',
          },
          excludeTags: {
            type: 'array',
            items: { type: 'string' },
            description: 'Optional HTML tag, #id, or .class selectors (e.g. [".comments", "aside"]) to remove before Markdown conversion.',
          },
          includeImages: {
            type: 'boolean',
            default: true,
            description: 'Include content images >=100px (set false to omit inline image links).',
          },
          maxChars: {
            type: 'integer',
            minimum: 500,
            maximum: 500000,
            description:
              'Maximum Markdown characters returned inline (default and cap 40000 on MCP unless allowLarge:true; truncates cleanly and returns markdownArtifactId + nextOffset for paging via read_artifact). The chunks array gets the same budget: whole chunks in order, with chunksTruncated/chunksReturned/chunksTotal/chunksHint when some are dropped.',
          },
          allowLarge: ALLOW_LARGE_SCHEMA,
          discoverLlmsTxt: { type: 'boolean', default: true, description: 'Check /llms.txt and prefer publisher-provided companion .md files when available.' },
          preferOriginMarkdown: {
            type: 'boolean',
            default: true,
            description: 'Set false to request text/html instead of text/markdown from servers that negotiate Markdown directly.',
          },
          maxAgeMs: { type: 'integer', minimum: 0, default: 0, description: 'Return a cached scrape result if fetched with the same options within maxAgeMs milliseconds.' },
          redactPii: { type: 'boolean', default: false, description: 'Redact email addresses, phone numbers, and US SSNs from extracted text.' },
          checkPromptInjection: {
            type: 'boolean',
            default: false,
            description: 'When true, rejects pages containing prompt-injection override directives with HTTP 403.',
          },
          mobile: { type: 'boolean', default: false, description: 'Emulate a 390x844 mobile viewport in headless browser mode.' },
          location: {
            type: 'object',
            properties: {
              country: { type: 'string' },
              languages: { type: 'array', items: { type: 'string' } },
            },
          },
          actions: {
            type: 'array',
            maxItems: 50,
            description: 'Optional browser actions to run before scraping (wait, click, write, fill, press, scroll, hover, observe, screenshot, scrape, executeJavascript, pdf).',
            items: { type: 'object' },
          },
          parsers: {
            type: 'array',
            description: 'Optional PDF parser controls (e.g. [{ type: "pdf", mode: "auto", pages: true, pageMarkers: true }] or [] for raw base64).',
            items: { anyOf: [{ type: 'string' }, { type: 'object' }] },
          },
          query: { type: 'string', description: 'Optional focus query to surface only the most relevant passages.' },
          jsonFilter: {
            type: 'string',
            description:
              'Optional filter for JSON array responses (e.g. `title~"Engineer"` or `id=abc123`), emitting one chunk per matching record (with formats ["json"], the matching records as a JSON array instead).',
          },
          collectionId: { type: 'string', description: 'Optional collection ID to index the extracted Markdown into for search_collection.' },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Cache and storage visibility ("private" isolates cached content to the current authenticated user).',
          },
          waybackFallback: {
            type: 'boolean',
            default: false,
            description:
              'Opt-in Internet Archive Wayback Machine fallback strictly on 5xx errors or unreachable hosts (never used on robots.txt blocks, 401/403/429, or bot challenges).',
          },
          spaFallback: {
            type: 'string',
            enum: ['auto', 'off', 'crawl4ai', 'firecrawl'],
            default: 'auto',
            description:
              'Optional external SPA renderer fallback when configured on the server (never used on robots.txt blocks, 403/429, or bot challenges).',
          },
          blockTrackers: {
            type: 'boolean',
            default: true,
            description:
              'Abort third-party tracking subresources during headless Chromium renders using the Hub EasyPrivacy host list (default true when loaded; set false to disable for this request only).',
          },
          allowPageKeyTwins: {
            type: 'boolean',
            default: true,
            description:
              'Resolve embedded front-end page-key API twins (algolia, bazaarvoice, powerreviews, yext-locator). Defaults to true; set false to disable and fall back to HTML/JSON-LD.',
          },
          apiKeys: {
            type: 'object',
            additionalProperties: { type: 'string' },
            description:
              'Optional per-call official API key overrides keyed by provider or adapter ID (e.g. { "api-data-gov": "..." }). Forces visibility="private" and never enters shared cache.',
          },
          target: { type: 'string', enum: allowedTargets, default: defaultTarget },
          site: { type: 'string', description: 'Optional worker site ID when target="agent".' },
        },
        required: ['url'],
        additionalProperties: false,
      },
    },
    {
      name: 'extract',
      description:
        'Extracts clean, query-ranked Markdown passages across 1 to 20 public HTTPS URLs in one batch. Returns top matching chunks per URL (or noRelevantMatch: true with empty chunks when zero query terms appear on a page). Prefer extract for multi-URL question answering and scrape for reading one full page.',
      annotations: {
        title: 'Extract Focused Passages from URLs',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          urls: {
            type: 'array',
            items: { type: 'string' },
            minItems: 1,
            maxItems: 20,
            description: '1 to 20 public https:// URLs to extract passages from.',
          },
          query: {
            type: 'string',
            description:
              'Keyword or question used to rank the most relevant passages per URL (heuristic BM25 keyword ranking; returns noRelevantMatch: true when zero query terms match).',
          },
          jsonFilter: {
            type: 'string',
            description: 'Optional filter for JSON array responses (e.g. `title~"Engineer"` or `id=abc123`), emitting one chunk per matching record.',
          },
          renderMode: {
            type: 'string',
            enum: ['off', 'auto', 'always', 'browser'],
            default: 'auto',
            description: '"auto" (default) renders thin JavaScript-driven pages in a headless browser; "off" disables browser rendering; "always" forces it.',
          },
          chunksPerSource: { type: 'integer', minimum: 1, maximum: 10, default: 3, description: 'Maximum ranked chunks returned per URL.' },
          includeRawContent: {
            type: 'boolean',
            default: false,
            description: 'Set true to also include combined Markdown in rawContent on each result (omitted by default to avoid duplicating chunk text).',
          },
          maxAgeMs: { type: 'integer', minimum: 0, default: 0, description: 'Reuse cached Markdown if fetched within maxAgeMs milliseconds.' },
          redactPii: { type: 'boolean', default: false, description: 'Redact email addresses, phone numbers, and US SSNs.' },
          collectionId: { type: 'string', description: 'Optional collection ID to index extracted pages into for search_collection.' },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Cache and index isolation mode ("private" isolates data to the authenticated user).',
          },
          waybackFallback: {
            type: 'boolean',
            default: false,
            description:
              'Opt-in Internet Archive Wayback Machine fallback strictly on 5xx errors or unreachable hosts (never used on robots.txt blocks, 401/403/429, or bot challenges).',
          },
          spaFallback: {
            type: 'string',
            enum: ['auto', 'off', 'crawl4ai', 'firecrawl'],
            default: 'auto',
            description:
              'Optional external SPA renderer fallback when configured on the server (never used on robots.txt blocks, 403/429, or bot challenges).',
          },
          blockTrackers: {
            type: 'boolean',
            default: true,
            description:
              'Abort third-party tracking subresources during headless Chromium renders using the Hub EasyPrivacy host list (default true when loaded; set false to disable for this request only).',
          },
          allowPageKeyTwins: {
            type: 'boolean',
            default: true,
            description:
              'Resolve embedded front-end page-key API twins (algolia, bazaarvoice, powerreviews, yext-locator). Defaults to true; set false to disable and fall back to HTML/JSON-LD.',
          },
          apiKeys: {
            type: 'object',
            additionalProperties: { type: 'string' },
            description:
              'Optional per-call official API key overrides keyed by provider or adapter ID (e.g. { "api-data-gov": "..." }). Forces visibility="private" and never enters shared cache.',
          },
          target: { type: 'string', enum: allowedTargets, default: defaultTarget },
          site: { type: 'string', description: 'Optional worker site ID when target="agent".' },
        },
        required: ['urls'],
        additionalProperties: false,
      },
    },
    {
      name: 'map',
      description:
        'Discovers public URLs on a website using sitemaps, /llms.txt, and homepage links, returning a filtered list of links without scraping every page.',
      annotations: {
        title: 'Map Site URLs',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          url: { type: 'string', description: 'Root public https:// URL of the site to map.' },
          search: { type: 'string', description: 'Optional keyword filter to rank and narrow discovered URLs.' },
          limit: { type: 'integer', minimum: 1, maximum: 5000, default: 500 },
          includeSubdomains: { type: 'boolean', default: false },
          includeOutsidePath: {
            type: 'boolean',
            default: false,
            description: 'When false (default), restricts discovered URLs to the root URL path prefix when url includes a subpath.',
          },
          ignoreSitemap: { type: 'boolean', default: false },
          target: { type: 'string', enum: allowedTargets, default: defaultTarget },
          site: { type: 'string', description: 'Optional worker site ID when target="agent".' },
        },
        required: ['url'],
        additionalProperties: false,
      },
    },
    {
      name: 'crawl',
      description:
        'Crawls multiple pages of a website breadth-first (respecting robots.txt and path filters) and indexes them into a searchable collection. Small crawls (limit <= 5) wait up to 25 seconds to return completed pages directly; larger or background crawls return a crawlId that you can poll or cancel by calling crawl with { crawlId }.',
      annotations: {
        title: 'Site Crawl (Run / Poll Status / Cancel)',
        readOnlyHint: false,
        destructiveHint: false,
        idempotentHint: false,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          url: { type: 'string', description: 'Root public https:// URL to start crawling (omit when polling or cancelling an existing crawlId).' },
          crawlId: { type: 'string', description: 'Existing crawl ID (`crw_...`) to poll progress/results or cancel.' },
          cancel: { type: 'boolean', default: false, description: 'Set true with crawlId to cancel a running crawl.' },
          async: { type: 'boolean', description: 'Set true to run in the background immediately and return crawlId even when limit <= 5.' },
          limit: { type: 'integer', minimum: 1, maximum: 200, default: 25, description: 'Maximum pages to crawl (1..200).' },
          maxDepth: { type: 'integer', minimum: 0, maximum: 5, default: 2, description: 'Maximum link hop depth from the root URL.' },
          allowSubdomains: { type: 'boolean', default: false },
          includePaths: { type: 'array', items: { type: 'string' }, description: 'Optional path prefixes or regexes to include.' },
          excludePaths: { type: 'array', items: { type: 'string' }, description: 'Optional path prefixes or regexes to skip.' },
          collectionId: { type: 'string', description: 'Optional collection ID to index crawled pages into for search_collection.' },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Cache and storage visibility ("private" isolates crawled pages and indexed collections to the authenticated user).',
          },
          offset: { type: 'integer', minimum: 0, default: 0, description: 'Result offset when polling an existing crawlId.' },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'search',
      description:
        'Searches the web, news headlines (topic="news"), and optional indexed collections, returning ranked results with titles, URLs, snippets, and optional extracted page chunks when includeRawContent is true.',
      annotations: {
        title: 'Search Web & News',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          query: {
            type: 'string',
            description:
              'Search query, 1-500 characters. Supports site:domain.com (and site:<lang>.wikipedia.org).',
          },
          maxResults: { type: 'integer', minimum: 1, maximum: 20, default: 5, description: 'Maximum search results to return (1..20).' },
          timeRange: { type: 'string', enum: ['day', 'week', 'month', 'year'], description: 'Optional recency filter.' },
          includeDomains: { type: 'array', items: { type: 'string' }, description: 'Restrict results to these domains.' },
          excludeDomains: { type: 'array', items: { type: 'string' }, description: 'Exclude results from these domains.' },
          includeRawContent: {
            type: 'boolean',
            default: false,
            description: 'When true, fetches the top result URLs and attaches ranked Markdown chunks.',
          },
          checkPromptInjection: {
            type: 'boolean',
            default: false,
            description: 'Drop results flagged for prompt injection (they are always flagged).',
          },
          chunksPerSource: {
            type: 'integer',
            minimum: 1,
            maximum: 10,
            default: 3,
            description: 'Maximum Markdown chunks attached per result when includeRawContent is true.',
          },
          mode: {
            type: 'string',
            enum: ['waterfall', 'rrf', 'serper'],
            description: 'rrf: providers in parallel, fused. waterfall: next provider only while results are thin. serper: Serper only.',
          },
          providers: {
            type: 'array',
            items: { type: 'string', enum: ['serper', 'brave', 'searxng', 'tavily', 'cloudflare', 'ceramic'] },
            description: 'Optional allowlist of search providers to use.',
          },
          rerank: {
            type: ['boolean', 'string'],
            description:
              'Rerank results: false, true (operator default) or a model: "cohere/rerank-5-fast", "cohere/rerank-5-pro", "cohere/rerank-4-fast", "cohere/rerank-4-pro", "cohere/rerank-v3.5", "mongodb/rerank-2.5" or "mongodb/rerank-2.5-lite" ("voyage/" and "voyageai/" rerank-2.5 names are accepted as aliases).',
          },
          detail: {
            type: 'string',
            enum: ['compact', 'standard', 'full'],
            default: 'standard',
            description: 'compact: title, URL, short snippet, score. full: adds score breakdown.',
          },
          collectionId: { type: 'string', description: 'Optional indexed collection ID to merge into search results.' },
          noCache: { type: 'boolean', default: false, description: 'Set true to bypass cached search results and fetch fresh results.' },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Cache and search isolation mode ("private" isolates search and collection results to the authenticated user).',
          },
        },
        required: ['query'],
        additionalProperties: true,
      },
    },
    {
      name: 'search_collection',
      description:
        'Searches pages previously indexed into a collection by scrape, extract, or crawl, returning BM25 relevance-scored chunks (with compact query excerpts on long passages and empty hits when no terms match).',
      annotations: {
        title: 'Search Indexed Collection',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
      inputSchema: {
        type: 'object',
        properties: {
          collectionId: {
            type: 'string',
            default: 'default',
            description: 'Target collection ID (e.g. "default" or a crawl ID `crw_...`).',
          },
          query: { type: 'string', description: 'Keyword query to match against indexed document chunks.' },
          limit: { type: 'integer', minimum: 1, maximum: 50, default: 10, description: 'Maximum matching chunks to return (1..50).' },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Index isolation visibility ("private" searches the authenticated user private collection).',
          },
        },
        required: ['query'],
        additionalProperties: false,
      },
    },
    {
      name: 'interact',
      description:
        'Opens a page in a sandboxed headless browser and executes interactive steps (observe, click, fill, type, press, select, hover, scroll, wait, navigate, screenshot), returning rendered Markdown, per-action URL/DOM change telemetry, warnings when clicks have no effect, optional screenshots, and a sessionId when keepSession is true.',
      annotations: {
        title: 'Interact with Page in Sandboxed Headless Browser',
        readOnlyHint: false,
        destructiveHint: false,
        idempotentHint: false,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          url: { type: 'string', description: 'Initial public https:// URL (omit when resuming or closing an existing sessionId).' },
          sessionId: { type: 'string', description: 'Session token returned from a prior interact call with keepSession=true.' },
          keepSession: { type: 'boolean', default: false, description: 'Keep the isolated browser tab open for follow-up interact calls.' },
          closeSession: { type: 'boolean', default: false, description: 'Close an open browser session after this call.' },
          includeScreenshots: {
            type: 'boolean',
            default: false,
            description:
              'Return per-action screenshots (from screenshot actions and observe actions with screenshot:true). MCP responses return them as stored-artifact refs in actionScreenshotArtifacts; read each with read_artifact({ artifactId, format: "raw" }).',
          },
          actions: {
            type: 'array',
            maxItems: 25,
            items: {
              type: 'object',
              properties: {
                type: {
                  type: 'string',
                  enum: ['observe', 'click', 'fill', 'type', 'press', 'wait', 'scroll', 'select', 'hover', 'navigate', 'screenshot'],
                },
                selector: { type: 'string' },
                ref: {
                  type: 'integer',
                  minimum: 1,
                  maximum: 300,
                  description:
                    'Element number from the latest observe action (alternative to selector for click, fill, type, select, press, hover, scroll). Refs expire on navigation; a stale_ref error means call observe again.',
                },
                value: { type: 'string' },
                key: { type: 'string' },
                direction: { type: 'string', enum: ['down', 'up'], description: 'On a scroll action, scroll down (default) or up.' },
                url: { type: 'string' },
                waitMs: { type: 'integer', minimum: 0, maximum: 15000 },
                screenshot: {
                  type: 'boolean',
                  description:
                    'On an observe action, also capture a JPEG screenshot annotated with the element refs (returned in actionScreenshots when includeScreenshots is true).',
                },
                fullPage: {
                  type: 'boolean',
                  description: 'On a screenshot action, capture the full scrollable page instead of the viewport.',
                },
              },
              required: ['type'],
              additionalProperties: false,
            },
          },
          formats: {
            type: 'array',
            items: { type: 'string', enum: ['markdown', 'html', 'rawHtml', 'screenshot', 'transcript'] },
            default: ['markdown'],
          },
          waitForMs: { type: 'integer', minimum: 0, maximum: 15000, description: 'Milliseconds to wait for page state to settle.' },
          waitSelector: { type: 'string', description: 'Optional CSS selector to wait for before extracting output.' },
          maxChars: {
            type: 'integer',
            minimum: 100,
            maximum: 500000,
            description: 'Maximum Markdown characters to return in this call (returns totalChars, remainingChars, and nextOffset when truncated).',
          },
          offset: {
            type: 'integer',
            minimum: 0,
            default: 0,
            description: 'Character offset into the rendered Markdown for paging large pages.',
          },
          blockTrackers: {
            type: 'boolean',
            default: true,
            description:
              'Abort third-party tracking subresources during headless Chromium renders using the Hub EasyPrivacy host list (default true when loaded; set false to disable for this request only).',
          },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Cache and storage visibility ("private" disables shared artifact persistence and isolates responses to the authenticated user).',
          },
          site: { type: 'string', description: 'Optional browser-capable worker site ID.' },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'read_artifact',
      description:
        'Reads a character slice of a stored response artifact by artifactId (a 64-character hex SHA-256 from fetch_url/fetch_batch/scrape, an `md:<sha256>` markdownArtifactId from scrape, or a `set:<sha256>` large download) using offset and limit paging. ' +
        MCP_INLINE_CAP_DOC,
      annotations: {
        title: 'Read Paged Crawl Artifact',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
      inputSchema: {
        type: 'object',
        properties: {
          artifactId: {
            type: 'string',
            description: 'The artifactId, markdownArtifactId or artifactSet.id from an earlier reply: a 64-character hex SHA-256, `md:<sha256>`, or `set:<sha256>` for a large download.',
          },
          format: {
            type: 'string',
            enum: ['raw', 'markdown'],
            description:
              'Optional output format ("raw" default for raw artifacts: the stored bytes as-is, no Markdown fence, so joined pages reproduce a JSON body exactly; "markdown" reads derived clean Markdown when available).',
          },
          retention: { type: 'string', enum: ['transient', 'stored'], description: 'Optional retention tier hint.' },
          offset: { type: 'integer', minimum: 0, default: 0, description: 'Character offset to start reading from.' },
          limit: {
            type: 'integer',
            minimum: 1,
            maximum: 262144,
            default: 40000,
            description: 'Maximum characters to return in this page (capped at 40000 unless allowLarge:true; follow nextOffset for the rest).',
          },
          allowLarge: ALLOW_LARGE_SCHEMA,
        },
        required: ['artifactId'],
        additionalProperties: false,
      },
    },
    {
      name: 'search_artifact',
      description:
        'Finds text, regex matches or JSON records inside one stored artifact and returns only those parts with their positions, instead of paging the whole artifact through read_artifact. Takes the same artifactId as read_artifact. Pass exactly one of text, pattern or filter. Each match has offset (use it as read_artifact offset to read on from there), line (1-based), length, and text: the match with context, or the whole record for filter. No match is ok:true with an empty matches array. Follow nextCursor for more; replies stay under 40000 characters. Match text is untrusted page content.',
      annotations: {
        title: 'Search Inside a Stored Artifact',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
      inputSchema: {
        type: 'object',
        properties: {
          artifactId: {
            type: 'string',
            description: '64-character hex SHA-256, `md:<sha256>` or `set:<sha256>` artifact ID, as for read_artifact.',
          },
          text: {
            type: 'string',
            maxLength: 512,
            description: 'Literal text to find (case-insensitive unless caseSensitive:true; may contain line breaks).',
          },
          pattern: {
            type: 'string',
            maxLength: 512,
            description:
              'RE2 regular expression, applied to each line (^ and $ are line edges; no lookaround or backreferences). Case-sensitive unless (?i) or caseSensitive:false. Empty matches are ignored.',
          },
          filter: {
            type: 'string',
            maxLength: 512,
            description:
              'Record filter in the scrape jsonFilter syntax (e.g. "department=Engineering, location~remote"; =, != or ~ regex, nested.path fields, comma or && means AND) over a JSON array, NDJSON, or an object holding a jobs/postings/jobPostings/results/data/items array.',
          },
          caseSensitive: { type: 'boolean', description: 'Overrides the default case handling of text (false) and pattern (true).' },
          context: {
            type: 'integer',
            minimum: 0,
            maximum: 2000,
            default: 200,
            description: 'Characters returned before and after each text or pattern match.',
          },
          limit: { type: 'integer', minimum: 1, maximum: 100, default: 20, description: 'Maximum matches to return.' },
          cursor: { type: 'string', description: 'nextCursor from the previous reply to the same artifact, format and query.' },
          format: {
            type: 'string',
            enum: ['raw', 'markdown'],
            description: 'Which text to search, as for read_artifact; offsets refer to this format, so read with the same one.',
          },
          retention: { type: 'string', enum: ['transient', 'stored'], description: 'Optional retention tier hint.' },
        },
        required: ['artifactId'],
        additionalProperties: false,
      },
    },
    {
      name: 'jobs',
      description:
        'Searches official company job boards (Greenhouse, Ashby, Lever, Workday, Workable, Gem, Rippling, SmartRecruiters, company-domain career page discovery, and Built In) or batch-verifies saved job URLs, returning normalized compensation, workplaceType, locations, and posting status. Search results include `coverage` ("none" | "partial" | "full") and `complete`: count 0 with coverage "none" means no board could be read (not that no roles exist), and complete:false means candidates remain or a board failed. `company` resolves through the company careers page like `domains`; boardSource says whether the board was "discovered" there or is a slug "guess".',
      annotations: {
        title: 'Search & Verify Structured Job Postings',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          query: { type: 'string', description: 'Role or keyword query (e.g. "Forward Deployed Engineer", "Solutions Architect").' },
          company: { type: 'string', description: 'Optional company name or job-board organization slug.' },
          domains: {
            type: 'array',
            items: { type: 'string' },
            maxItems: 10,
            description:
              'Optional company domains (e.g. ["cloudflare.com", "stripe.com"]) to probe /careers and /jobs for official job-board discovery.',
          },
          remote: { type: 'boolean', description: 'When true, keep only remote-eligible roles.' },
          locations: {
            type: 'array',
            items: { type: 'string' },
            description: 'Optional location substrings to match (e.g. ["United States", "Remote", "New York"]).',
          },
          minBase: {
            type: 'number',
            minimum: 0,
            description: 'Minimum annual base salary filter.',
          },
          minBaseMode: {
            type: 'string',
            enum: ['floor', 'ceiling', 'overlap'],
            default: 'floor',
            description: 'How minBase compares against salary ranges: "floor" (pay.min >= minBase) or "overlap" / "ceiling" (pay.max >= minBase).',
          },
          strictPay: {
            type: 'boolean',
            default: false,
            description:
              'When true and minBase is set, exclude every posting whose pay cannot be compared: not listed, not checked because it was past the detail-enrichment limit, or listed in another currency. The response counts them in payUnknownExcludedCount (of which payUnverifiedCount were never checked) and a note says how many were excluded. Without strictPay such postings are returned with payUnknown: true (no pay found) or payCurrencyMismatch: true (pay listed, not in USD).',
          },
          postedWithinDays: { type: 'integer', minimum: 1, maximum: 365, description: 'Keep postings published within the last N days.' },
          fallbackSearch: {
            type: 'boolean',
            default: false,
            description:
              'Opt in: when coverage is "none" (no board could be read), run one web search for "<company> <query> careers" and return its hits as unverifiedLeads (verified: false), never mixed into jobs. Spends search budget. If the search backend is unavailable the call still succeeds with warnings: ["search_backend_unavailable"].',
          },
          limit: { type: 'integer', minimum: 1, maximum: 50, default: 20 },
          offset: {
            type: 'integer',
            minimum: 0,
            default: 0,
            description: 'Board pagination offset for paging large job boards (e.g. pass 100 after reading 0..99).',
          },
          cursor: {
            type: 'string',
            description: 'Pagination cursor returned in nextCursor from a previous truncated jobs response.',
          },
          includeHybrid: { type: 'boolean', default: false, description: "With remote: true, also return postings marked hybrid that list a remote location. Off by default: postings marked hybrid or onsite are not remote. Each returned posting has remoteBasis: workplace_type (the job board marks it remote), location_text (a location says remote) or hybrid." },
          includeBuiltIn: { type: 'boolean', default: false, description: "Include Built In listings. Off by default: Built In's robots.txt forbids its job search pages, so this usually returns a `builtin_unavailable` warning instead of jobs." },
          includePublicFeeds: {
            type: 'boolean',
            default: false,
            description: 'Opt in to public remote job feeds (We Work Remotely, Himalayas, Working Nomads).',
          },
          mode: {
            type: 'string',
            enum: ['search', 'verify'],
            description: 'Execution mode ("search" default, or "verify" to batch-check whether saved job URLs are still live).',
          },
          verify: {
            type: 'array',
            items: { type: 'string' },
            maxItems: 50,
            description: 'Saved https:// job posting URLs to batch-verify ("live" | "closed" | "board_gone" | "unknown").',
          },
          urls: {
            type: 'array',
            items: { type: 'string' },
            maxItems: 50,
            description: 'Alias for verify when mode="verify".',
          },
          exclude: {
            type: 'array',
            items: {
              type: 'object',
              properties: {
                company: { type: 'string' },
                title: { type: 'string' },
                url: { type: 'string' },
              },
              additionalProperties: false,
            },
            description: 'Optional list of roles to exclude from results.',
          },
          target: { type: 'string', enum: allowedTargets, default: defaultTarget },
          site: { type: 'string', description: 'Optional worker site ID when target="agent".' },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'find_extractors',
      description:
        'Searches built-in keyless site and public-data adapters (such as SEC EDGAR, arXiv, OpenAlex, ClinicalTrials, openFDA, NIST NVD CVEs, npm, PyPI, Crates, job boards, and Shopify) and returns matching adapter URL patterns and capabilities.',
      annotations: {
        title: 'Search Built-In Keyless Site Adapters',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
      inputSchema: {
        type: 'object',
        properties: {
          query: { type: 'string', description: 'Provider name, domain, or data topic (e.g. "SEC 10-K", "CVE", "clinical trials").' },
          category: {
            type: 'string',
            enum: ['jobs', 'finance', 'public-records', 'research-health', 'developer', 'genai', 'commerce-social'],
          },
          limit: { type: 'integer', minimum: 1, maximum: 50, default: 10 },
        },
        required: ['query'],
        additionalProperties: false,
      },
    },
    {
      name: 'company',
      description:
        'Builds a sourced company profile from official and public sources: the company website (schema.org Organization, socials), Wikidata (founded, HQ, industry, employees, ticker), SEC EDGAR (legal name, SIC, latest annual revenue), GitHub, its official ATS job board (open roles, locations), and Google Maps place details when a Google Maps MCP is connected. Every field carries its source.',
      annotations: {
        title: 'Company Profile (Sourced)',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          name: { type: 'string', description: 'Company name (e.g. "Cloudflare"). Provide name and/or domain.' },
          domain: { type: 'string', description: 'Company website domain (e.g. "cloudflare.com"); strongly recommended for accurate matching.' },
          includeHiring: { type: 'boolean', default: true, description: 'Include the official ATS hiring summary (open roles, locations, sample titles).' },
          includePlaces: { type: 'boolean', default: true, description: 'Include Google Maps place details when a Google Maps MCP server is connected.' },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'salaries',
      description:
        'Aggregates employer-posted pay ranges for a job title from official ATS job postings EdgeFetch has seen (p10/p25/median/p75/p90, by seniority, location, and company, with sample postings). Runs a fresh jobs search when data is thin or refresh=true. Ranges are posted by employers, not self-reported estimates.',
      annotations: {
        title: 'Salary Ranges from Employer Postings',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: false,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          title: { type: 'string', description: 'Job title (e.g. "Senior Software Engineer", "Solutions Engineer").' },
          location: { type: 'string', description: 'Optional location ("Remote", "United States", "New York, NY", "London").' },
          seniority: { type: 'string', description: 'Optional seniority filter (junior, mid, senior, staff, principal, manager, director, ...).' },
          company: { type: 'string', description: 'Optional company filter.' },
          currency: { type: 'string', description: 'Optional ISO 4217 currency (defaults to the most common in the matches).' },
          basis: { type: 'string', enum: ['base', 'total', 'ote', 'all'], description: 'Pay basis filter (default: base when enough base ranges exist).' },
          maxAgeDays: { type: 'integer', minimum: 1, maximum: 730, description: 'Only use postings seen within this many days (default 180).' },
          refresh: { type: 'boolean', default: false, description: 'Run a fresh jobs search first to collect new observations.' },
        },
        required: ['title'],
        additionalProperties: false,
      },
    },
    {
      name: 'catalog',
      description:
        'Extracts normalized product, variant, pricing, SKU, and availability records from a public Shopify or WooCommerce storefront (respecting robots.txt and rate limits), or pages and filters an existing catalog snapshot by catalogId.',
      annotations: {
        title: 'Extract & Diff Full Storefront Catalog',
        readOnlyHint: false,
        destructiveHint: false,
        idempotentHint: false,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          url: { type: 'string', description: 'Public https:// storefront or collection URL (omit when paging an existing catalogId).' },
          catalogId: { type: 'string', description: 'Existing catalog run ID (`cat_...`) to poll status or page/filter product records.' },
          platform: {
            type: 'string',
            enum: ['auto', 'shopify', 'woocommerce'],
            default: 'auto',
            description: 'Storefront platform ("auto" detects Shopify vs WooCommerce).',
          },
          collection: { type: 'string', description: 'Optional collection or category slug.' },
          country: {
            type: 'string',
            description:
              'Optional two-letter ISO country code (for example "US") that pins a Shopify store\'s market, so prices come in that country\'s currency. Shopify otherwise prices by the visitor\'s location. The run reports the currency it saw as `currency`.',
          },
          fields: {
            type: 'string',
            enum: ['full', 'lean'],
            default: 'full',
            description: '"full" includes descriptions and images; "lean" returns compact pricing, SKU, and availability fields.',
          },
          maxPages: { type: 'integer', minimum: 1, maximum: 200, description: 'Maximum catalog pages to fetch sequentially.' },
          pauseMs: { type: 'integer', minimum: 500, maximum: 30000, description: 'Polite pause between sequential pages in milliseconds.' },
          sync: { type: 'boolean', default: true, description: 'Set false to run in the background and poll with catalogId.' },
          offset: { type: 'integer', minimum: 0, description: 'Record offset when paging an existing catalogId.' },
          limit: { type: 'integer', minimum: 1, maximum: 250, description: 'Maximum records to return when paging an existing catalogId (default 50).' },
          vendor: {
            anyOf: [{ type: 'string' }, { type: 'array', items: { type: 'string' } }],
            description: 'Optional vendor/brand filter when paging catalogId records.',
          },
          productType: {
            anyOf: [{ type: 'string' }, { type: 'array', items: { type: 'string' } }],
            description: 'Optional productType filter when paging catalogId records.',
          },
          availableOnly: { type: 'boolean', description: 'When true, keep only products with at least one in-stock variant.' },
          query: { type: 'string', description: 'Optional keyword filter across title, handle, vendor, tags, and SKUs when paging catalogId.' },
          target: { type: 'string', enum: allowedTargets, default: defaultTarget },
          site: { type: 'string', description: 'Optional worker site ID when target="agent".' },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'agent',
      description:
        'Runs a multi-step LLM-guided web research and semantic JSON-Schema extraction agent using either a configured server LLM or a caller-supplied BYO-LLM (OpenAI, Anthropic, Gemini, OpenRouter, Ollama, or Workers AI), returning synthesized answers or schema-validated JSON. With artifactId it answers the prompt from that one stored artifact instead, with verified quotes and their offsets, so a large file never has to be read here.',
      annotations: {
        title: 'Autonomous Research & Structured Data Agent',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: false,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          prompt: { type: 'string', description: 'Natural-language research question or extraction goal.' },
          agentId: { type: 'string', description: 'Existing `agt_...` run ID to poll status, fetch trace spans, or cancel.' },
          trace: { type: 'boolean', default: false, description: 'Return execution trace spans when polling agentId.' },
          cancel: { type: 'boolean', default: false, description: 'Cancel a running agentId.' },
          urls: { type: 'array', items: { type: 'string' }, description: 'Optional starting public https:// URLs.' },
          artifactId: {
            type: 'string',
            description:
              'Ask prompt about this stored artifact (<sha256>, md:<sha256> or set:<sha256>). The run searches and reads only that artifact, with no web or MCP access, and returns citations: [{quote, offset, line}], each checked against the artifact. Not combinable with urls, threadId or mcpServers.',
          },
          strictConstrainToURLs: { type: 'boolean', default: false, description: 'Restrict navigation strictly to the provided seed urls.' },
          schema: { type: 'object', description: 'Optional JSON Schema for semantic structured output validation.' },
          effort: { type: 'string', enum: ['low', 'medium', 'high'], default: 'medium' },
          maxSteps: { type: 'integer', minimum: 1, maximum: 20 },
          maxPages: { type: 'integer', minimum: 1, maximum: 40 },
          threadId: { type: 'string', description: 'Optional prior `agt_...` threadId for multi-turn follow-up.' },
          zeroDataRetention: { type: 'boolean', default: false, description: 'When true, skips persisting run history or cached artifacts.' },
          visibility: {
            type: 'string',
            enum: ['public', 'private'],
            default: 'public',
            description: 'Run and storage visibility ("private" isolates run state, memory, and tool scrapes to the authenticated user).',
          },
          safe: { type: 'boolean', default: false },
          location: {
            type: 'object',
            properties: {
              country: { type: 'string' },
              languages: { type: 'array', items: { type: 'string' } },
            },
          },
          llm: {
            type: 'object',
            description: 'Optional BYO-LLM configuration (e.g. { provider: "openai"|"anthropic"|"gemini"|"ollama", model, baseUrl, apiKey }).',
            properties: {
              provider: { type: 'string' },
              baseUrl: { type: 'string' },
              model: { type: 'string' },
              apiKey: { type: 'string' },
            },
          },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'discover_mcps',
      description:
        'Searches the curated 26 Official Vendor Remote MCP catalog plus Official MCP Registry and community directories (Smithery, Glama, PulseMCP) to find remote and local MCP servers, returning endpoint URLs, authentication requirements, trustTier/untrusted flags, and associated domains.',
      annotations: {
        title: 'Discover MCP Servers (Vendor Catalog + Official Registry + Smithery + Glama + PulseMCP)',
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          query: {
            type: 'string',
            description: 'Search keyword, service name, or domain (e.g. "linear", "notion", "github", "sentry", "stripe", "strava").',
          },
          remoteOnly: {
            type: 'boolean',
            default: false,
            description: 'When true, return only servers offering remote HTTP or SSE endpoints.',
          },
          limit: {
            type: 'integer',
            minimum: 1,
            maximum: 100,
            default: 20,
            description: 'Maximum registry entries to return (1..100).',
          },
        },
        additionalProperties: false,
      },
    },
    {
      name: 'query_mcp',
      description:
        'Lists your connected downstream MCP servers, inspects their available tool schemas on demand, or invokes a tool on a connected downstream MCP server.',
      annotations: {
        title: 'Query Connected Federated MCP Server',
        readOnlyHint: false,
        destructiveHint: false,
        idempotentHint: false,
        openWorldHint: true,
      },
      inputSchema: {
        type: 'object',
        properties: {
          action: {
            type: 'string',
            enum: ['list_connected', 'list_tools', 'call_tool'],
            default: 'list_connected',
            description:
              '"list_connected" lists connected MCP servers; "list_tools" inspects tools on a server; "call_tool" executes a tool on a server.',
          },
          server: {
            type: 'string',
            description: 'Connected MCP server id or slug (required for "list_tools" and "call_tool").',
          },
          tool: {
            type: 'string',
            description: 'Downstream MCP tool name to execute (required when action="call_tool").',
          },
          arguments: {
            type: 'object',
            description: 'JSON object arguments passed to the downstream MCP tool when action="call_tool".',
          },
          allowedMcpTools: {
            type: 'array',
            items: { type: 'string' },
            description:
              'Optional per-request allow-list of non-read-only cached downstream tools in exact "<slug>/<tool>" format.',
          },
          writeConsent: {
            type: 'boolean',
            description:
              'Optional per-call write consent flag. Permitted when exact "<slug>/<tool>" is in allowedMcpTools unless writeConsent is explicitly false (explicit false vetoes; always blocked for readOnlyOnly vendors like stripe/mapbox).',
          },
          refresh: {
            type: 'boolean',
            default: false,
            description: 'When true, bypasses cached tools or private call_tool cache and fetches fresh data from the remote MCP server.',
          },
        },
        additionalProperties: false,
      },
    },
  ];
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
