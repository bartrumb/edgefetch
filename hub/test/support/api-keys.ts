// Test support: not part of the Worker.
import {
  callGoOfficialExtra,
  type ApiKeyVaultStore,
  type StoredUserApiKeyRow,
  normalizeApiKeyUserId,
  normalizeProviderId,
  attachApiKeyHelpers,
  type PublicUserApiKeySummary,
} from '../../src/api-keys.ts';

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
