// Test support: not part of the Worker.
import {
  callGoOfficialExtra,
  type ApiKeyVaultStore,
  type StoredUserApiKeyRow,
  normalizeApiKeyUserId,
  normalizeProviderId,
  attachApiKeyHelpers,
  type PublicUserApiKeySummary,
  type ResolveOfficialApiKeyResult,
  resolveOfficialApiKey,
  buildKeyRequiredResponse,
} from '../../src/api-keys.ts';
import { type McpVaultStore } from '../../src/mcp-vault';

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
