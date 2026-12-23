/** Caller API keys. Owner only. */
import { type CallerKeyScope, generateCallerKey } from '../caller-keys';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, refuseAdmin } from './http';

export async function listCallerKeys({ deps }: AdminSessionContext): Promise<Response> {
  const legacy = await deps.oauthStore.listLegacyCallerTokenUsage();
  return adminJson({ ok: true, keys: await deps.oauthStore.listCallerKeys(), legacy });
}

export async function listCallerKeyEvents({ url, deps }: AdminSessionContext): Promise<Response> {
  const { limit } = callCoreWasm<{ limit: number }>('read_info_query', {
    route: 'caller_key_events',
    limit: url.searchParams.get('limit'),
  });
  return adminJson({ ok: true, events: await deps.oauthStore.listCallerKeyEvents(limit) });
}

interface CallerKeyChangePlan {
  action?: 'create' | 'rename' | 'revoke';
  key: { name: string; scopes: CallerKeyScope[] };
  refusal?: AdminRefusal | null;
  notFound?: AdminRefusal | null;
  scopesCsv?: string;
  audit?: Record<string, unknown>;
}

export async function changeCallerKey(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, session, deps } = c;
  const { id } = op;
  const store = deps.oauthStore;
  const actor = session.userId;
  const now = Date.now();
  const keys = await store.listCallerKeys();
  const keySummaries = keys.map((k) => ({ id: k.id, name: k.name, prefix: k.prefix, revokedAt: k.revokedAt }));
  let fields: Record<string, unknown> = {};
  if (op.name !== 'caller_key_revoke') {
    const body = await readAdminJsonObject(request, 4_096);
    if (!body.ok) return refuseAdmin(span, body);
    fields = body.value;
  }
  const plan = callCoreWasm<CallerKeyChangePlan>('read_caller_key', {
    op: op.name,
    id,
    actor,
    keys: keySummaries,
    fields,
  });
  if (plan.refusal) return refuseAdmin(span, plan.refusal);
  if (plan.action === 'revoke') {
    if (!(await store.revokeCallerKey(id, now, actor))) return refuseAdmin(span, plan.notFound!);
    await c.audit('caller_key_revoke', plan.audit ?? { id, actor });
    return done(span, { ok: true, id });
  }
  const { name, scopes } = plan.key;
  if (plan.action === 'rename') {
    if (!(await store.renameCallerKey(id, name, now, actor))) return refuseAdmin(span, plan.notFound!);
    await c.audit('caller_key_rename', plan.audit ?? { id, to: name, actor });
    return done(span, { ok: true, id, name });
  }
  const made = await generateCallerKey();
  const { prefix, keyHash } = made;
  await store.createCallerKey({ id: made.id, name, prefix, keyHash, scopes, createdAt: now, createdBy: actor });
  await c.audit('caller_key_create', { id: made.id, name, prefix, scopes: plan.scopesCsv ?? scopes.join(','), actor });
  // Only this answer has the key: the hub keeps its hash.
  return done(span, { ok: true, id: made.id, name, prefix, scopes, key: made.key });
}
