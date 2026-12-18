/**
 * The MCP servers the hub knows by name and what their tools may do. The catalogue and the rules are in Go
 * (`internal/mcpfed`), shared with the self-hosted hub.
 */
import type { CachedMcpToolSchema } from './mcp-vault';
import { callCoreWasm } from './wasm-bridge';

export interface VendorDirectoryEntry {
  id: string;
  serverId: string;
  slug: string;
  name: string;
  title: string;
  description: string;
  category: string;
  aliases?: string[];
  sources: string[];
  trustTier: 'official';
  untrusted: boolean;
  readOnlyOnly: boolean;
  hasRemote: boolean;
  remotes: Array<{ type: 'streamable-http' | 'sse'; url: string; headers: [] }>;
  packages: [];
  domains: string[];
}

/** Every vendor-run server. */
export function officialVendorDirectory(): VendorDirectoryEntry[] {
  return callCoreWasm<{ entries: VendorDirectoryEntry[] }>('mcp_vendor_directory', { officialOnly: true }).entries;
}

/** Vendor-run and virtual servers that match the query; an empty query matches all. */
export function searchVendorDirectory(query: string, limit: number): VendorDirectoryEntry[] {
  return callCoreWasm<{ entries: VendorDirectoryEntry[] }>('mcp_vendor_directory', { query, limit }).entries;
}

export type ClosedApiMcpClassification =
  | { refused: true; status: 403; error: 'closed_api_refusal'; target: string; guidance: string }
  | { refused: false };

/** Refuses a server that stands in for a site with a closed API (LinkedIn, Indeed, Glassdoor, Zillow). */
export function classifyClosedApiMcpTarget(server: {
  slug?: unknown;
  name?: unknown;
  remoteUrl?: unknown;
  remoteOrigin?: unknown;
}): ClosedApiMcpClassification {
  const identifiers = [server.slug, server.name, server.remoteUrl, server.remoteOrigin].filter((v) => typeof v === 'string');
  const found = callCoreWasm<{ refused: boolean; target?: string; guidance?: string }>('mcp_closed_api', { identifiers });
  if (!found.refused) return { refused: false };
  return { refused: true, status: 403, error: 'closed_api_refusal', target: found.target ?? '', guidance: found.guidance ?? '' };
}

/** A server's tool list as a caller may see it: a read-only vendor shows only its curated read-only tools. */
export function filterVendorListedTools(
  server: { slug: string; remoteOrigin: string },
  tools: readonly CachedMcpToolSchema[],
): CachedMcpToolSchema[] {
  if (tools.length === 0) return [];
  return callCoreWasm<{ tools: CachedMcpToolSchema[] }>('mcp_listed_tools', {
    slug: server.slug,
    remoteOrigin: server.remoteOrigin,
    tools,
  }).tools;
}

export interface ToolCallDecision {
  permitted: boolean;
  errorCode?: string;
  reason?: string;
  /** The vendor is locked to reading: no consent would help. */
  readOnlyOnly?: boolean;
  /** The call changes nothing, so its answer may be cached. */
  readOnly?: boolean;
}

/** Whether one tool call may go out, given the server's tool list, the vendor's rules and the caller's consent. */
export function decideToolCall(
  server: { slug: string; remoteOrigin: string; cachedTools: readonly CachedMcpToolSchema[] },
  call: { tool: string; allowedTools: ReadonlySet<string>; writeConsent?: boolean },
): ToolCallDecision {
  return callCoreWasm<ToolCallDecision>('mcp_decide_tool_call', {
    slug: server.slug,
    remoteOrigin: server.remoteOrigin,
    cachedTools: server.cachedTools,
    tool: call.tool,
    allowedTools: [...call.allowedTools],
    ...(call.writeConsent !== undefined ? { writeConsent: call.writeConsent } : {}),
  });
}
