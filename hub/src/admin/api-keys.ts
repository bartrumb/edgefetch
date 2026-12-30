/** Per-user provider API keys, sealed in the vault. */
import { validateVaultMasterKey } from '../mcp-vault';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, refuseAdmin } from './http';

export async function listApiKeys({ deps, userId }: AdminSessionContext): Promise<Response> {
  if (!deps.apiKeyVaultStore) return adminJson({ ok: true, userId, vaultConfigured: false, keys: [] });
  const keys = await deps.apiKeyVaultStore.listUserKeys(userId);
  return adminJson({ ok: true, userId, vaultConfigured: validateVaultMasterKey(deps.vaultMasterKey).ok, keys });
}

export async function changeApiKey(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, deps, url, userId } = c;
  const remove = op.name === 'api_keys_delete';
  if (!remove && request.method !== 'POST') return adminJson({ error: 'method_not_allowed' }, 405);
  const store = deps.apiKeyVaultStore;
  if (!store) return refuseAdmin(span, { status: 503, error: 'vault_not_configured' });
  const body = await readAdminJsonObject(request);
  if (!body.ok) return refuseAdmin(span, body);
  const { provider, apiKey, refusal } = callCoreWasm<{ provider: string; apiKey: string; refusal: AdminRefusal | null }>(
    'read_api_key_change',
    { fields: body.value, queryProvider: url.searchParams.get('provider') ?? '', remove },
  );
  if (refusal) return refuseAdmin(span, refusal);
  span.setAttribute('admin.api_key_provider', provider);
  if (remove) {
    const deleted = await store.deleteUserKey(userId, provider);
    span.setAttribute('admin.deleted', deleted);
    if (deleted) {
      await c.audit('api_key_deleted', { userId, provider });
    }
    return done(span, { ok: true, provider, deleted });
  }
  const saved = await store.setApiKey({ userId, provider, apiKey, vaultMasterKey: deps.vaultMasterKey });
  if (!saved.ok) return refuseAdmin(span, saved);
  const { keyHint, updatedAt } = saved.summary;
  await c.audit('api_key_configured', { userId, provider: saved.summary.provider, keyHint });
  return done(span, { ok: true, provider: saved.summary.provider, configured: true, keyHint, updatedAt }, 'configured');
}
