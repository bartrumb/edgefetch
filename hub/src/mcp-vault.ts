/**
 * The vault of the MCP connectors that members add: what a connector is, and how its credentials are sealed. Go
 * (`internal/mcpfed`) decides the format of an envelope and what it is bound to. This file runs the WebCrypto.
 * `mcp-vault-store.ts` keeps the rows, and `mcp-oauth.ts` signs a member in to a server.
 */

import { base64ToBytes, bytesToBase64Url } from './bytes';
import { callCoreWasm } from './wasm-bridge';

export function isSafeMcpIdentifier(raw: string): boolean {
  if (!raw || typeof raw !== 'string') return false;
  return callCoreWasm<{ ok: boolean }>('mcp_vault_is_safe_id', { raw }).ok;
}

export function isValidMcpConnectorSlug(raw: string): boolean {
  if (!raw || typeof raw !== 'string') return false;
  return callCoreWasm<{ ok: boolean }>('mcp_vault_is_valid_slug', { raw }).ok;
}

export function normalizeMcpConnectorSlug(rawName: string): string {
  return callCoreWasm<{ slug: string }>('mcp_vault_normalize_slug', { rawName: String(rawName ?? '') }).slug;
}

export function parseAllowedMcpTools(
  raw: unknown,
): { ok: true; allowed: Set<string> } | { ok: false; error: 'invalid_allowed_mcp_tools'; message: string } {
  if (raw === undefined || raw === null) {
    return { ok: true, allowed: new Set() };
  }
  const items: unknown[] | null = raw instanceof Set ? [...raw] : Array.isArray(raw) ? raw : null;
  if (!items) {
    return {
      ok: false,
      error: 'invalid_allowed_mcp_tools',
      message: 'allowedMcpTools must be an array of exact "<slug>/<tool>" strings.',
    };
  }
  for (const entry of items) {
    if (typeof entry !== 'string') {
      return {
        ok: false,
        error: 'invalid_allowed_mcp_tools',
        message: 'Every allowedMcpTools entry must be a "<slug>/<tool>" string.',
      };
    }
  }
  const res = callCoreWasm<{ ok: boolean; allowed?: string[]; message?: string }>('mcp_vault_parse_allowed_tools', {
    raw: items,
  });
  if (!res.ok) {
    return {
      ok: false,
      error: 'invalid_allowed_mcp_tools',
      message: res.message ?? 'Invalid allowedMcpTools',
    };
  }
  return { ok: true, allowed: new Set(res.allowed ?? []) };
}

export function isCachedMcpToolPermitted(
  serverSlug: string,
  tool: CachedMcpToolSchema,
  allowedMcpTools?: ReadonlySet<string>,
  remoteOrigin?: string,
  writeConsent?: boolean,
): boolean {
  return callCoreWasm<{ permitted: boolean }>('mcp_vault_is_tool_permitted', {
    serverSlug: String(serverSlug ?? ''),
    ...(remoteOrigin ? { remoteOrigin } : {}),
    tool,
    allowed: allowedMcpTools ? [...allowedMcpTools] : [],
    ...(writeConsent !== undefined ? { writeConsent } : {}),
  }).permitted;
}

export const MCP_OAUTH_STATE_TTL_MS = 10 * 60_000;
export const MCP_OAUTH_BIND_COOKIE = '__Host-ef_mcp_oauth_bind';
export const MCP_OAUTH_BIND_COOKIE_DEV = 'ef_mcp_oauth_bind';
export interface CachedMcpToolSchema {
  name: string;
  title?: string;
  description?: string;
  inputSchema: Record<string, unknown>;
  readOnlyHint?: boolean;
  destructiveHint?: boolean;
}

export interface VaultSecretPayload {
  kind: 'headers' | 'oauth2' | 'none';
  pinnedOrigin: string;
  pinnedUrl?: string;
  purpose?: 'user_mcp_servers:credentials';
  serverId?: string;
  slug?: string;
  authType?: 'oauth2' | 'headers' | 'none';
  headers?: Record<string, string>;
  oauth?: {
    accessToken: string;
    refreshToken?: string;
    tokenType?: string;
    expiresAt?: number;
    scope?: string;
    issuer?: string;
    resource?: string;
    tokenEndpoint: string;
    confirmedAuthOrigin?: string;
    clientId: string;
    clientSecret?: string;
  };
}

export interface MaskedAuthSummary {
  authMode: 'oauth2' | 'bearer' | 'headers' | 'none';
  headerNames: string[];
  maskedBadge: string;
  hasRefreshToken?: boolean;
  tokenExpiresAt?: number;
}

export interface StoredMcpServerRow {
  id: string;
  userId: string;
  slug: string;
  name: string;
  remoteUrl: string;
  remoteOrigin: string;
  transport: 'streamable-http' | 'sse';
  authType: 'oauth2' | 'headers' | 'none';
  encryptedCredentials: string | null;
  secretVersion?: number;
  authSummary: MaskedAuthSummary;
  domains: string[];
  autoRouteScrape?: boolean;
  trustTier?: string;
  untrusted?: boolean;
  source?: string;
  cachedTools: CachedMcpToolSchema[];
  toolCount: number;
  enabled: boolean;
  lastVerifiedAt: number | null;
  lastError: string | null;
  createdAt: number;
  updatedAt: number;
}

export interface PublicMcpServerSummary {
  id: string;
  userId: string;
  slug: string;
  name: string;
  remoteUrl: string;
  remoteOrigin: string;
  transport: 'streamable-http' | 'sse';
  authType: 'oauth2' | 'headers' | 'none';
  authSummary: MaskedAuthSummary;
  domains: string[];
  autoRouteScrape: boolean;
  tools: CachedMcpToolSchema[];
  toolCount: number;
  enabled: boolean;
  lastVerifiedAt: number | null;
  lastError: string | null;
  createdAt: number;
  updatedAt: number;
}

export interface PendingMcpOAuthStateRow {
  stateHash: string;
  userId: string;
  slug: string;
  name: string;
  remoteUrl: string;
  remoteOrigin: string;
  transport: 'streamable-http' | 'sse';
  domains: string[];
  autoRouteScrape?: boolean;
  confirmedAuthOrigin?: string;
  encryptedPkceBlob: string;
  expiresAt: number;
}

export interface McpVaultStore {
  readonly cacheScope?: object;
  listServers(userId: string): Promise<StoredMcpServerRow[]> | StoredMcpServerRow[];
  getServer(userId: string, slugOrId: string): Promise<StoredMcpServerRow | null> | StoredMcpServerRow | null;
  upsertServer(row: StoredMcpServerRow): Promise<void> | void;
  resealServerSecret(params: {
    id: string;
    userId: string;
    expectedEncryptedCredentials?: string;
    encryptedCredentials: string;
    secretVersion: number;
    updatedAt: number;
  }): Promise<boolean> | boolean;
  deleteServer(userId: string, slug: string): Promise<boolean> | boolean;
  putOAuthState(row: PendingMcpOAuthStateRow): Promise<void> | void;
  consumeOAuthState(
    stateHash: string,
    userId: string,
    now: number,
  ): Promise<PendingMcpOAuthStateRow | null> | PendingMcpOAuthStateRow | null;
}

// resolveCallerUserId runs on every MCP and admin request. Its answer depends only on its two inputs, and an isolate
// sees few distinct callers, so answers are cached per isolate: a warm isolate never starts the engine for it.
// The rule itself stays in Go (mcpfed.ResolveCallerUserID); this is a cache, not a copy.
const RESOLVED_USER_ID_MEMO_MAX = 256;
const resolvedUserIdMemo = new Map<string, string>();

export function resolveCallerUserId(auth?: { userId?: string; principal?: string } | null): string {
  const rawUserId = typeof auth?.userId === 'string' ? auth.userId : '';
  const rawPrincipal = typeof auth?.principal === 'string' ? auth.principal : '';
  const memoKey = `${rawUserId}\u0000${rawPrincipal}`;
  const memo = resolvedUserIdMemo.get(memoKey);
  if (memo !== undefined) return memo;
  const userId = callCoreWasm<{ userId: string }>('mcp_vault_resolve_user_id', {
    userId: rawUserId,
    principal: rawPrincipal,
  }).userId;
  if (resolvedUserIdMemo.size >= RESOLVED_USER_ID_MEMO_MAX) resolvedUserIdMemo.clear();
  resolvedUserIdMemo.set(memoKey, userId);
  return userId;
}

export function toPublicMcpServerSummary(row: StoredMcpServerRow): PublicMcpServerSummary {
  return callCoreWasm<{ summary: PublicMcpServerSummary }>('mcp_vault_public_summary', { row }).summary;
}

type VaultMasterKeyCheck =
  | { ok: true; key: string }
  | { ok: false; status: 503; error: 'vault_master_key_unconfigured'; message: string };

// The key is fixed for the isolate's lifetime and admin pages check it on every load, so the last answer is reused
// (only the most recent key is kept). hub-secrets.ts shares this memo, so an isolate validates its key once.
let vaultMasterKeyMemo: { input: string; result: VaultMasterKeyCheck } | null = null;

export function validateVaultMasterKey(vaultMasterKey: string | undefined): VaultMasterKeyCheck {
  const input = vaultMasterKey ?? '';
  if (vaultMasterKeyMemo && vaultMasterKeyMemo.input === input) return vaultMasterKeyMemo.result;
  const res = callCoreWasm<{
    ok: boolean;
    key?: string;
    message?: string;
  }>('mcp_vault_validate_master_key', { vaultMasterKey: input });
  const result: VaultMasterKeyCheck =
    !res.ok || !res.key
      ? {
          ok: false,
          status: 503,
          error: 'vault_master_key_unconfigured',
          message: res.message ?? 'VAULT_MASTER_KEY unconfigured',
        }
      : { ok: true, key: res.key };
  vaultMasterKeyMemo = { input, result };
  return result;
}

/** Test hook: forget memoized vault-key checks and caller ids so the next call asks the engine again. */
export function resetVaultMemosForTests(): void {
  vaultMasterKeyMemo = null;
  resolvedUserIdMemo.clear();
}

const vaultTextEncoder = new TextEncoder();

async function deriveVaultAesGcmKey(cleanMasterKey: string, salt: Uint8Array, hkdfInfo: string): Promise<CryptoKey> {
  const baseKey = await crypto.subtle.importKey(
    'raw',
    vaultTextEncoder.encode(cleanMasterKey),
    { name: 'HKDF' },
    false,
    ['deriveKey'],
  );
  return crypto.subtle.deriveKey(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: salt as BufferSource,
      info: vaultTextEncoder.encode(hkdfInfo),
    },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}

/** Seals text under the vault key. Go decides `hkdfInfo`, `aad` and `plaintext`; this only runs WebCrypto. */
export async function sealWithVaultKeyAead(params: {
  cleanKey: string;
  hkdfInfo: string;
  aad: string;
  plaintext: string;
}): Promise<{ saltB64: string; ivB64: string; ctB64: string }> {
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const aesKey = await deriveVaultAesGcmKey(params.cleanKey, salt, params.hkdfInfo);
  const encryptedBuf = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: iv as BufferSource, additionalData: vaultTextEncoder.encode(params.aad) },
    aesKey,
    vaultTextEncoder.encode(params.plaintext),
  );
  return {
    saltB64: bytesToBase64Url(salt),
    ivB64: bytesToBase64Url(iv),
    ctB64: bytesToBase64Url(new Uint8Array(encryptedBuf)),
  };
}

/** Counterpart of `sealWithVaultKeyAead`; returns `null` on any AEAD/UTF-8 failure. */
export async function openWithVaultKeyAead(params: {
  cleanKey: string;
  hkdfInfo: string;
  aad: string;
  saltB64: string;
  ivB64: string;
  ctB64: string;
}): Promise<string | null> {
  try {
    const aesKey = await deriveVaultAesGcmKey(params.cleanKey, base64ToBytes(params.saltB64), params.hkdfInfo);
    const plainBuf = await crypto.subtle.decrypt(
      {
        name: 'AES-GCM',
        iv: base64ToBytes(params.ivB64) as BufferSource,
        additionalData: vaultTextEncoder.encode(params.aad),
      },
      aesKey,
      base64ToBytes(params.ctB64) as BufferSource,
    );
    return new TextDecoder('utf-8', { fatal: true }).decode(plainBuf);
  } catch {
    return null;
  }
}

export async function sealVaultCredentials(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  remoteOrigin: string;
  id?: string;
  serverId?: string;
  slug?: string;
  authType?: 'oauth2' | 'headers' | 'none' | string;
  payload: VaultSecretPayload;
}): Promise<
  | { ok: true; ciphertext: string; secretVersion: number }
  | {
      ok: false;
      status: 400 | 503;
      error: 'vault_master_key_unconfigured' | 'invalid_slug';
      message: string;
    }
> {
  const prep = callCoreWasm<{
    ok: boolean;
    cleanKey?: string;
    hkdfInfo?: string;
    aad?: string;
    plaintext?: string;
    envelopeVersion?: string;
    secretVersion?: number;
    status?: 400 | 503;
    error?: 'vault_master_key_unconfigured' | 'invalid_slug';
    message?: string;
  }>('mcp_vault_prepare_seal', {
    vaultMasterKey: params.vaultMasterKey ?? '',
    userId: params.userId,
    remoteOrigin: params.remoteOrigin,
    ...(params.id !== undefined ? { id: params.id } : {}),
    ...(params.serverId !== undefined ? { serverId: params.serverId } : {}),
    ...(params.slug !== undefined ? { slug: params.slug } : {}),
    ...(params.authType !== undefined ? { authType: params.authType } : {}),
    payload: params.payload,
  });
  if (!prep.ok || !prep.cleanKey || !prep.hkdfInfo || prep.aad === undefined || prep.plaintext === undefined) {
    return {
      ok: false,
      status: prep.status ?? 503,
      error: prep.error ?? 'vault_master_key_unconfigured',
      message: prep.message ?? 'Vault encryption failed',
    };
  }
  const sealed = await sealWithVaultKeyAead({
    cleanKey: prep.cleanKey,
    hkdfInfo: prep.hkdfInfo,
    aad: prep.aad,
    plaintext: prep.plaintext,
  });
  return {
    ok: true,
    ciphertext: `${prep.envelopeVersion ?? 'v2'}.${sealed.saltB64}.${sealed.ivB64}.${sealed.ctB64}`,
    secretVersion: prep.secretVersion ?? 1,
  };
}

export async function unsealVaultCredentials(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  remoteOrigin: string;
  remoteUrl?: string;
  id?: string;
  serverId?: string;
  slug?: string;
  authType?: 'oauth2' | 'headers' | 'none' | string;
  secretVersion?: number;
  ciphertext: string;
}): Promise<
  | { ok: true; payload: VaultSecretPayload; resealedCiphertext?: string; resealedSecretVersion?: number }
  | { ok: false; error: 'vault_master_key_unconfigured' | 'vault_decryption_failed'; message: string }
> {
  if (!params.ciphertext || typeof params.ciphertext !== 'string') {
    return { ok: false, error: 'vault_decryption_failed', message: 'Malformed vault ciphertext envelope' };
  }
  const wireReq = {
    vaultMasterKey: params.vaultMasterKey ?? '',
    userId: params.userId,
    remoteOrigin: params.remoteOrigin,
    ...(params.remoteUrl ? { remoteUrl: params.remoteUrl } : {}),
    ...(params.id !== undefined ? { id: params.id } : {}),
    ...(params.serverId !== undefined ? { serverId: params.serverId } : {}),
    ...(params.slug !== undefined ? { slug: params.slug } : {}),
    ...(params.authType !== undefined ? { authType: params.authType } : {}),
    ...(typeof params.secretVersion === 'number' ? { secretVersion: params.secretVersion } : {}),
    ciphertext: params.ciphertext,
  };
  const prep = callCoreWasm<{
    ok: boolean;
    cleanKey?: string;
    saltB64?: string;
    ivB64?: string;
    ctB64?: string;
    attempts?: Array<{ hkdfInfo: string; aad: string; shouldReseal: boolean; failMessage: string }>;
    error?: 'vault_master_key_unconfigured' | 'vault_decryption_failed';
    message?: string;
  }>('mcp_vault_prepare_unseal', wireReq);
  if (!prep.ok || !prep.cleanKey || !prep.saltB64 || !prep.ivB64 || !prep.ctB64 || !prep.attempts?.length) {
    return {
      ok: false,
      error: prep.error ?? 'vault_decryption_failed',
      message: prep.message ?? 'Vault decryption failed',
    };
  }
  const { cleanKey, saltB64, ivB64, ctB64 } = prep;

  // Older envelopes were sealed with other key information, which Go lists in the order to try.
  let plainText: string | null = null;
  let shouldReseal = false;
  let lastFailMsg = 'AES-256-GCM authentication failed';
  for (const att of prep.attempts) {
    plainText = await openWithVaultKeyAead({ cleanKey, hkdfInfo: att.hkdfInfo, aad: att.aad, saltB64, ivB64, ctB64 });
    if (plainText !== null) {
      shouldReseal = att.shouldReseal;
      break;
    }
    lastFailMsg = att.failMessage;
  }
  if (plainText === null) {
    return { ok: false, error: 'vault_decryption_failed', message: lastFailMsg };
  }

  const verified = callCoreWasm<{
    ok: boolean;
    payload?: VaultSecretPayload;
    needsReseal?: boolean;
    error?: 'vault_master_key_unconfigured' | 'vault_decryption_failed';
    message?: string;
  }>('mcp_vault_verify_unseal', {
    ...wireReq,
    plaintext: plainText,
    attemptShouldReseal: shouldReseal,
  });
  if (!verified.ok || !verified.payload) {
    return {
      ok: false,
      error: verified.error ?? 'vault_decryption_failed',
      message: verified.message ?? 'Vault decryption failed',
    };
  }
  if (verified.needsReseal) {
    const resealed = await sealVaultCredentials({
      vaultMasterKey: prep.cleanKey,
      userId: params.userId,
      remoteOrigin: params.remoteOrigin,
      ...(params.id !== undefined ? { id: params.id } : {}),
      ...(params.serverId !== undefined ? { serverId: params.serverId } : {}),
      ...(params.slug !== undefined ? { slug: params.slug } : {}),
      ...(params.authType !== undefined ? { authType: params.authType } : {}),
      payload: verified.payload,
    });
    if (resealed.ok) {
      return {
        ok: true,
        payload: verified.payload,
        resealedCiphertext: resealed.ciphertext,
        resealedSecretVersion: resealed.secretVersion,
      };
    }
  }
  return { ok: true, payload: verified.payload };
}

export function sanitizeSecretHeadersInput(params: {
  bearerToken?: unknown;
  headers?: unknown;
}): { ok: true; headers: Record<string, string> } | { ok: false; error: string } {
  const hasHeaders = params.headers !== undefined && params.headers !== null;
  if (hasHeaders) {
    if (typeof params.headers !== 'object' || Array.isArray(params.headers)) {
      return { ok: false, error: 'headers must be a JSON object mapping header names to string values' };
    }
    for (const [k, v] of Object.entries(params.headers as Record<string, unknown>)) {
      if (v !== undefined && v !== null && typeof v !== 'string') {
        return { ok: false, error: `Header "${k}" value must be a string` };
      }
      const lowerKey = k.trim().toLowerCase();
      if (
        (lowerKey === 'cookie' || lowerKey === 'cookie2' || lowerKey === 'set-cookie') &&
        v !== undefined &&
        v !== null &&
        String(v).trim() !== ''
      ) {
        return { ok: false, error: `Disallowed reserved HTTP header "${k.trim()}"` };
      }
    }
  }
  const res = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>(
    'mcp_vault_sanitize_headers',
    {
      ...(typeof params.bearerToken === 'string' ? { bearerToken: params.bearerToken } : {}),
      headers: hasHeaders ? params.headers : null,
      hasHeaders,
    },
  );
  if (!res.ok) {
    return { ok: false, error: res.error ?? 'Invalid custom headers' };
  }
  return { ok: true, headers: res.headers ?? {} };
}

export function buildMaskedAuthSummary(payload: VaultSecretPayload): MaskedAuthSummary {
  return callCoreWasm<{ summary: MaskedAuthSummary }>('mcp_vault_masked_auth_summary', { payload }).summary;
}

export function filterSafeCachedMcpTools(rawTools: unknown): CachedMcpToolSchema[] {
  if (!Array.isArray(rawTools)) return [];
  return callCoreWasm<{ tools: CachedMcpToolSchema[] }>('mcp_vault_filter_cached_tools', {
    tools: rawTools.slice(0, 64),
  }).tools;
}
