/** Caller API keys. Owner only: the reads check the role themselves, the mutations sit behind the owner gate. */
import { generateCallerKey, MAX_CALLER_KEYS, normalizeCallerKeyName, normalizeCallerKeyScopes } from '../caller-keys';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

export async function handleCallerKeyList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/caller-keys' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    if (typeof deps.oauthStore.listCallerKeys !== 'function') return adminJson({ ok: false, error: 'caller_keys_unavailable' }, 501);
    const legacy = typeof deps.oauthStore.listLegacyCallerTokenUsage === 'function' ? await deps.oauthStore.listLegacyCallerTokenUsage() : [];
    return adminJson({ ok: true, keys: await deps.oauthStore.listCallerKeys(), legacy }, 200);
  }

  return null;
}

export async function handleCallerKeyEvents(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/caller-keys/events' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    if (typeof deps.oauthStore.listCallerKeyEvents !== 'function') return adminJson({ ok: false, error: 'caller_keys_unavailable' }, 501);
    const limit = Number(new URL(request.url).searchParams.get('limit') ?? '100');
    return adminJson({ ok: true, events: await deps.oauthStore.listCallerKeyEvents(Number.isFinite(limit) ? limit : 100) }, 200);
  }

  return null;
}

export async function handleCallerKeyMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  const callerKeyPathMatch = /^\/admin\/api\/caller-keys(?:\/([A-Za-z0-9]{1,32}))?$/.exec(path);
  const callerKeyOp =
    callerKeyPathMatch && request.method === 'POST' && !callerKeyPathMatch[1]
      ? ('caller_key_create' as const)
      : callerKeyPathMatch && request.method === 'DELETE' && callerKeyPathMatch[1]
        ? ('caller_key_revoke' as const)
        : callerKeyPathMatch && request.method === 'PATCH' && callerKeyPathMatch[1]
          ? ('caller_key_rename' as const)
          : null;
  if (callerKeyPathMatch && callerKeyOp) {
    return withAdminAuditSpan(callerKeyOp, async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      const store = deps.oauthStore;
      if (
        typeof store.createCallerKey !== 'function' ||
        typeof store.listCallerKeys !== 'function' ||
        typeof store.revokeCallerKey !== 'function' ||
        typeof store.renameCallerKey !== 'function'
      ) {
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ ok: false, error: 'caller_keys_unavailable' }, 501);
      }
      const now = Date.now();
      const id = callerKeyPathMatch[1] ?? '';
      if (callerKeyOp === 'caller_key_revoke') {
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
      if (!body.ok) {
        span.setAttributes({ 'admin.outcome': body.error, 'http.response.status_code': body.status });
        span.setStatus(false, body.error);
        return adminJson({ ok: false, error: body.error }, body.status);
      }
      const name = normalizeCallerKeyName(body.value.name);
      if (!name) {
        span.setAttributes({ 'admin.outcome': 'invalid_name', 'http.response.status_code': 400 });
        return adminJson({ ok: false, error: 'invalid_name', message: 'Give the key a name (who or what will use it).' }, 400);
      }
      if (callerKeyOp === 'caller_key_rename') {
        const existing = (await store.listCallerKeys()).find((k) => k.id === id);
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
      const scopes = normalizeCallerKeyScopes(body.value.scopes);
      if (!scopes) {
        span.setAttributes({ 'admin.outcome': 'invalid_scopes', 'http.response.status_code': 400 });
        return adminJson(
          { ok: false, error: 'invalid_scopes', message: 'Pick at least one scope: fetch, mcp or admin-read.' },
          400,
        );
      }
      const live = (await store.listCallerKeys()).filter((k) => k.revokedAt === null).length;
      if (live >= MAX_CALLER_KEYS) {
        span.setAttributes({ 'admin.outcome': 'too_many_keys', 'http.response.status_code': 409 });
        return adminJson({ ok: false, error: 'too_many_keys', message: `Revoke an unused key first (limit ${MAX_CALLER_KEYS}).` }, 409);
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
