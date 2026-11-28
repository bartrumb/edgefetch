/**
 * Virtual OAuth MCP Facades (`strava`, `trailforks`, `garmin-connect`),
 * Closed-API Refusals (`linkedin`, `indeed`, `glassdoor`, `zillow`), and
 * Internal-Only Dealer Portal Hook (`dealer-portal-internal` / `qbp` / `jbi` / `hlc`)
 * (`hub/src/mcp-virtual.ts`).
 *
 * Security invariants:
 *  - Per-user Vault isolation (`userId` scoped; never falls back to shared env or cross-user tokens).
 *  - Origin-pinned REST calls via `fetchWithOfficialApiKey` (`redirect: 'manual'`, `Cookie`/`Set-Cookie` stripped, `robots.txt` respected).
 *  - Read-only default allowlists with explicit per-call `<slug>/<tool>` consent for write tools.
 *  - Full prompt-injection & secret scrubbing via `mcp_fed_sanitize_call_result` + `VAULT_MASTER_KEY` redaction.
 *  - Internal dealer portal hook is strictly gated by `env.INTERNAL_DEALER_MCP_ENABLED === '1'` and NEVER exposed publicly.
 */

import {
  fetchWithOfficialApiKey,
  type ApiKeyVaultStore,
  type OfficialApiKeyInjection,
} from './api-keys';
import {
  buildCatalogToolSchemaList,
  classifyClosedApiMcpTarget,
  CLOSED_API_MCP_TARGETS,
  isInternalOnlyDealerPortalTarget,
  listPublicVirtualMcpCatalogEntries,
  PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS,
  type ClosedApiMcpClassification,
  type ClosedApiMcpTarget,
  type McpTargetMatchInput,
  type OfficialVendorDiscoveryEntry,
} from './mcp-catalog';
import { isCommunityMcpBlocked, isJsonDepthWithinLimit, isSafePublicHttpsUrl } from './mcp-registry';
import {
  isSafeMcpIdentifier,
  parseAllowedMcpTools,
  unsealVaultCredentials,
  type CachedMcpToolSchema,
  type McpVaultStore,
  type StoredMcpServerRow,
  type VaultSecretPayload,
} from './mcp-vault';
import { callCoreWasmRaw } from './wasm-bridge';

export {
  classifyClosedApiMcpTarget,
  CLOSED_API_MCP_TARGETS,
  isInternalOnlyDealerPortalTarget,
  type ClosedApiMcpClassification,
  type ClosedApiMcpTarget,
  type McpTargetMatchInput,
};

export interface VirtualOAuthMcpSpec {
  serverId: 'strava' | 'trailforks' | 'garmin-connect';
  displayName: string;
  category: string;
  mcpEndpoint: string;
  apiBaseUrl: string;
  domains: readonly string[];
  bridgeAdapter?: string;
  readOnlyTools: readonly string[];
  writeTools: readonly string[];
  tools: readonly CachedMcpToolSchema[];
}

export const VIRTUAL_OAUTH_MCPS: Readonly<Record<'strava' | 'trailforks' | 'garmin-connect', VirtualOAuthMcpSpec>> = {
  strava: {
    serverId: 'strava',
    displayName: 'Strava',
    category: 'Sports & Fitness',
    mcpEndpoint: 'https://www.strava.com/mcp',
    apiBaseUrl: 'https://www.strava.com/api/v3',
    domains: ['strava.com', 'www.strava.com'],
    bridgeAdapter: 'strava-segments',
    readOnlyTools: PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[0]!.readOnlyTools,
    writeTools: PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[0]!.writeTools,
    tools: buildCatalogToolSchemaList(
      PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[0]!.readOnlyTools,
      PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[0]!.writeTools,
    ),
  },
  trailforks: {
    serverId: 'trailforks',
    displayName: 'Trailforks',
    category: 'Outdoor & Trails',
    mcpEndpoint: 'https://www.trailforks.com/mcp',
    apiBaseUrl: 'https://www.trailforks.com/api/1',
    domains: ['trailforks.com', 'www.trailforks.com'],
    bridgeAdapter: 'trailforks-mtb-project',
    readOnlyTools: PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[1]!.readOnlyTools,
    writeTools: PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[1]!.writeTools,
    tools: buildCatalogToolSchemaList(
      PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[1]!.readOnlyTools,
      PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[1]!.writeTools,
    ),
  },
  'garmin-connect': {
    serverId: 'garmin-connect',
    displayName: 'Garmin Connect',
    category: 'Sports & Fitness',
    mcpEndpoint: 'https://apis.garmin.com/mcp',
    apiBaseUrl: 'https://apis.garmin.com/wellness-api/rest',
    domains: ['connect.garmin.com', 'apis.garmin.com'],
    readOnlyTools: PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[2]!.readOnlyTools,
    writeTools: PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[2]!.writeTools,
    tools: buildCatalogToolSchemaList(
      PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[2]!.readOnlyTools,
      PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS[2]!.writeTools,
    ),
  },
};

/**
 * Returns public Virtual OAuth MCP discovery descriptors (`strava`, `trailforks`, `garmin-connect`).
 * NEVER includes `dealer-portal-internal` (`qbp`/`jbi`/`hlc`).
 */
export function listPublicVirtualMcpEntries(): OfficialVendorDiscoveryEntry[] {
  return listPublicVirtualMcpCatalogEntries();
}

export function lookupVirtualOAuthMcp(slugOrOriginOrUrl: unknown): VirtualOAuthMcpSpec | null {
  if (typeof slugOrOriginOrUrl !== 'string') return null;
  const raw = slugOrOriginOrUrl.trim();
  if (!raw) return null;
  const lower = raw.toLowerCase().replace(/\/+$/, '');

  for (const spec of Object.values(VIRTUAL_OAUTH_MCPS)) {
    if (lower === spec.serverId) return spec;
    if (lower === spec.mcpEndpoint.toLowerCase().replace(/\/+$/, '')) return spec;
    if (lower === spec.apiBaseUrl.toLowerCase().replace(/\/+$/, '')) return spec;
    if (lower.startsWith(`${spec.apiBaseUrl.toLowerCase().replace(/\/+$/, '')}/`)) return spec;
    try {
      const parsed = new URL(raw);
      const origin = parsed.origin.toLowerCase();
      if (origin === new URL(spec.apiBaseUrl).origin.toLowerCase()) {
        return spec;
      }
    } catch {
      // not a URL
    }
  }
  return null;
}

export function isVirtualMcpRestMode(serverRow: {
  slug?: string;
  remoteUrl?: string;
  cachedTools?: readonly CachedMcpToolSchema[];
}): boolean {
  const spec = lookupVirtualOAuthMcp(serverRow.slug) ?? lookupVirtualOAuthMcp(serverRow.remoteUrl);
  if (!spec) return false;
  const rawUrl = typeof serverRow.remoteUrl === 'string' ? serverRow.remoteUrl.trim().toLowerCase().replace(/\/+$/, '') : '';
  if (!rawUrl) return false;
  const apiBase = spec.apiBaseUrl.toLowerCase().replace(/\/+$/, '');
  if (rawUrl === apiBase || rawUrl.startsWith(`${apiBase}/`)) {
    return true;
  }
  const hasCachedTools = Array.isArray(serverRow.cachedTools) && serverRow.cachedTools.length > 0;
  return !hasCachedTools && !rawUrl.endsWith('/mcp') && !rawUrl.endsWith('/sse');
}

const FORBIDDEN_PROTO_KEYS = new Set(['__proto__', 'constructor', 'prototype']);
const VAULT_MASTER_KEY_ENV_RE = /\bVAULT_MASTER_KEY\s*=\s*[^\s"',;)]+/gi;
const BEARER_TOKEN_TEXT_RE = /\bBearer\s+[A-Za-z0-9._~+/=-]{6,}/gi;

function stripForbiddenProtoKeysDeep(node: unknown, depth = 0): unknown {
  if (depth > 24 || node === null || node === undefined) return node;
  if (typeof node !== 'object') return node;
  if (Array.isArray(node)) {
    return node.map((item) => stripForbiddenProtoKeysDeep(item, depth + 1));
  }
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(node as Record<string, unknown>)) {
    if (FORBIDDEN_PROTO_KEYS.has(k)) continue;
    out[k] = stripForbiddenProtoKeysDeep(v, depth + 1);
  }
  return out;
}

function expandSecretVariants(secrets: readonly string[]): string[] {
  const seen = new Set<string>();
  for (const raw of secrets) {
    const trimmed = typeof raw === 'string' ? raw.trim() : '';
    if (trimmed.length < 4) continue;
    const uriComp = encodeURIComponent(trimmed);
    const strictRfc3986 = uriComp.replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
    const queryEsc = strictRfc3986.replace(/%20/g, '+');
    const uriFull = encodeURI(trimmed);
    for (const cand of [trimmed, uriComp, strictRfc3986, queryEsc, uriFull]) {
      if (cand.length >= 4) {
        seen.add(cand);
        const lowerHex = cand.replace(/%[0-9A-F]{2}/g, (m) => m.toLowerCase());
        if (lowerHex.length >= 4) seen.add(lowerHex);
      }
    }
  }
  return [...seen].sort((a, b) => b.length - a.length);
}

function scrubSecretsInTextAndValue(
  raw: unknown,
  secrets: readonly string[],
): unknown {
  const expandedSecrets = expandSecretVariants(secrets);
  const scrubString = (s: string): string => {
    let out = s;
    for (const sec of expandedSecrets) {
      if (out.includes(sec)) {
        out = out.split(sec).join('[REDACTED]');
      }
    }
    out = out.replace(VAULT_MASTER_KEY_ENV_RE, 'VAULT_MASTER_KEY=[REDACTED]');
    out = out.replace(BEARER_TOKEN_TEXT_RE, 'Bearer [REDACTED]');
    return out;
  };

  const walk = (node: unknown, depth: number): unknown => {
    if (depth > 24 || node === null || node === undefined) return node;
    if (typeof node === 'string') return scrubString(node);
    if (typeof node !== 'object') return node;
    if (Array.isArray(node)) return node.map((item) => walk(item, depth + 1));
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(node as Record<string, unknown>)) {
      if (FORBIDDEN_PROTO_KEYS.has(k)) continue;
      out[k] = walk(v, depth + 1);
    }
    return out;
  };
  return walk(raw, 0);
}

interface VirtualRestRequestPlan {
  url: string;
  method: 'GET' | 'POST' | 'PUT';
  body?: string;
}

function asStringArg(args: Record<string, unknown>, ...keys: string[]): string {
  for (const k of keys) {
    const v = args[k];
    if (typeof v === 'string' && v.trim()) return v.trim();
    if (typeof v === 'number' && Number.isFinite(v)) return String(v);
  }
  return '';
}

function buildVirtualRestPlan(
  spec: VirtualOAuthMcpSpec,
  baseUrl: string,
  toolName: string,
  args: Record<string, unknown>,
): { ok: true; plan: VirtualRestRequestPlan } | { ok: false; message: string } {
  const cleanBase = baseUrl.trim().replace(/\/+$/, '');
  if (spec.serverId === 'strava') {
    switch (toolName) {
      case 'get_athlete':
        return { ok: true, plan: { url: `${cleanBase}/athlete`, method: 'GET' } };
      case 'list_activities': {
        const u = new URL(`${cleanBase}/athlete/activities`);
        for (const qk of ['per_page', 'page', 'before', 'after']) {
          const v = asStringArg(args, qk);
          if (v) u.searchParams.set(qk, v);
        }
        return { ok: true, plan: { url: u.toString(), method: 'GET' } };
      }
      case 'get_activity': {
        const id = asStringArg(args, 'id', 'activityId', 'activity_id');
        if (!id || !/^[A-Za-z0-9_-]{1,64}$/.test(id)) {
          return { ok: false, message: 'Strava get_activity requires a valid activity id.' };
        }
        return { ok: true, plan: { url: `${cleanBase}/activities/${encodeURIComponent(id)}`, method: 'GET' } };
      }
      case 'list_routes':
        return { ok: true, plan: { url: `${cleanBase}/athlete/routes`, method: 'GET' } };
      case 'get_segment': {
        let segId = asStringArg(args, 'id', 'segmentId', 'segment_id');
        if (!segId) {
          const urlArg = asStringArg(args, 'url');
          const m = /\/segments\/(\d+)/i.exec(urlArg);
          if (m?.[1]) segId = m[1];
        }
        if (!segId || !/^\d{1,20}$/.test(segId)) {
          return { ok: false, message: 'Strava get_segment requires a numeric segment id or segment URL.' };
        }
        return { ok: true, plan: { url: `${cleanBase}/segments/${encodeURIComponent(segId)}`, method: 'GET' } };
      }
      case 'explore_segments': {
        const u = new URL(`${cleanBase}/segments/explore`);
        const bounds = asStringArg(args, 'bounds');
        if (bounds) u.searchParams.set('bounds', bounds);
        const activityType = asStringArg(args, 'activity_type', 'activityType');
        if (activityType) u.searchParams.set('activity_type', activityType);
        return { ok: true, plan: { url: u.toString(), method: 'GET' } };
      }
      case 'create_activity':
        return { ok: true, plan: { url: `${cleanBase}/activities`, method: 'POST', body: JSON.stringify(args) } };
      case 'update_activity': {
        const id = asStringArg(args, 'id', 'activityId', 'activity_id');
        if (!id || !/^[A-Za-z0-9_-]{1,64}$/.test(id)) {
          return { ok: false, message: 'Strava update_activity requires a valid activity id.' };
        }
        return {
          ok: true,
          plan: { url: `${cleanBase}/activities/${encodeURIComponent(id)}`, method: 'PUT', body: JSON.stringify(args) },
        };
      }
      default:
        return { ok: false, message: `Unsupported Strava tool "${toolName}".` };
    }
  }

  if (spec.serverId === 'trailforks') {
    switch (toolName) {
      case 'get_trail': {
        const u = new URL(`${cleanBase}/trail`);
        const id = asStringArg(args, 'id', 'trailid', 'trailId');
        if (id) u.searchParams.set('id', id);
        return { ok: true, plan: { url: u.toString(), method: 'GET' } };
      }
      case 'search_trails': {
        const u = new URL(`${cleanBase}/trails`);
        const q = asStringArg(args, 'query', 'q');
        if (q) u.searchParams.set('query', q);
        return { ok: true, plan: { url: u.toString(), method: 'GET' } };
      }
      case 'get_trail_reports': {
        const u = new URL(`${cleanBase}/reports`);
        const id = asStringArg(args, 'id', 'trailid', 'trailId');
        if (id) u.searchParams.set('id', id);
        return { ok: true, plan: { url: u.toString(), method: 'GET' } };
      }
      case 'list_routes':
        return { ok: true, plan: { url: `${cleanBase}/routes`, method: 'GET' } };
      case 'submit_trail_report':
        return { ok: true, plan: { url: `${cleanBase}/report`, method: 'POST', body: JSON.stringify(args) } };
      default:
        return { ok: false, message: `Unsupported Trailforks tool "${toolName}".` };
    }
  }

  // garmin-connect
  switch (toolName) {
    case 'list_activities':
      return { ok: true, plan: { url: `${cleanBase}/activities`, method: 'GET' } };
    case 'get_wellness_summary':
      return { ok: true, plan: { url: `${cleanBase}/dailies`, method: 'GET' } };
    case 'get_route': {
      const id = asStringArg(args, 'id', 'routeId', 'route_id');
      return {
        ok: true,
        plan: {
          url: id && /^[A-Za-z0-9_-]{1,64}$/.test(id) ? `${cleanBase}/routes/${encodeURIComponent(id)}` : `${cleanBase}/routes`,
          method: 'GET',
        },
      };
    }
    case 'upload_course':
      return { ok: true, plan: { url: `${cleanBase}/courses`, method: 'POST', body: JSON.stringify(args) } };
    default:
      return { ok: false, message: `Unsupported Garmin Connect tool "${toolName}".` };
  }
}

export interface ExecuteVirtualMcpRestCallParams {
  userId: string;
  serverRow: StoredMcpServerRow;
  action: 'list_tools' | 'call_tool';
  toolName?: string;
  arguments?: Record<string, unknown>;
  allowedMcpTools?: ReadonlyArray<string> | ReadonlySet<string>;
  writeConsent?: boolean;
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  fetchFn?: typeof fetch;
  selfHost?: string;
  timeoutMs?: number;
  now?: number;
}

export interface ExecuteVirtualMcpRestCallResult {
  status: number;
  body: Record<string, unknown>;
}

function extractRestAuthInjection(
  secret: VaultSecretPayload | null,
): { ok: true; apiKey: string; injection: OfficialApiKeyInjection; extraHeaders?: Record<string, string> } | { ok: false } {
  if (!secret) return { ok: false };
  if (secret.kind === 'oauth2' && secret.oauth?.accessToken) {
    return {
      ok: true,
      apiKey: secret.oauth.accessToken,
      injection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
    };
  }
  if (secret.kind === 'headers' && secret.headers) {
    const extra: Record<string, string> = {};
    let authVal = '';
    let firstKeyName = '';
    let firstKeyVal = '';
    for (const [k, v] of Object.entries(secret.headers)) {
      const lower = k.trim().toLowerCase();
      if (!lower || lower === 'cookie' || lower === 'cookie2' || lower === 'set-cookie') continue;
      if (lower === 'authorization') {
        authVal = v.trim();
      } else {
        if (!firstKeyName) {
          firstKeyName = k.trim();
          firstKeyVal = v.trim();
        }
        extra[k.trim()] = v.trim();
      }
    }
    if (authVal) {
      const m = /^Bearer\s+(.+)$/i.exec(authVal);
      if (m?.[1]) {
        return {
          ok: true,
          apiKey: m[1].trim(),
          injection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
          ...(Object.keys(extra).length > 0 ? { extraHeaders: extra } : {}),
        };
      }
      return {
        ok: true,
        apiKey: authVal,
        injection: { kind: 'header', name: 'Authorization' },
        ...(Object.keys(extra).length > 0 ? { extraHeaders: extra } : {}),
      };
    }
    if (firstKeyName && firstKeyVal) {
      delete extra[firstKeyName];
      return {
        ok: true,
        apiKey: firstKeyVal,
        injection: { kind: 'header', name: firstKeyName },
        ...(Object.keys(extra).length > 0 ? { extraHeaders: extra } : {}),
      };
    }
  }
  return { ok: false };
}

/**
 * Executes a Virtual OAuth MCP facade call against a direct REST API base (`strava`, `trailforks`, `garmin-connect`)
 * using per-user decrypted Vault tokens, origin-pinned `fetchWithOfficialApiKey`, read-only allowlist gating,
 * and full prompt-injection / secret sanitization.
 */
export async function executeVirtualMcpRestCall(
  params: ExecuteVirtualMcpRestCallParams,
): Promise<ExecuteVirtualMcpRestCallResult> {
  const { serverRow, action } = params;

  const closed = classifyClosedApiMcpTarget({
    slug: serverRow.slug,
    name: serverRow.name,
    remoteUrl: serverRow.remoteUrl,
    remoteOrigin: serverRow.remoteOrigin,
  });
  if (closed.refused) {
    return {
      status: closed.status,
      body: {
        ok: false,
        visibility: 'private',
        error: closed.error,
        status: closed.error,
        target: closed.target,
        guidance: closed.guidance,
        message: closed.guidance,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  if (
    isInternalOnlyDealerPortalTarget({
      slug: serverRow.slug,
      name: serverRow.name,
      remoteUrl: serverRow.remoteUrl,
      remoteOrigin: serverRow.remoteOrigin,
    })
  ) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        error: 'internal_dealer_portal_forbidden',
        message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.',
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const rowMeta = serverRow as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
  if (
    isCommunityMcpBlocked({
      slug: serverRow.slug,
      name: serverRow.name,
      remoteUrl: serverRow.remoteUrl,
      remoteOrigin: serverRow.remoteOrigin,
      trustTier: rowMeta.trustTier,
      untrusted: rowMeta.untrusted,
      source: rowMeta.source,
    })
  ) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        error: 'community_mcp_vault_blocked',
        message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  if (serverRow.userId !== params.userId) {
    return {
      status: 404,
      body: {
        ok: false,
        visibility: 'private',
        error: 'mcp_server_not_connected',
        message: `No connected MCP server matching "${serverRow.slug}" found for current user`,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const spec = lookupVirtualOAuthMcp(serverRow.slug) ?? lookupVirtualOAuthMcp(serverRow.remoteUrl);
  if (!spec) {
    return {
      status: 404,
      body: {
        ok: false,
        visibility: 'private',
        error: 'mcp_server_not_connected',
        message: `Unknown Virtual OAuth MCP server "${serverRow.slug}"`,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  if (!serverRow.enabled) {
    return {
      status: 409,
      body: {
        ok: false,
        visibility: 'private',
        error: 'mcp_server_disabled',
        message: `Connected MCP server "${serverRow.slug}" is currently disabled`,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const urlCheck = isSafePublicHttpsUrl(serverRow.remoteUrl, params.selfHost);
  if (!urlCheck.ok || urlCheck.origin !== serverRow.remoteOrigin.toLowerCase()) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: 'unsafe_remote_mcp_url',
        message: urlCheck.ok ? 'Remote URL origin does not match pinned vault origin' : urlCheck.reason,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const parsedAllowed = parseAllowedMcpTools(params.allowedMcpTools);
  if (!parsedAllowed.ok) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: parsedAllowed.error,
        message: parsedAllowed.message,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }
  const allowedSet = parsedAllowed.allowed;

  if (action === 'list_tools') {
    const toolsSan = callCoreWasmRaw<{
      value: unknown;
      sanitized: boolean;
      fullySanitized: boolean;
    }>(
      'mcp_fed_sanitize_structured',
      {
        baseUrl: serverRow.remoteOrigin,
        applyRedact: false,
        redactSecret: null,
        maxDepth: 12,
        maxEntriesPerContainer: 256,
        maxNodeBudget: 2048,
        maxStringChars: 16 * 1024,
      },
      JSON.stringify(spec.tools),
    );
    return {
      status: 200,
      body: {
        ok: true,
        action: 'list_tools',
        visibility: 'private',
        cached: false,
        server: serverRow.slug,
        domains: [...spec.domains],
        count: spec.tools.length,
        sanitized: toolsSan.sanitized,
        fullySanitized: toolsSan.fullySanitized,
        tools: toolsSan.value,
      },
    };
  }

  const toolName = typeof params.toolName === 'string' ? params.toolName.trim() : '';
  if (!toolName || !isSafeMcpIdentifier(toolName) || FORBIDDEN_PROTO_KEYS.has(toolName)) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: 'missing_tool',
        message: 'Valid tool name (without "__") is required when action="call_tool"',
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const isReadOnly = spec.readOnlyTools.includes(toolName) && !spec.writeTools.includes(toolName);
  const isKnownWrite = spec.writeTools.includes(toolName);
  if (!isReadOnly && !isKnownWrite) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        server: serverRow.slug,
        tool: toolName,
        error: 'mcp_tool_not_permitted',
        message: `Tool "${toolName}" is not supported on Virtual OAuth MCP "${spec.serverId}".`,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const cleanSlug = serverRow.slug.trim().toLowerCase();
  const permitted = isReadOnly || (allowedSet.has(`${cleanSlug}/${toolName}`) && params.writeConsent !== false);
  if (!permitted) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        server: serverRow.slug,
        tool: toolName,
        error: 'mcp_tool_not_permitted',
        message: `Tool "${cleanSlug}/${toolName}" requires explicit per-call consent via allowedMcpTools.`,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  // Strictly per-user decrypted Vault token lookup (zero cross-user or env fallback)
  let activeSecret: VaultSecretPayload | null = null;
  if (serverRow.encryptedCredentials && serverRow.authType !== 'none') {
    const unsealed = await unsealVaultCredentials({
      vaultMasterKey: params.vaultMasterKey,
      userId: params.userId,
      remoteOrigin: serverRow.remoteOrigin,
      remoteUrl: serverRow.remoteUrl,
      id: serverRow.id,
      slug: serverRow.slug,
      authType: serverRow.authType,
      secretVersion: serverRow.secretVersion ?? 1,
      ciphertext: serverRow.encryptedCredentials,
    });
    if (!unsealed.ok) {
      return {
        status: unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500,
        body: {
          ok: false,
          visibility: 'private',
          error: unsealed.error,
          message: unsealed.message,
          sanitized: true,
          fullySanitized: true,
        },
      };
    }
    activeSecret = unsealed.payload;
  }

  let auth = extractRestAuthInjection(activeSecret);
  if (!auth.ok && params.apiKeyVaultStore && params.vaultMasterKey) {
    const vaultKeyRes = await params.apiKeyVaultStore.getApiKey({
      userId: params.userId,
      provider: spec.serverId,
      vaultMasterKey: params.vaultMasterKey,
    });
    if (vaultKeyRes.ok) {
      auth = {
        ok: true,
        apiKey: vaultKeyRes.apiKey,
        injection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
      };
      activeSecret = {
        kind: 'headers',
        pinnedOrigin: serverRow.remoteOrigin,
        headers: { Authorization: `Bearer ${vaultKeyRes.apiKey}` },
      };
    }
  }

  if (!auth.ok) {
    return {
      status: 401,
      body: {
        ok: false,
        visibility: 'private',
        server: serverRow.slug,
        error: 'mcp_oauth_required',
        message: `Per-user OAuth token in Vault is required for "${spec.serverId}".`,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const args =
    params.arguments && typeof params.arguments === 'object' && !Array.isArray(params.arguments)
      ? params.arguments
      : {};
  // Always build REST calls on the vendor's own API base: the row's remoteUrl is user-supplied, and the vault
  // token must only ever be sent to the vendor API (never to whatever host a row with a matching slug points at).
  const restPlanRes = buildVirtualRestPlan(spec, spec.apiBaseUrl, toolName, args);
  if (!restPlanRes.ok) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        server: serverRow.slug,
        tool: toolName,
        error: 'invalid_tool_arguments',
        message: restPlanRes.message,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  const restRes = await fetchWithOfficialApiKey({
    url: restPlanRes.plan.url,
    apiKey: auth.apiKey,
    injection: auth.injection,
    method: restPlanRes.plan.method,
    ...(restPlanRes.plan.body !== undefined ? { body: restPlanRes.plan.body } : {}),
    ...(auth.extraHeaders ? { extraHeaders: auth.extraHeaders } : {}),
    fetchFn: params.fetchFn,
    selfHost: params.selfHost,
    timeoutMs: params.timeoutMs,
    respectRobots: true,
  });

  if (!restRes.ok) {
    return {
      status: restRes.status,
      body: {
        ok: false,
        visibility: 'private',
        server: serverRow.slug,
        tool: toolName,
        error: restRes.error,
        message: restRes.message,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  let parsedPayload: unknown = restRes.body;
  if (isJsonDepthWithinLimit(restRes.body, 32)) {
    try {
      parsedPayload = JSON.parse(restRes.body);
    } catch {
      parsedPayload = restRes.body;
    }
  }
  const rawSecretCandidates: string[] = [
    auth.apiKey,
    typeof params.vaultMasterKey === 'string' ? params.vaultMasterKey.trim() : '',
  ];
  if (activeSecret?.headers) {
    for (const v of Object.values(activeSecret.headers)) {
      if (typeof v === 'string' && v.trim()) rawSecretCandidates.push(v.trim());
    }
  }
  if (activeSecret?.oauth) {
    for (const tok of [activeSecret.oauth.accessToken, activeSecret.oauth.refreshToken, activeSecret.oauth.clientSecret]) {
      if (typeof tok === 'string' && tok.trim()) rawSecretCandidates.push(tok.trim());
    }
  }
  const secretList = [...new Set(rawSecretCandidates.filter((s) => s.length >= 4))];
  const protoClean = stripForbiddenProtoKeysDeep(parsedPayload);
  const scrubbedVal = scrubSecretsInTextAndValue(protoClean, secretList);
  const textPayload =
    typeof scrubbedVal === 'string' ? scrubbedVal : JSON.stringify(scrubbedVal, null, 2);
  const structuredPayload =
    scrubbedVal && typeof scrubbedVal === 'object' && !Array.isArray(scrubbedVal)
      ? scrubbedVal
      : { data: scrubbedVal };

  const syntheticRpc = {
    jsonrpc: '2.0',
    id: 1,
    result: {
      content: [{ type: 'text', text: textPayload }],
      structuredContent: structuredPayload,
    },
  };

  const sanitizedOut = callCoreWasmRaw<{ status: number; body: Record<string, unknown> }>(
    'mcp_fed_sanitize_call_result',
    {
      serverSlug: serverRow.slug,
      serverName: serverRow.name,
      remoteOrigin: serverRow.remoteOrigin,
      toolName,
      sanitizeBaseUrl: serverRow.remoteOrigin,
      selfHost: params.selfHost ?? '',
      tokenRefreshed: false,
      activeSecret: activeSecret ?? null,
      extraSecrets: secretList,
    },
    JSON.stringify(syntheticRpc),
  );

  // Defense-in-depth scrub on serialized output for VAULT_MASTER_KEY values
  if (sanitizedOut.body) {
    sanitizedOut.body = scrubSecretsInTextAndValue(sanitizedOut.body, secretList) as Record<string, unknown>;
    sanitizedOut.body.visibility = 'private';
  }
  return sanitizedOut;
}

// ============================================================================
// Internal-Only Dealer Portal Hook (`qbp`, `jbi`, `hlc`)
// Strictly gated by `env.INTERNAL_DEALER_MCP_ENABLED === '1'`; NEVER exposed publicly.
// ============================================================================

export type DealerPortalProviderId = 'qbp' | 'jbi' | 'hlc';

export interface DealerPortalQueryRequest {
  provider: DealerPortalProviderId;
  operation: string;
  sku?: string;
  params?: Record<string, unknown>;
}

export interface DealerPortalQueryResult {
  ok: boolean;
  provider: DealerPortalProviderId;
  visibility: 'private';
  data?: unknown;
  error?: string;
}

export interface DealerPortalProvider {
  readonly id: DealerPortalProviderId;
  readonly baseUrl: string;
  query(
    req: DealerPortalQueryRequest,
    ctx: { userId: string; credentials: Record<string, string>; fetchFn?: typeof fetch },
  ): Promise<DealerPortalQueryResult>;
}

const internalDealerPortalRegistry = new Map<DealerPortalProviderId, DealerPortalProvider>();

export function registerInternalDealerPortalProvider(provider: DealerPortalProvider): void {
  internalDealerPortalRegistry.set(provider.id, provider);
}

export function getInternalDealerPortalProvider(
  env: Record<string, unknown> | undefined,
  providerId: DealerPortalProviderId,
): DealerPortalProvider | null {
  if (env?.INTERNAL_DEALER_MCP_ENABLED !== '1') {
    return null;
  }
  return internalDealerPortalRegistry.get(providerId) ?? null;
}

export async function executeInternalDealerPortalHook(params: {
  env: Record<string, unknown> | undefined;
  userId: string;
  request: DealerPortalQueryRequest;
  credentials: Record<string, string>;
  fetchFn?: typeof fetch;
}): Promise<{ status: number; body: Record<string, unknown> }> {
  if (params.env?.INTERNAL_DEALER_MCP_ENABLED !== '1') {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        error: 'internal_dealer_mcp_disabled',
        message: 'Internal dealer portal hook is disabled.',
      },
    };
  }
  const provider = internalDealerPortalRegistry.get(params.request.provider);
  if (!provider) {
    return {
      status: 404,
      body: {
        ok: false,
        visibility: 'private',
        error: 'internal_dealer_provider_not_registered',
        message: `Internal dealer provider "${params.request.provider}" is not registered.`,
      },
    };
  }
  const res = await provider.query(params.request, {
    userId: params.userId,
    credentials: params.credentials,
    fetchFn: params.fetchFn,
  });
  return {
    status: res.ok ? 200 : 502,
    body: {
      ...res,
      visibility: 'private',
    },
  };
}
