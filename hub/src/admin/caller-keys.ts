/** Caller API keys. Owner only. */
import { type CallerKeyScope, generateCallerKey } from '../caller-keys';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, refuseAdmin } from './http';

const NOT_FOUND: AdminRefusal = { status: 404, error: 'caller_key_not_found' };

export async function listCallerKeys({ deps }: AdminSessionContext): Promise<Response> {
  const legacy = await deps.oauthStore.listLegacyCallerTokenUsage();
  return adminJson({ ok: true, keys: await deps.oauthStore.listCallerKeys(), legacy });
}

export async function listCallerKeyEvents({ url, deps }: AdminSessionContext): Promise<Response> {
  const limit = Number(url.searchParams.get('limit') ?? '100');
  return adminJson({ ok: true, events: await deps.oauthStore.listCallerKeyEvents(Number.isFinite(limit) ? limit : 100) });
}

export async function changeCallerKey(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, session, deps } = c;
  const { id } = op;
  const store = deps.oauthStore;
  const actor = session.userId;
  const now = Date.now();
  const keys = await store.listCallerKeys();
  const existing = keys.find((k) => k.id === id);
  if (op.name === 'caller_key_revoke') {
    if (!(await store.revokeCallerKey(id, now, actor))) return refuseAdmin(span, NOT_FOUND);
    await c.audit('caller_key_revoke', { id, name: existing?.name, prefix: existing?.prefix, actor });
    return done(span, { ok: true, id });
  }
  const body = await readAdminJsonObject(request, 4_096);
  if (!body.ok) return refuseAdmin(span, body);
  const rename = op.name === 'caller_key_rename';
  const { key, refusal } = callCoreWasm<{ key: { name: string; scopes: CallerKeyScope[] }; refusal: AdminRefusal | null }>(
    'read_caller_key',
    { fields: body.value, rename, live: keys.filter((k) => k.revokedAt === null).length },
  );
  if (refusal) return refuseAdmin(span, refusal);
  const { name, scopes } = key;
  if (rename) {
    if (!existing || !(await store.renameCallerKey(id, name, now, actor))) return refuseAdmin(span, NOT_FOUND);
    await c.audit('caller_key_rename', { id, prefix: existing.prefix, from: existing.name, to: name, actor });
    return done(span, { ok: true, id, name });
  }
  const made = await generateCallerKey();
  const { prefix, keyHash } = made;
  await store.createCallerKey({ id: made.id, name, prefix, keyHash, scopes, createdAt: now, createdBy: actor });
  await c.audit('caller_key_create', { id: made.id, name, prefix, scopes: scopes.join(','), actor });
  // Only this answer has the key: the hub keeps its hash.
  return done(span, { ok: true, id: made.id, name, prefix, scopes, key: made.key });
}
