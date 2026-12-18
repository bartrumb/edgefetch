/** The API keys that users store in the hub, each sealed for one user and one provider. */

import { validateVaultMasterKey, openWithVaultKeyAead, sealWithVaultKeyAead } from './mcp-vault';
import type { SqlStorageLike } from './oauth';
import { callCoreWasm } from './wasm-bridge';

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

export type PublicUserApiKeySummary = Omit<StoredUserApiKeyRow, 'id' | 'userId' | 'encryptedKey'>;

/** The rows as they are kept. Only `withSealing` reads what is in them. */
export interface ApiKeyRows {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
}

export interface ApiKeyVaultStore extends ApiKeyRows {
  setApiKey(params: {
    userId: string;
    provider: string;
    apiKey: string;
    vaultMasterKey: string | undefined;
  }): Promise<{ ok: true; summary: PublicUserApiKeySummary } | { ok: false; status: 400 | 503; error: string; message: string }>;
  getApiKey(params: {
    userId: string;
    provider: string;
    vaultMasterKey: string | undefined;
  }): Promise<{ ok: true; apiKey: string } | { ok: false; status: 403 | 404 | 500 | 503; error: string; message: string }>;
}

const filedUnder = (userId = '', provider = '') => callCoreWasm<{ userId: string; provider: string }>('api_key_names', { userId, provider });

export const normalizeApiKeyUserId = (userId?: string): string => filedUnder(userId).userId;

/** What a sealed key is bound to: it opens for this user and provider only. */
const binding = (userId: string, provider: string, secretVersion: number) => ({
  hkdfInfo: 'edgefetch-user-api-keys-v1',
  aad: JSON.stringify({ v: 1, purpose: 'user_api_keys', userId, provider, secretVersion }),
});

export async function sealUserApiKey(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  provider: string;
  apiKey: string;
}): Promise<{ ok: true; encryptedKey: string; keyHint: string } | { ok: false; status: 400 | 503; error: string; message: string }> {
  const master = validateVaultMasterKey(params.vaultMasterKey);
  if (!master.ok) return master;
  const { apiKey, hint } = callCoreWasm<{ apiKey: string; hint: string }>('api_key_check', { apiKey: params.apiKey });
  if (!apiKey) {
    return { ok: false, status: 400, error: 'invalid_api_key', message: 'API key must be a non-empty single-line string.' };
  }
  const { userId, provider } = filedUnder(params.userId, params.provider);
  const sealed = await sealWithVaultKeyAead({
    ...binding(userId, provider, 1),
    cleanKey: master.key,
    plaintext: JSON.stringify({ v: 1, userId, provider, apiKey }),
  });
  const envelope = { v: 1, alg: 'HKDF-SHA256-AES-256-GCM', salt: sealed.saltB64, iv: sealed.ivB64, ct: sealed.ctB64 };
  return { ok: true, encryptedKey: JSON.stringify(envelope), keyHint: hint };
}

function parseEnvelope(text: string): { saltB64: string; ivB64: string; ctB64: string } | null {
  try {
    const { v, salt, iv, ct } = JSON.parse(text) as Record<string, unknown>;
    if (v !== 1 || typeof salt !== 'string' || typeof iv !== 'string' || typeof ct !== 'string') return null;
    return { saltB64: salt, ivB64: iv, ctB64: ct };
  } catch {
    return null;
  }
}

export async function unsealUserApiKey(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  provider: string;
  encryptedKey: string;
  secretVersion?: number;
}): Promise<{ ok: true; apiKey: string } | { ok: false; status: 403 | 500 | 503; error: string; message: string }> {
  const master = validateVaultMasterKey(params.vaultMasterKey);
  if (!master.ok) return master;
  const envelope = parseEnvelope(params.encryptedKey);
  if (!envelope) {
    return { ok: false, status: 500, error: 'vault_corrupt_ciphertext', message: 'Encrypted API key envelope is invalid.' };
  }
  const { userId, provider } = filedUnder(params.userId, params.provider);
  const plaintext = await openWithVaultKeyAead({ ...binding(userId, provider, params.secretVersion ?? 1), ...envelope, cleanKey: master.key });
  if (plaintext === null) {
    return { ok: false, status: 403, error: 'vault_unseal_failed', message: 'Unable to unseal API key for this user and provider.' };
  }
  const opened = JSON.parse(plaintext) as { userId?: string; provider?: string; apiKey?: string };
  if (opened.userId !== userId || opened.provider !== provider || typeof opened.apiKey !== 'string' || !opened.apiKey) {
    return { ok: false, status: 403, error: 'vault_user_mismatch', message: 'API key vault identity mismatch.' };
  }
  return { ok: true, apiKey: opened.apiKey };
}

/** Adds sealing and opening to the rows. It runs in the Worker, so the Durable Object never sees a key. */
export function withSealing(rows: ApiKeyRows): ApiKeyVaultStore {
  return {
    ...rows,
    async setApiKey({ apiKey, vaultMasterKey, ...owner }) {
      const { userId, provider } = filedUnder(owner.userId, owner.provider);
      const sealed = await sealUserApiKey({ vaultMasterKey, userId, provider, apiKey });
      if (!sealed.ok) return sealed;
      const existing = await rows.getEncryptedRow(userId, provider);
      const updatedAt = Date.now();
      const summary = { provider, keyHint: sealed.keyHint, secretVersion: 1, createdAt: existing?.createdAt ?? updatedAt, updatedAt };
      await rows.putEncryptedRow({ ...summary, id: existing?.id ?? `${userId}:${provider}`, userId, encryptedKey: sealed.encryptedKey });
      return { ok: true, summary };
    },
    async getApiKey({ vaultMasterKey, ...owner }) {
      const { userId, provider } = filedUnder(owner.userId, owner.provider);
      const row = await rows.getEncryptedRow(userId, provider);
      if (!row) {
        return { ok: false, status: 404, error: 'not_found', message: 'No stored API key for this user and provider.' };
      }
      if (row.userId !== userId || row.provider !== provider) {
        return { ok: false, status: 403, error: 'vault_user_mismatch', message: 'API key vault row identity mismatch.' };
      }
      return unsealUserApiKey({ vaultMasterKey, userId, provider, encryptedKey: row.encryptedKey, secretVersion: row.secretVersion });
    },
  };
}

const SUMMARY_COLUMNS =
  'provider, key_hint AS keyHint, secret_version AS secretVersion, created_at AS createdAt, updated_at AS updatedAt';

/** The rows in the Durable Object's SQLite. */
export function createSqliteApiKeyRows(sql: SqlStorageLike): ApiKeyRows {
  const query = <T>(statement: string, ...values: unknown[]): T[] => sql.exec<T>(statement, ...values).toArray();
  const getEncryptedRow = (owner: string, name: string) => {
    const { userId, provider } = filedUnder(owner, name);
    const found = query<StoredUserApiKeyRow>(
      `SELECT id, user_id AS userId, encrypted_key AS encryptedKey, ${SUMMARY_COLUMNS} FROM user_api_keys WHERE user_id = ? AND provider = ?`,
      userId,
      provider,
    );
    return found[0] ?? null;
  };
  return {
    getEncryptedRow,
    putEncryptedRow(row) {
      query(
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
    listUserKeys: (owner) =>
      query(`SELECT ${SUMMARY_COLUMNS} FROM user_api_keys WHERE user_id = ? ORDER BY provider ASC`, normalizeApiKeyUserId(owner)),
    deleteUserKey(owner, name) {
      const row = getEncryptedRow(owner, name);
      if (row) query('DELETE FROM user_api_keys WHERE user_id = ? AND provider = ?', row.userId, row.provider);
      return row !== null;
    },
  };
}
