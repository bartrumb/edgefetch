/**
 * The vault of the MCP connectors that members add: what a connector is, and how its credentials are sealed. Go
 * (`internal/mcpfed`) decides the format of an envelope and what it is bound to. This file runs the WebCrypto.
 * `mcp-vault-store.ts` keeps the rows, and `mcp-oauth.ts` signs a member in to a server.
 */

import { base64ToBytes, bytesToBase64Url } from './bytes';
import { callCoreWasm } from './wasm-bridge';

export function isValidMcpConnectorSlug(raw: string): boolean {
  return callCoreWasm<{ ok: boolean }>('mcp_vault_is_valid_slug', { raw }).ok;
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

/** What something sealed is bound to. Go decides it. */
export interface VaultBinding {
  cleanKey: string;
  hkdfInfo: string;
  aad: string;
}

export interface VaultOpening extends VaultBinding {
  saltB64: string;
  ivB64: string;
  ctB64: string;
}

/** Seals text under the vault key. */
export async function sealWithVaultKeyAead(params: VaultBinding & { plaintext: string }): Promise<{ saltB64: string; ivB64: string; ctB64: string }> {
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
export async function openWithVaultKeyAead(params: VaultOpening): Promise<string | null> {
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

/** The row that credentials belong to. They open for that row only. */
interface CredentialOwner {
  vaultMasterKey: string | undefined;
  userId: string;
  remoteOrigin: string;
  id?: string;
  slug?: string;
  authType?: string;
}

type VaultRefusal = { ok: false; status: number; error: string; message: string };

export async function sealVaultCredentials(
  params: CredentialOwner & { payload: VaultSecretPayload },
): Promise<{ ok: true; ciphertext: string; secretVersion: number } | VaultRefusal> {
  const step = callCoreWasm<
    (VaultBinding & { ok: true; plaintext: string; envelopeVersion: string; secretVersion: number }) | VaultRefusal
  >('mcp_vault_prepare_seal', params);
  if (!step.ok) return step;
  const { saltB64, ivB64, ctB64 } = await sealWithVaultKeyAead(step);
  return { ok: true, ciphertext: `${step.envelopeVersion}.${saltB64}.${ivB64}.${ctB64}`, secretVersion: step.secretVersion };
}

/** `resealed` is set when the credentials were sealed in an older way. It should then replace what is stored. */
export async function unsealVaultCredentials(
  params: CredentialOwner & { remoteUrl?: string; secretVersion?: number; ciphertext: string },
): Promise<{ ok: true; payload: VaultSecretPayload; resealed?: { ciphertext: string; secretVersion: number } } | VaultRefusal> {
  // Older envelopes were sealed with other key information, which Go lists in the order to try.
  type Attempt = Pick<VaultBinding, 'hkdfInfo' | 'aad'> & { shouldReseal: boolean; failMessage: string };
  const step = callCoreWasm<(Omit<VaultOpening, 'hkdfInfo' | 'aad'> & { ok: true; attempts: Attempt[] }) | VaultRefusal>(
    'mcp_vault_prepare_unseal',
    params,
  );
  if (!step.ok) return step;
  let message = '';
  for (const { hkdfInfo, aad, shouldReseal, failMessage } of step.attempts) {
    const plaintext = await openWithVaultKeyAead({ ...step, hkdfInfo, aad });
    if (plaintext === null) {
      message = failMessage;
      continue;
    }
    const opened = callCoreWasm<{ ok: true; payload: VaultSecretPayload; needsReseal?: boolean } | VaultRefusal>(
      'mcp_vault_verify_unseal',
      { ...params, plaintext, shouldReseal },
    );
    if (!opened.ok) return opened;
    const { payload, needsReseal } = opened;
    const resealed = needsReseal ? await sealVaultCredentials({ ...params, payload }) : null;
    return { ok: true, payload, ...(resealed?.ok ? { resealed } : {}) };
  }
  return { ok: false, status: 500, error: 'vault_decryption_failed', message };
}

/** `mcpfed.Connector`: a server under the name and for the sites that its owner gave it. */
export type Connector = Pick<
  StoredMcpServerRow,
  'slug' | 'name' | 'remoteUrl' | 'remoteOrigin' | 'transport' | 'authType' | 'authSummary' | 'domains' | 'autoRouteScrape' | 'enabled'
>;

/** How a server answered when it was asked for its tools. */
type ConnectorTest = { ok: true; tools: CachedMcpToolSchema[] } | { ok: false; message: string };

interface ConnectorRow {
  row: StoredMcpServerRow;
  /** What the owner may see of it. */
  server: PublicMcpServerSummary;
}

/** Seals and stores a connector, in place of the owner's earlier one with the same slug. */
export async function storeConnector(params: {
  connector: Connector;
  secret: VaultSecretPayload;
  test?: ConnectorTest;
  userId: string;
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  now: number;
}): Promise<({ ok: true } & ConnectorRow) | VaultRefusal> {
  const { connector, secret, test, userId, vaultStore, vaultMasterKey, now: nowMs } = params;
  const { slug, authType, remoteOrigin } = connector;
  const existing = await vaultStore.getServer(userId, slug);
  const id = existing?.id ?? `mcp_${crypto.randomUUID().replace(/-/g, '').slice(0, 20)}`;
  const sealed =
    authType === 'none'
      ? null
      : await sealVaultCredentials({ vaultMasterKey, userId, id, slug, authType, remoteOrigin, payload: secret });
  if (sealed && !sealed.ok) return sealed;
  const stored = callCoreWasm<ConnectorRow>('mcp_connector_row', { connector, id, userId, existing, sealed, test, nowMs });
  await vaultStore.upsertServer(stored.row);
  return { ok: true, ...stored };
}

/** Notes how a test of a stored connector went. */
export async function storeConnectorTest(
  existing: StoredMcpServerRow,
  test: ConnectorTest,
  vaultStore: McpVaultStore,
): Promise<PublicMcpServerSummary> {
  const { row, server } = callCoreWasm<ConnectorRow>('mcp_connector_row', { existing, test, nowMs: Date.now() });
  await vaultStore.upsertServer(row);
  return server;
}

export function filterSafeCachedMcpTools(rawTools: unknown): CachedMcpToolSchema[] {
  if (!Array.isArray(rawTools) || rawTools.length === 0) return [];
  return callCoreWasm<{ tools: CachedMcpToolSchema[] }>('mcp_vault_filter_cached_tools', { tools: rawTools }).tools;
}
