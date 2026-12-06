/**
 * Federated "One MCP" Execution Engine & Domain-First Router (`hub/src/mcp-federation.ts`).
 *
 * Thin Cloudflare `safe-fetch` / concurrency / OAuth-refresh orchestrator delegating all untrusted envelope
 * construction, Markdown/HTML/link/prompt-injection scrubbing, bounded recursive JSON sanitization, JSON Schema
 * allowlist rebuilding, SSE JSON-RPC matching, and domain routing to Go WASM (`internal/mcpfed`).
 */

import {
  classifyClosedApiMcpTarget,
  evaluateVendorMcpToolPolicy,
  filterVendorListedTools,
  isInternalOnlyDealerPortalTarget,
  lookupOfficialVendorMcp,
} from './mcp-catalog';
import { isCommunityMcpBlocked, isJsonDepthWithinLimit, isSafePublicHttpsUrl } from './mcp-registry';
import {
  buildMaskedAuthSummary,
  filterSafeCachedMcpTools,
  isCachedMcpToolPermitted,
  isSafeMcpIdentifier,
  isValidMcpConnectorSlug,
  parseAllowedMcpTools,
  sealVaultCredentials,
  toPublicMcpServerSummary,
  unsealVaultCredentials,
  type CachedMcpToolSchema,
  type McpVaultStore,
  type PublicMcpServerSummary,
  type StoredMcpServerRow,
  type VaultSecretPayload,
} from './mcp-vault';
import { executeVirtualMcpRestCall, isVirtualMcpRestMode, lookupVirtualOAuthMcp } from './mcp-virtual';
import {
  listCallableServersForCaller,
  listSharedServersFor,
  resolveMcpServerForCaller,
  type AccessPolicyStore,
} from './access-policy';
import { getActiveCallerAuthContext } from './oauth';
import { getActiveRequestTracer, sanitizeUrlForSpan, type RequestTracer } from './otel';
import { type ApiKeyVaultStore } from './api-keys';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

export const MAX_REMOTE_MCP_RESPONSE_BYTES = 4 * 1024 * 1024;
export const MAX_MCP_CONTENT_BLOCKS = 64;
export const MAX_MCP_BLOCK_TEXT_CHARS = 64 * 1024;
export const MAX_MCP_LINK_LABEL_CHARS = 512;
export const MAX_MCP_LINK_TARGET_CHARS = 2048;
export const MAX_MCP_TOOL_SCHEMA_BYTES = 16 * 1024;
/** Absolute raw tools/list pre-check ceiling; Go applies the per-origin limit (16 KiB except first-party presets). */
const MAX_FIRST_PARTY_MCP_TOOL_SCHEMA_BYTES = 128 * 1024;
export const REMOTE_MCP_TIMEOUT_MS = 25_000;
export const MAX_CONCURRENT_MCP_CALLS_PER_USER = 8;
export const MAX_STRUCTURED_SANITIZE_DEPTH = 12;
export const MAX_STRUCTURED_CONTAINER_ENTRIES = 256;
export const MAX_STRUCTURED_NODE_BUDGET = 2_048;
export const MAX_STRUCTURED_STRING_CHARS = 16 * 1024;
export const MAX_MCP_RPC_ERROR_DATA_BYTES = 4 * 1024;
export const MAX_MCP_RPC_ERROR_DATA_DEPTH = 4;
export const MAX_MCP_RPC_ERROR_DATA_ENTRIES = 16;
export const MAX_MCP_RPC_ERROR_DATA_NODES = 64;
export const MAX_MCP_RPC_ERROR_DATA_STRING_CHARS = 512;

const MAX_OAUTH_REFRESH_BYTES = 256 * 1024;
const OAUTH_REFRESH_TIMEOUT_MS = 15_000;
const DOWNSTREAM_PROTOCOL_VERSION = '2025-03-26';
const FORBIDDEN_PROTO_KEYS = new Set(['__proto__', 'constructor', 'prototype']);
const MAX_FEDERATED_CALL_CACHE_ENTRIES = 256;
const FEDERATED_CALL_CACHE_TTL_MS = 60_000;

interface FederatedCallCacheEntry {
  epoch: number;
  userId: string;
  serverSlug: string;
  toolName: string;
  expiresAt: number;
  output: QueryMcpCallOutput;
}

const activeFederatedCallsByUser = new Map<string, number>();
const federatedMcpCallCachesByStore = new WeakMap<object, Map<string, FederatedCallCacheEntry>>();
let federatedMcpCallCacheEpoch = 1;

export function resetFederatedMcpCallCacheForTests(): void {
  federatedMcpCallCacheEpoch++;
}

function getStoreCallCache(vaultStore: McpVaultStore): Map<string, FederatedCallCacheEntry> {
  const scopeKey = vaultStore.cacheScope ?? vaultStore;
  let map = federatedMcpCallCachesByStore.get(scopeKey);
  if (!map) {
    map = new Map<string, FederatedCallCacheEntry>();
    federatedMcpCallCachesByStore.set(scopeKey, map);
  }
  return map;
}

function buildExtraSecrets(vaultMasterKey?: string): string[] {
  if (typeof vaultMasterKey !== 'string') return [];
  const trimmed = vaultMasterKey.trim();
  return trimmed ? [trimmed] : [];
}

function redactExtraSecretsText(raw: string, secret: VaultSecretPayload | null | undefined, extraSecrets: readonly string[]): string {
  if (!raw) return raw;
  let out = raw;
  if (extraSecrets.length > 0 || secret) {
    try {
      out = callCoreWasmRaw<{ out: string }>(
        'mcp_fed_redact_secrets_extra',
        { secret: secret ?? null, extraSecrets },
        out,
      ).out;
    } catch {
      for (const s of extraSecrets) {
        if (!s) continue;
        const enc = encodeURIComponent(s);
        const qEsc = enc.replace(/%20/g, '+');
        for (const v of [s, enc, qEsc]) {
          if (v && out.includes(v)) out = out.split(v).join('[redacted-secret]');
        }
      }
      out = out.replace(/\bVAULT_MASTER_KEY\s*=\s*[^\s"'`,;)}\]]+/gi, 'VAULT_MASTER_KEY=[redacted-secret]');
    }
  }
  return out;
}

function stripProtoKeysFromUnknown(node: unknown, depth = 0): unknown {
  if (depth > MAX_STRUCTURED_SANITIZE_DEPTH || !node || typeof node !== 'object') return node;
  if (Array.isArray(node)) return node.map((item) => stripProtoKeysFromUnknown(item, depth + 1));
  const out: Record<string, unknown> = Object.create(null) as Record<string, unknown>;
  for (const [k, v] of Object.entries(node as Record<string, unknown>)) {
    if (FORBIDDEN_PROTO_KEYS.has(k)) continue;
    out[k] = stripProtoKeysFromUnknown(v, depth + 1);
  }
  return out;
}

function scrubProtoKeysInJsonText(text: string): string {
  if (!text) return text;
  if (!/(?:__proto__|constructor|prototype)/i.test(text)) return text;
  const trimmed = text.trim();
  if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
    try {
      const parsed = JSON.parse(trimmed) as unknown;
      if (parsed && typeof parsed === 'object') {
        return JSON.stringify(stripProtoKeysFromUnknown(parsed));
      }
    } catch {
      // fall through to key-pattern scrub
    }
  }
  return text.replace(/(['"])(?:__proto__|constructor|prototype)\1\s*:/gi, '"[redacted-proto-key]":');
}

function postScrubCallOutput(
  out: QueryMcpCallOutput,
  extraSecrets: readonly string[],
  secret?: VaultSecretPayload | null,
): QueryMcpCallOutput {
  if (!out || !out.body || typeof out.body !== 'object') return out;
  const body: Record<string, unknown> = { ...out.body, visibility: 'private' as const };
  if (typeof body.message === 'string') {
    body.message = redactExtraSecretsText(body.message, secret, extraSecrets);
  }
  if (typeof body.markdown === 'string') {
    body.markdown = scrubProtoKeysInJsonText(redactExtraSecretsText(body.markdown, secret, extraSecrets));
  }
  if (Array.isArray(body.content)) {
    body.content = body.content.map((block: unknown) => {
      if (!block || typeof block !== 'object') return block;
      const b = { ...(block as Record<string, unknown>) };
      if (typeof b.text === 'string') {
        b.text = scrubProtoKeysInJsonText(redactExtraSecretsText(b.text, secret, extraSecrets));
      }
      return b;
    });
  }
  if (body.structuredContent !== undefined) {
    const cleaned = stripProtoKeysFromUnknown(body.structuredContent);
    if (extraSecrets.length > 0 && cleaned && typeof cleaned === 'object') {
      try {
        const redactedJson = redactExtraSecretsText(JSON.stringify(cleaned), secret, extraSecrets);
        body.structuredContent = stripProtoKeysFromUnknown(JSON.parse(redactedJson));
      } catch {
        body.structuredContent = cleaned;
      }
    } else {
      body.structuredContent = cleaned;
    }
  }
  return { status: out.status, body };
}

async function computeFederatedCallCacheKeyHash(params: {
  userId: string;
  serverSlug: string;
  toolName: string;
  arguments: Record<string, unknown>;
}): Promise<string | null> {
  try {
    const canon = callCoreWasm<{
      ok: boolean;
      key?: { preimage: string };
    }>('mcp_fed_canonical_cache_key', {
      userId: params.userId,
      serverSlug: params.serverSlug,
      toolName: params.toolName,
      arguments: params.arguments,
    });
    if (!canon.ok || !canon.key?.preimage) return null;
    const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(canon.key.preimage));
    const bytes = new Uint8Array(digest);
    let hex = '';
    for (let i = 0; i < bytes.length; i++) {
      hex += bytes[i]!.toString(16).padStart(2, '0');
    }
    return hex;
  } catch {
    return null;
  }
}

function getFederatedCachedResult(
  vaultStore: McpVaultStore,
  cacheKey: string,
  userId: string,
  now: number,
): QueryMcpCallOutput | null {
  const storeCache = getStoreCallCache(vaultStore);
  const hit = storeCache.get(cacheKey);
  if (!hit) return null;
  if (hit.epoch !== federatedMcpCallCacheEpoch || hit.expiresAt <= now || hit.userId !== userId) {
    if (hit.epoch !== federatedMcpCallCacheEpoch || hit.expiresAt <= now) storeCache.delete(cacheKey);
    return null;
  }
  return {
    status: hit.output.status,
    body: {
      ...hit.output.body,
      cached: true,
      visibility: 'private',
    },
  };
}

function setFederatedCachedResult(
  vaultStore: McpVaultStore,
  cacheKey: string,
  entry: Omit<FederatedCallCacheEntry, 'expiresAt' | 'epoch'>,
  now: number,
): void {
  const storeCache = getStoreCallCache(vaultStore);
  if (storeCache.size >= MAX_FEDERATED_CALL_CACHE_ENTRIES) {
    const oldest = storeCache.keys().next().value;
    if (oldest !== undefined) storeCache.delete(oldest);
  }
  storeCache.set(cacheKey, {
    ...entry,
    epoch: federatedMcpCallCacheEpoch,
    expiresAt: now + FEDERATED_CALL_CACHE_TTL_MS,
  });
}

export function neutralizeUntrustedMcpBoundaryTags(input: string): string {
  if (!input || !/untrusted_/i.test(input)) return input;
  return callCoreWasm<{ out: string }>('mcp_fed_neutralize_boundary_tags', { input }).out;
}

export function formatFenceSafeUntrustedMcpEnvelope(params: {
  tag?: 'untrusted_mcp_output' | 'untrusted_mcp_tool_output';
  attributes?: Record<string, string | undefined>;
  content: string;
  maxChars?: number;
}): string {
  return callCoreWasm<{ out: string }>('mcp_fed_format_envelope', {
    tag: params.tag ?? 'untrusted_mcp_output',
    attributes: params.attributes ?? {},
    content: params.content ?? '',
    maxChars: typeof params.maxChars === 'number' && params.maxChars > 0 ? params.maxChars : 0,
  }).out;
}

export function sanitizeMcpMarkdownOutput(
  rawMarkdown: string,
  baseUrl?: string,
  maxChars = MAX_REMOTE_MCP_RESPONSE_BYTES,
): string {
  if (!rawMarkdown) return '';
  return callCoreWasmRaw<{ out: string }>(
    'mcp_fed_sanitize_markdown',
    { baseUrl: baseUrl ?? '', maxChars },
    rawMarkdown,
  ).out;
}

export interface SanitizedTextResult {
  text: string;
  detected: boolean;
  scrubbed: boolean;
  triggers: string[];
}

export function sanitizeRemoteMcpText(raw: string, maxChars = MAX_REMOTE_MCP_RESPONSE_BYTES): SanitizedTextResult {
  if (!raw) return { text: '', detected: false, scrubbed: false, triggers: [] };
  return callCoreWasmRaw<SanitizedTextResult>('mcp_fed_sanitize_remote_text', { maxChars }, raw);
}

/**
 * Early-aborting O(maxBytes) JSON serializer + Go WASM size estimator with cycle detection.
 */
export function measureJsonSizeCapped(rawValue: unknown, maxBytes: number): number {
  let acc = 0;
  const seen = new WeakSet<object>();
  const chunks: string[] = [];

  const emit = (node: unknown): void => {
    if (acc > maxBytes) return;
    if (node === null || node === undefined) {
      acc += 4;
      chunks.push('null');
      return;
    }
    const t = typeof node;
    if (t === 'boolean') {
      const s = (node as boolean) ? 'true' : 'false';
      acc += s.length;
      chunks.push(s);
      return;
    }
    if (t === 'number') {
      const s = Number.isFinite(node as number) ? String(node) : 'null';
      acc += String(node).length;
      chunks.push(s);
      return;
    }
    if (t === 'bigint') {
      const s = String(node);
      acc += s.length;
      chunks.push(JSON.stringify({ '\u0000ef_bigint': s }));
      return;
    }
    if (t === 'string') {
      acc += (node as string).length + 2;
      if (acc > maxBytes) return;
      chunks.push(JSON.stringify(node));
      return;
    }
    if (t !== 'object') {
      acc += 4;
      chunks.push('null');
      return;
    }
    const obj = node as object;
    if (seen.has(obj)) {
      acc = maxBytes + 1;
      return;
    }
    seen.add(obj);
    try {
      if (Array.isArray(obj)) {
        acc += 2;
        chunks.push('[');
        for (let i = 0; i < obj.length; i++) {
          if (i > 0) {
            acc += 1;
            chunks.push(',');
          }
          emit(obj[i]);
          if (acc > maxBytes) return;
        }
        chunks.push(']');
        return;
      }
      acc += 2;
      chunks.push('{');
      let first = true;
      for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
        if (!first) {
          acc += 1;
          chunks.push(',');
        }
        first = false;
        acc += k.length + 3;
        if (acc > maxBytes) return;
        chunks.push(JSON.stringify(k), ':');
        emit(v);
        if (acc > maxBytes) return;
      }
      chunks.push('}');
    } finally {
      seen.delete(obj);
    }
  };

  emit(rawValue);
  if (acc > maxBytes) return acc;
  return callCoreWasmRaw<{ size: number }>('mcp_fed_measure_json_size', { maxBytes }, chunks.join('')).size;
}

export interface SanitizedConnectorTextResult {
  text: string;
  sanitized: boolean;
  fullySanitized: boolean;
  truncated: boolean;
  detected: boolean;
  scrubbed: boolean;
  triggers: string[];
}

export interface SanitizedConnectorStructuredResult {
  value: unknown;
  sanitized: boolean;
  fullySanitized: boolean;
  truncated: boolean;
  detected: boolean;
  scrubbed: boolean;
  triggers: string[];
}

export function sanitizeConnectorText(
  raw: string,
  maxChars = MAX_STRUCTURED_STRING_CHARS,
  baseUrl?: string,
  redactSecret?: VaultSecretPayload | null,
): SanitizedConnectorTextResult {
  if (typeof raw !== 'string') {
    return { text: '', sanitized: false, fullySanitized: false, truncated: false, detected: false, scrubbed: false, triggers: [] };
  }
  if (!raw) {
    return { text: '', sanitized: true, fullySanitized: true, truncated: false, detected: false, scrubbed: false, triggers: [] };
  }
  if (!Number.isFinite(maxChars) || maxChars <= 0) {
    return { text: '', sanitized: false, fullySanitized: false, truncated: true, detected: false, scrubbed: false, triggers: [] };
  }
  try {
    return callCoreWasmRaw<SanitizedConnectorTextResult>(
      'mcp_fed_sanitize_connector_text',
      {
        maxChars: Math.floor(maxChars),
        baseUrl: baseUrl ?? '',
        applyRedact: redactSecret !== undefined,
        redactSecret: redactSecret ?? null,
      },
      raw,
    );
  } catch {
    return {
      text: '[sanitization_failed]',
      sanitized: false,
      fullySanitized: false,
      truncated: true,
      detected: false,
      scrubbed: true,
      triggers: [],
    };
  }
}

function serializeWithSentinelsForWasm(rawValue: unknown): string {
  const replacer = (_k: string, v: unknown): unknown => {
    if (typeof v === 'function' || typeof v === 'symbol') return { '\u0000ef_nonjson': 1 };
    if (typeof v === 'bigint') return { '\u0000ef_bigint': String(v) };
    return v;
  };
  try {
    return JSON.stringify(rawValue, replacer) ?? 'null';
  } catch {
    const ancestors = new WeakSet<object>();
    const breakCycles = (node: unknown): unknown => {
      if (typeof node === 'function' || typeof node === 'symbol') return { '\u0000ef_nonjson': 1 };
      if (typeof node === 'bigint') return { '\u0000ef_bigint': String(node) };
      if (!node || typeof node !== 'object') return node;
      if (ancestors.has(node)) return { '\u0000ef_cycle': 1 };
      ancestors.add(node);
      try {
        if (Array.isArray(node)) return node.map(breakCycles);
        const out: Record<string, unknown> = Object.create(null) as Record<string, unknown>;
        for (const [k, v] of Object.entries(node as Record<string, unknown>)) {
          out[k] = breakCycles(v);
        }
        return out;
      } finally {
        ancestors.delete(node);
      }
    };
    return JSON.stringify(breakCycles(rawValue)) ?? 'null';
  }
}

export function sanitizeConnectorStructuredValue(
  rawValue: unknown,
  opts?: {
    baseUrl?: string;
    redactSecret?: VaultSecretPayload | null;
    maxDepth?: number;
    maxEntriesPerContainer?: number;
    maxNodeBudget?: number;
    maxStringChars?: number;
    maxTotalChars?: number;
  },
): SanitizedConnectorStructuredResult {
  if (rawValue === undefined) {
    return {
      value: undefined,
      sanitized: true,
      fullySanitized: true,
      truncated: false,
      detected: false,
      scrubbed: false,
      triggers: [],
    };
  }
  const serialized = serializeWithSentinelsForWasm(rawValue);
  return callCoreWasmRaw<SanitizedConnectorStructuredResult>(
    'mcp_fed_sanitize_structured',
    {
      baseUrl: opts?.baseUrl ?? '',
      applyRedact: opts?.redactSecret !== undefined,
      redactSecret: opts?.redactSecret ?? null,
      maxDepth: opts?.maxDepth ?? MAX_STRUCTURED_SANITIZE_DEPTH,
      maxEntriesPerContainer: opts?.maxEntriesPerContainer ?? MAX_STRUCTURED_CONTAINER_ENTRIES,
      maxNodeBudget: opts?.maxNodeBudget ?? MAX_STRUCTURED_NODE_BUDGET,
      maxStringChars: opts?.maxStringChars ?? MAX_STRUCTURED_STRING_CHARS,
      ...(opts?.maxTotalChars !== undefined ? { maxTotalChars: opts.maxTotalChars } : {}),
    },
    serialized,
  );
}

export function rebuildSafeMcpInputSchema(
  rawNode: unknown,
  depth = 0,
): { schema: Record<string, unknown>; scrubbed: boolean } {
  return callCoreWasm<{ schema: Record<string, unknown>; scrubbed: boolean }>('mcp_fed_rebuild_schema', {
    rawNode: rawNode && typeof rawNode === 'object' && !Array.isArray(rawNode) ? rawNode : null,
    depth,
  });
}

export function sanitizeRemoteMcpToolDefs(
  rawTools: unknown,
  /** Pinned remote origin; verified first-party preset origins (Go `IsFirstPartyMCPOrigin`) get a 128 KiB ceiling. */
  origin?: string,
): {
  tools: CachedMcpToolSchema[];
  promptInjectionScrubbed: boolean;
  oversizedRejected?: boolean;
} {
  if (!Array.isArray(rawTools)) return { tools: [], promptInjectionScrubbed: false };
  let serialized: string;
  try {
    serialized = JSON.stringify(rawTools);
  } catch {
    return { tools: [], promptInjectionScrubbed: false, oversizedRejected: true };
  }
  if (serialized.length > (origin ? MAX_FIRST_PARTY_MCP_TOOL_SCHEMA_BYTES : MAX_MCP_TOOL_SCHEMA_BYTES)) {
    return { tools: [], promptInjectionScrubbed: false, oversizedRejected: true };
  }
  return callCoreWasmRaw<{
    tools: CachedMcpToolSchema[];
    promptInjectionScrubbed: boolean;
    oversizedRejected?: boolean;
  }>('mcp_fed_sanitize_tool_defs', origin ? { origin } : {}, serialized);
}

async function readBoundedBytes(
  resp: Response,
  maxBytes: number,
): Promise<{ ok: true; text: string; byteLength: number } | { ok: false; error: 'too_large' | 'read_error' }> {
  const cl = resp.headers.get('content-length');
  if (cl !== null && cl.trim() !== '') {
    const n = Number(cl);
    if (!Number.isFinite(n) || n < 0 || n > maxBytes) {
      await resp.body?.cancel().catch(() => undefined);
      return { ok: false, error: 'too_large' };
    }
  }
  if (!resp.body) return { ok: true, text: '', byteLength: 0 };
  const reader = resp.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        total += value.byteLength;
        if (total > maxBytes) {
          await reader.cancel('downstream MCP response exceeded 4 MiB').catch(() => undefined);
          return { ok: false, error: 'too_large' };
        }
        chunks.push(value);
      }
    }
  } catch {
    await reader.cancel().catch(() => undefined);
    return { ok: false, error: 'read_error' };
  } finally {
    reader.releaseLock();
  }
  const merged = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    merged.set(c, off);
    off += c.byteLength;
  }
  return {
    ok: true,
    text: new TextDecoder('utf-8', { fatal: false }).decode(merged),
    byteLength: total,
  };
}

export function parseSseJsonRpcResponse(
  sseText: string,
  expectedId?: string | number,
): Record<string, unknown> | null {
  if (!sseText) return null;
  return callCoreWasmRaw<{ rpc: Record<string, unknown> | null }>(
    'mcp_fed_parse_sse_rpc',
    expectedId !== undefined ? { expectedId } : {},
    sseText,
  ).rpc;
}

async function refreshDownstreamOAuthIfNeeded(params: {
  server: StoredMcpServerRow;
  secret: VaultSecretPayload;
  forceRefresh?: boolean;
  vaultMasterKey: string | undefined;
  vaultStore: McpVaultStore;
  fetchFn: typeof fetch;
  selfHost?: string;
  now?: number;
  deadlineAt?: number;
  tracer?: RequestTracer | null;
}): Promise<{ ok: true; secret: VaultSecretPayload; refreshed: boolean } | { ok: false; error: string }> {
  const { server, secret, forceRefresh = false } = params;
  const serverMeta = server as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
  if (
    isCommunityMcpBlocked({
      slug: server.slug,
      name: server.name,
      remoteUrl: server.remoteUrl,
      remoteOrigin: server.remoteOrigin,
      trustTier: serverMeta.trustTier,
      untrusted: serverMeta.untrusted,
      source: serverMeta.source,
    })
  ) {
    return { ok: false, error: 'Community directory MCP servers are blocked from OAuth refresh' };
  }
  const closedPre = classifyClosedApiMcpTarget({
    slug: server.slug,
    name: server.name,
    remoteUrl: server.remoteUrl,
    remoteOrigin: server.remoteOrigin,
  });
  if (closedPre.refused) {
    return { ok: false, error: closedPre.guidance };
  }
  if (
    isInternalOnlyDealerPortalTarget({
      slug: server.slug,
      name: server.name,
      remoteUrl: server.remoteUrl,
      remoteOrigin: server.remoteOrigin,
    })
  ) {
    return { ok: false, error: 'Internal dealer portal MCP hooks cannot be accessed via federated refresh' };
  }
  if (secret.kind !== 'oauth2' || !secret.oauth) {
    return { ok: true, secret, refreshed: false };
  }
  const now = params.now ?? Date.now();
  const isExpiringSoon = typeof secret.oauth.expiresAt === 'number' && secret.oauth.expiresAt <= now + 60_000;
  if (!forceRefresh && !isExpiringSoon) {
    return { ok: true, secret, refreshed: false };
  }
  if (!secret.oauth.refreshToken) {
    return forceRefresh
      ? { ok: false, error: 'Downstream OAuth access token expired and no refresh_token is available' }
      : { ok: true, secret, refreshed: false };
  }

  const tracer = getActiveRequestTracer(params.tracer ?? undefined);
  const runRefresh = async (): Promise<{ ok: true; secret: VaultSecretPayload; refreshed: boolean } | { ok: false; error: string }> => {
    const epCheck = callCoreWasm<{ ok: boolean; normalizedUrl?: string; message?: string }>(
      'mcp_vault_oauth_validate_token_ep',
      {
        tokenEndpoint: secret.oauth!.tokenEndpoint,
        expectedIssuer: secret.oauth!.issuer ?? '',
        confirmedAuthOrigin: secret.oauth!.confirmedAuthOrigin ?? '',
        remoteOrigin: server.remoteOrigin,
        selfHost: params.selfHost ?? '',
      },
    );
    if (!epCheck.ok || !epCheck.normalizedUrl) {
      return { ok: false, error: `Unsafe OAuth token_endpoint: ${epCheck.message ?? 'origin mismatch'}` };
    }

    const form = new URLSearchParams({
      grant_type: 'refresh_token',
      refresh_token: secret.oauth!.refreshToken!,
      client_id: secret.oauth!.clientId,
    });
    if (secret.oauth!.clientSecret) form.set('client_secret', secret.oauth!.clientSecret);
    if (secret.oauth!.resource) form.set('resource', secret.oauth!.resource);

    const remBudgetMs = params.deadlineAt !== undefined ? params.deadlineAt - Date.now() : OAUTH_REFRESH_TIMEOUT_MS;
    if (remBudgetMs <= 50) {
      return { ok: false, error: 'Downstream OAuth refresh timed out (exchange budget exhausted)' };
    }

    let resp: Response;
    const fetchFn = params.fetchFn;
    try {
      resp = await fetchFn(epCheck.normalizedUrl, {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded', accept: 'application/json' },
        body: form.toString(),
        redirect: 'manual',
        signal: AbortSignal.timeout(Math.min(OAUTH_REFRESH_TIMEOUT_MS, Math.max(250, remBudgetMs))),
      });
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : 'OAuth token refresh network error' };
    }

    if (resp.status >= 300 && resp.status < 400) {
      await resp.body?.cancel().catch(() => undefined);
      return { ok: false, error: `Blocked redirect HTTP ${resp.status} during OAuth token refresh` };
    }

    const bodyRead = await readBoundedBytes(resp, MAX_OAUTH_REFRESH_BYTES);
    if (!bodyRead.ok || resp.status !== 200) {
      return { ok: false, error: `Downstream OAuth refresh failed (HTTP ${resp.status})` };
    }
    if (!isJsonDepthWithinLimit(bodyRead.text, 32)) {
      return { ok: false, error: 'Malformed JSON nesting from downstream OAuth token refresh' };
    }

    let parsedTokenJson: unknown;
    try {
      parsedTokenJson = JSON.parse(bodyRead.text);
    } catch {
      return { ok: false, error: 'Malformed JSON from downstream OAuth token refresh' };
    }
    if (!parsedTokenJson || typeof parsedTokenJson !== 'object' || Array.isArray(parsedTokenJson)) {
      return { ok: false, error: 'Malformed JSON object from downstream OAuth token refresh' };
    }
    const tokenJson = parsedTokenJson as Record<string, unknown>;

    const nextAccess = typeof tokenJson.access_token === 'string' ? tokenJson.access_token.trim() : '';
    if (!nextAccess || /[\x00-\x08\x0a-\x1f\x7f]/.test(nextAccess)) {
      return { ok: false, error: 'Downstream OAuth refresh response missing valid access_token' };
    }
    const nextRefresh =
      typeof tokenJson.refresh_token === 'string' &&
      tokenJson.refresh_token.trim() &&
      !/[\x00-\x08\x0a-\x1f\x7f]/.test(tokenJson.refresh_token)
        ? tokenJson.refresh_token.trim()
        : secret.oauth!.refreshToken;
    const expiresIn = Number(tokenJson.expires_in);
    const nextExpiresAt =
      Number.isFinite(expiresIn) && expiresIn > 0 ? now + Math.floor(expiresIn * 1_000) : secret.oauth!.expiresAt;

    const updatedSecret: VaultSecretPayload = {
      kind: 'oauth2',
      pinnedOrigin: server.remoteOrigin,
      pinnedUrl: server.remoteUrl,
      oauth: {
        ...secret.oauth!,
        accessToken: nextAccess,
        ...(nextRefresh ? { refreshToken: nextRefresh } : {}),
        ...(nextExpiresAt ? { expiresAt: nextExpiresAt } : {}),
      },
    };

    const reSealed = await sealVaultCredentials({
      vaultMasterKey: params.vaultMasterKey,
      userId: server.userId,
      remoteOrigin: server.remoteOrigin,
      id: server.id,
      slug: server.slug,
      authType: server.authType,
      payload: updatedSecret,
    });
    if (reSealed.ok) {
      const latestServer = (await params.vaultStore.getServer(server.userId, server.id)) ?? server;
      await params.vaultStore.upsertServer({
        ...latestServer,
        encryptedCredentials: reSealed.ciphertext,
        secretVersion: reSealed.secretVersion,
        authSummary: buildMaskedAuthSummary(updatedSecret),
        updatedAt: now,
      });
    }

    return { ok: true, secret: updatedSecret, refreshed: true };
  };

  if (!tracer) return runRefresh();
  return tracer.withSpan(
    'edgefetch.mcp.oauth_refresh',
    {
      attributes: {
        'mcp.server': server.slug,
        'mcp.force_refresh': forceRefresh,
        'url.full': sanitizeUrlForSpan(server.remoteOrigin),
      },
    },
    async (span) => {
      const res = await runRefresh();
      span.setAttributes({
        'mcp.oauth_refreshed': res.ok ? res.refreshed : false,
        'mcp.error': res.ok ? false : true,
      });
      return res;
    },
  );
}

interface ExchangeBudgetState {
  deadlineAt: number;
  remainingBytes: number;
}

interface LegacySseSession {
  postEndpoint: string;
  reader: ReadableStreamDefaultReader<Uint8Array> | null;
  decoder: TextDecoder;
  buffer: string;
  closed: boolean;
  close: () => Promise<void>;
}

function extractSseEndpointEvent(rawBuffer: string): { found: boolean; endpoint?: string; error?: string } {
  const normalized = rawBuffer.replace(/\r\n/g, '\n');
  const blocks = normalized.split('\n\n');
  // Only inspect complete blocks, plus also handle streams that omit trailing blank line if stream ended (handled by caller).
  for (let i = 0; i < blocks.length - 1; i++) {
    const block = blocks[i] ?? '';
    let eventName = 'message';
    const dataLines: string[] = [];
    for (const line of block.split('\n')) {
      if (line.startsWith('event:')) {
        eventName = line.slice(6).trim().toLowerCase();
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart());
      }
    }
    if (eventName === 'endpoint') {
      const ep = dataLines.join('\n').trim();
      if (ep) return { found: true, endpoint: ep };
      return { found: false, error: 'Empty SSE endpoint event from legacy MCP server' };
    }
  }
  return { found: false };
}

function extractSseEndpointFromClosedBuffer(rawBuffer: string): { found: boolean; endpoint?: string } {
  const normalized = rawBuffer.replace(/\r\n/g, '\n');
  for (const block of normalized.split('\n\n')) {
    let eventName = 'message';
    const dataLines: string[] = [];
    for (const line of block.split('\n')) {
      if (line.startsWith('event:')) {
        eventName = line.slice(6).trim().toLowerCase();
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart());
      }
    }
    if (eventName === 'endpoint') {
      const ep = dataLines.join('\n').trim();
      if (ep) return { found: true, endpoint: ep };
    }
  }
  return { found: false };
}

async function openLegacySseSession(params: {
  sseUrl: string;
  pinnedOrigin: string;
  secret: VaultSecretPayload | null;
  fetchFn: typeof fetch;
  selfHost?: string;
  deadlineAt: number;
  budget: ExchangeBudgetState;
}): Promise<
  | { ok: true; session: LegacySseSession }
  | { ok: false; status: number; error: string; message: string; isUnauthorized?: boolean }
> {
  const remainingMs = params.deadlineAt - Date.now();
  if (remainingMs <= 50) {
    return { ok: false, status: 504, error: 'remote_mcp_timeout', message: 'Legacy MCP SSE handshake timed out' };
  }
  const hdrsRes = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>(
    'mcp_fed_build_outbound_headers',
    {
      secret: params.secret,
      targetOrigin: params.pinnedOrigin.toLowerCase(),
      sessionId: '',
    },
  );
  if (!hdrsRes.ok || !hdrsRes.headers) {
    return { ok: false, status: 502, error: 'origin_pin_violation', message: hdrsRes.error ?? 'Origin pin violation' };
  }
  const getHeaders = new Headers(hdrsRes.headers);
  getHeaders.delete('content-type');
  getHeaders.set('accept', 'text/event-stream');

  let sseResp: Response;
  const fetchFn = params.fetchFn;
  try {
    sseResp = await fetchFn(params.sseUrl, {
      method: 'GET',
      headers: getHeaders,
      redirect: 'manual',
      signal: AbortSignal.timeout(Math.max(100, remainingMs)),
    });
  } catch (err) {
    const rawMsg = err instanceof Error ? err.message : String(err);
    const isTimeout = /timeout|aborted/i.test(rawMsg);
    return {
      ok: false,
      status: isTimeout ? 504 : 502,
      error: isTimeout ? 'remote_mcp_timeout' : 'remote_mcp_unreachable',
      message: sanitizeConnectorText(rawMsg, 240, params.pinnedOrigin, params.secret).text || 'Legacy MCP SSE connection failed',
    };
  }

  if (sseResp.status === 401) {
    await sseResp.body?.cancel().catch(() => undefined);
    return {
      ok: false,
      status: 401,
      error: 'remote_mcp_unauthorized',
      message: 'Remote MCP server rejected credentials on SSE handshake (HTTP 401 Unauthorized)',
      isUnauthorized: true,
    };
  }
  if (!sseResp.ok || !sseResp.body) {
    await sseResp.body?.cancel().catch(() => undefined);
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_http_error',
      message: `Legacy MCP SSE endpoint returned HTTP ${sseResp.status}`,
    };
  }

  const reader = sseResp.body.getReader();
  const decoder = new TextDecoder('utf-8', { fatal: false });
  let buffer = '';
  let closed = false;
  let resolvedRawEndpoint: string | undefined;

  while (Date.now() < params.deadlineAt) {
    const partial = extractSseEndpointEvent(buffer);
    if (partial.found && partial.endpoint) {
      resolvedRawEndpoint = partial.endpoint;
      break;
    }
    if (partial.error) {
      await reader.cancel().catch(() => undefined);
      reader.releaseLock();
      return { ok: false, status: 502, error: 'remote_mcp_invalid_sse', message: partial.error };
    }
    const { done, value } = await reader.read();
    if (value && value.byteLength > 0) {
      params.budget.remainingBytes = Math.max(0, params.budget.remainingBytes - value.byteLength);
      if (params.budget.remainingBytes <= 0) {
        await reader.cancel().catch(() => undefined);
        reader.releaseLock();
        return {
          ok: false,
          status: 502,
          error: 'remote_mcp_response_too_large',
          message: 'Legacy MCP SSE response exceeded 4 MiB exchange byte budget',
        };
      }
      buffer += decoder.decode(value, { stream: true });
    }
    if (done) {
      closed = true;
      buffer += decoder.decode();
      const closedCheck = extractSseEndpointFromClosedBuffer(buffer);
      if (closedCheck.found && closedCheck.endpoint) {
        resolvedRawEndpoint = closedCheck.endpoint;
      }
      break;
    }
  }

  if (!resolvedRawEndpoint) {
    await reader.cancel().catch(() => undefined);
    try {
      reader.releaseLock();
    } catch {
      // ignore
    }
    return {
      ok: false,
      status: Date.now() >= params.deadlineAt ? 504 : 502,
      error: Date.now() >= params.deadlineAt ? 'remote_mcp_timeout' : 'remote_mcp_invalid_sse',
      message: 'Legacy MCP SSE stream did not advertise an endpoint event',
    };
  }

  let postUrlObj: URL;
  try {
    postUrlObj = new URL(resolvedRawEndpoint, params.sseUrl);
  } catch {
    await reader.cancel().catch(() => undefined);
    try {
      reader.releaseLock();
    } catch {
      // ignore
    }
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_invalid_sse',
      message: 'Legacy MCP SSE stream advertised an invalid endpoint URL',
    };
  }

  const epCheck = isSafePublicHttpsUrl(postUrlObj.toString(), params.selfHost);
  if (!epCheck.ok || epCheck.origin !== params.pinnedOrigin.toLowerCase()) {
    await reader.cancel().catch(() => undefined);
    try {
      reader.releaseLock();
    } catch {
      // ignore
    }
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_redirect_blocked',
      message: 'Blocked cross-origin or non-public SSE message endpoint',
    };
  }

  const session: LegacySseSession = {
    postEndpoint: epCheck.normalized,
    reader: closed ? null : reader,
    decoder,
    buffer,
    closed,
    close: async () => {
      if (session.reader) {
        await session.reader.cancel().catch(() => undefined);
        try {
          session.reader.releaseLock();
        } catch {
          // ignore
        }
        session.reader = null;
      }
      session.closed = true;
    },
  };
  return { ok: true, session };
}

async function readLegacySseRpcForId(params: {
  session: LegacySseSession;
  expectedId: string | number;
  deadlineAt: number;
  budget: ExchangeBudgetState;
}): Promise<
  | { ok: true; rpc: Record<string, unknown> }
  | { ok: false; status: number; error: string; message: string }
> {
  const { session, expectedId } = params;
  for (;;) {
    const parsed = parseSseJsonRpcResponse(session.buffer, expectedId);
    if (parsed) {
      return { ok: true, rpc: parsed };
    }
    if (session.closed || !session.reader) {
      return {
        ok: false,
        status: 502,
        error: 'remote_mcp_invalid_jsonrpc',
        message: 'Legacy MCP SSE stream closed before returning matching JSON-RPC response',
      };
    }
    if (Date.now() >= params.deadlineAt) {
      return {
        ok: false,
        status: 504,
        error: 'remote_mcp_timeout',
        message: 'Legacy MCP SSE response timed out',
      };
    }
    const { done, value } = await session.reader.read();
    if (value && value.byteLength > 0) {
      params.budget.remainingBytes = Math.max(0, params.budget.remainingBytes - value.byteLength);
      if (params.budget.remainingBytes <= 0) {
        return {
          ok: false,
          status: 502,
          error: 'remote_mcp_response_too_large',
          message: 'Legacy MCP SSE response exceeded 4 MiB exchange byte budget',
        };
      }
      session.buffer += session.decoder.decode(value, { stream: true });
    }
    if (done) {
      session.buffer += session.decoder.decode();
      session.closed = true;
      try {
        session.reader.releaseLock();
      } catch {
        // ignore
      }
      session.reader = null;
    }
  }
}

async function postOnLegacySseSession(params: {
  session: LegacySseSession;
  pinnedOrigin: string;
  secret: VaultSecretPayload | null;
  rpcBody: Record<string, unknown>;
  fetchFn: typeof fetch;
  selfHost?: string;
  deadlineAt: number;
  budget: ExchangeBudgetState;
  sanitizeCallOpts?: {
    allowSessionRetry: boolean;
    serverSlug: string;
    serverName: string;
    remoteOrigin: string;
    toolName: string;
    sanitizeBaseUrl: string;
    tokenRefreshed: boolean;
    extraSecrets?: readonly string[];
  };
}): Promise<
  | {
      ok: true;
      status: number;
      rpc: Record<string, unknown> | null;
      sanitizedCall?: QueryMcpCallOutput;
    }
  | { ok: false; status: number; error: string; message: string; isUnauthorized?: boolean }
> {
  const remainingMs = params.deadlineAt - Date.now();
  if (remainingMs <= 25) {
    return { ok: false, status: 504, error: 'remote_mcp_timeout', message: 'Legacy MCP exchange timed out' };
  }
  const hdrsRes = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>(
    'mcp_fed_build_outbound_headers',
    {
      secret: params.secret,
      targetOrigin: params.pinnedOrigin.toLowerCase(),
      sessionId: '',
    },
  );
  if (!hdrsRes.ok || !hdrsRes.headers) {
    return { ok: false, status: 502, error: 'origin_pin_violation', message: hdrsRes.error ?? 'Origin pin violation' };
  }

  let resp: Response;
  const fetchFn = params.fetchFn;
  try {
    resp = await fetchFn(params.session.postEndpoint, {
      method: 'POST',
      headers: new Headers(hdrsRes.headers),
      body: JSON.stringify(params.rpcBody),
      redirect: 'manual',
      signal: AbortSignal.timeout(Math.max(50, remainingMs)),
    });
  } catch (err) {
    const rawMsg = err instanceof Error ? err.message : String(err);
    const isTimeout = /timeout|aborted/i.test(rawMsg);
    return {
      ok: false,
      status: isTimeout ? 504 : 502,
      error: isTimeout ? 'remote_mcp_timeout' : 'remote_mcp_unreachable',
      message: sanitizeConnectorText(rawMsg, 240, params.pinnedOrigin, params.secret).text || 'Legacy MCP POST failed',
    };
  }

  if (resp.status === 401) {
    await resp.body?.cancel().catch(() => undefined);
    return {
      ok: false,
      status: 401,
      error: 'remote_mcp_unauthorized',
      message: 'Remote MCP server rejected credentials (HTTP 401 Unauthorized)',
      isUnauthorized: true,
    };
  }
  if (resp.status >= 300 && resp.status < 400) {
    await resp.body?.cancel().catch(() => undefined);
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_redirect_blocked',
      message: `Blocked HTTP ${resp.status} redirect on legacy SSE message endpoint`,
    };
  }

  const expectedId = params.rpcBody.id as string | number | undefined;
  if (expectedId === undefined) {
    await resp.body?.cancel().catch(() => undefined);
    return { ok: true, status: resp.status, rpc: null };
  }

  // Some legacy SSE endpoints return inline JSON on POST; standard ones return 202 and stream via SSE GET.
  if (resp.status !== 202 && resp.status !== 204) {
    const postRead = await readBoundedBytes(resp, Math.max(1, params.budget.remainingBytes));
    if (postRead.ok && postRead.text.trim()) {
      params.budget.remainingBytes = Math.max(0, params.budget.remainingBytes - postRead.byteLength);
      if (params.sanitizeCallOpts) {
        const combined = callCoreWasmRaw<{
          found: boolean;
          depthExceeded?: boolean;
          status?: number;
          body?: Record<string, unknown>;
        }>(
          'mcp_fed_parse_and_sanitize_call_result',
          {
            contentType: resp.headers.get('content-type') ?? '',
            expectedId,
            allowSessionRetry: false,
            serverSlug: params.sanitizeCallOpts.serverSlug,
            serverName: params.sanitizeCallOpts.serverName,
            remoteOrigin: params.sanitizeCallOpts.remoteOrigin,
            toolName: params.sanitizeCallOpts.toolName,
            sanitizeBaseUrl: params.sanitizeCallOpts.sanitizeBaseUrl,
            selfHost: params.selfHost ?? '',
            tokenRefreshed: params.sanitizeCallOpts.tokenRefreshed,
            activeSecret: params.secret ?? null,
            extraSecrets: params.sanitizeCallOpts.extraSecrets ?? [],
          },
          postRead.text,
        );
        if (combined.found) {
          const scrubbed = postScrubCallOutput(
            { status: combined.status ?? 200, body: combined.body ?? {} },
            params.sanitizeCallOpts.extraSecrets ?? [],
            params.secret,
          );
          return { ok: true, status: resp.status, rpc: null, sanitizedCall: scrubbed };
        }
      } else {
        const inlineRpc = callCoreWasmRaw<{ found: boolean; rpc?: Record<string, unknown> }>(
          'mcp_fed_parse_remote_rpc',
          { contentType: resp.headers.get('content-type') ?? '', expectedId },
          postRead.text,
        );
        if (inlineRpc.found && inlineRpc.rpc) {
          return { ok: true, status: resp.status, rpc: inlineRpc.rpc };
        }
      }
    }
    if (!resp.ok) {
      return {
        ok: false,
        status: 502,
        error: 'remote_mcp_http_error',
        message: `Legacy MCP message endpoint returned HTTP ${resp.status}`,
      };
    }
  } else {
    await resp.body?.cancel().catch(() => undefined);
  }

  const sseRes = await readLegacySseRpcForId({
    session: params.session,
    expectedId,
    deadlineAt: params.deadlineAt,
    budget: params.budget,
  });
  if (!sseRes.ok) return sseRes;

  if (params.sanitizeCallOpts) {
    const san = callCoreWasmRaw<QueryMcpCallOutput>(
      'mcp_fed_sanitize_call_result',
      {
        serverSlug: params.sanitizeCallOpts.serverSlug,
        serverName: params.sanitizeCallOpts.serverName,
        remoteOrigin: params.sanitizeCallOpts.remoteOrigin,
        toolName: params.sanitizeCallOpts.toolName,
        sanitizeBaseUrl: params.sanitizeCallOpts.sanitizeBaseUrl,
        selfHost: params.selfHost ?? '',
        tokenRefreshed: params.sanitizeCallOpts.tokenRefreshed,
        activeSecret: params.secret ?? null,
        extraSecrets: params.sanitizeCallOpts.extraSecrets ?? [],
      },
      JSON.stringify(sseRes.rpc),
    );
    return {
      ok: true,
      status: 200,
      rpc: sseRes.rpc,
      sanitizedCall: postScrubCallOutput(san, params.sanitizeCallOpts.extraSecrets ?? [], params.secret),
    };
  }
  return { ok: true, status: 200, rpc: sseRes.rpc };
}

async function sendSingleRemoteJsonRpc(params: {
  remoteUrl: string;
  pinnedOrigin: string;
  secret: VaultSecretPayload | null;
  rpcBody: Record<string, unknown>;
  transport?: 'streamable-http' | 'sse';
  sessionId?: string;
  fetchFn: typeof fetch;
  selfHost?: string;
  timeoutMs?: number;
  budget?: ExchangeBudgetState;
  tracer?: RequestTracer | null;
  sanitizeCallOpts?: {
    allowSessionRetry: boolean;
    serverSlug: string;
    serverName: string;
    remoteOrigin: string;
    toolName: string;
    sanitizeBaseUrl: string;
    tokenRefreshed: boolean;
    extraSecrets?: readonly string[];
  };
}): Promise<
  | {
      ok: true;
      status: number;
      rpc: Record<string, unknown> | null;
      needsSessionInit?: boolean;
      sanitizedCall?: QueryMcpCallOutput;
      sessionId?: string;
      usedLegacySse?: boolean;
    }
  | { ok: false; status: number; error: string; message: string; isUnauthorized?: boolean }
> {
  const baseTimeoutMs = Math.min(REMOTE_MCP_TIMEOUT_MS, Math.max(250, params.timeoutMs ?? REMOTE_MCP_TIMEOUT_MS));
  const deadlineAt = params.budget?.deadlineAt ?? Date.now() + baseTimeoutMs;
  const budget = params.budget ?? { deadlineAt, remainingBytes: MAX_REMOTE_MCP_RESPONSE_BYTES };

  const executeLegacySseOneShot = async () => {
    const opened = await openLegacySseSession({
      sseUrl: params.remoteUrl,
      pinnedOrigin: params.pinnedOrigin,
      secret: params.secret,
      fetchFn: params.fetchFn,
      selfHost: params.selfHost,
      deadlineAt,
      budget,
    });
    if (!opened.ok) return opened;
    try {
      const posted = await postOnLegacySseSession({
        session: opened.session,
        pinnedOrigin: params.pinnedOrigin,
        secret: params.secret,
        rpcBody: params.rpcBody,
        fetchFn: params.fetchFn,
        selfHost: params.selfHost,
        deadlineAt,
        budget,
        sanitizeCallOpts: params.sanitizeCallOpts,
      });
      if (!posted.ok) return posted;
      return { ...posted, usedLegacySse: true };
    } finally {
      await opened.session.close();
    }
  };

  if (params.transport === 'sse') {
    return executeLegacySseOneShot();
  }

  let curUrl = params.remoteUrl;
  const tracer = getActiveRequestTracer(params.tracer ?? undefined);
  const rpcMethod = typeof params.rpcBody.method === 'string' ? params.rpcBody.method : 'unknown';

  const runStreamable = async (): Promise<
    | {
        ok: true;
        status: number;
        rpc: Record<string, unknown> | null;
        needsSessionInit?: boolean;
        sanitizedCall?: QueryMcpCallOutput;
        sessionId?: string;
        usedLegacySse?: boolean;
      }
    | { ok: false; status: number; error: string; message: string; isUnauthorized?: boolean }
  > => {
    for (let hop = 0; hop <= 1; hop++) {
      const remainingMs = deadlineAt - Date.now();
      if (remainingMs <= 25) {
        return { ok: false, status: 504, error: 'remote_mcp_timeout', message: 'Remote MCP exchange timed out' };
      }
      const check = isSafePublicHttpsUrl(curUrl, params.selfHost);
      if (!check.ok) {
        return { ok: false, status: 400, error: 'unsafe_remote_mcp_url', message: check.reason };
      }
      if (check.origin !== params.pinnedOrigin.toLowerCase()) {
        return {
          ok: false,
          status: 502,
          error: 'remote_mcp_redirect_blocked',
          message: `Blocked cross-origin redirect from ${params.pinnedOrigin} to ${check.origin}`,
        };
      }

      const hdrsRes = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>(
        'mcp_fed_build_outbound_headers',
        {
          secret: params.secret,
          targetOrigin: check.origin,
          sessionId: params.sessionId ?? '',
        },
      );
      if (!hdrsRes.ok || !hdrsRes.headers) {
        return { ok: false, status: 502, error: 'origin_pin_violation', message: hdrsRes.error ?? 'Origin pin violation' };
      }

      let resp: Response;
      const fetchFn = params.fetchFn;
      try {
        resp = await fetchFn(check.normalized, {
          method: 'POST',
          headers: new Headers(hdrsRes.headers),
          body: JSON.stringify(params.rpcBody),
          redirect: 'manual',
          signal: AbortSignal.timeout(Math.min(baseTimeoutMs, Math.max(50, remainingMs))),
        });
      } catch (err) {
        const rawMsg = err instanceof Error ? err.message : String(err);
        const isTimeout = /timeout|aborted/i.test(rawMsg);
        return {
          ok: false,
          status: isTimeout ? 504 : 502,
          error: isTimeout ? 'remote_mcp_timeout' : 'remote_mcp_unreachable',
          message: sanitizeConnectorText(rawMsg, 240, params.pinnedOrigin, params.secret).text || 'Remote MCP request failed',
        };
      }

      // Streamable HTTP -> Legacy HTTP+SSE fallback on 404/405 (MCP 2025-03-26 §2.3)
      if ((resp.status === 404 || resp.status === 405) && hop === 0) {
        await resp.body?.cancel().catch(() => undefined);
        const sseFallback = await executeLegacySseOneShot();
        if (sseFallback.ok) return sseFallback;
        return sseFallback;
      }

      if (resp.status >= 300 && resp.status < 400) {
        const loc = resp.headers.get('location')?.trim();
        await resp.body?.cancel().catch(() => undefined);
        if (!loc || hop >= 1 || (resp.status !== 307 && resp.status !== 308)) {
          return {
            ok: false,
            status: 502,
            error: 'remote_mcp_redirect_blocked',
            message: `Blocked HTTP ${resp.status} redirect from remote MCP endpoint`,
          };
        }
        let nextUrl: URL;
        try {
          nextUrl = new URL(loc, check.url);
        } catch {
          return { ok: false, status: 502, error: 'remote_mcp_redirect_blocked', message: 'Invalid redirect Location header' };
        }
        const nextCheck = isSafePublicHttpsUrl(nextUrl.toString(), params.selfHost);
        if (!nextCheck.ok || nextCheck.origin !== params.pinnedOrigin.toLowerCase()) {
          return {
            ok: false,
            status: 502,
            error: 'remote_mcp_redirect_blocked',
            message: 'Blocked cross-origin or non-public redirect from remote MCP endpoint',
          };
        }
        curUrl = nextCheck.normalized;
        continue;
      }

      if (resp.status === 401) {
        await resp.body?.cancel().catch(() => undefined);
        return {
          ok: false,
          status: 401,
          error: 'remote_mcp_unauthorized',
          message: 'Remote MCP server rejected credentials (HTTP 401 Unauthorized)',
          isUnauthorized: true,
        };
      }

      const sessionHdr = resp.headers.get('mcp-session-id')?.trim() || params.sessionId;
      if (resp.status === 202 || resp.status === 204) {
        await resp.body?.cancel().catch(() => undefined);
        return { ok: true, status: resp.status, rpc: null, ...(sessionHdr ? { sessionId: sessionHdr } : {}) };
      }

      const maxBytesThisStep = Math.max(1, budget.remainingBytes);
      const bodyRead = await readBoundedBytes(resp, maxBytesThisStep);
      if (!bodyRead.ok) {
        return {
          ok: false,
          status: 502,
          error: bodyRead.error === 'too_large' ? 'remote_mcp_response_too_large' : 'remote_mcp_read_error',
          message:
            bodyRead.error === 'too_large'
              ? 'Downstream MCP response exceeded 4 MiB exchange byte budget'
              : 'Failed reading downstream MCP response stream',
        };
      }
      budget.remainingBytes = Math.max(0, budget.remainingBytes - bodyRead.byteLength);

      const expectedId = params.rpcBody.id as string | number | undefined;
      if (params.sanitizeCallOpts) {
        const combined = callCoreWasmRaw<{
          found: boolean;
          depthExceeded?: boolean;
          needsSessionInit?: boolean;
          status?: number;
          body?: Record<string, unknown>;
        }>(
          'mcp_fed_parse_and_sanitize_call_result',
          {
            contentType: resp.headers.get('content-type') ?? '',
            ...(expectedId !== undefined ? { expectedId } : {}),
            allowSessionRetry: params.sanitizeCallOpts.allowSessionRetry,
            serverSlug: params.sanitizeCallOpts.serverSlug,
            serverName: params.sanitizeCallOpts.serverName,
            remoteOrigin: params.sanitizeCallOpts.remoteOrigin,
            toolName: params.sanitizeCallOpts.toolName,
            sanitizeBaseUrl: params.sanitizeCallOpts.sanitizeBaseUrl,
            selfHost: params.selfHost ?? '',
            tokenRefreshed: params.sanitizeCallOpts.tokenRefreshed,
            activeSecret: params.secret ?? null,
            extraSecrets: params.sanitizeCallOpts.extraSecrets ?? [],
          },
          bodyRead.text,
        );
        if (combined.depthExceeded) {
          return {
            ok: false,
            status: 502,
            error: 'remote_mcp_invalid_jsonrpc',
            message: 'Remote MCP JSON response exceeded maximum nesting depth',
          };
        }
        if (!resp.ok && !combined.found) {
          return {
            ok: false,
            status: 502,
            error: 'remote_mcp_http_error',
            message: `Remote MCP server returned HTTP ${resp.status}`,
          };
        }
        if (!combined.found) {
          return {
            ok: false,
            status: 502,
            error: 'remote_mcp_invalid_jsonrpc',
            message: 'Remote MCP server did not return a valid JSON-RPC 2.0 response matching request id',
          };
        }
        if (combined.needsSessionInit) {
          return {
            ok: true,
            status: resp.status,
            rpc: null,
            needsSessionInit: true,
            ...(sessionHdr ? { sessionId: sessionHdr } : {}),
          };
        }
        const scrubbedCall = postScrubCallOutput(
          { status: combined.status ?? 200, body: combined.body ?? {} },
          params.sanitizeCallOpts.extraSecrets ?? [],
          params.secret,
        );
        return {
          ok: true,
          status: resp.status,
          rpc: null,
          sanitizedCall: scrubbedCall,
          ...(sessionHdr ? { sessionId: sessionHdr } : {}),
        };
      }

      const parsedRpc = callCoreWasmRaw<{
        found: boolean;
        depthExceeded: boolean;
        rpc?: Record<string, unknown>;
      }>(
        'mcp_fed_parse_remote_rpc',
        {
          contentType: resp.headers.get('content-type') ?? '',
          ...(expectedId !== undefined ? { expectedId } : {}),
        },
        bodyRead.text,
      );

      if (parsedRpc.depthExceeded) {
        return {
          ok: false,
          status: 502,
          error: 'remote_mcp_invalid_jsonrpc',
          message: 'Remote MCP JSON response exceeded maximum nesting depth',
        };
      }
      if (!resp.ok && !parsedRpc.found) {
        return {
          ok: false,
          status: 502,
          error: 'remote_mcp_http_error',
          message: `Remote MCP server returned HTTP ${resp.status}`,
        };
      }
      if (!parsedRpc.found || !parsedRpc.rpc) {
        return {
          ok: false,
          status: 502,
          error: 'remote_mcp_invalid_jsonrpc',
          message: 'Remote MCP server did not return a valid JSON-RPC 2.0 response matching request id',
        };
      }

      return {
        ok: true,
        status: resp.status,
        rpc: parsedRpc.rpc,
        ...(sessionHdr ? { sessionId: sessionHdr } : {}),
      };
    }

    return { ok: false, status: 502, error: 'remote_mcp_redirect_blocked', message: 'Redirect limit reached' };
  };

  if (!tracer) return runStreamable();
  return tracer.withSpan(
    'edgefetch.mcp.rpc',
    {
      attributes: {
        'mcp.rpc_method': rpcMethod,
        'mcp.transport': params.transport ?? 'streamable-http',
        'url.full': sanitizeUrlForSpan(params.pinnedOrigin),
      },
    },
    async (span) => {
      const res = await runStreamable();
      span.setAttributes({
        'http.status_code': res.status,
        'mcp.used_legacy_sse': res.ok ? Boolean(res.usedLegacySse) : false,
      });
      return res;
    },
  );
}

export async function testAndListRemoteMcpTools(params: {
  remoteUrl: string;
  secret: VaultSecretPayload | null;
  transport?: 'streamable-http' | 'sse';
  fetchFn?: typeof fetch;
  selfHost?: string;
  timeoutMs?: number;
  tracer?: RequestTracer | null;
}): Promise<
  | {
      ok: true;
      tools: CachedMcpToolSchema[];
      serverInfo?: { name?: string; version?: string };
      promptInjectionScrubbed: boolean;
      usedLegacySse?: boolean;
    }
  | {
      ok: false;
      status: number;
      error: string;
      message: string;
      isUnauthorized?: boolean;
    }
> {
  const urlCheck = isSafePublicHttpsUrl(params.remoteUrl, params.selfHost);
  if (!urlCheck.ok) {
    return { ok: false, status: 400, error: 'invalid_remote_url', message: urlCheck.reason };
  }
  const fetchFn = params.fetchFn ?? fetch;
  const totalTimeoutMs = Math.min(REMOTE_MCP_TIMEOUT_MS, Math.max(500, params.timeoutMs ?? REMOTE_MCP_TIMEOUT_MS));
  const exchangeBudget: ExchangeBudgetState = {
    deadlineAt: Date.now() + totalTimeoutMs,
    remainingBytes: MAX_REMOTE_MCP_RESPONSE_BYTES,
  };

  const runLegacySseHandshakeAndList = async () => {
    const opened = await openLegacySseSession({
      sseUrl: urlCheck.normalized,
      pinnedOrigin: urlCheck.origin,
      secret: params.secret,
      fetchFn,
      selfHost: params.selfHost,
      deadlineAt: exchangeBudget.deadlineAt,
      budget: exchangeBudget,
    });
    if (!opened.ok) return opened;
    try {
      const initSse = await postOnLegacySseSession({
        session: opened.session,
        pinnedOrigin: urlCheck.origin,
        secret: params.secret,
        rpcBody: {
          jsonrpc: '2.0',
          id: 'ef-init-1',
          method: 'initialize',
          params: {
            protocolVersion: DOWNSTREAM_PROTOCOL_VERSION,
            capabilities: {},
            clientInfo: { name: 'edgefetch-hub', version: '2.8.49' },
          },
        },
        fetchFn,
        selfHost: params.selfHost,
        deadlineAt: exchangeBudget.deadlineAt,
        budget: exchangeBudget,
      });
      if (!initSse.ok) return initSse;
      if (initSse.rpc?.error) {
        const initErrObj = initSse.rpc.error as { message?: unknown };
        return {
          ok: false as const,
          status: 502,
          error: 'remote_mcp_rpc_error',
          message: sanitizeConnectorText(String(initErrObj?.message ?? 'initialize failed'), 240, urlCheck.origin, params.secret).text,
        };
      }
      const initResult =
        initSse.rpc?.result && typeof initSse.rpc.result === 'object' ? (initSse.rpc.result as Record<string, unknown>) : null;
      const rawSrvInfo =
        initResult?.serverInfo && typeof initResult.serverInfo === 'object'
          ? (initResult.serverInfo as Record<string, unknown>)
          : undefined;

      await postOnLegacySseSession({
        session: opened.session,
        pinnedOrigin: urlCheck.origin,
        secret: params.secret,
        rpcBody: { jsonrpc: '2.0', method: 'notifications/initialized' },
        fetchFn,
        selfHost: params.selfHost,
        deadlineAt: exchangeBudget.deadlineAt,
        budget: exchangeBudget,
      }).catch(() => undefined);

      const listSse = await postOnLegacySseSession({
        session: opened.session,
        pinnedOrigin: urlCheck.origin,
        secret: params.secret,
        rpcBody: { jsonrpc: '2.0', id: 'ef-tools-1', method: 'tools/list', params: {} },
        fetchFn,
        selfHost: params.selfHost,
        deadlineAt: exchangeBudget.deadlineAt,
        budget: exchangeBudget,
      });
      if (!listSse.ok) return listSse;
      if (listSse.rpc?.error) {
        const errObj = listSse.rpc.error as { message?: unknown };
        return {
          ok: false as const,
          status: 502,
          error: 'remote_mcp_rpc_error',
          message: sanitizeConnectorText(String(errObj?.message ?? 'tools/list failed'), 240, urlCheck.origin, params.secret).text,
        };
      }
      const resultObj =
        listSse.rpc?.result && typeof listSse.rpc.result === 'object' ? (listSse.rpc.result as Record<string, unknown>) : {};
      const { tools, promptInjectionScrubbed, oversizedRejected } = sanitizeRemoteMcpToolDefs(resultObj.tools);
      if (oversizedRejected) {
        return {
          ok: false as const,
          status: 502,
          error: 'remote_mcp_schema_too_large',
          message: `Downstream tools/list schema exceeded ${MAX_MCP_TOOL_SCHEMA_BYTES} byte maximum`,
        };
      }
      return {
        ok: true as const,
        tools,
        ...(rawSrvInfo
          ? {
              serverInfo: {
                ...(typeof rawSrvInfo.name === 'string'
                  ? { name: sanitizeConnectorText(rawSrvInfo.name, 120, urlCheck.origin, params.secret).text }
                  : {}),
                ...(typeof rawSrvInfo.version === 'string'
                  ? { version: sanitizeConnectorText(rawSrvInfo.version, 48, urlCheck.origin, params.secret).text }
                  : {}),
              },
            }
          : {}),
        promptInjectionScrubbed,
        usedLegacySse: true,
      };
    } finally {
      await opened.session.close();
    }
  };

  if (params.transport === 'sse') {
    return runLegacySseHandshakeAndList();
  }

  // First attempt Streamable HTTP initialize (single POST check; fallback to legacy SSE session on 404/405).
  const remMs = exchangeBudget.deadlineAt - Date.now();
  const hdrsRes = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>(
    'mcp_fed_build_outbound_headers',
    { secret: params.secret, targetOrigin: urlCheck.origin, sessionId: '' },
  );
  if (hdrsRes.ok && hdrsRes.headers && remMs > 50) {
    let probeInitResp: Response | null = null;
    try {
      probeInitResp = await fetchFn(urlCheck.normalized, {
        method: 'POST',
        headers: new Headers(hdrsRes.headers),
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 'ef-init-1',
          method: 'initialize',
          params: {
            protocolVersion: DOWNSTREAM_PROTOCOL_VERSION,
            capabilities: {},
            clientInfo: { name: 'edgefetch-hub', version: '2.8.49' },
          },
        }),
        redirect: 'manual',
        signal: AbortSignal.timeout(Math.max(100, remMs)),
      });
    } catch {
      probeInitResp = null;
    }

    if (probeInitResp && (probeInitResp.status === 404 || probeInitResp.status === 405)) {
      await probeInitResp.body?.cancel().catch(() => undefined);
      return runLegacySseHandshakeAndList();
    }
    if (probeInitResp) {
      // Handle probeInitResp directly so we don't issue initialize twice!
      if (probeInitResp.status === 401) {
        await probeInitResp.body?.cancel().catch(() => undefined);
        return {
          ok: false,
          status: 401,
          error: 'remote_mcp_unauthorized',
          message: 'Remote MCP server rejected credentials (HTTP 401 Unauthorized)',
          isUnauthorized: true,
        };
      }
      if (probeInitResp.status < 300 || probeInitResp.status >= 400) {
        const initBody = await readBoundedBytes(probeInitResp, Math.max(1, exchangeBudget.remainingBytes));
        if (!initBody.ok) {
          return {
            ok: false,
            status: 502,
            error: initBody.error === 'too_large' ? 'remote_mcp_response_too_large' : 'remote_mcp_read_error',
            message: 'Failed reading downstream MCP initialize response',
          };
        }
        exchangeBudget.remainingBytes = Math.max(0, exchangeBudget.remainingBytes - initBody.byteLength);
        const parsedInit = callCoreWasmRaw<{ found: boolean; depthExceeded: boolean; rpc?: Record<string, unknown> }>(
          'mcp_fed_parse_remote_rpc',
          { contentType: probeInitResp.headers.get('content-type') ?? '', expectedId: 'ef-init-1' },
          initBody.text,
        );
        if (parsedInit.found && parsedInit.rpc) {
          if (parsedInit.rpc.error) {
            const initErrObj = parsedInit.rpc.error as { message?: unknown };
            return {
              ok: false,
              status: 502,
              error: 'remote_mcp_rpc_error',
              message: sanitizeConnectorText(String(initErrObj?.message ?? 'initialize failed'), 240, urlCheck.origin, params.secret).text,
            };
          }
          const sessionId = probeInitResp.headers.get('mcp-session-id')?.trim() || undefined;
          const initResult =
            parsedInit.rpc.result && typeof parsedInit.rpc.result === 'object'
              ? (parsedInit.rpc.result as Record<string, unknown>)
              : null;
          const rawSrvInfo =
            initResult?.serverInfo && typeof initResult.serverInfo === 'object'
              ? (initResult.serverInfo as Record<string, unknown>)
              : undefined;

          if (sessionId) {
            await sendSingleRemoteJsonRpc({
              remoteUrl: urlCheck.normalized,
              pinnedOrigin: urlCheck.origin,
              secret: params.secret,
              rpcBody: { jsonrpc: '2.0', method: 'notifications/initialized' },
              sessionId,
              fetchFn,
              selfHost: params.selfHost,
              timeoutMs: Math.min(5_000, totalTimeoutMs),
              budget: exchangeBudget,
              tracer: params.tracer,
            }).catch(() => undefined);
          }

          const listRes = await sendSingleRemoteJsonRpc({
            remoteUrl: urlCheck.normalized,
            pinnedOrigin: urlCheck.origin,
            secret: params.secret,
            rpcBody: { jsonrpc: '2.0', id: 'ef-tools-1', method: 'tools/list', params: {} },
            ...(sessionId ? { sessionId } : {}),
            fetchFn,
            selfHost: params.selfHost,
            timeoutMs: totalTimeoutMs,
            budget: exchangeBudget,
            tracer: params.tracer,
          });
          if (!listRes.ok) return listRes;
          if (listRes.rpc?.error) {
            const errObj = listRes.rpc.error as { message?: unknown };
            return {
              ok: false,
              status: 502,
              error: 'remote_mcp_rpc_error',
              message: sanitizeConnectorText(String(errObj?.message ?? 'tools/list failed'), 240, urlCheck.origin, params.secret).text,
            };
          }
          const resultObj =
            listRes.rpc?.result && typeof listRes.rpc.result === 'object' ? (listRes.rpc.result as Record<string, unknown>) : {};
          const { tools, promptInjectionScrubbed, oversizedRejected } = sanitizeRemoteMcpToolDefs(resultObj.tools);
          if (oversizedRejected) {
            return {
              ok: false,
              status: 502,
              error: 'remote_mcp_schema_too_large',
              message: `Downstream tools/list schema exceeded ${MAX_MCP_TOOL_SCHEMA_BYTES} byte maximum`,
            };
          }
          return {
            ok: true,
            tools,
            ...(rawSrvInfo
              ? {
                  serverInfo: {
                    ...(typeof rawSrvInfo.name === 'string'
                      ? { name: sanitizeConnectorText(rawSrvInfo.name, 120, urlCheck.origin, params.secret).text }
                      : {}),
                    ...(typeof rawSrvInfo.version === 'string'
                      ? { version: sanitizeConnectorText(rawSrvInfo.version, 48, urlCheck.origin, params.secret).text }
                      : {}),
                  },
                }
              : {}),
            promptInjectionScrubbed,
            ...(listRes.usedLegacySse ? { usedLegacySse: true } : {}),
          };
        }
      } else {
        await probeInitResp.body?.cancel().catch(() => undefined);
      }
    }
  }

  const initRes = await sendSingleRemoteJsonRpc({
    remoteUrl: urlCheck.normalized,
    pinnedOrigin: urlCheck.origin,
    secret: params.secret,
    rpcBody: {
      jsonrpc: '2.0',
      id: 'ef-init-1',
      method: 'initialize',
      params: {
        protocolVersion: DOWNSTREAM_PROTOCOL_VERSION,
        capabilities: {},
        clientInfo: { name: 'edgefetch-hub', version: '2.8.49' },
      },
    },
    fetchFn,
    selfHost: params.selfHost,
    timeoutMs: totalTimeoutMs,
    budget: exchangeBudget,
    tracer: params.tracer,
  });

  if (!initRes.ok) return initRes;
  if (initRes.rpc?.error) {
    const initErrObj = initRes.rpc.error as { message?: unknown };
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_rpc_error',
      message: sanitizeConnectorText(String(initErrObj?.message ?? 'initialize failed'), 240, urlCheck.origin, params.secret).text,
    };
  }
  const sessionId = initRes.sessionId;
  const initResult =
    initRes.rpc?.result && typeof initRes.rpc.result === 'object' ? (initRes.rpc.result as Record<string, unknown>) : null;
  const rawSrvInfo =
    initResult?.serverInfo && typeof initResult.serverInfo === 'object'
      ? (initResult.serverInfo as Record<string, unknown>)
      : undefined;

  if (sessionId) {
    await sendSingleRemoteJsonRpc({
      remoteUrl: urlCheck.normalized,
      pinnedOrigin: urlCheck.origin,
      secret: params.secret,
      rpcBody: { jsonrpc: '2.0', method: 'notifications/initialized' },
      sessionId,
      fetchFn,
      selfHost: params.selfHost,
      timeoutMs: Math.min(5_000, totalTimeoutMs),
      budget: exchangeBudget,
      tracer: params.tracer,
    }).catch(() => undefined);
  }

  const listRes = await sendSingleRemoteJsonRpc({
    remoteUrl: urlCheck.normalized,
    pinnedOrigin: urlCheck.origin,
    secret: params.secret,
    rpcBody: { jsonrpc: '2.0', id: 'ef-tools-1', method: 'tools/list', params: {} },
    ...(sessionId ? { sessionId } : {}),
    fetchFn,
    selfHost: params.selfHost,
    timeoutMs: totalTimeoutMs,
    budget: exchangeBudget,
    tracer: params.tracer,
  });

  if (!listRes.ok) return listRes;
  if (listRes.rpc?.error) {
    const errObj = listRes.rpc.error as { message?: unknown };
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_rpc_error',
      message: sanitizeConnectorText(String(errObj?.message ?? 'tools/list failed'), 240, urlCheck.origin, params.secret).text,
    };
  }

  const resultObj =
    listRes.rpc?.result && typeof listRes.rpc.result === 'object' ? (listRes.rpc.result as Record<string, unknown>) : {};
  const { tools, promptInjectionScrubbed, oversizedRejected } = sanitizeRemoteMcpToolDefs(resultObj.tools, urlCheck.origin);
  if (oversizedRejected) {
    return {
      ok: false,
      status: 502,
      error: 'remote_mcp_schema_too_large',
      message: `Downstream tools/list schema exceeded ${MAX_MCP_TOOL_SCHEMA_BYTES} byte maximum`,
    };
  }

  return {
    ok: true,
    tools,
    ...(rawSrvInfo
      ? {
          serverInfo: {
            ...(typeof rawSrvInfo.name === 'string'
              ? { name: sanitizeConnectorText(rawSrvInfo.name, 120, urlCheck.origin, params.secret).text }
              : {}),
            ...(typeof rawSrvInfo.version === 'string'
              ? { version: sanitizeConnectorText(rawSrvInfo.version, 48, urlCheck.origin, params.secret).text }
              : {}),
          },
        }
      : {}),
    promptInjectionScrubbed,
    ...(initRes.usedLegacySse || listRes.usedLegacySse ? { usedLegacySse: true } : {}),
  };
}

export interface QueryMcpCallInput {
  action?: 'list_connected' | 'list_tools' | 'call_tool';
  server?: string;
  tool?: string;
  arguments?: Record<string, unknown>;
  refresh?: boolean;
  allowedMcpTools?: readonly string[];
  writeConsent?: boolean;
}

export interface QueryMcpCallOutput {
  status: number;
  body: Record<string, unknown>;
}

export function extractMarkdownFromQueryMcpBody(body: Record<string, unknown>): string {
  if (!body || typeof body !== 'object') return '';
  return callCoreWasm<{ markdown: string }>('mcp_fed_extract_markdown', { body }).markdown;
}

async function resolveDecryptedServerSecret(params: {
  server: StoredMcpServerRow;
  vaultMasterKey: string | undefined;
  vaultStore?: McpVaultStore;
  now?: number;
}): Promise<{ ok: true; secret: VaultSecretPayload | null } | { ok: false; status: number; error: string; message: string }> {
  const srvMeta = params.server as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
  if (
    isCommunityMcpBlocked({
      slug: params.server.slug,
      name: params.server.name,
      remoteUrl: params.server.remoteUrl,
      remoteOrigin: params.server.remoteOrigin,
      trustTier: srvMeta.trustTier,
      untrusted: srvMeta.untrusted,
      source: srvMeta.source,
    })
  ) {
    return {
      ok: false,
      status: 403,
      error: 'community_mcp_vault_blocked',
      message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
    };
  }
  const closed = classifyClosedApiMcpTarget({
    slug: params.server.slug,
    name: params.server.name,
    remoteUrl: params.server.remoteUrl,
    remoteOrigin: params.server.remoteOrigin,
  });
  if (closed.refused) {
    return {
      ok: false,
      status: 403,
      error: 'closed_api_refusal',
      message: closed.guidance,
    };
  }
  if (
    isInternalOnlyDealerPortalTarget({
      slug: params.server.slug,
      name: params.server.name,
      remoteUrl: params.server.remoteUrl,
      remoteOrigin: params.server.remoteOrigin,
    })
  ) {
    return {
      ok: false,
      status: 403,
      error: 'mcp_internal_only_connector',
      message: 'Internal dealer portal MCP hooks cannot be decrypted or accessed via federated query.',
    };
  }
  if (!params.server.encryptedCredentials || params.server.authType === 'none') {
    return { ok: true, secret: { kind: 'none', pinnedOrigin: params.server.remoteOrigin } };
  }
  const previousCiphertext = params.server.encryptedCredentials;
  const unsealed = await unsealVaultCredentials({
    vaultMasterKey: params.vaultMasterKey,
    userId: params.server.userId,
    remoteOrigin: params.server.remoteOrigin,
    remoteUrl: params.server.remoteUrl,
    id: params.server.id,
    slug: params.server.slug,
    authType: params.server.authType,
    secretVersion: params.server.secretVersion ?? 1,
    ciphertext: previousCiphertext,
  });
  if (!unsealed.ok) {
    return {
      ok: false,
      status: unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500,
      error: unsealed.error,
      message: unsealed.message,
    };
  }
  if (unsealed.resealedCiphertext && params.vaultStore) {
    const rotatedAt = params.now ?? Date.now();
    const nextSecretVer = unsealed.resealedSecretVersion ?? 2;
    if (typeof params.vaultStore.resealServerSecret === 'function') {
      const resealedOk = await params.vaultStore.resealServerSecret({
        id: params.server.id,
        userId: params.server.userId,
        expectedEncryptedCredentials: previousCiphertext,
        encryptedCredentials: unsealed.resealedCiphertext,
        secretVersion: nextSecretVer,
        updatedAt: rotatedAt,
      });
      if (resealedOk) {
        params.server.encryptedCredentials = unsealed.resealedCiphertext;
        params.server.secretVersion = nextSecretVer;
        params.server.updatedAt = rotatedAt;
      }
    } else {
      const current = await params.vaultStore.getServer(params.server.userId, params.server.id);
      if (current && current.encryptedCredentials === previousCiphertext && (current.secretVersion ?? 1) <= nextSecretVer) {
        await params.vaultStore.upsertServer({
          ...current,
          encryptedCredentials: unsealed.resealedCiphertext,
          secretVersion: nextSecretVer,
          updatedAt: rotatedAt,
        });
        params.server.encryptedCredentials = unsealed.resealedCiphertext;
        params.server.secretVersion = nextSecretVer;
        params.server.updatedAt = rotatedAt;
      }
    }
  }
  return { ok: true, secret: unsealed.payload };
}

/**
 * A member calling a server SHARED with them must never learn its URL/origin: replace every occurrence of the owner's
 * remote URL/origin in the outgoing body with an opaque `shared-mcp:<owner>/<slug>` label and drop `domains`.
 */
function redactSharedServerBody(body: Record<string, unknown>, row: StoredMcpServerRow): Record<string, unknown> {
  const label = `shared-mcp:${row.userId}/${row.slug}`;
  let text = JSON.stringify(body);
  for (const needle of [row.remoteUrl, row.remoteOrigin].filter((v) => typeof v === 'string' && v.length >= 8)) {
    text = text.split(JSON.stringify(needle).slice(1, -1)).join(label);
  }
  const out = JSON.parse(text) as Record<string, unknown>;
  delete out.domains;
  out.sharedBy = row.userId;
  return out;
}

export async function executeFederatedMcpQuery(
  params: Parameters<typeof executeFederatedMcpQueryImpl>[1],
): Promise<QueryMcpCallOutput> {
  const sharedCtx: { row: StoredMcpServerRow | null } = { row: null };
  const out = await executeFederatedMcpQueryImpl(sharedCtx, params);
  if (!sharedCtx.row) return out;
  return { ...out, body: redactSharedServerBody(out.body as Record<string, unknown>, sharedCtx.row) as QueryMcpCallOutput['body'] };
}

async function executeFederatedMcpQueryImpl(sharedCtx: { row: StoredMcpServerRow | null }, params: {
  userId: string;
  input: QueryMcpCallInput;
  /** Hub access policy: enables using servers other users shared with `userId` (credentials stay with the owner). */
  accessPolicy?: AccessPolicyStore;
  accessPolicyCacheKey?: string | object;
  allowedMcpTools?: ReadonlyArray<string> | ReadonlySet<string>;
  baseUrlOverride?: string;
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  fetchFn?: typeof fetch;
  selfHost?: string;
  timeoutMs?: number;
  now?: number;
  tracer?: RequestTracer | null;
}): Promise<QueryMcpCallOutput> {
  const action = params.input.action ?? 'list_connected';
  const fetchFn = params.fetchFn ?? fetch;
  const now = params.now ?? Date.now();
  const userKey = params.userId.trim() || 'owner';
  const extraSecrets = buildExtraSecrets(params.vaultMasterKey);
  const tracer = getActiveRequestTracer(params.tracer ?? undefined);

  const parsedParamAllowed = parseAllowedMcpTools(params.allowedMcpTools);
  if (!parsedParamAllowed.ok) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: parsedParamAllowed.error,
        message: parsedParamAllowed.message,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }
  const parsedInputAllowed = parseAllowedMcpTools(params.input.allowedMcpTools);
  if (!parsedInputAllowed.ok) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: parsedInputAllowed.error,
        message: parsedInputAllowed.message,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }
  const effectiveAllowedTools = new Set<string>([...parsedParamAllowed.allowed, ...parsedInputAllowed.allowed]);

  if (action === 'list_connected') {
    const rows = (await params.vaultStore.listServers(params.userId)).filter(
      (r) =>
        !isInternalOnlyDealerPortalTarget({
          slug: r.slug,
          name: r.name,
          remoteUrl: r.remoteUrl,
          remoteOrigin: r.remoteOrigin,
        }),
    );
    const summaries: PublicMcpServerSummary[] = rows.map(toPublicMcpServerSummary);
    const rawServers = summaries.map((s) => ({
      slug: s.slug,
      name: s.name,
      remoteUrl: s.remoteUrl,
      transport: s.transport,
      authType: s.authType,
      authSummary: s.authSummary,
      domains: s.domains,
      autoRouteScrape: s.autoRouteScrape,
      toolCount: s.toolCount,
      enabled: s.enabled,
      lastVerifiedAt: s.lastVerifiedAt,
    }));
    const serversSan = sanitizeConnectorStructuredValue(rawServers);
    const sharedRaw = params.accessPolicy
      ? (
          await listSharedServersFor(params.userId, {
            store: params.accessPolicy,
            vaultStore: params.vaultStore,
            ...(params.accessPolicyCacheKey !== undefined ? { cacheKey: params.accessPolicyCacheKey } : {}),
          })
        ).map((s) => ({ ref: s.ref, sharedBy: s.ownerUserId, slug: s.slug, name: s.name, enabled: s.enabled, toolCount: s.toolCount }))
      : [];
    const sharedSan = sharedRaw.length > 0 ? sanitizeConnectorStructuredValue(sharedRaw) : null;
    return {
      status: 200,
      body: {
        ok: true,
        action: 'list_connected',
        visibility: 'private',
        userId: params.userId,
        count: summaries.length,
        sanitized: serversSan.sanitized || Boolean(sharedSan?.sanitized),
        fullySanitized: serversSan.fullySanitized && (sharedSan ? sharedSan.fullySanitized : true),
        servers: serversSan.value,
        ...(sharedSan ? { shared: sharedSan.value } : {}),
      },
    };
  }

  const serverRef = typeof params.input.server === 'string' ? params.input.server.trim() : '';
  if (!serverRef) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: 'missing_server',
        message: 'server id or slug is required for list_tools and call_tool',
        sanitized: true,
        fullySanitized: true,
      },
    };
  }

  if (isInternalOnlyDealerPortalTarget({ slug: serverRef, remoteUrl: serverRef })) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        error: 'mcp_internal_only_connector',
        message: 'Internal dealer portal MCP hooks are not exposed via public MCP federation.',
        sanitized: true,
        fullySanitized: true,
      },
    };
  }
  const preClosed = classifyClosedApiMcpTarget({ slug: serverRef, remoteUrl: serverRef });
  if (preClosed.refused) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        error: 'closed_api_refusal',
        target: preClosed.target,
        guidance: preClosed.guidance,
        message: preClosed.guidance,
        sanitized: true,
        fullySanitized: true,
      },
    };
  }
  if (isCommunityMcpBlocked({ slug: serverRef, remoteUrl: serverRef })) {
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

  // Own server first; with an access policy store, fall back to servers shared with this caller. A shared row is the
  // OWNER's row, so every vault read/write below uses rowOwnerId and unsealing stays bound to the owner's user id.
  const resolved = params.accessPolicy
    ? await resolveMcpServerForCaller({
        store: params.accessPolicy,
        vaultStore: params.vaultStore,
        callerUserId: params.userId,
        ref: serverRef,
        ...(params.accessPolicyCacheKey !== undefined ? { cacheKey: params.accessPolicyCacheKey } : {}),
      })
    : null;
  const directRow = resolved ? null : await params.vaultStore.getServer(params.userId, serverRef);
  const serverRefNorm = serverRef.toLowerCase();
  const serverRow = resolved
    ? resolved.ok
      ? resolved.server
      : null
    : directRow && (directRow.id.toLowerCase() === serverRefNorm || directRow.slug.toLowerCase() === serverRefNorm)
      ? directRow
      : null;
  if (resolved?.ok && resolved.shared && serverRow) sharedCtx.row = serverRow;
  const rowOwnerId = serverRow?.userId ?? params.userId;
  if (resolved && !resolved.ok && resolved.status === 409) {
    return {
      status: 409,
      body: { ok: false, visibility: 'private', error: resolved.error, message: resolved.message, sanitized: true, fullySanitized: true },
    };
  }
  if (!serverRow) {
    const refSan = sanitizeConnectorText(serverRef, 80);
    return {
      status: 404,
      body: {
        ok: false,
        visibility: 'private',
        error: 'mcp_server_not_connected',
        message: `No connected MCP server matching "${refSan.text}" found for current user`,
        sanitized: refSan.sanitized,
        fullySanitized: refSan.fullySanitized,
      },
    };
  }
  if (!isValidMcpConnectorSlug(serverRow.slug)) {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: 'invalid_server_slug',
        message: 'Connected MCP server has an invalid slug ("__" and unsafe characters are forbidden)',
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
        error: 'mcp_internal_only_connector',
        message: 'Internal dealer portal MCP hooks cannot be queried via public federation.',
        sanitized: true,
        fullySanitized: true,
      },
    };
  }
  const rowClosed = classifyClosedApiMcpTarget({
    slug: serverRow.slug,
    name: serverRow.name,
    remoteUrl: serverRow.remoteUrl,
    remoteOrigin: serverRow.remoteOrigin,
  });
  if (rowClosed.refused) {
    return {
      status: 403,
      body: {
        ok: false,
        visibility: 'private',
        error: 'closed_api_refusal',
        target: rowClosed.target,
        guidance: rowClosed.guidance,
        message: rowClosed.guidance,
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

  if (action !== 'list_tools' && action !== 'call_tool') {
    return {
      status: 400,
      body: {
        ok: false,
        visibility: 'private',
        error: 'invalid_action',
        message: 'action must be one of "list_connected", "list_tools", or "call_tool"',
      },
    };
  }

  // Virtual OAuth MCP direct REST API mode (e.g., Strava /api/v3, Trailforks, Garmin Connect wellness REST)
  if (isVirtualMcpRestMode(serverRow)) {
    const vAction = action;
    const vToolName = typeof params.input.tool === 'string' ? params.input.tool.trim() : '';
    const vArgs =
      params.input.arguments && typeof params.input.arguments === 'object' && !Array.isArray(params.input.arguments)
        ? params.input.arguments
        : {};
    const virtualDef =
      lookupVirtualOAuthMcp(serverRow.slug) ??
      lookupVirtualOAuthMcp(serverRow.remoteOrigin) ??
      lookupVirtualOAuthMcp(serverRow.remoteUrl);
    const isVirtualReadOnly =
      vAction === 'call_tool' &&
      Boolean(virtualDef?.readOnlyTools.includes(vToolName)) &&
      !virtualDef?.writeTools.includes(vToolName);

    let vCacheKey: string | null = null;
    if (isVirtualReadOnly) {
      vCacheKey = await computeFederatedCallCacheKeyHash({
        userId: userKey,
        serverSlug: serverRow.slug,
        toolName: vToolName,
        arguments: vArgs,
      });
      if (vCacheKey && !params.input.refresh) {
        const hit = getFederatedCachedResult(params.vaultStore, vCacheKey, userKey, now);
        if (hit) {
          return postScrubCallOutput(hit, extraSecrets);
        }
      }
    }

    const execVirtual = async () => {
      const rawOut = await executeVirtualMcpRestCall({
        userId: params.userId,
        serverRow,
        action: vAction,
        ...(vToolName ? { toolName: vToolName } : {}),
        arguments: vArgs,
        allowedMcpTools: [...effectiveAllowedTools],
        ...(params.input.writeConsent !== undefined ? { writeConsent: params.input.writeConsent } : {}),
        vaultStore: params.vaultStore,
        vaultMasterKey: params.vaultMasterKey,
        apiKeyVaultStore: params.apiKeyVaultStore,
        fetchFn,
        selfHost: params.selfHost,
        timeoutMs: params.timeoutMs,
        now,
      });
      return postScrubCallOutput(rawOut, extraSecrets);
    };

    const virtualOut = tracer
      ? await tracer.withSpan(
          'edgefetch.mcp.virtual',
          {
            attributes: {
              'mcp.server': serverRow.slug,
              'mcp.action': vAction,
              ...(vToolName ? { 'mcp.tool': vToolName } : {}),
            },
          },
          async (span) => {
            const res = await execVirtual();
            span.setAttributes({
              'http.status_code': res.status,
              'mcp.ok': Boolean(res.body?.ok),
            });
            return res;
          },
        )
      : await execVirtual();

    if (
      isVirtualReadOnly &&
      vCacheKey &&
      virtualOut.status === 200 &&
      virtualOut.body.ok === true &&
      virtualOut.body.isError !== true &&
      virtualOut.body.fullySanitized !== false
    ) {
      setFederatedCachedResult(
        params.vaultStore,
        vCacheKey,
        { userId: userKey, serverSlug: serverRow.slug, toolName: vToolName, output: virtualOut },
        now,
      );
    }
    return virtualOut;
  }

  if (action === 'list_tools' && !params.input.refresh && serverRow.cachedTools.length > 0) {
    const safeCached = filterVendorListedTools(serverRow, filterSafeCachedMcpTools(serverRow.cachedTools));
    const cachedSan = sanitizeConnectorStructuredValue(safeCached, { baseUrl: serverRow.remoteOrigin });
    return {
      status: 200,
      body: {
        ok: true,
        action: 'list_tools',
        visibility: 'private',
        cached: true,
        server: serverRow.slug,
        domains: serverRow.domains,
        count: safeCached.length,
        sanitized: cachedSan.sanitized,
        fullySanitized: cachedSan.fullySanitized,
        tools: cachedSan.value,
      },
    };
  }

  const inFlightForUser = activeFederatedCallsByUser.get(userKey) ?? 0;
  if (inFlightForUser >= MAX_CONCURRENT_MCP_CALLS_PER_USER) {
    return {
      status: 429,
      body: {
        ok: false,
        visibility: 'private',
        error: 'too_many_concurrent_mcp_queries',
        message: `Too many concurrent federated MCP requests (${MAX_CONCURRENT_MCP_CALLS_PER_USER} max per user).`,
      },
    };
  }
  activeFederatedCallsByUser.set(userKey, inFlightForUser + 1);

  const totalExchangeTimeoutMs = Math.min(REMOTE_MCP_TIMEOUT_MS, Math.max(500, params.timeoutMs ?? REMOTE_MCP_TIMEOUT_MS));
  const exchangeBudget: ExchangeBudgetState = {
    deadlineAt: Date.now() + totalExchangeTimeoutMs,
    remainingBytes: MAX_REMOTE_MCP_RESPONSE_BYTES,
  };

  try {
    if (action === 'list_tools') {
      const execListTools = async (): Promise<QueryMcpCallOutput> => {
        const dec = await resolveDecryptedServerSecret({
          server: serverRow,
          vaultMasterKey: params.vaultMasterKey,
          vaultStore: params.vaultStore,
          now,
        });
        if (!dec.ok) {
          return {
            status: dec.status,
            body: {
              ok: false,
              visibility: 'private',
              error: dec.error,
              message: redactExtraSecretsText(dec.message, null, extraSecrets),
            },
          };
        }
        let activeSecret = dec.secret;
        if (activeSecret?.kind === 'oauth2') {
          const preRef = await refreshDownstreamOAuthIfNeeded({
            server: serverRow,
            secret: activeSecret,
            vaultMasterKey: params.vaultMasterKey,
            vaultStore: params.vaultStore,
            fetchFn,
            selfHost: params.selfHost,
            now,
            deadlineAt: exchangeBudget.deadlineAt,
            tracer,
          });
          if (preRef.ok) activeSecret = preRef.secret;
        }

        let listed = await testAndListRemoteMcpTools({
          remoteUrl: urlCheck.normalized,
          secret: activeSecret,
          transport: serverRow.transport,
          fetchFn,
          selfHost: params.selfHost,
          timeoutMs: Math.max(250, exchangeBudget.deadlineAt - Date.now()),
          tracer,
        });
        if (!listed.ok && listed.isUnauthorized && activeSecret?.kind === 'oauth2' && activeSecret.oauth?.refreshToken) {
          const rotated = await refreshDownstreamOAuthIfNeeded({
            server: serverRow,
            secret: activeSecret,
            forceRefresh: true,
            vaultMasterKey: params.vaultMasterKey,
            vaultStore: params.vaultStore,
            fetchFn,
            selfHost: params.selfHost,
            now,
            deadlineAt: exchangeBudget.deadlineAt,
            tracer,
          });
          if (rotated.ok) {
            listed = await testAndListRemoteMcpTools({
              remoteUrl: urlCheck.normalized,
              secret: rotated.secret,
              transport: serverRow.transport,
              fetchFn,
              selfHost: params.selfHost,
              timeoutMs: Math.max(250, exchangeBudget.deadlineAt - Date.now()),
              tracer,
            });
          }
        }

        if (!listed.ok) {
          const listErrSan = sanitizeConnectorText(listed.message, 240, serverRow.remoteOrigin, activeSecret);
          const cleanErrMsg = redactExtraSecretsText(listErrSan.text, activeSecret, extraSecrets);
          await params.vaultStore.upsertServer({ ...serverRow, lastError: cleanErrMsg, updatedAt: now });
          return {
            status: listed.status,
            body: {
              ok: false,
              visibility: 'private',
              server: serverRow.slug,
              error: listed.error,
              message: cleanErrMsg,
              sanitized: listErrSan.sanitized,
              fullySanitized: listErrSan.fullySanitized,
            },
          };
        }

        const filteredTools = filterVendorListedTools(serverRow, listed.tools);
        const latestRow = (await params.vaultStore.getServer(rowOwnerId, serverRow.slug)) ?? serverRow;
        const liveToolsSan = sanitizeConnectorStructuredValue(filteredTools, {
          baseUrl: serverRow.remoteOrigin,
          redactSecret: activeSecret,
        });
        await params.vaultStore.upsertServer({
          ...latestRow,
          cachedTools: filteredTools,
          toolCount: filteredTools.length,
          lastVerifiedAt: now,
          lastError: null,
          updatedAt: now,
        });

        return {
          status: 200,
          body: {
            ok: true,
            action: 'list_tools',
            visibility: 'private',
            cached: false,
            server: serverRow.slug,
            domains: serverRow.domains,
            count: filteredTools.length,
            sanitized: liveToolsSan.sanitized,
            fullySanitized: liveToolsSan.fullySanitized,
            tools: liveToolsSan.value,
            ...(listed.promptInjectionScrubbed || liveToolsSan.detected ? { promptInjectionScrubbed: true } : {}),
          },
        };
      };

      return tracer
        ? await tracer.withSpan(
            'edgefetch.mcp.list_tools',
            {
              attributes: {
                'mcp.server': serverRow.slug,
                'mcp.transport': serverRow.transport,
                'mcp.refresh': Boolean(params.input.refresh),
              },
            },
            async (span) => {
              const res = await execListTools();
              span.setAttributes({
                'http.status_code': res.status,
                'mcp.ok': Boolean(res.body?.ok),
              });
              return res;
            },
          )
        : await execListTools();
    }

    const toolName = typeof params.input.tool === 'string' ? params.input.tool.trim() : '';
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

    const safeCachedTools = filterSafeCachedMcpTools(serverRow.cachedTools);
    const cachedTool = safeCachedTools.find((t) => t.name === toolName);
    const vendorEntry = lookupOfficialVendorMcp(serverRow.slug) ?? lookupOfficialVendorMcp(serverRow.remoteOrigin);
    const virtualEntry =
      lookupVirtualOAuthMcp(serverRow.slug) ??
      lookupVirtualOAuthMcp(serverRow.remoteOrigin) ??
      lookupVirtualOAuthMcp(serverRow.remoteUrl);

    if (!cachedTool && (serverRow.cachedTools.length > 0 || (!vendorEntry && !virtualEntry))) {
      return {
        status: 403,
        body: {
          ok: false,
          visibility: 'private',
          server: serverRow.slug,
          tool: toolName,
          error: 'mcp_tool_not_permitted',
          message: `Tool "${toolName}" is not in cached tools for connector "${serverRow.slug}". Run list_tools first.`,
          sanitized: true,
          fullySanitized: true,
        },
      };
    }

    const effectiveToolMeta: CachedMcpToolSchema = cachedTool ?? {
      name: toolName,
      readOnlyHint: Boolean(
        vendorEntry?.readOnlyTools.includes(toolName) || virtualEntry?.readOnlyTools.includes(toolName),
      ),
      destructiveHint: false,
      inputSchema: { type: 'object' },
    };

    const vendorPolicy = evaluateVendorMcpToolPolicy({
      slug: serverRow.slug,
      remoteOrigin: serverRow.remoteOrigin,
      remoteUrl: serverRow.remoteUrl,
      toolName,
      toolMeta: effectiveToolMeta,
      allowedMcpTools: effectiveAllowedTools,
      writeConsent: params.input.writeConsent,
    });
    const wasmPermitted = isCachedMcpToolPermitted(
      serverRow.slug,
      effectiveToolMeta,
      effectiveAllowedTools,
      serverRow.remoteOrigin,
      params.input.writeConsent,
    );

    if (!vendorPolicy.permitted || !wasmPermitted) {
      return {
        status: vendorPolicy.permitted ? 403 : vendorPolicy.status,
        body: {
          ok: false,
          visibility: 'private',
          server: serverRow.slug,
          tool: toolName,
          error: vendorPolicy.error ?? 'mcp_tool_not_permitted',
          message:
            vendorPolicy.reason ??
            `Tool "${serverRow.slug}/${toolName}" requires readOnlyHint=true and destructiveHint!=true unless explicitly allow-listed via allowedMcpTools as "${serverRow.slug}/${toolName}".`,
          ...(vendorPolicy.readOnlyOnly ? { readOnlyOnly: true } : {}),
          sanitized: true,
          fullySanitized: true,
        },
      };
    }

    const toolArgs =
      params.input.arguments && typeof params.input.arguments === 'object' && !Array.isArray(params.input.arguments)
        ? params.input.arguments
        : {};

    const isReadOnlyCall =
      effectiveToolMeta.readOnlyHint === true &&
      effectiveToolMeta.destructiveHint !== true &&
      !vendorEntry?.writeTools.includes(toolName) &&
      !virtualEntry?.writeTools.includes(toolName);

    let callCacheKey: string | null = null;
    if (isReadOnlyCall) {
      callCacheKey = await computeFederatedCallCacheKeyHash({
        userId: userKey,
        serverSlug: serverRow.slug,
        toolName,
        arguments: toolArgs,
      });
      if (callCacheKey && !params.input.refresh) {
        const cacheHit = getFederatedCachedResult(params.vaultStore, callCacheKey, userKey, now);
        if (cacheHit) {
          return postScrubCallOutput(cacheHit, extraSecrets);
        }
      }
    }

    const execCallTool = async (): Promise<QueryMcpCallOutput> => {
      const dec = await resolveDecryptedServerSecret({
        server: serverRow,
        vaultMasterKey: params.vaultMasterKey,
        vaultStore: params.vaultStore,
        now,
      });
      if (!dec.ok) {
        return {
          status: dec.status,
          body: {
            ok: false,
            visibility: 'private',
            error: dec.error,
            message: redactExtraSecretsText(dec.message, null, extraSecrets),
          },
        };
      }

      let activeSecret = dec.secret;
      let tokenRefreshed = false;
      if (activeSecret?.kind === 'oauth2') {
        const preRef = await refreshDownstreamOAuthIfNeeded({
          server: serverRow,
          secret: activeSecret,
          vaultMasterKey: params.vaultMasterKey,
          vaultStore: params.vaultStore,
          fetchFn,
          selfHost: params.selfHost,
          now,
          deadlineAt: exchangeBudget.deadlineAt,
          tracer,
        });
        if (!preRef.ok && typeof activeSecret.oauth?.expiresAt === 'number' && activeSecret.oauth.expiresAt <= now) {
          const refErrSan = sanitizeConnectorText(preRef.error, 240, serverRow.remoteOrigin, activeSecret);
          return {
            status: 502,
            body: {
              ok: false,
              visibility: 'private',
              server: serverRow.slug,
              error: 'oauth_refresh_failed',
              message: redactExtraSecretsText(refErrSan.text, activeSecret, extraSecrets),
              sanitized: refErrSan.sanitized,
              fullySanitized: refErrSan.fullySanitized,
            },
          };
        }
        if (preRef.ok) {
          activeSecret = preRef.secret;
          tokenRefreshed = preRef.refreshed;
        }
      }

      const sanitizeBaseUrl = params.baseUrlOverride ?? serverRow.remoteOrigin;
      const invokeToolsCall = async (secretToUse: VaultSecretPayload | null, refreshedFlag: boolean) => {
        const callBody = {
          jsonrpc: '2.0',
          id: `ef-call-${Date.now()}`,
          method: 'tools/call',
          params: { name: toolName, arguments: toolArgs },
        };
        const baseSanitizeOpts = {
          serverSlug: serverRow.slug,
          serverName: serverRow.name,
          remoteOrigin: serverRow.remoteOrigin,
          toolName,
          sanitizeBaseUrl,
          tokenRefreshed: refreshedFlag,
          extraSecrets,
        };
        const direct = await sendSingleRemoteJsonRpc({
          remoteUrl: urlCheck.normalized,
          pinnedOrigin: urlCheck.origin,
          secret: secretToUse,
          rpcBody: callBody,
          transport: serverRow.transport,
          fetchFn,
          selfHost: params.selfHost,
          timeoutMs: totalExchangeTimeoutMs,
          budget: exchangeBudget,
          tracer,
          sanitizeCallOpts: { ...baseSanitizeOpts, allowSessionRetry: true },
        });
        if (direct.ok && direct.needsSessionInit) {
          const initStep = await sendSingleRemoteJsonRpc({
            remoteUrl: urlCheck.normalized,
            pinnedOrigin: urlCheck.origin,
            secret: secretToUse,
            rpcBody: {
              jsonrpc: '2.0',
              id: 'ef-session-init',
              method: 'initialize',
              params: {
                protocolVersion: DOWNSTREAM_PROTOCOL_VERSION,
                capabilities: {},
                clientInfo: { name: 'edgefetch-hub', version: '2.8.49' },
              },
            },
            transport: serverRow.transport,
            fetchFn,
            selfHost: params.selfHost,
            timeoutMs: totalExchangeTimeoutMs,
            budget: exchangeBudget,
            tracer,
          });
          if (initStep.ok && initStep.sessionId) {
            return await sendSingleRemoteJsonRpc({
              remoteUrl: urlCheck.normalized,
              pinnedOrigin: urlCheck.origin,
              secret: secretToUse,
              rpcBody: callBody,
              transport: serverRow.transport,
              sessionId: initStep.sessionId,
              fetchFn,
              selfHost: params.selfHost,
              timeoutMs: totalExchangeTimeoutMs,
              budget: exchangeBudget,
              tracer,
              sanitizeCallOpts: { ...baseSanitizeOpts, allowSessionRetry: false },
            });
          }
        }
        return direct;
      };

      let callRes = await invokeToolsCall(activeSecret, tokenRefreshed);
      if (!callRes.ok && callRes.isUnauthorized && activeSecret?.kind === 'oauth2' && activeSecret.oauth?.refreshToken) {
        const rotated = await refreshDownstreamOAuthIfNeeded({
          server: serverRow,
          secret: activeSecret,
          forceRefresh: true,
          vaultMasterKey: params.vaultMasterKey,
          vaultStore: params.vaultStore,
          fetchFn,
          selfHost: params.selfHost,
          now,
          deadlineAt: exchangeBudget.deadlineAt,
          tracer,
        });
        if (rotated.ok) {
          activeSecret = rotated.secret;
          tokenRefreshed = true;
          callRes = await invokeToolsCall(activeSecret, tokenRefreshed);
        }
      }

      if (!callRes.ok) {
        const netErrSan = sanitizeConnectorText(callRes.message, 400, serverRow.remoteOrigin, activeSecret);
        return {
          status: callRes.status,
          body: {
            ok: false,
            visibility: 'private',
            server: serverRow.slug,
            tool: toolName,
            error: callRes.error,
            message: redactExtraSecretsText(netErrSan.text, activeSecret, extraSecrets),
            sanitized: netErrSan.sanitized,
            fullySanitized: netErrSan.fullySanitized,
          },
        };
      }

      const finalOut = callRes.sanitizedCall
        ? callRes.sanitizedCall
        : callCoreWasmRaw<QueryMcpCallOutput>(
            'mcp_fed_sanitize_call_result',
            {
              serverSlug: serverRow.slug,
              serverName: serverRow.name,
              remoteOrigin: serverRow.remoteOrigin,
              toolName,
              sanitizeBaseUrl,
              selfHost: params.selfHost ?? '',
              tokenRefreshed,
              activeSecret: activeSecret ?? null,
              extraSecrets,
            },
            JSON.stringify(callRes.rpc ?? {}),
          );

      const scrubbedOut = postScrubCallOutput(finalOut, extraSecrets, activeSecret);
      if (
        isReadOnlyCall &&
        callCacheKey &&
        scrubbedOut.status === 200 &&
        scrubbedOut.body.ok === true &&
        scrubbedOut.body.isError !== true &&
        scrubbedOut.body.fullySanitized !== false
      ) {
        setFederatedCachedResult(
          params.vaultStore,
          callCacheKey,
          { userId: userKey, serverSlug: serverRow.slug, toolName, output: scrubbedOut },
          now,
        );
      }
      return scrubbedOut;
    };

    return tracer
      ? await tracer.withSpan(
          'edgefetch.mcp.call_tool',
          {
            attributes: {
              'mcp.server': serverRow.slug,
              'mcp.tool': toolName,
              'mcp.transport': serverRow.transport,
              'mcp.read_only': isReadOnlyCall,
              'mcp.refresh': Boolean(params.input.refresh),
            },
          },
          async (span) => {
            const res = await execCallTool();
            span.setAttributes({
              'http.status_code': res.status,
              'mcp.ok': Boolean(res.body?.ok),
              'mcp.cached': Boolean(res.body?.cached),
            });
            return res;
          },
        )
      : await execCallTool();
  } finally {
    const cur = activeFederatedCallsByUser.get(userKey) ?? 0;
    if (cur <= 1) activeFederatedCallsByUser.delete(userKey);
    else activeFederatedCallsByUser.set(userKey, cur - 1);
  }
}

export interface MatchedConnectedMcp {
  server: PublicMcpServerSummary;
  matchedDomains: string[];
  score: number;
}

export function matchConnectedMcpsForContext(params: {
  servers: readonly StoredMcpServerRow[];
  query?: string;
  urls?: readonly string[];
}): MatchedConnectedMcp[] {
  if (!params.servers || params.servers.length === 0) return [];
  const eligible = params.servers.filter(
    (s) => {
      const m = s as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
      return (
        !isInternalOnlyDealerPortalTarget({ slug: s.slug, name: s.name, remoteUrl: s.remoteUrl, remoteOrigin: s.remoteOrigin }) &&
        !isCommunityMcpBlocked({
          slug: s.slug,
          name: s.name,
          remoteUrl: s.remoteUrl,
          remoteOrigin: s.remoteOrigin,
          trustTier: m.trustTier,
          untrusted: m.untrusted,
          source: m.source,
        }) &&
        !classifyClosedApiMcpTarget({ slug: s.slug, name: s.name, remoteUrl: s.remoteUrl, remoteOrigin: s.remoteOrigin }).refused
      );
    },
  );
  if (eligible.length === 0) return [];
  return callCoreWasm<{ matches: MatchedConnectedMcp[] }>('mcp_fed_match_context', {
    servers: eligible,
    query: params.query ?? '',
    urls: params.urls ?? [],
  }).matches;
}

export async function tryScrapeViaConnectedMcp(params: {
  userId: string;
  targetUrl: string;
  query?: string;
  preferMcp?: boolean;
  allowedServerIds?: ReadonlySet<string>;
  allowedMcpTools?: ReadonlyArray<string> | ReadonlySet<string>;
  requireExplicitReadOnlyHint?: boolean;
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  apiKeyVaultStore?: ApiKeyVaultStore;
  /** Hub access policy: lets scrape auto-routing use servers shared with `userId`. */
  accessPolicy?: AccessPolicyStore;
  accessPolicyCacheKey?: string | object;
  fetchFn?: typeof fetch;
  selfHost?: string;
  tracer?: RequestTracer | null;
}): Promise<{ status: number; via: string; body: Record<string, unknown> } | null> {
  const activeAuth = getActiveCallerAuthContext();
  if (activeAuth && activeAuth.principal.startsWith('oauth:') && !activeAuth.scopes.includes('mcp:call')) {
    return null;
  }

  const parsedAllowed = parseAllowedMcpTools(params.allowedMcpTools);
  if (!parsedAllowed.ok) {
    return null;
  }
  const allowedToolSet = parsedAllowed.allowed;

  const targetCheck = isSafePublicHttpsUrl(params.targetUrl, params.selfHost);
  if (!targetCheck.ok) {
    return null;
  }

  const callable = params.accessPolicy
    ? await listCallableServersForCaller(params.userId, {
        store: params.accessPolicy,
        vaultStore: params.vaultStore,
        ...(params.accessPolicyCacheKey !== undefined ? { cacheKey: params.accessPolicyCacheKey } : {}),
      })
    : { rows: await params.vaultStore.listServers(params.userId), refBySlug: null as Map<string, string> | null };
  const allRows = callable.rows.filter(
    (s) => {
      const m = s as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
      return (
        !isInternalOnlyDealerPortalTarget({ slug: s.slug, name: s.name, remoteUrl: s.remoteUrl, remoteOrigin: s.remoteOrigin }) &&
        !isCommunityMcpBlocked({
          slug: s.slug,
          name: s.name,
          remoteUrl: s.remoteUrl,
          remoteOrigin: s.remoteOrigin,
          trustTier: m.trustTier,
          untrusted: m.untrusted,
          source: m.source,
        }) &&
        !classifyClosedApiMcpTarget({ slug: s.slug, name: s.name, remoteUrl: s.remoteUrl, remoteOrigin: s.remoteOrigin }).refused
      );
    },
  );
  if (allRows.length === 0) return null;

  const { plan } = callCoreWasm<{
    plan: {
      matched: boolean;
      normalizedTarget?: string;
      safeForwardUrl?: string;
      serverSlug?: string;
      toolName?: string;
      toolArguments?: Record<string, unknown>;
    };
  }>('mcp_fed_select_scrape_tool', {
    servers: allRows,
    targetUrl: targetCheck.normalized,
    query: params.query ?? '',
    preferMcp: params.preferMcp === true,
    hasAllowedServerIds: Boolean(params.allowedServerIds),
    allowedServerIds: params.allowedServerIds ? [...params.allowedServerIds] : [],
    allowedTools: [...allowedToolSet],
    requireExplicitReadOnlyHint: params.requireExplicitReadOnlyHint !== false,
    selfHost: params.selfHost ?? '',
  });

  if (!plan.matched || !plan.serverSlug || !plan.toolName || !plan.safeForwardUrl || !plan.normalizedTarget) {
    return null;
  }

  const out = await executeFederatedMcpQuery({
    userId: params.userId,
    ...(params.accessPolicy ? { accessPolicy: params.accessPolicy } : {}),
    ...(params.accessPolicyCacheKey !== undefined ? { accessPolicyCacheKey: params.accessPolicyCacheKey } : {}),
    input: {
      action: 'call_tool',
      server: callable.refBySlug?.get(plan.serverSlug.toLowerCase()) ?? plan.serverSlug,
      tool: plan.toolName,
      arguments: plan.toolArguments ?? {},
    },
    allowedMcpTools: allowedToolSet,
    baseUrlOverride: plan.safeForwardUrl,
    vaultStore: params.vaultStore,
    vaultMasterKey: params.vaultMasterKey,
    apiKeyVaultStore: params.apiKeyVaultStore,
    fetchFn: params.fetchFn,
    selfHost: params.selfHost,
    tracer: params.tracer,
  });

  if (out.status !== 200 || !out.body.ok) {
    return null;
  }
  const safeMarkdown = extractMarkdownFromQueryMcpBody(out.body);
  if (!safeMarkdown.trim()) {
    return null;
  }

  const prevPi = (out.body.promptInjection as { detected?: boolean; scrubbed?: boolean; triggers?: string[] } | undefined) ?? {};
  const wasSanitized = out.body.sanitized === true;
  const wasFullySanitized = Boolean(wasSanitized && out.body.fullySanitized !== false);

  return {
    status: 200,
    via: `mcp:${plan.serverSlug}`,
    body: {
      ok: true,
      cached: false,
      visibility: 'private',
      url: plan.normalizedTarget,
      finalUrl: plan.normalizedTarget,
      status: 200,
      via: `mcp:${plan.serverSlug}`,
      extractorId: `mcp:${plan.serverSlug}:${plan.toolName}`,
      markdown: safeMarkdown,
      sanitized: wasSanitized,
      fullySanitized: wasFullySanitized,
      promptInjection: {
        detected: Boolean(prevPi.detected),
        scrubbed: Boolean(prevPi.scrubbed),
        triggers: Array.isArray(prevPi.triggers) ? prevPi.triggers : [],
      },
      metadata: {
        title: `${plan.serverSlug} — ${plan.toolName}`,
        sourceMcpServer: plan.serverSlug,
        sourceMcpTool: plan.toolName,
        visibility: 'private',
      },
    },
  };
}
