/** Per-user provider API keys, sealed in the vault. */
import { validateVaultMasterKey } from '../mcp-vault';
import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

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

export async function handleApiKeyMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, url, userId } = c;

  if (path === '/admin/api/api-keys') {
    if (request.method === 'DELETE') {
      return withAdminAuditSpan('api_keys_delete', async (span) => {
        if (!deps.apiKeyVaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
        let provider = (url.searchParams.get('provider') ?? '').trim().toLowerCase();
        if (!provider) {
          const capped = await readBodyTextCapped(request, 16_384);
          if (!capped.ok) {
            return adminJson({ ok: false, error: 'payload_too_large' }, capped.error === 'too_large' ? 413 : 400);
          }
          if (capped.text.trim()) {
            let body: { provider?: unknown } = {};
            try {
              const parsed = JSON.parse(capped.text) as unknown;
              if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
                return adminJson({ ok: false, error: 'bad_json' }, 400);
              }
              body = parsed as { provider?: unknown };
            } catch {
              return adminJson({ ok: false, error: 'invalid_json' }, 400);
            }
            provider = typeof body.provider === 'string' ? body.provider.trim().toLowerCase() : '';
          }
        }
        if (!provider || !/^[a-z0-9][a-z0-9_.-]{0,63}$/.test(provider)) {
          return adminJson({ ok: false, error: 'invalid_provider' }, 400);
        }
        const deleted = await deps.apiKeyVaultStore.deleteUserKey(userId, provider);
        span.setAttributes({ 'admin.user_id': userId, 'admin.api_key_provider': provider, 'admin.deleted': deleted });
        return adminJson({ ok: true, provider, deleted }, 200);
      });
    }
    if (request.method === 'POST') {
      return withAdminAuditSpan('api_keys_set', async (span) => {
        if (!deps.apiKeyVaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
        const capped = await readBodyTextCapped(request, 16_384);
        if (!capped.ok) {
          return adminJson({ ok: false, error: 'payload_too_large' }, capped.error === 'too_large' ? 413 : 400);
        }
        let body: { provider?: unknown; apiKey?: unknown } = {};
        try {
          const parsed = JSON.parse(capped.text || '{}') as unknown;
          if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
            return adminJson({ ok: false, error: 'bad_json' }, 400);
          }
          body = parsed as { provider?: unknown; apiKey?: unknown };
        } catch {
          return adminJson({ ok: false, error: 'invalid_json' }, 400);
        }
        const provider = typeof body.provider === 'string' ? body.provider.trim().toLowerCase() : '';
        if (!provider || !/^[a-z0-9][a-z0-9_.-]{0,63}$/.test(provider)) {
          return adminJson({ ok: false, error: 'invalid_provider', message: 'Invalid provider identifier.' }, 400);
        }
        const apiKey = typeof body.apiKey === 'string' ? body.apiKey : '';
        if (!apiKey.trim()) {
          return adminJson({ ok: false, error: 'invalid_api_key', message: 'API key must be non-empty.' }, 400);
        }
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
