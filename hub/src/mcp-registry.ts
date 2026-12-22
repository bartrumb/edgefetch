/**
 * Finding and checking MCP servers. The rules, the list of public directories and the merging of their answers are in
 * Go (`internal/mcpfed`); this file does the requests and keeps answers for a few minutes.
 */

import { readTextCapped } from './bytes';
import type { VendorDirectoryEntry } from './mcp-catalog';
import { getActiveRequestTracer, type RequestTracer } from './otel';
import { SizeCappedCache } from './size-capped-cache';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const REGISTRY_TIMEOUT_MS = 10_000;
const MAX_REGISTRY_RESPONSE_BYTES = 2 * 1024 * 1024;
const MAX_REGISTRY_CACHE_ENTRIES = 128;

interface McpRemoteHeaderSpec {
  name: string;
  description?: string;
  isRequired: boolean;
  isSecret: boolean;
  default?: string;
  placeholder?: string;
}

interface McpRemoteEndpointSpec {
  type: 'streamable-http' | 'sse';
  url: string;
  headers: McpRemoteHeaderSpec[];
}

interface McpEnvVarSpec {
  name: string;
  description?: string;
  isRequired: boolean;
  isSecret: boolean;
  default?: string;
}

interface McpPackageSpec {
  registryType?: string;
  identifier: string;
  version?: string;
  transport?: string;
  environmentVariables: McpEnvVarSpec[];
}

interface NormalizedMcpRegistryEntry {
  id: string;
  slug: string;
  name: string;
  title: string;
  description: string;
  version?: string;
  websiteUrl?: string;
  repositoryUrl?: string;
  /** The record's Glama listing; the Glama API Data License requires linking to it wherever the record is shown. */
  glamaUrl?: string;
  /** Glama listing with an active Boost: label it as a sponsored placement when presenting it. */
  sponsored?: boolean;
  sources: Array<'official-registry' | 'glama' | 'smithery' | 'pulsemcp' | 'first-party'>;
  trustTier?: 'official' | 'community';
  untrusted?: boolean;
  hasRemote: boolean;
  remotes: McpRemoteEndpointSpec[];
  packages: McpPackageSpec[];
  domains: string[];
}

interface DiscoverMcpsResult {
  ok: boolean;
  status: number;
  query: string;
  remoteOnly: boolean;
  partial: boolean;
  cached: boolean;
  count: number;
  servers: NormalizedMcpRegistryEntry[];
  vendorCatalog?: VendorDirectoryEntry[];
  catalog?: VendorDirectoryEntry[];
  sourceStatus: {
    officialRegistry: 'ok' | 'error';
    /** `disabled` when no `GLAMA_API_KEY` is configured (Glama's API requires a key), so it is not queried. */
    glama: 'ok' | 'error' | 'disabled';
    smithery: 'ok' | 'error';
    pulsemcp: 'ok' | 'error';
  };
  /** Present when any returned server came from Glama, as its API Data License requires. */
  attribution?: string;
  warnings?: string[];
  error?: string;
}

/** The address as ASCII when it parses: the runtime knows international host names, and Go does not. */
export function asciiUrl(address: string): string {
  const isPlain = !/[^\x00-\x7f]/.test(address) || /[\r\n\0]/.test(address);
  return isPlain || !URL.canParse(address) ? address : new URL(address).toString();
}

/** Whether an address is public https on port 443, without credentials or fragment, and not this hub's own. */
export function isSafePublicHttpsUrl(
  rawUrl: unknown,
  selfHost?: string,
): { ok: true; url: URL; normalized: string; origin: string } | { ok: false; reason: string } {
  const check = callCoreWasm<{ ok: boolean; normalized?: string; origin?: string; reason?: string }>('mcp_reg_check_https_url', {
    rawUrl: typeof rawUrl === 'string' ? asciiUrl(rawUrl.trim()) : '',
    selfHost: selfHost ?? '',
  });
  if (!check.ok || !check.normalized || !check.origin) return { ok: false, reason: check.reason ?? `invalid URL: ${rawUrl}` };
  return { ok: true, url: new URL(check.normalized), normalized: check.normalized, origin: check.origin };
}

/** What is known about a server. The last three come from the directory that listed it. */
interface ServerIdentity {
  slug?: unknown;
  name?: unknown;
  remoteUrl?: unknown;
  remoteOrigin?: unknown;
  trustTier?: unknown;
  untrusted?: unknown;
  source?: unknown;
}

interface ServerRefusal {
  error: string;
  message: string;
  /** The site whose API is closed. */
  target?: string;
}

/** Why a server may not be used at all, or null when it may: a closed API, or a community directory entry. */
export function serverRefusal(server: ServerIdentity): ServerRefusal | null {
  const { slug, name, remoteUrl, remoteOrigin, trustTier, untrusted, source } = server;
  return callCoreWasm<{ refusal: ServerRefusal | null }>('mcp_server_refusal', {
    slug,
    name,
    remoteUrl,
    remoteOrigin,
    trustTier,
    untrusted,
    source,
  }).refusal;
}

const registryCache = new SizeCappedCache<{ expiresAt: number; result: DiscoverMcpsResult }>(MAX_REGISTRY_CACHE_ENTRIES);

export function resetMcpRegistryCacheForTests(): void {
  registryCache.clear();
}

interface DirectorySearch {
  query: string;
  remoteOnly: boolean;
  limit: number;
  selfHost: string;
  hasGlamaKey: boolean;
}

interface DirectoryRequest {
  source: string;
  urls: string[];
  headers: Record<string, string>;
}

/** What came of asking one directory: its servers, or the HTTP status or error it failed with. */
interface DirectoryAnswer {
  source: string;
  entries?: NormalizedMcpRegistryEntry[];
  status?: number;
  error?: string;
}

interface DiscoverMcpsParams {
  q?: string | undefined;
  query?: string | undefined;
  remoteOnly?: boolean | string | undefined;
  limit?: number | string | undefined;
  fetchFn?: typeof fetch;
  selfHost?: string;
  now?: number;
  tracer?: RequestTracer;
  /** Glama's API answers 401 without a key, so Glama is not asked without one. */
  glamaApiKey?: string;
}

/** Searches the public MCP directories. */
export async function discoverMcps(params: DiscoverMcpsParams): Promise<DiscoverMcpsResult> {
  const tracer = getActiveRequestTracer(params.tracer);
  if (!tracer) return searchDirectories(params);
  const queryText = params.q ?? params.query ?? '';
  const attributes = {
    'mcp.remote_only': params.remoteOnly === true || params.remoteOnly === 'true' || params.remoteOnly === '1',
    'mcp.query_present': Boolean(queryText.trim()),
  };
  return tracer.withSpan('edgefetch.mcp.discover', { kind: 1, attributes }, async (span) => {
    const result = await searchDirectories(params);
    span.setAttribute('mcp.cache', result.cached ? 'hit' : 'miss');
    span.setAttribute('mcp.result_count', result.count);
    span.setAttribute('http.response.status_code', result.status);
    if (!result.ok) span.setStatus(false, result.error ?? 'registry_unavailable');
    return result;
  });
}

async function searchDirectories(params: DiscoverMcpsParams): Promise<DiscoverMcpsResult> {
  const glamaApiKey = (params.glamaApiKey ?? '').trim();
  const { search, requests, cacheKey, fullTtlMs, partialTtlMs } = callCoreWasm<{
    search: DirectorySearch;
    requests: DirectoryRequest[];
    cacheKey: string;
    fullTtlMs: number;
    partialTtlMs: number;
  }>('mcp_directory_requests', {
    ...(params.q !== undefined ? { q: params.q } : {}),
    ...(params.query !== undefined ? { query: params.query } : {}),
    ...(params.remoteOnly !== undefined ? { remoteOnly: params.remoteOnly } : {}),
    ...(params.limit !== undefined ? { limit: params.limit } : {}),
    selfHost: params.selfHost ?? '',
    hasGlamaKey: glamaApiKey !== '',
  });

  const now = params.now ?? Date.now();
  const hit = registryCache.get(cacheKey);
  if (hit && hit.expiresAt > now) return { ...hit.result, cached: true };

  const fetchFn = params.fetchFn ?? fetch;
  const answers = await Promise.all(
    requests.map((request) => {
      const headers = request.source === 'glama' ? { ...request.headers, authorization: `Bearer ${glamaApiKey}` } : request.headers;
      return askDirectory(search, { ...request, headers }, fetchFn);
    }),
  );
  const result = callCoreWasm<DiscoverMcpsResult>('mcp_directory_merge', { search, answers });
  if (result.ok) {
    registryCache.set(cacheKey, { expiresAt: now + (result.partial ? partialTtlMs : fullTtlMs), result });
  }
  return result;
}

/** Tries a directory's addresses in order until one answers. */
async function askDirectory(search: DirectorySearch, request: DirectoryRequest, fetchFn: typeof fetch): Promise<DirectoryAnswer> {
  const { source, headers } = request;
  let answer: DirectoryAnswer = { source };
  for (const address of request.urls) {
    try {
      const reply = await fetchFn(address, { headers, redirect: 'manual', signal: AbortSignal.timeout(REGISTRY_TIMEOUT_MS) });
      answer = { source, status: reply.status };
      if (reply.ok) {
        const body = await readTextCapped(reply, MAX_REGISTRY_RESPONSE_BYTES);
        const { entries } = callCoreWasmRaw<{ entries: NormalizedMcpRegistryEntry[] }>('mcp_directory_read', { search, source }, body);
        return { ...answer, entries };
      }
      await reply.body?.cancel().catch(() => undefined);
    } catch (err) {
      answer = { source, error: err instanceof Error ? err.message : String(err) };
    }
  }
  return answer;
}
