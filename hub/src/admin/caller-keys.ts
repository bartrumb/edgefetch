/** Caller API keys. Owner only: the reads check the role themselves, the mutations sit behind the owner gate. */
import { type CallerKeyScope, generateCallerKey } from '../caller-keys';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminRefusal, adminJson, readAdminJsonObject, refuseAdmin, withAdminAuditSpan } from './http';

export async function handleCallerKeyList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/caller-keys' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    const legacy = await deps.oauthStore.listLegacyCallerTokenUsage();
    return adminJson({ ok: true, keys: await deps.oauthStore.listCallerKeys(), legacy }, 200);
  }

  return null;
}

export async function handleCallerKeyEvents(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/caller-keys/events' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    const limit = Number(new URL(request.url).searchParams.get('limit') ?? '100');
    return adminJson({ ok: true, events: await deps.oauthStore.listCallerKeyEvents(Number.isFinite(limit) ? limit : 100) }, 200);
  }

  return null;
}

export async function handleCallerKeyMutation(c: AdminSessionContext): Promise<Response | null> {
  const { op, request, session, deps } = c;

  if (op.name.startsWith('caller_key_')) {
    return withAdminAuditSpan(op.name, async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      const store = deps.oauthStore;
      const now = Date.now();
      const { id } = op;
      if (op.name === 'caller_key_revoke') {
        const existing = (await store.listCallerKeys()).find((k) => k.id === id);
        const revoked = await store.revokeCallerKey(id, now, session.userId);
        span.setAttributes({ 'admin.outcome': revoked ? 'ok' : 'not_found', 'http.response.status_code': revoked ? 200 : 404 });
        if (!revoked) return adminJson({ ok: false, error: 'caller_key_not_found' }, 404);
        await deps.recordAdminEvent?.({
          level: 'info',
          category: 'admin',
          event: 'caller_key_revoke',
          summary: `Caller key "${existing?.name ?? id}" revoked`,
          details: { id, name: existing?.name ?? '', prefix: existing?.prefix ?? '', actor: session.userId },
        });
        return adminJson({ ok: true, id }, 200);
      }
      const body = await readAdminJsonObject(request, 4_096);
      if (!body.ok) return refuseAdmin(span, body);
      const rename = op.name === 'caller_key_rename';
      const keys = await store.listCallerKeys();
      const { key, refusal } = callCoreWasm<{ key: { name: string; scopes: CallerKeyScope[] }; refusal: AdminRefusal | null }>(
        'read_caller_key',
        { fields: body.value, rename, live: keys.filter((k) => k.revokedAt === null).length },
      );
      if (refusal) return refuseAdmin(span, refusal);
      const { name, scopes } = key;
      if (rename) {
        const existing = keys.find((k) => k.id === id);
        const renamed = existing ? await store.renameCallerKey(id, name, now, session.userId) : false;
        span.setAttributes({ 'admin.outcome': renamed ? 'ok' : 'not_found', 'http.response.status_code': renamed ? 200 : 404 });
        if (!renamed || !existing) return adminJson({ ok: false, error: 'caller_key_not_found' }, 404);
        await deps.recordAdminEvent?.({
          level: 'info',
          category: 'admin',
          event: 'caller_key_rename',
          summary: `Caller key "${existing.name}" renamed to "${name}"`,
          details: { id, prefix: existing.prefix, from: existing.name, to: name, actor: session.userId },
        });
        return adminJson({ ok: true, id, name }, 200);
      }
      const gen = await generateCallerKey();
      await store.createCallerKey({
        id: gen.id,
        name,
        prefix: gen.prefix,
        keyHash: gen.keyHash,
        scopes,
        createdAt: now,
        createdBy: session.userId,
      });
      span.setAttributes({ 'admin.outcome': 'ok', 'http.response.status_code': 200 });
      await deps.recordAdminEvent?.({
        level: 'info',
        category: 'admin',
        event: 'caller_key_create',
        summary: `Caller key "${name}" created`,
        details: { id: gen.id, name, prefix: gen.prefix, scopes: scopes.join(','), actor: session.userId },
      });
      // The key is returned exactly once (this response only); the hub stores only its SHA-256.
      return adminJson({ ok: true, id: gen.id, name, prefix: gen.prefix, scopes, key: gen.key }, 200);
    });
  }

  return null;
}
