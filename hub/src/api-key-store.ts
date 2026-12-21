/** The API keys that users store in the hub, each sealed for one user and one provider. */

import { openWithVaultKeyAead, sealWithVaultKeyAead, type VaultBinding, type VaultOpening } from './mcp-vault';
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

/** `mcpfed.VaultRefusal` */
type Refusal = { ok: false; status: number; error: string; message: string };

interface KeyOwner {
  userId?: string | undefined;
  provider: string;
  vaultMasterKey: string | undefined;
}

export interface ApiKeyVaultStore extends ApiKeyRows {
  setApiKey(params: KeyOwner & { apiKey: string }): Promise<{ ok: true; summary: PublicUserApiKeySummary } | Refusal>;
  getApiKey(params: KeyOwner): Promise<{ ok: true; apiKey: string } | Refusal>;
}

const filedUnder = (userId = '', provider = '') => callCoreWasm<{ userId: string; provider: string }>('api_key_names', { userId, provider });

export const normalizeApiKeyUserId = (userId?: string): string => filedUnder(userId).userId;

/** `mcpfed.APIKeySeal` */
interface KeySeal extends VaultBinding {
  ok: true;
  userId: string;
  provider: string;
  plaintext: string;
  envelope: object;
  secretVersion: number;
  keyHint: string;
}

/**
 * Adds sealing and opening to the rows. It runs in the Worker, so the Durable Object never sees a key. Go
 * (`internal/mcpfed/api_key_vault.go`) decides what a key is bound to and what is stored; this runs the WebCrypto.
 */
export function withSealing(rows: ApiKeyRows): ApiKeyVaultStore {
  return {
    ...rows,
    async setApiKey(params) {
      const seal = callCoreWasm<KeySeal | Refusal>('api_key_seal', params);
      if (!seal.ok) return seal;
      const { userId, provider, keyHint, secretVersion } = seal;
      const { saltB64: salt, ivB64: iv, ctB64: ct } = await sealWithVaultKeyAead(seal);
      const existing = await rows.getEncryptedRow(userId, provider);
      const updatedAt = Date.now();
      const summary = { provider, keyHint, secretVersion, createdAt: existing?.createdAt ?? updatedAt, updatedAt };
      const encryptedKey = JSON.stringify({ ...seal.envelope, salt, iv, ct });
      await rows.putEncryptedRow({ ...summary, id: existing?.id ?? `${userId}:${provider}`, userId, encryptedKey });
      return { ok: true, summary };
    },
    async getApiKey({ userId = '', provider, vaultMasterKey }) {
      const row = await rows.getEncryptedRow(userId, provider);
      const opening = callCoreWasm<({ ok: true } & VaultOpening) | Refusal>('api_key_open', { userId, provider, vaultMasterKey, row });
      if (!opening.ok) return opening;
      return callCoreWasm('api_key_opened', { userId, provider, plaintext: await openWithVaultKeyAead(opening) });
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
