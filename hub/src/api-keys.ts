/**
 * Shared `api.data.gov` & Official API Key Resolution + Encrypted Per-User Vault Helper (`hub/src/api-keys.ts`).
 *
 * Pure provider specs, multi-host routing, companion header/secret resolution, outbound auth header/query construction,
 * key hints, endpoint path comparison, and multi-encoding secret redaction live in Go (`internal/extract/official_api_providers.go`)
 * and execute via `edgefetch-core.wasm`. This module retains only SQLite `user_api_keys` persistence, WebCrypto
 * (`HKDF-SHA256` + `AES-256-GCM`, `SHA-256` key-scope hashing, PodcastIndex `SHA-1` request signing), async Vault/env
 * resolution, and origin-pinned `fetch()` / `robots.txt` / host-lock I/O.
 */

import {
  DEFAULT_EDGEFETCH_UA,
  isValidUserAgentHeaderValue,
  resolveAdapterPolicyForUrl,
  resolveUserAgentProfile,
} from './adapter-policy';
import { isSafePublicHttpsUrl } from './mcp-registry';
import { validateVaultMasterKey, unsealVaultCredentials, type McpVaultStore, type SqlStorageLike } from './mcp-vault';
import { sanitizeErrorMessageForSpan, sanitizeUrlForSpan } from './otel';
import {
  acquireOverflowHostLock,
  DNS_NOT_FOUND_MESSAGE,
  fetchOverflowRobots,
  getProcessHostLastFetchAt,
  isRobotsAllowed,
  recordProcessHostFetch,
} from './overflow';
import { callCoreWasm, callCoreWasmRawString } from './wasm-bridge';

export const API_KEYS_VAULT_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS user_api_keys (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT 'owner',
    provider TEXT NOT NULL,
    encrypted_key TEXT NOT NULL,
    key_hint TEXT NOT NULL DEFAULT '',
    secret_version INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (user_id, provider)
  );
  CREATE INDEX IF NOT EXISTS idx_user_api_keys_user ON user_api_keys(user_id);
`;

let cachedDataGovIds: Set<string> | null = null;
function getDataGovSet(): Set<string> {
  if (!cachedDataGovIds) {
    const res = callCoreWasm<{ ids?: string[] }>('official_api_helper', { kind: 'data_gov_ids' });
    cachedDataGovIds = new Set(res.ids ?? []);
  }
  return cachedDataGovIds;
}

export const DATA_GOV_ADAPTER_IDS: ReadonlySet<string> = {
  get size(): number {
    return getDataGovSet().size;
  },
  has(value: string): boolean {
    return getDataGovSet().has(value);
  },
  forEach(callbackfn: (value: string, value2: string, set: ReadonlySet<string>) => void, thisArg?: unknown): void {
    getDataGovSet().forEach((v) => callbackfn.call(thisArg, v, v, DATA_GOV_ADAPTER_IDS));
  },
  entries(): SetIterator<[string, string]> {
    return getDataGovSet().entries();
  },
  keys(): SetIterator<string> {
    return getDataGovSet().keys();
  },
  values(): SetIterator<string> {
    return getDataGovSet().values();
  },
  [Symbol.iterator](): SetIterator<string> {
    return getDataGovSet()[Symbol.iterator]();
  },
};

export interface OfficialApiKeyInjection {
  kind: 'header' | 'query';
  name: string;
  prefix?: string;
}

export interface OfficialApiKeyProviderSpec {
  provider: string;
  envKeyName: string;
  vaultProvider: string;
  aliases?: readonly string[];
  fallbackDemoKey?: string;
  defaultInjection?: OfficialApiKeyInjection;
}

export function normalizeApiKeyUserId(rawUserId?: string): string {
  return callCoreWasm<{ userId: string }>('official_api_helper', {
    kind: 'normalize',
    userId: typeof rawUserId === 'string' ? rawUserId : '',
  }).userId;
}

export function normalizeProviderId(rawProvider: string): string {
  return callCoreWasm<{ provider: string }>('official_api_helper', {
    kind: 'normalize',
    provider: typeof rawProvider === 'string' ? rawProvider : '',
  }).provider;
}

export function makeKeyHint(apiKey: string): string {
  return callCoreWasm<{ hint: string }>('official_api_helper', {
    kind: 'key_hint',
    apiKey: typeof apiKey === 'string' ? apiKey : '',
  }).hint;
}

export function resolveOfficialApiProviderSpec(providerOrAdapter: string): OfficialApiKeyProviderSpec {
  return callCoreWasm<{ spec: OfficialApiKeyProviderSpec }>('official_api_helper', {
    kind: 'spec',
    provider: providerOrAdapter,
  }).spec;
}

export function resolveOfficialApiProviderSpecForUrl(
  providerOrAdapter: string,
  targetUrl?: string,
): OfficialApiKeyProviderSpec {
  if (!targetUrl) return resolveOfficialApiProviderSpec(providerOrAdapter);
  return callCoreWasm<{ spec: OfficialApiKeyProviderSpec }>('official_api_helper', {
    kind: 'spec_for_url',
    provider: providerOrAdapter,
    targetUrl,
  }).spec;
}

function stringMapFromUnknownRecord(raw: unknown): Record<string, string> | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  let out: Record<string, string> | undefined;
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    if (typeof v === 'string') {
      out ??= {};
      out[k] = v;
    }
  }
  return out;
}

export function extractSensitiveHeaderSecrets(extraHeaders?: Record<string, string>): string[] {
  if (!extraHeaders || Object.keys(extraHeaders).length === 0) return [];
  return (
    callCoreWasm<{ secrets?: string[] }>('official_api_helper', {
      kind: 'sensitive_headers',
      extraHeaders,
    }).secrets ?? []
  );
}

interface GoOfficialExtraOutput {
  extraHeaders?: Record<string, string>;
  extraSecrets?: string[];
  podcastIndexApiSecret?: string;
}

function callGoOfficialExtra(params: {
  kind: 'extra' | 'extra_secrets';
  provider: string;
  targetUrl?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  baseHeaders?: Record<string, string>;
  extraHeaders?: Record<string, string>;
  includeNonce?: boolean;
}): GoOfficialExtraOutput {
  const callerMap = extractCallerApiKeysMap(params.callerApiKeys, params.callerHeaders);
  return callCoreWasm<GoOfficialExtraOutput>('official_api_helper', {
    kind: params.kind,
    provider: params.provider,
    ...(params.targetUrl ? { targetUrl: params.targetUrl } : {}),
    ...(Object.keys(callerMap).length > 0 ? { callerApiKeys: callerMap } : {}),
    ...(stringMapFromUnknownRecord(params.callerHeaders) ? { callerHeaders: stringMapFromUnknownRecord(params.callerHeaders) } : {}),
    ...(stringMapFromUnknownRecord(params.env) ? { env: stringMapFromUnknownRecord(params.env) } : {}),
    ...(params.baseHeaders ? { baseHeaders: params.baseHeaders } : {}),
    ...(params.extraHeaders ? { extraHeaders: params.extraHeaders } : {}),
    ...(params.includeNonce ? { randomNonce: crypto.randomUUID().slice(0, 12) } : {}),
  });
}

export function resolveOfficialApiExtraHeaders(params: {
  provider: string;
  targetUrl?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  baseHeaders?: Record<string, string>;
}): Record<string, string> | undefined {
  const res = callGoOfficialExtra({
    kind: 'extra',
    provider: params.provider,
    targetUrl: params.targetUrl,
    callerApiKeys: params.callerApiKeys,
    callerHeaders: params.callerHeaders,
    env: params.env,
    baseHeaders: params.baseHeaders,
    includeNonce: true,
  });
  return res.extraHeaders && Object.keys(res.extraHeaders).length > 0 ? res.extraHeaders : undefined;
}

export function resolveOfficialApiExtraSecrets(params: {
  provider: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  extraHeaders?: Record<string, string>;
}): string[] {
  return (
    callGoOfficialExtra({
      kind: 'extra_secrets',
      provider: params.provider,
      callerApiKeys: params.callerApiKeys,
      callerHeaders: params.callerHeaders,
      env: params.env,
      extraHeaders: params.extraHeaders,
    }).extraSecrets ?? []
  );
}

export async function resolveOfficialApiExtraHeadersAsync(params: {
  provider: string;
  apiKey?: string;
  targetUrl?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  baseHeaders?: Record<string, string>;
  nowMs?: number;
}): Promise<Record<string, string> | undefined> {
  const res = callGoOfficialExtra({
    kind: 'extra',
    provider: params.provider,
    targetUrl: params.targetUrl,
    callerApiKeys: params.callerApiKeys,
    callerHeaders: params.callerHeaders,
    env: params.env,
    baseHeaders: params.baseHeaders,
    includeNonce: true,
  });
  const out: Record<string, string> = res.extraHeaders ? { ...res.extraHeaders } : {};
  if (res.podcastIndexApiSecret && params.apiKey) {
    const authDate = String(Math.floor((params.nowMs ?? Date.now()) / 1000));
    const digest = await crypto.subtle.digest(
      'SHA-1',
      apiKeyEncoder.encode(`${params.apiKey}${res.podcastIndexApiSecret}${authDate}`),
    );
    const view = new Uint8Array(digest);
    let authHash = '';
    for (let i = 0; i < view.length; i++) {
      authHash += view[i]!.toString(16).padStart(2, '0');
    }
    out['X-Auth-Key'] = params.apiKey;
    out['X-Auth-Date'] = authDate;
    out['Authorization'] = authHash;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

const apiKeyEncoder = new TextEncoder();
const apiKeyDecoder = new TextDecoder();

function bytesToB64Url(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.byteLength; i++) {
    bin += String.fromCharCode(bytes[i]!);
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function b64UrlToBytes(raw: string): Uint8Array {
  const b64 = raw.replace(/-/g, '+').replace(/_/g, '/');
  const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

async function sha256Hex(input: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', apiKeyEncoder.encode(input));
  const view = new Uint8Array(digest);
  let hex = '';
  for (let i = 0; i < view.length; i++) {
    hex += view[i]!.toString(16).padStart(2, '0');
  }
  return hex;
}

async function deriveApiKeyVaultAesKey(cleanMasterKey: string, salt: Uint8Array): Promise<CryptoKey> {
  const baseKey = await crypto.subtle.importKey(
    'raw',
    apiKeyEncoder.encode(cleanMasterKey),
    { name: 'HKDF' },
    false,
    ['deriveKey'],
  );
  return crypto.subtle.deriveKey(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: salt as BufferSource,
      info: apiKeyEncoder.encode('edgefetch-user-api-keys-v1'),
    },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}

function buildApiKeyVaultAad(userId: string, provider: string, secretVersion = 1): Uint8Array {
  return apiKeyEncoder.encode(
    JSON.stringify({
      v: 1,
      purpose: 'user_api_keys',
      userId,
      provider,
      secretVersion,
    }),
  );
}

function sanitizeApiKeySecretValue(rawKey: string): string | null {
  if (typeof rawKey !== 'string') return null;
  const trimmed = rawKey.trim();
  if (!trimmed || trimmed.length > 2048 || trimmed.includes('\r') || trimmed.includes('\n') || trimmed.includes('\0')) {
    return null;
  }
  return trimmed;
}

export interface StoredUserApiKeyRow {
  id: string;
  userId: string;
  provider: string;
  encryptedKey: string;
  keyHint: string;
  secretVersion: number;
  createdAt: number;
  updatedAt: number;
}

export interface PublicUserApiKeySummary {
  provider: string;
  keyHint: string;
  secretVersion: number;
  createdAt: number;
  updatedAt: number;
}

export async function sealUserApiKey(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  provider: string;
  apiKey: string;
}): Promise<{ ok: true; encryptedKey: string; keyHint: string } | { ok: false; status: 400 | 503; error: string; message: string }> {
  const mk = validateVaultMasterKey(params.vaultMasterKey);
  if (!mk.ok) return mk;
  const cleanKey = sanitizeApiKeySecretValue(params.apiKey);
  if (!cleanKey) {
    return { ok: false, status: 400, error: 'invalid_api_key', message: 'API key must be a non-empty single-line string.' };
  }
  const safeUser = normalizeApiKeyUserId(params.userId);
  const safeProvider = normalizeProviderId(params.provider);
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const aesKey = await deriveApiKeyVaultAesKey(mk.key, salt);
  const aad = buildApiKeyVaultAad(safeUser, safeProvider, 1);
  const plaintext = apiKeyEncoder.encode(
    JSON.stringify({
      v: 1,
      userId: safeUser,
      provider: safeProvider,
      apiKey: cleanKey,
    }),
  );
  const ct = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad as BufferSource },
    aesKey,
    plaintext,
  );
  const envelope = JSON.stringify({
    v: 1,
    alg: 'HKDF-SHA256-AES-256-GCM',
    salt: bytesToB64Url(salt),
    iv: bytesToB64Url(iv),
    ct: bytesToB64Url(new Uint8Array(ct)),
  });
  return {
    ok: true,
    encryptedKey: envelope,
    keyHint: makeKeyHint(cleanKey),
  };
}

export async function unsealUserApiKey(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  provider: string;
  encryptedKey: string;
  secretVersion?: number;
}): Promise<{ ok: true; apiKey: string } | { ok: false; status: 403 | 500 | 503; error: string; message: string }> {
  const mk = validateVaultMasterKey(params.vaultMasterKey);
  if (!mk.ok) return mk;
  const safeUser = normalizeApiKeyUserId(params.userId);
  const safeProvider = normalizeProviderId(params.provider);

  let envObj: { v?: number; salt?: string; iv?: string; ct?: string };
  try {
    envObj = JSON.parse(params.encryptedKey) as { v?: number; salt?: string; iv?: string; ct?: string };
  } catch {
    return { ok: false, status: 500, error: 'vault_corrupt_ciphertext', message: 'Encrypted API key envelope is invalid.' };
  }
  if (!envObj || envObj.v !== 1 || typeof envObj.salt !== 'string' || typeof envObj.iv !== 'string' || typeof envObj.ct !== 'string') {
    return { ok: false, status: 500, error: 'vault_corrupt_ciphertext', message: 'Encrypted API key envelope has invalid format.' };
  }
  try {
    const salt = b64UrlToBytes(envObj.salt);
    const iv = b64UrlToBytes(envObj.iv);
    const ct = b64UrlToBytes(envObj.ct);
    const aesKey = await deriveApiKeyVaultAesKey(mk.key, salt);
    const aad = buildApiKeyVaultAad(safeUser, safeProvider, params.secretVersion ?? 1);
    const pt = await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad as BufferSource },
      aesKey,
      ct as BufferSource,
    );
    const parsed = JSON.parse(apiKeyDecoder.decode(pt)) as { userId?: string; provider?: string; apiKey?: string };
    if (parsed.userId !== safeUser || parsed.provider !== safeProvider || typeof parsed.apiKey !== 'string' || !parsed.apiKey) {
      return { ok: false, status: 403, error: 'vault_user_mismatch', message: 'API key vault identity mismatch.' };
    }
    return { ok: true, apiKey: parsed.apiKey };
  } catch {
    return { ok: false, status: 403, error: 'vault_unseal_failed', message: 'Unable to unseal API key for this user and provider.' };
  }
}

export interface ApiKeyVaultStore {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
  setApiKey(params: {
    userId: string;
    provider: string;
    apiKey: string;
    vaultMasterKey: string | undefined;
    now?: number;
  }): Promise<{ ok: true; summary: PublicUserApiKeySummary } | { ok: false; status: 400 | 503; error: string; message: string }>;
  getApiKey(params: {
    userId: string;
    provider: string;
    vaultMasterKey: string | undefined;
  }): Promise<{ ok: true; apiKey: string } | { ok: false; status: 403 | 404 | 500 | 503; error: string; message: string }>;
}

function attachApiKeyHelpers(base: {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
}): ApiKeyVaultStore {
  return {
    ...base,
    async setApiKey({ userId, provider, apiKey, vaultMasterKey, now = Date.now() }) {
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const sealed = await sealUserApiKey({
        vaultMasterKey,
        userId: safeUser,
        provider: safeProvider,
        apiKey,
      });
      if (!sealed.ok) return sealed;
      const existing = await base.getEncryptedRow(safeUser, safeProvider);
      const row: StoredUserApiKeyRow = {
        id: existing?.id ?? `${safeUser}:${safeProvider}`,
        userId: safeUser,
        provider: safeProvider,
        encryptedKey: sealed.encryptedKey,
        keyHint: sealed.keyHint,
        secretVersion: 1,
        createdAt: existing?.createdAt ?? now,
        updatedAt: now,
      };
      await base.putEncryptedRow(row);
      return {
        ok: true,
        summary: {
          provider: row.provider,
          keyHint: row.keyHint,
          secretVersion: row.secretVersion,
          createdAt: row.createdAt,
          updatedAt: row.updatedAt,
        },
      };
    },
    async getApiKey({ userId, provider, vaultMasterKey }) {
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const row = await base.getEncryptedRow(safeUser, safeProvider);
      if (!row) {
        return { ok: false, status: 404, error: 'not_found', message: 'No stored API key for this user and provider.' };
      }
      if (row.userId !== safeUser || row.provider !== safeProvider) {
        return { ok: false, status: 403, error: 'vault_user_mismatch', message: 'API key vault row identity mismatch.' };
      }
      return unsealUserApiKey({
        vaultMasterKey,
        userId: safeUser,
        provider: safeProvider,
        encryptedKey: row.encryptedKey,
        secretVersion: row.secretVersion,
      });
    },
  };
}

export function createApiKeyVaultStore(base: {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
}): ApiKeyVaultStore {
  return attachApiKeyHelpers(base);
}

export function createSqliteApiKeyVaultStore(sql: SqlStorageLike): ApiKeyVaultStore {
  let initialized = false;
  const ensureTable = () => {
    if (initialized) return;
    sql.exec(
      `CREATE TABLE IF NOT EXISTS user_api_keys (
        id TEXT PRIMARY KEY,
        user_id TEXT NOT NULL DEFAULT 'owner',
        provider TEXT NOT NULL,
        encrypted_key TEXT NOT NULL,
        key_hint TEXT NOT NULL DEFAULT '',
        secret_version INTEGER NOT NULL DEFAULT 1,
        created_at INTEGER NOT NULL,
        updated_at INTEGER NOT NULL,
        UNIQUE (user_id, provider)
      )`,
    );
    sql.exec('CREATE INDEX IF NOT EXISTS idx_user_api_keys_user ON user_api_keys(user_id)');
    initialized = true;
  };
  return attachApiKeyHelpers({
    getEncryptedRow(userId, provider) {
      ensureTable();
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const row = sql
        .exec<{
          id: string;
          user_id: string;
          provider: string;
          encrypted_key: string;
          key_hint: string;
          secret_version: number;
          created_at: number;
          updated_at: number;
        }>(
          'SELECT id, user_id, provider, encrypted_key, key_hint, secret_version, created_at, updated_at FROM user_api_keys WHERE user_id = ? AND provider = ?',
          safeUser,
          safeProvider,
        )
        .toArray()[0];
      if (!row) return null;
      return {
        id: row.id,
        userId: row.user_id,
        provider: row.provider,
        encryptedKey: row.encrypted_key,
        keyHint: row.key_hint,
        secretVersion: row.secret_version,
        createdAt: row.created_at,
        updatedAt: row.updated_at,
      };
    },
    putEncryptedRow(row) {
      ensureTable();
      sql.exec(
        `INSERT INTO user_api_keys (id, user_id, provider, encrypted_key, key_hint, secret_version, created_at, updated_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(user_id, provider) DO UPDATE SET
           encrypted_key = excluded.encrypted_key,
           key_hint = excluded.key_hint,
           secret_version = excluded.secret_version,
           updated_at = excluded.updated_at`,
        row.id,
        row.userId,
        row.provider,
        row.encryptedKey,
        row.keyHint,
        row.secretVersion,
        row.createdAt,
        row.updatedAt,
      );
    },
    listUserKeys(userId) {
      ensureTable();
      const safeUser = normalizeApiKeyUserId(userId);
      return sql
        .exec<{
          provider: string;
          key_hint: string;
          secret_version: number;
          created_at: number;
          updated_at: number;
        }>(
          'SELECT provider, key_hint, secret_version, created_at, updated_at FROM user_api_keys WHERE user_id = ? ORDER BY provider ASC',
          safeUser,
        )
        .toArray()
        .map((r) => ({
          provider: r.provider,
          keyHint: r.key_hint,
          secretVersion: r.secret_version,
          createdAt: r.created_at,
          updatedAt: r.updated_at,
        }));
    },
    deleteUserKey(userId, provider) {
      ensureTable();
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const existing = sql
        .exec<{ id: string }>('SELECT id FROM user_api_keys WHERE user_id = ? AND provider = ?', safeUser, safeProvider)
        .toArray()[0];
      if (!existing) return false;
      sql.exec('DELETE FROM user_api_keys WHERE user_id = ? AND provider = ?', safeUser, safeProvider);
      return true;
    },
  });
}

export function createInMemoryApiKeyVaultStore(): ApiKeyVaultStore {
  const rows = new Map<string, StoredUserApiKeyRow>();
  const keyFor = (userId: string, provider: string) => `${normalizeApiKeyUserId(userId)}\u0000${normalizeProviderId(provider)}`;
  return attachApiKeyHelpers({
    getEncryptedRow(userId, provider) {
      const row = rows.get(keyFor(userId, provider));
      return row ? { ...row } : null;
    },
    putEncryptedRow(row) {
      rows.set(keyFor(row.userId, row.provider), { ...row });
    },
    listUserKeys(userId) {
      const safeUser = normalizeApiKeyUserId(userId);
      const out: PublicUserApiKeySummary[] = [];
      for (const row of rows.values()) {
        if (row.userId === safeUser) {
          out.push({
            provider: row.provider,
            keyHint: row.keyHint,
            secretVersion: row.secretVersion,
            createdAt: row.createdAt,
            updatedAt: row.updatedAt,
          });
        }
      }
      out.sort((a, b) => a.provider.localeCompare(b.provider));
      return out;
    },
    deleteUserKey(userId, provider) {
      return rows.delete(keyFor(userId, provider));
    },
  });
}

export type OfficialApiKeySource = 'vault' | 'caller' | 'env' | 'demo';

export type ResolveOfficialApiKeyResult =
  | {
      ok: true;
      apiKey: string;
      source: OfficialApiKeySource;
      provider: string;
      envKeyName: string;
      vaultProvider: string;
      requiresPrivateVisibility: boolean;
      keyScope: string;
    }
  | {
      ok: false;
      outcome: 'key_required' | 'vault_error';
      status: 422 | 403 | 500 | 503;
      error: string;
      adapter: string;
      provider: string;
      envKeyName: string;
      vaultProvider: string;
      message: string;
    };

function extractCallerApiKeysMap(callerApiKeys: unknown, callerHeaders?: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  const assignEntry = (k: unknown, v: unknown) => {
    if (typeof k !== 'string' || typeof v !== 'string') return;
    const cleanKey = sanitizeApiKeySecretValue(v);
    if (!cleanKey) return;
    const rawName = k.trim();
    if (!rawName) return;
    out[rawName] = cleanKey;
    out[normalizeProviderId(rawName)] = cleanKey;
  };

  if (callerApiKeys && typeof callerApiKeys === 'object' && !Array.isArray(callerApiKeys)) {
    for (const [k, v] of Object.entries(callerApiKeys as Record<string, unknown>)) {
      assignEntry(k, v);
    }
  }
  if (callerHeaders && typeof callerHeaders === 'object' && !Array.isArray(callerHeaders)) {
    for (const [hk, hv] of Object.entries(callerHeaders as Record<string, unknown>)) {
      if (typeof hv !== 'string') continue;
      const lower = hk.trim().toLowerCase();
      if (lower === 'x-edgefetch-api-keys') {
        try {
          const parsed = JSON.parse(hv) as Record<string, unknown>;
          if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
            for (const [pk, pv] of Object.entries(parsed)) assignEntry(pk, pv);
          }
        } catch {
          // ignore malformed caller key header
        }
      } else if (lower === 'x-data-gov-api-key') {
        assignEntry('api-data-gov', hv);
      }
    }
  }
  return out;
}

export function hasExplicitCallerApiKeys(payload: unknown, headers?: unknown): boolean {
  const obj = payload && typeof payload === 'object' && !Array.isArray(payload) ? (payload as Record<string, unknown>) : {};
  const map = extractCallerApiKeysMap(obj.apiKeys, headers ?? obj.headers);
  return Object.keys(map).length > 0;
}

export async function computeCallerApiKeysScopeHash(payload: unknown, headers?: unknown): Promise<string | undefined> {
  const obj = payload && typeof payload === 'object' && !Array.isArray(payload) ? (payload as Record<string, unknown>) : {};
  const map = extractCallerApiKeysMap(obj.apiKeys, headers ?? obj.headers);
  const entries = Object.entries(map).sort((a, b) => a[0].localeCompare(b[0]));
  if (entries.length === 0) return undefined;
  const digest = await sha256Hex(`edgefetch-caller-apikeys:${JSON.stringify(entries)}`);
  return `caller:${digest.slice(0, 16)}`;
}

export async function computeNonSecretKeyScope(params: {
  source: OfficialApiKeySource;
  userId: string;
  provider: string;
  apiKey: string;
}): Promise<string> {
  const safeUser = normalizeApiKeyUserId(params.userId);
  const safeProvider = normalizeProviderId(params.provider);
  const digest = await sha256Hex(`edgefetch-key-scope:${params.source}:${safeUser}:${safeProvider}:${params.apiKey}`);
  return `${params.source}:${digest.slice(0, 16)}`;
}

function isEnvAliasKeyName(alias: string): boolean {
  if (alias.length < 3) return false;
  const first = alias.charCodeAt(0);
  if (first < 65 || first > 90) return false;
  for (let i = 1; i < alias.length; i++) {
    const c = alias.charCodeAt(i);
    if (!((c >= 65 && c <= 90) || (c >= 48 && c <= 57) || c === 95)) return false;
  }
  return true;
}

function stripLeadingBearerPrefix(val: string): string {
  const trimmed = val.trimStart();
  if (trimmed.slice(0, 6).toLowerCase() !== 'bearer') return val;
  let idx = 6;
  while (idx < trimmed.length && (trimmed[idx] === ' ' || trimmed[idx] === '\t')) idx++;
  return idx > 6 ? trimmed.slice(idx) : val;
}

export async function resolveOfficialApiKey(params: {
  provider: string;
  adapterId?: string;
  targetUrl?: string;
  userId?: string;
  vaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  vaultMasterKey?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
}): Promise<ResolveOfficialApiKeyResult> {
  const adapterId = typeof params.adapterId === 'string' && params.adapterId.trim() ? params.adapterId.trim().toLowerCase() : params.provider;
  const spec = params.targetUrl
    ? resolveOfficialApiProviderSpecForUrl(params.provider || adapterId, params.targetUrl)
    : resolveOfficialApiProviderSpec(params.provider || adapterId);
  const safeUser = normalizeApiKeyUserId(params.userId);
  const callerMap = extractCallerApiKeysMap(params.callerApiKeys, params.callerHeaders);
  const envObj = params.env ?? {};
  const checkMissingCompanionSecret = (): ResolveOfficialApiKeyResult | null => {
    if (spec.provider !== 'podcast-index') return null;
    const extraOut = callGoOfficialExtra({
      kind: 'extra_secrets',
      provider: spec.provider,
      callerApiKeys: params.callerApiKeys,
      callerHeaders: params.callerHeaders,
      env: envObj,
    });
    if (extraOut.podcastIndexApiSecret) return null;
    return {
      ok: false,
      outcome: 'key_required',
      status: 422,
      error: 'key_required',
      adapter: adapterId,
      provider: spec.provider,
      envKeyName: 'PODCASTINDEX_API_SECRET',
      vaultProvider: spec.vaultProvider,
      message: `Official API secret required for ${adapterId} (${spec.provider}): pass payload.apiKeys["PODCASTINDEX_API_SECRET"] or set Worker secret PODCASTINDEX_API_SECRET alongside ${spec.envKeyName}.`,
    };
  };
  const candidateNames = [
    spec.vaultProvider,
    spec.provider,
    normalizeProviderId(adapterId),
    spec.envKeyName,
    ...(spec.aliases ?? []),
  ].filter((v, idx, arr) => Boolean(v) && arr.indexOf(v) === idx);

  // (1) Per-user Vault key (strictly isolated per userId; fails closed on unseal/userId mismatch!)
  if (params.vaultStore) {
    for (const cand of candidateNames) {
      const vaultName = normalizeProviderId(cand);
      const row = await params.vaultStore.getEncryptedRow(safeUser, vaultName);
      if (!row) continue;
      const unsealed = await params.vaultStore.getApiKey({
        userId: safeUser,
        provider: vaultName,
        vaultMasterKey: params.vaultMasterKey ?? (params.env?.VAULT_MASTER_KEY as string | undefined),
      });
      if (!unsealed.ok) {
        return {
          ok: false,
          outcome: 'vault_error',
          status: unsealed.status === 404 ? 500 : unsealed.status,
          error: unsealed.error,
          adapter: adapterId,
          provider: spec.provider,
          envKeyName: spec.envKeyName,
          vaultProvider: spec.vaultProvider,
          message: unsealed.message,
        };
      }
      const missingSecret = checkMissingCompanionSecret();
      if (missingSecret) return missingSecret;
      const keyScope = await computeNonSecretKeyScope({
        source: 'vault',
        userId: safeUser,
        provider: spec.provider,
        apiKey: unsealed.apiKey,
      });
      return {
        ok: true,
        apiKey: unsealed.apiKey,
        source: 'vault',
        provider: spec.provider,
        envKeyName: spec.envKeyName,
        vaultProvider: spec.vaultProvider,
        requiresPrivateVisibility: true,
        keyScope,
      };
    }
  }

  // (1b) Fallback to per-user mcpVault credentials (e.g. `POST /admin/api/mcp/connect` with `slug === provider` or `'api-data-gov'`)
  if (params.mcpVaultStore) {
    const mcpCandidateSlugs = [
      spec.vaultProvider,
      spec.provider,
      normalizeProviderId(adapterId),
      ...(spec.vaultProvider === 'api-data-gov' || spec.provider === 'api-data-gov' || DATA_GOV_ADAPTER_IDS.has(adapterId)
        ? ['api-data-gov']
        : []),
    ]
      .map((s) => normalizeProviderId(s))
      .filter((v, idx, arr) => Boolean(v) && arr.indexOf(v) === idx);

    const masterKey = params.vaultMasterKey ?? (params.env?.VAULT_MASTER_KEY as string | undefined);
    for (const slug of mcpCandidateSlugs) {
      const mcpRow = await params.mcpVaultStore.getServer(safeUser, slug);
      if (!mcpRow || !mcpRow.enabled || !mcpRow.encryptedCredentials) continue;
      if (normalizeApiKeyUserId(mcpRow.userId) !== safeUser) continue;
      const unsealed = await unsealVaultCredentials({
        vaultMasterKey: masterKey,
        userId: safeUser,
        remoteOrigin: mcpRow.remoteOrigin,
        remoteUrl: mcpRow.remoteUrl,
        id: mcpRow.id,
        serverId: mcpRow.id,
        slug: mcpRow.slug,
        authType: mcpRow.authType,
        secretVersion: mcpRow.secretVersion,
        ciphertext: mcpRow.encryptedCredentials,
      });
      if (!unsealed.ok) {
        return {
          ok: false,
          outcome: 'vault_error',
          status: unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500,
          error: unsealed.error,
          adapter: adapterId,
          provider: spec.provider,
          envKeyName: spec.envKeyName,
          vaultProvider: spec.vaultProvider,
          message: unsealed.message,
        };
      }
      let extractedRaw = '';
      if (unsealed.payload.kind === 'oauth2' && typeof unsealed.payload.oauth?.accessToken === 'string') {
        extractedRaw = unsealed.payload.oauth.accessToken;
      } else if (unsealed.payload.kind === 'headers' && unsealed.payload.headers) {
        const hdrEntries = Object.entries(unsealed.payload.headers).map(([k, v]) => [k.toLowerCase(), v] as const);
        const preferredOrder = [
          'x-api-key',
          'x-data-gov-api-key',
          'apikey',
          'api-key',
          'api_key',
          'authorization-key',
          'uspto-api-key',
          'x-goog-api-key',
          'webkey',
          'authorization',
        ];
        for (const pName of preferredOrder) {
          const hit = hdrEntries.find(([k, v]) => k === pName && typeof v === 'string' && v.trim().length > 0);
          if (hit) {
            extractedRaw = hit[1];
            if (pName === 'authorization' && spec.defaultInjection?.prefix === 'Bearer ') {
              extractedRaw = stripLeadingBearerPrefix(extractedRaw);
            }
            break;
          }
        }
        if (!extractedRaw && hdrEntries.length === 1) {
          extractedRaw = hdrEntries[0]![1];
        }
      }
      const cleanMcpKey = sanitizeApiKeySecretValue(extractedRaw);
      if (!cleanMcpKey) continue;
      const missingSecret = checkMissingCompanionSecret();
      if (missingSecret) return missingSecret;
      const keyScope = await computeNonSecretKeyScope({
        source: 'vault',
        userId: safeUser,
        provider: spec.provider,
        apiKey: cleanMcpKey,
      });
      return {
        ok: true,
        apiKey: cleanMcpKey,
        source: 'vault',
        provider: spec.provider,
        envKeyName: spec.envKeyName,
        vaultProvider: spec.vaultProvider,
        requiresPrivateVisibility: true,
        keyScope,
      };
    }
  }

  // (2) Explicit caller config (`payload.apiKeys` / caller config header)
  for (const cand of candidateNames) {
    const found = callerMap[cand] ?? callerMap[normalizeProviderId(cand)];
    if (found) {
      const missingSecret = checkMissingCompanionSecret();
      if (missingSecret) return missingSecret;
      const keyScope = await computeNonSecretKeyScope({
        source: 'caller',
        userId: safeUser,
        provider: spec.provider,
        apiKey: found,
      });
      return {
        ok: true,
        apiKey: found,
        source: 'caller',
        provider: spec.provider,
        envKeyName: spec.envKeyName,
        vaultProvider: spec.vaultProvider,
        requiresPrivateVisibility: true,
        keyScope,
      };
    }
  }

  // (3) Worker env secrets (`DATA_GOV_API_KEY` or provider-specific env secret, including uppercase alias env vars)
  const envCandidates = [spec.envKeyName];
  for (const alias of spec.aliases ?? []) {
    if (isEnvAliasKeyName(alias) && !envCandidates.includes(alias)) {
      envCandidates.push(alias);
    }
  }
  for (const envName of envCandidates) {
    const envRaw = envObj[envName];
    if (typeof envRaw !== 'string') continue;
    const cleanEnvKey = sanitizeApiKeySecretValue(envRaw);
    if (!cleanEnvKey) continue;
    const missingSecret = checkMissingCompanionSecret();
    if (missingSecret) return missingSecret;
    const keyScope = await computeNonSecretKeyScope({
      source: 'env',
      userId: 'owner',
      provider: spec.provider,
      apiKey: cleanEnvKey,
    });
    return {
      ok: true,
      apiKey: cleanEnvKey,
      source: 'env',
      provider: spec.provider,
      envKeyName: envName,
      vaultProvider: spec.vaultProvider,
      requiresPrivateVisibility: false,
      keyScope,
    };
  }

  // (3b) Official demo fallback key (e.g. NASA DEMO_KEY) — never requires private visibility
  if (typeof spec.fallbackDemoKey === 'string' && spec.fallbackDemoKey.trim().length > 0) {
    const demoKey = spec.fallbackDemoKey.trim();
    return {
      ok: true,
      apiKey: demoKey,
      source: 'demo',
      provider: spec.provider,
      envKeyName: spec.envKeyName,
      vaultProvider: spec.vaultProvider,
      requiresPrivateVisibility: false,
      keyScope: `demo:${spec.provider}`,
    };
  }

  // (4) Unconfigured
  return {
    ok: false,
    outcome: 'key_required',
    status: 422,
    error: 'key_required',
    adapter: adapterId,
    provider: spec.provider,
    envKeyName: spec.envKeyName,
    vaultProvider: spec.vaultProvider,
    message: `Official API key required for ${adapterId} (${spec.provider}): configure per-user Vault key "${spec.vaultProvider}", pass payload.apiKeys["${spec.provider}"], or set Worker secret ${spec.envKeyName}.`,
  };
}

export function buildKeyRequiredResponse(params: {
  adapter: string;
  provider: string;
  envKeyName: string;
  vaultProvider: string;
  message?: string;
  isPrivate?: boolean;
}): { status: 422; via: 'hub'; body: Record<string, unknown> } {
  return {
    status: 422,
    via: 'hub',
    body: {
      ok: false,
      success: false,
      outcome: 'key_required',
      error: 'key_required',
      adapter: params.adapter,
      provider: params.provider,
      envKeyName: params.envKeyName,
      vaultProvider: params.vaultProvider,
      message:
        params.message ??
        `Official API key required for ${params.adapter}: configure Vault key "${params.vaultProvider}", caller apiKeys, or env ${params.envKeyName}.`,
      ...(params.isPrivate ? { visibility: 'private' as const } : {}),
    },
  };
}

export async function resolveOfficialApiOrFallback<T>(params: {
  provider: string;
  adapterId?: string;
  userId?: string;
  vaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  vaultMasterKey?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  isPrivate?: boolean;
  htmlFallback?: () => Promise<T | null> | T | null;
}): Promise<
  | { kind: 'keyed'; key: Extract<ResolveOfficialApiKeyResult, { ok: true }> }
  | { kind: 'fallback'; data: T; guidanceWarning: string }
  | { kind: 'error'; response: { status: number; via: 'hub'; body: Record<string, unknown> } }
> {
  const keyRes = await resolveOfficialApiKey(params);
  if (keyRes.ok) {
    return { kind: 'keyed', key: keyRes };
  }
  if (keyRes.outcome === 'vault_error') {
    return {
      kind: 'error',
      response: {
        status: keyRes.status,
        via: 'hub',
        body: {
          ok: false,
          success: false,
          error: keyRes.error,
          adapter: keyRes.adapter,
          provider: keyRes.provider,
          message: keyRes.message,
          ...(params.isPrivate ? { visibility: 'private' as const } : {}),
        },
      },
    };
  }
  if (params.htmlFallback) {
    const fb = await params.htmlFallback();
    if (fb !== null && fb !== undefined) {
      return {
        kind: 'fallback',
        data: fb,
        guidanceWarning: keyRes.message,
      };
    }
  }
  return {
    kind: 'error',
    response: buildKeyRequiredResponse({
      adapter: keyRes.adapter,
      provider: keyRes.provider,
      envKeyName: keyRes.envKeyName,
      vaultProvider: keyRes.vaultProvider,
      message: keyRes.message,
      isPrivate: params.isPrivate,
    }),
  };
}

const REDACT_WASM_CHUNK_CHARS = 1_000_000;
const REDACT_WASM_BOUNDARY_CHARS = 6_144;

/**
 * Replaces every injected secret in an upstream response body with `[redacted]` across raw, `encodeURIComponent`,
 * `URLSearchParams` (`+` / `%20`), and mixed-case `%xx`/`%XX` forms via Go WASM (`RedactSecretsInBody`).
 */
export function redactSecretsInBody(body: string, secrets: readonly string[]): string {
  if (!body || secrets.length === 0) return body;
  const filtered: string[] = [];
  for (const s of secrets) {
    if (s && s.length >= 4) filtered.push(s);
  }
  if (filtered.length === 0) return body;
  if (body.length <= REDACT_WASM_CHUNK_CHARS) {
    return callCoreWasmRawString('redact_secrets_in_body', { secrets: filtered }, body);
  }
  let out = '';
  let pos = 0;
  while (pos < body.length) {
    let end = Math.min(body.length, pos + REDACT_WASM_CHUNK_CHARS);
    if (end < body.length) {
      const last = body.charCodeAt(end - 1);
      if (last >= 0xd800 && last <= 0xdbff) end--;
      const winStart = Math.max(pos, end - REDACT_WASM_BOUNDARY_CHARS);
      const winEnd = Math.min(body.length, end + REDACT_WASM_BOUNDARY_CHARS);
      const winRaw = body.slice(winStart, winEnd);
      const winRedacted = callCoreWasmRawString('redact_secrets_in_body', { secrets: filtered }, winRaw);
      if (winRedacted !== winRaw) {
        if (winStart > pos) {
          out += callCoreWasmRawString('redact_secrets_in_body', { secrets: filtered }, body.slice(pos, winStart));
        }
        out += winRedacted;
        pos = winEnd;
        continue;
      }
    }
    out += callCoreWasmRawString('redact_secrets_in_body', { secrets: filtered }, body.slice(pos, end));
    pos = end;
  }
  return out;
}

export function scrubSecretFromText(rawText: string, secrets: readonly string[]): string {
  return redactSecretsInBody(sanitizeErrorMessageForSpan(redactSecretsInBody(rawText, secrets)), secrets);
}

/**
 * Returns true when `fetchUrl` and `normalizedUrl` refer to the same origin and decoded pathname.
 */
export function isSameApiEndpointOriginAndPath(fetchUrl: string, normalizedUrl: string): boolean {
  if (fetchUrl === normalizedUrl) return true;
  return Boolean(
    callCoreWasm<{ same?: boolean }>('official_api_helper', {
      kind: 'same_endpoint',
      fetchUrl,
      normalizedUrl,
    }).same,
  );
}

export interface OfficialApiFetchResult {
  ok: true;
  status: number;
  contentType: string;
  body: string;
  /** Scrubbed URL without query-param secrets (safe for metadata / logs). */
  finalUrl: string;
  truncated: boolean;
}

export interface OfficialApiFetchError {
  ok: false;
  status: number;
  error: string;
  message: string;
}

async function readLimitedText(
  body: ReadableStream<Uint8Array> | null,
  maxBytes: number,
  signal: AbortSignal,
): Promise<{ text: string; truncated: boolean }> {
  if (!body) return { text: '', truncated: false };
  const reader = body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  let truncated = false;
  try {
    while (true) {
      if (signal.aborted) break;
      const { value, done } = await reader.read();
      if (done) break;
      if (!value || value.byteLength === 0) continue;
      if (total + value.byteLength > maxBytes) {
        const take = Math.max(0, maxBytes - total);
        if (take > 0) chunks.push(value.subarray(0, take));
        total = maxBytes;
        truncated = true;
        await reader.cancel().catch(() => undefined);
        break;
      }
      chunks.push(value);
      total += value.byteLength;
    }
  } finally {
    reader.releaseLock();
  }
  const merged = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    merged.set(c, off);
    off += c.byteLength;
  }
  return { text: apiKeyDecoder.decode(merged), truncated };
}

/**
 * Origin-pinned authenticated official API fetch:
 *  - Validates public HTTPS URL (`isSafePublicHttpsUrl`).
 *  - Enforces RFC 9309 `robots.txt` via `fetchOverflowRobots` + `isRobotsAllowed` using host UA profile.
 *  - Injects API key ONLY on the pinned origin request (`redirect: 'manual'`), blocking 3xx / cross-origin redirects.
 *  - Scrubs secret keys from any error message and never exposes secret query parameters in `finalUrl`.
 */
export async function fetchWithOfficialApiKey(params: {
  url: string;
  apiKey: string;
  injection: OfficialApiKeyInjection;
  method?: 'GET' | 'POST' | 'PUT';
  body?: string;
  contentType?: string;
  accept?: string;
  extraHeaders?: Record<string, string>;
  extraSecrets?: readonly string[];
  fetchFn?: typeof fetch;
  sleepFn?: (ms: number) => Promise<void>;
  selfHost?: string;
  userAgent?: string;
  maxBytes?: number;
  timeoutMs?: number;
  respectRobots?: boolean;
}): Promise<OfficialApiFetchResult | OfficialApiFetchError> {
  const fetchFn = params.fetchFn ?? fetch;
  const sleepFn = params.sleepFn ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const maxBytes = Math.min(8 * 1024 * 1024, Math.max(1024, Math.floor(params.maxBytes ?? 2 * 1024 * 1024)));
  const timeoutMs = Math.min(30_000, Math.max(500, Math.floor(params.timeoutMs ?? 15_000)));
  const secretsToScrub: string[] = [
    params.apiKey,
    ...extractSensitiveHeaderSecrets(params.extraHeaders),
    ...(params.extraSecrets ?? []),
  ];
  const safePublic = isSafePublicHttpsUrl(params.url, params.selfHost);
  if (!safePublic.ok) {
    return {
      ok: false,
      status: 400,
      error: 'invalid_url',
      message: scrubSecretFromText(safePublic.reason, secretsToScrub),
    };
  }

  const parsedUrl = safePublic.url;
  const pinnedOrigin = parsedUrl.origin.toLowerCase();
  const scrubbedUrl = sanitizeUrlForSpan(parsedUrl.toString());

  let host = parsedUrl.hostname.toLowerCase();
  while (host.endsWith('.')) host = host.slice(0, -1);
  const hostPolicy = resolveAdapterPolicyForUrl(parsedUrl.toString());
  const explicitUsajobsUa =
    (hostPolicy.adapterId === 'usajobs' || hostPolicy.userAgentProfile === 'usajobs') &&
    typeof params.userAgent === 'string' &&
    isValidUserAgentHeaderValue(params.userAgent)
      ? params.userAgent.trim()
      : undefined;
  const effectiveUa =
    explicitUsajobsUa ?? resolveUserAgentProfile(hostPolicy.userAgentProfile, params.userAgent ?? DEFAULT_EDGEFETCH_UA);
  const policyMinIntervalMs = Math.max(0, hostPolicy.minIntervalMs ?? 0);
  const serializeHost = hostPolicy.maxConcurrent === 1 || policyMinIntervalMs > 0;

  let releaseHostLock: (() => void) | undefined;
  try {
    if (serializeHost) {
      releaseHostLock = await acquireOverflowHostLock(host);
    }

    if (params.respectRobots !== false || hostPolicy.strictRobots === true) {
      const robots = await fetchOverflowRobots(
        parsedUrl.origin,
        effectiveUa,
        fetchFn,
        Date.now() + Math.min(timeoutMs, 10_000),
        params.selfHost ?? '',
      );
      if (robots.dnsNotFound) {
        return { ok: false, status: 422, error: 'dns_not_found', message: DNS_NOT_FOUND_MESSAGE };
      }
      const pathAndQuery = `${parsedUrl.pathname || '/'}${parsedUrl.search || ''}`;
      if (!isRobotsAllowed(robots, pathAndQuery)) {
        return {
          ok: false,
          status: 422,
          error: 'robots_disallowed',
          message: scrubSecretFromText(robots.reason ?? `robots.txt disallowed ${parsedUrl.pathname || '/'}`, secretsToScrub),
        };
      }
    }

    if (policyMinIntervalMs > 0) {
      const prevDone = getProcessHostLastFetchAt(host);
      if (prevDone !== undefined) {
        const wait = prevDone + policyMinIntervalMs - Date.now();
        if (wait > 0) {
          await sleepFn(wait);
        }
      }
    }

    const builtOutbound = callCoreWasm<{
      ok: boolean;
      outboundUrl?: string;
      headers?: Record<string, string>;
    }>('official_api_helper', {
      kind: 'build_outbound',
      outbound: {
        url: parsedUrl.toString(),
        pinnedOrigin,
        apiKey: params.apiKey,
        injection: params.injection,
        method: params.method ?? 'GET',
        ...(params.contentType ? { contentType: params.contentType } : {}),
        accept: params.accept ?? 'application/json',
        userAgent: effectiveUa,
        ...(params.extraHeaders ? { extraHeaders: params.extraHeaders } : {}),
      },
    });
    if (!builtOutbound.ok || !builtOutbound.outboundUrl || !builtOutbound.headers) {
      return { ok: false, status: 403, error: 'origin_pin_mismatch', message: 'API key fetch origin mismatch' };
    }

    const outboundParsed = new URL(builtOutbound.outboundUrl);
    if (outboundParsed.origin.toLowerCase() !== pinnedOrigin) {
      return { ok: false, status: 403, error: 'origin_pin_mismatch', message: 'API key fetch origin mismatch' };
    }
    const headers = new Headers(builtOutbound.headers);

    const signal = AbortSignal.timeout(timeoutMs);
    let resp: Response;
    try {
      resp = await fetchFn(outboundParsed.toString(), {
        method: params.method ?? 'GET',
        headers,
        ...((params.method === 'POST' || params.method === 'PUT') && params.body !== undefined ? { body: params.body } : {}),
        redirect: 'manual',
        signal,
      });
    } catch (e) {
      if (policyMinIntervalMs > 0) recordProcessHostFetch(host, Date.now());
      return {
        ok: false,
        status: 502,
        error: 'upstream_fetch_failed',
        message: scrubSecretFromText(e instanceof Error ? e.message : String(e), secretsToScrub),
      };
    }
    if (policyMinIntervalMs > 0) recordProcessHostFetch(host, Date.now());

    // Strictly block 3xx redirects so API keys (in headers or query params) can NEVER be forwarded to redirect targets.
    if (resp.status >= 300 && resp.status < 400) {
      await resp.body?.cancel().catch(() => undefined);
      const loc = resp.headers.get('location')?.trim() ?? '';
      let crossOrigin = false;
      if (loc) {
        try {
          const nextUrl = new URL(loc, parsedUrl);
          crossOrigin = nextUrl.origin.toLowerCase() !== pinnedOrigin;
        } catch {
          crossOrigin = true;
        }
      }
      return {
        ok: false,
        status: 403,
        error: crossOrigin ? 'cross_origin_redirect_blocked' : 'redirect_blocked',
        message: crossOrigin
          ? 'Blocked cross-origin 3xx redirect on authenticated official API request.'
          : 'Blocked 3xx redirect on authenticated official API request (origin-pinned).',
      };
    }

    const { text, truncated } = await readLimitedText(resp.body, maxBytes, signal);
    const contentType = resp.headers.get('content-type') ?? 'application/json';
    if (!resp.ok) {
      return {
        ok: false,
        status: resp.status,
        error: `upstream_http_${resp.status}`,
        message: scrubSecretFromText(`Official API returned HTTP ${resp.status} for ${scrubbedUrl}`, secretsToScrub),
      };
    }

    return {
      ok: true,
      status: resp.status,
      contentType,
      // Never hand the key back: some APIs echo it into the payload (pagination URLs, debug fields).
      body: redactSecretsInBody(text, secretsToScrub),
      finalUrl: scrubbedUrl,
      truncated,
    };
  } finally {
    releaseHostLock?.();
  }
}
