/** The tools of the hub's MCP server: who may call each one, what it refuses, and which part of the hub runs it. */
import mcpTools from '../../docs/mcp-tools.json';
import type { AffinityPin, AgentAttachment, FetchTarget } from './agent-hub';
import {
  clampInlineChars,
  hubUnavailable,
  jsonReply,
  MAX_BODY_PREVIEW_CHARS,
  recordRobotsBypass,
  textReply,
  type ArtifactFailure,
  type ArtifactLookup,
  type HubReply,
  type McpServerDeps,
  type ToolArgs,
  type ToolCall,
  type ToolExecutor,
  type ToolReply,
} from './mcp-call';
import { fetchPages } from './mcp-fetch';
import { formatFenceSafeUntrustedMcpEnvelope, sanitizeConnectorStructuredValue } from './mcp-sanitize';
import { parseAllowedMcpTools } from './mcp-vault';
import { isHostInAllowlist } from './robots-bypass';
import { buildSessionCookieRejectedBody, findCallerCookieRejection, isPrivateRequestPayload } from './storage';

const DEFAULT_SCRAPE_MAX_CHARS = 100_000;
const MAX_SCRAPE_CHARS = 500_000;
const MAX_ARTIFACT_PAGE_CHARS = 262_144;
const INLINE_CAP_HINT =
  'Output capped at 40000 characters for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true.';

interface Tool {
  scope: 'crawl:read' | 'crawl:fetch';
  /** The `mcp:call` scope is enough as well. */
  orMcpCall?: true;
  /** Refuses arguments that carry session cookies of the caller. */
  refusesCookies?: true;
  /** The addresses that a call with `respectRobots: false` names; the owner's list must have every one. */
  pages?: (args: ToolArgs) => unknown[];
  /** The part of the hub that the tool needs. Without it, the tool is not listed. */
  uses: keyof McpServerDeps;
  run: (call: ToolCall) => Promise<ToolReply>;
}

/** The parts of the hub that take the arguments of a tool as they are. */
type ExecutorName = {
  [K in keyof McpServerDeps]-?: NonNullable<McpServerDeps[K]> extends ToolExecutor ? K : never;
}[keyof McpServerDeps];

const failed = (status: number) => status < 200 || status >= 300;

const record = (value: unknown): Record<string, unknown> | null =>
  value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : null;

const visibilityOf = (args: ToolArgs) =>
  args.visibility === 'private' || args.visibility === 'public' ? { visibility: args.visibility } as const : {};

function hubReply({ status, body }: HubReply): ToolReply {
  recordRobotsBypass((body as { trace?: unknown } | undefined)?.trace);
  return jsonReply(body, failed(status));
}

/** A tool that one part of the hub answers from the arguments as they are. */
const passedTo = (uses: ExecutorName): Pick<Tool, 'uses' | 'run'> => ({
  uses,
  run: async ({ args, principal, userId, deps }) => hubReply(await deps[uses]!({ args, principal, userId })),
});

const TOOLS: Record<string, Tool> = {
  scrape: { scope: 'crawl:fetch', refusesCookies: true, pages: (args) => [args.url], uses: 'executeScrape', run: scrape },
  extract: {
    scope: 'crawl:fetch',
    refusesCookies: true,
    pages: (args) => (Array.isArray(args.urls) ? args.urls : []),
    ...passedTo('executeExtract'),
  },
  map: { scope: 'crawl:fetch', refusesCookies: true, pages: (args) => [args.url], ...passedTo('executeMap') },
  crawl: { scope: 'crawl:fetch', refusesCookies: true, pages: (args) => [args.url], ...passedTo('executeCrawl') },
  interact: {
    scope: 'crawl:fetch',
    refusesCookies: true,
    uses: 'executeInteract',
    run: async ({ args, principal, userId, deps }) => withoutInlineScreenshots(await deps.executeInteract!({ args, principal, userId })),
  },
  fetch_url: { scope: 'crawl:fetch', refusesCookies: true, pages: (args) => [args.url], uses: 'executeFetch', run: fetchPages },
  fetch_batch: {
    scope: 'crawl:fetch',
    refusesCookies: true,
    pages: (args) => (Array.isArray(args.urls) ? args.urls.map((entry) => record(entry)?.url ?? entry) : []),
    uses: 'executeFetch',
    run: fetchPages,
  },
  search: {
    scope: 'crawl:read',
    refusesCookies: true,
    uses: 'executeSearch',
    run: async ({ args, principal, userId, scopes, deps }) => hubReply(await deps.executeSearch!({ args, principal, userId, scopes })),
  },
  jobs: { scope: 'crawl:fetch', refusesCookies: true, ...passedTo('executeJobs') },
  catalog: { scope: 'crawl:fetch', refusesCookies: true, ...passedTo('executeCatalog') },
  agent: { scope: 'crawl:fetch', refusesCookies: true, ...passedTo('executeAgent') },
  company: { scope: 'crawl:fetch', ...passedTo('executeCompany') },
  salaries: { scope: 'crawl:fetch', ...passedTo('executeSalaries') },
  list_agents: { scope: 'crawl:read', uses: 'listFleet', run: listAgents },
  read_artifact: { scope: 'crawl:read', uses: 'readArtifact', run: readArtifact },
  search_artifact: { scope: 'crawl:read', uses: 'searchArtifact', run: searchArtifact },
  search_collection: { scope: 'crawl:read', uses: 'searchCollection', run: searchCollection },
  find_extractors: { scope: 'crawl:read', uses: 'findExtractors', run: findExtractors },
  discover_mcps: { scope: 'crawl:read', uses: 'discoverMcps', run: discoverMcps },
  query_mcp: { scope: 'crawl:read', orMcpCall: true, uses: 'executeQueryMcp', run: queryMcp },
};

const toolNamed = (name: string): Tool | undefined => (Object.hasOwn(TOOLS, name) ? TOOLS[name] : undefined);

/** The scope that a caller lacks for a tool, if any. `mcp:call` may ask for any tool that only reads. */
export function missingScope(name: string, scopes: readonly string[]): string | null {
  const scope = toolNamed(name)?.scope;
  if (!scope || scopes.includes('crawl:fetch') || scopes.includes(scope)) return null;
  return scope === 'crawl:read' && scopes.includes('mcp:call') ? null : scope;
}

/** Tools that read pages refuse a request with a Cookie header: a session of the caller must never reach a site. */
export function refusesCookieHeader(name: string): boolean {
  const tool = toolNamed(name);
  return Boolean(tool?.refusesCookies && tool.scope === 'crawl:fetch');
}

async function mayIgnoreRobots(pages: unknown[], deps: McpServerDeps): Promise<boolean> {
  const allowlist = (await deps.getRobotsBypassAllowlist?.()) ?? [];
  return pages.length > 0 && pages.every((page) => typeof page === 'string' && isHostInAllowlist(page, allowlist));
}

async function runTool(call: ToolCall): Promise<ToolReply> {
  const { name, args, scopes, userId, deps } = call;
  const tool = toolNamed(name);
  if (!tool) return textReply(`Unknown tool: ${name}`, true);
  if (!scopes.includes('crawl:fetch') && !scopes.includes(tool.scope) && !(tool.orMcpCall && scopes.includes('mcp:call'))) {
    return textReply(`Insufficient OAuth scope: ${tool.scope} is required.`, true);
  }
  if (tool.refusesCookies && findCallerCookieRejection(args).rejected) {
    return jsonReply(buildSessionCookieRejectedBody(isPrivateRequestPayload(args, userId)), true);
  }
  // Asking for a crawl that already runs reads nothing.
  const readsPages = name !== 'crawl' || typeof args.crawlId !== 'string' || !args.crawlId.trim();
  if (tool.pages && readsPages && (args.respectRobots === false || args.robots === false)) {
    if (!(await mayIgnoreRobots(tool.pages(args), deps))) {
      return textReply('Disabling robots.txt via MCP is not permitted.', true);
    }
  }
  if (!deps[tool.uses]) return jsonReply({ error: `${name}_not_configured` }, true);
  return tool.run(call);
}

export async function callTool(call: ToolCall): Promise<ToolReply> {
  try {
    return await runTool(call);
  } catch (err) {
    const message = err instanceof Error ? err.message : 'Unexpected tool execution failure';
    return jsonReply({ ok: false, error: 'tool_execution_error', message }, true);
  }
}

async function listAgents({ deps }: ToolCall): Promise<ToolReply> {
  try {
    return jsonReply(sanitizeFleetForMcp(await deps.listFleet()));
  } catch (e) {
    return hubUnavailable(e);
  }
}

async function scrape({ args, principal, userId, deps }: ToolCall): Promise<ToolReply> {
  const { allowLarge, ...rest } = args;
  const { chars } = clampInlineChars(args.maxChars, DEFAULT_SCRAPE_MAX_CHARS, MAX_SCRAPE_CHARS, allowLarge);
  const limit = args.maxChars === undefined ? { defaultMaxChars: chars } : { maxChars: chars };
  return withoutInlineScreenshots(await deps.executeScrape!({ args: { ...rest, ...limit }, principal, userId }));
}

/** Leaves out screenshots that the hub stored: the client can read them by their artifact ID. */
function withoutInlineScreenshots({ status, body }: HubReply): ToolReply {
  const copy: Record<string, unknown> = { ...body };
  if (typeof body.screenshotArtifactId === 'string' && body.screenshotArtifactId) {
    delete copy.screenshotBase64;
    delete copy.screenshot;
    copy.screenshotNote ||=
      'PNG screenshot stored as an R2 artifact; call read_artifact({ artifactId: screenshotArtifactId, format: "raw" }) on demand.';
  }
  // Screenshots of single steps are left out only when each one was stored, in the same order.
  const stored = body.actionScreenshotArtifacts;
  if (Array.isArray(body.actionScreenshots) && Array.isArray(stored) && stored.length === body.actionScreenshots.length) {
    delete copy.actionScreenshots;
    copy.actionScreenshotsNote =
      'Per-action screenshots stored as artifacts; call read_artifact({ artifactId: actionScreenshotArtifacts[i].artifactId, format: "raw" }) on demand.';
  }
  return hubReply({ status, body: copy });
}

/** The artifact ID, tier, format and visibility arguments shared by read_artifact and search_artifact. */
function artifactLookup(args: ToolArgs, userId: string): ArtifactLookup {
  const given = [args.artifactId, args.blobSha256].find((id): id is string => typeof id === 'string' && id.trim() !== '');
  return {
    blobSha256: (given ?? '').trim().toLowerCase(),
    ...(args.retention === 'stored' || args.retention === 'transient' ? { retention: args.retention } : {}),
    ...(args.format === 'markdown' || args.format === 'raw' ? { format: args.format } : {}),
    ...visibilityOf(args),
    userId,
  };
}

/** Artifact errors as MCP clients see them: missing, expired and not yours are one indistinguishable 404. */
function artifactFailure(out: ArtifactFailure): ToolReply {
  const missing =
    out.error === 'artifact_not_found' || out.error === 'artifact_expired' || out.status === 404 || out.status === 410;
  const { status, error, message } = missing
    ? { status: 404, error: 'artifact_not_found', message: 'Artifact was not found or has expired.' }
    : out;
  return jsonReply({ ok: false, status, via: 'hub', error, ...(message ? { message } : {}) }, true);
}

async function readArtifact({ args, userId, deps }: ToolCall): Promise<ToolReply> {
  const lookup = artifactLookup(args, userId);
  const offset = typeof args.offset === 'number' ? Math.max(0, Math.floor(args.offset)) : 0;
  const { chars: limit, clamped } = clampInlineChars(args.limit, MAX_BODY_PREVIEW_CHARS, MAX_ARTIFACT_PAGE_CHARS, args.allowLarge);
  const out = await deps.readArtifact!({ ...lookup, offset, limit });
  if (!out.ok) return artifactFailure(out);
  const more = out.page.nextOffset !== null && out.page.nextOffset !== undefined;
  const artifactId = typeof args.artifactId === 'string' && args.artifactId.trim() ? args.artifactId.trim() : lookup.blobSha256;
  return jsonReply(clamped && more ? { ...out.page, artifactId, limitClamped: true, hint: INLINE_CAP_HINT } : out.page);
}

async function searchArtifact({ args, userId, deps }: ToolCall): Promise<ToolReply> {
  const out = await deps.searchArtifact!({ ...artifactLookup(args, userId), args });
  return out.ok ? jsonReply(out.result) : artifactFailure(out);
}

async function searchCollection({ args, userId, deps }: ToolCall): Promise<ToolReply> {
  const collectionId = typeof args.collectionId === 'string' && args.collectionId.trim() ? args.collectionId.trim() : 'default';
  const query = typeof args.query === 'string' ? args.query : '';
  const limit = typeof args.limit === 'number' && Number.isFinite(args.limit) ? args.limit : 10;
  const visibility = visibilityOf(args);
  const res = await deps.searchCollection!({ collectionId, query, limit, userId, ...visibility });
  if (!res.ok) return jsonReply({ error: res.error }, true);
  return jsonReply({ collectionId, ...(visibility.visibility === 'private' ? visibility : {}), query, hits: res.hits });
}

async function findExtractors({ args, deps }: ToolCall): Promise<ToolReply> {
  const matches = deps.findExtractors!({
    query: typeof args.query === 'string' ? args.query : '',
    ...(typeof args.category === 'string' && args.category ? { category: args.category } : {}),
    limit: typeof args.limit === 'number' ? args.limit : 10,
  });
  return jsonReply({ ok: true, count: matches.length, matches });
}

async function discoverMcps({ args, deps }: ToolCall): Promise<ToolReply> {
  const { status, body } = await deps.discoverMcps!({
    ...(typeof args.query === 'string' ? { query: args.query } : {}),
    remoteOnly: args.remoteOnly === true,
    limit: typeof args.limit === 'number' && Number.isFinite(args.limit) ? args.limit : 20,
  });
  return untrustedReply({ tool: 'discover_mcps' }, cleaned(body), failed(status));
}

async function queryMcp({ args, scopes, principal, userId, deps }: ToolCall): Promise<ToolReply> {
  const action = typeof args.action === 'string' ? args.action : 'list_connected';
  if ((action === 'call_tool' || action === 'list_tools') && !scopes.includes('mcp:call')) {
    const message = `OAuth scope mcp:call is required for action="${action}"`;
    return jsonReply({ ok: false, error: 'insufficient_scope', message }, true);
  }
  const allowed = parseAllowedMcpTools(args.allowedMcpTools);
  if (!allowed.ok) return jsonReply({ ok: false, error: allowed.error, message: allowed.message }, true);

  const { status, body } = await deps.executeQueryMcp!({ args, principal, userId });
  // The federation code cleans what it returns and says so.
  const payload = typeof body.sanitized === 'boolean' ? withCleaningReport(body, body) : cleaned(body);
  const attributes = {
    tool: 'query_mcp',
    ...(/^[a-z_]{1,24}$/i.test(action) ? { action } : {}),
    ...(typeof payload.server === 'string' && /^[a-z0-9_-]{1,48}$/i.test(payload.server) ? { server: payload.server } : {}),
  };
  return untrustedReply(attributes, payload, failed(status) || payload.ok === false || payload.isError === true);
}

/** A body with what cleaning it found, in one shape for all tools that pass on text of other servers. */
function withCleaningReport(
  body: Record<string, unknown>,
  report: { sanitized?: unknown; fullySanitized?: unknown; promptInjection?: unknown },
): Record<string, unknown> {
  const injection = record(report.promptInjection) ?? {};
  const triggers = Array.isArray(injection.triggers) ? injection.triggers : [];
  return {
    ...body,
    sanitized: report.sanitized !== false,
    fullySanitized: report.sanitized !== false && report.fullySanitized !== false,
    promptInjection: {
      detected: Boolean(injection.detected),
      scrubbed: Boolean(injection.scrubbed),
      triggers: [...new Set(triggers.filter((trigger) => typeof trigger === 'string'))],
    },
  };
}

function cleaned(body: Record<string, unknown>): Record<string, unknown> {
  const before = withCleaningReport({}, body) as {
    sanitized: boolean;
    fullySanitized: boolean;
    promptInjection: { detected: boolean; scrubbed: boolean; triggers: string[] };
  };
  const found = sanitizeConnectorStructuredValue(body);
  return withCleaningReport(record(found.value) ?? { data: found.value }, {
    sanitized: before.sanitized && found.sanitized,
    fullySanitized: before.fullySanitized && found.fullySanitized,
    promptInjection: {
      detected: before.promptInjection.detected || found.detected,
      scrubbed: before.promptInjection.scrubbed || found.scrubbed,
      triggers: [...before.promptInjection.triggers, ...found.triggers],
    },
  });
}

function untrustedReply(attributes: Record<string, string>, payload: Record<string, unknown>, isError: boolean): ToolReply {
  const text = formatFenceSafeUntrustedMcpEnvelope({
    tag: 'untrusted_mcp_output',
    attributes,
    content: JSON.stringify(payload, null, 2),
  });
  return { ...textReply(text, isError), structuredContent: payload };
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

/** The tools this hub lists: those whose part of the hub is there. */
export function listedTools(deps: McpServerDeps) {
  return buildCanonicalMcpToolSchemas({ allowedTargets: deps.allowedTargets, defaultTarget: deps.defaultTarget })
    .filter(({ name }) => Boolean(deps[TOOLS[name]!.uses]))
    .map((tool) => ({ ...tool, title: tool.annotations.title }));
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
