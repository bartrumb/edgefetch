/** Per-user provider API keys, sealed in the vault. */
import { validateVaultMasterKey } from '../mcp-vault';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminRefusal, adminJson, readAdminJsonObject, refuseAdmin, withAdminAuditSpan } from './http';

export async function handleApiKeyList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, userId } = c;

  if (path === '/admin/api/api-keys' && request.method === 'GET') {
    if (!deps.apiKeyVaultStore) {
      return adminJson({ ok: true, userId, vaultConfigured: false, keys: [] }, 200);
    }
    const keys = await deps.apiKeyVaultStore.listUserKeys(userId);
    return adminJson(
      {
        ok: true,
        userId,
        vaultConfigured: validateVaultMasterKey(deps.vaultMasterKey).ok,
        keys,
      },
      200,
    );
  }

  return null;
}

interface ApiKeyChange {
  provider: string;
  apiKey: string;
  refusal: AdminRefusal | null;
}

function readApiKeyChange(input: { fields: Record<string, unknown>; queryProvider?: string; remove?: boolean }): ApiKeyChange {
  return callCoreWasm<ApiKeyChange>('read_api_key_change', input);
}

export async function handleApiKeyMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, url, userId } = c;

  if (path === '/admin/api/api-keys') {
    if (request.method === 'DELETE') {
      return withAdminAuditSpan('api_keys_delete', async (span) => {
        if (!deps.apiKeyVaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
        const body = await readAdminJsonObject(request);
        if (!body.ok) return refuseAdmin(span, body);
        const { provider, refusal } = readApiKeyChange({
          fields: body.value,
          queryProvider: url.searchParams.get('provider') ?? '',
          remove: true,
        });
        if (refusal) return refuseAdmin(span, refusal);
        const deleted = await deps.apiKeyVaultStore.deleteUserKey(userId, provider);
        span.setAttributes({ 'admin.user_id': userId, 'admin.api_key_provider': provider, 'admin.deleted': deleted });
        return adminJson({ ok: true, provider, deleted }, 200);
      });
    }
    if (request.method === 'POST') {
      return withAdminAuditSpan('api_keys_set', async (span) => {
        if (!deps.apiKeyVaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
        const body = await readAdminJsonObject(request);
        if (!body.ok) return refuseAdmin(span, body);
        const { provider, apiKey, refusal } = readApiKeyChange({ fields: body.value });
        if (refusal) return refuseAdmin(span, refusal);
        const saved = await deps.apiKeyVaultStore.setApiKey({
          userId,
          provider,
          apiKey,
          vaultMasterKey: deps.vaultMasterKey,
        });
        if (!saved.ok) {
          span.setAttributes({ 'admin.user_id': userId, 'admin.outcome': saved.error, 'http.response.status_code': saved.status });
          return adminJson({ ok: false, error: saved.error, message: saved.message }, saved.status);
        }
        if (deps.onEvent) {
          await deps.onEvent({
            level: 'info',
            category: 'oauth',
            event: 'api_key_configured',
            summary: `Configured API key for provider "${saved.summary.provider}" (${saved.summary.keyHint})`,
            details: { userId, provider: saved.summary.provider, keyHint: saved.summary.keyHint },
          });
        }
        span.setAttributes({
          'admin.user_id': userId,
          'admin.api_key_provider': saved.summary.provider,
          'admin.outcome': 'configured',
          'http.response.status_code': 200,
        });
        return adminJson(
          {
            ok: true,
            provider: saved.summary.provider,
            configured: true,
            keyHint: saved.summary.keyHint,
            updatedAt: saved.summary.updatedAt,
          },
          200,
        );
      });
    }
    return adminJson({ error: 'method_not_allowed' }, 405);
  }

  return null;
}
