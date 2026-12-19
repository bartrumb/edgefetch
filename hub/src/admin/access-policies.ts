/** MCP server shares (any user, own servers) and access-policy rules (owner only). */
import {
  accessPolicyEvent,
  deleteAccessPolicyRule,
  deleteMcpServerShare,
  putAccessPolicyRule,
  putMcpServerShare,
} from '../access-policy';
import { askOnce } from '../oauth/rules';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, readTexts, refuseAdmin } from './http';

const UNAVAILABLE: AdminRefusal = { status: 501, error: 'access_policy_unavailable' };

export async function listShares({ deps, userId, session }: AdminSessionContext): Promise<Response> {
  if (!deps.accessPolicyStore) return adminJson({ ok: false, error: UNAVAILABLE.error }, UNAVAILABLE.status);
  const allShares = await deps.accessPolicyStore.listMcpServerShares();
  const servers = ((await deps.vaultStore?.listServers(userId)) ?? []).map(({ slug, name, enabled }) => ({ slug, name, enabled }));
  return adminJson({
    ok: true,
    userId,
    servers,
    shares: allShares.filter((s) => s.ownerUserId === userId),
    ...(session.role === 'owner' ? { allShares } : {}),
  });
}

export async function changeShare(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, session, deps, userId } = c;
  const { accessPolicyStore: store, vaultStore } = deps;
  if (!store) return refuseAdmin(span, UNAVAILABLE);
  const body = await readAdminJsonObject(request);
  if (!body.ok) return refuseAdmin(span, body);
  const { refusal, ...share } = callCoreWasm<{
    ownerUserId: string;
    slug: string;
    subject: string;
    refusal: AdminRefusal | null;
  }>('read_share', { fields: body.value, callerId: userId, role: session.role });
  if (refusal) return refuseAdmin(span, refusal);
  const remove = op.name === 'share_delete';
  const out = remove ? await deleteMcpServerShare({ store, ...share }) : await putMcpServerShare({ store, vaultStore, ...share });
  if (!out.ok) return refuseAdmin(span, out);
  span.setAttribute('admin.share_owner', share.ownerUserId);
  await deps.onEvent?.(accessPolicyEvent({ action: remove ? 'share_delete' : 'share_set', actorUserId: session.userId, ...share }));
  return done(span, out);
}

export async function listPolicies({ deps }: AdminSessionContext): Promise<Response> {
  if (!deps.accessPolicyStore) return adminJson({ ok: false, error: UNAVAILABLE.error }, UNAVAILABLE.status);
  const rules = await deps.accessPolicyStore.listAccessPolicyRules();
  return adminJson({ ok: true, rules, ...askOnce<object>('access_policy_choices', {}) });
}

export async function changePolicy(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, session, deps } = c;
  const store = deps.accessPolicyStore;
  if (!store) return refuseAdmin(span, UNAVAILABLE);
  const body = await readAdminJsonObject(request);
  if (!body.ok) return refuseAdmin(span, body);
  const { subject, resource, effect } = readTexts(body.value, 'subject', 'resource', 'effect');
  const actorUserId = session.userId;
  if (op.name === 'policy_delete') {
    const out = await deleteAccessPolicyRule({ store, subject, resource });
    if (!out.ok) return refuseAdmin(span, out);
    await deps.onEvent?.(accessPolicyEvent({ action: 'rule_delete', actorUserId, subject: out.subject, resource: out.resource }));
    return done(span, out);
  }
  const out = await putAccessPolicyRule({ store, subject, resource, effect, actorUserId });
  if (!out.ok) return refuseAdmin(span, out);
  const { rule } = out;
  await deps.onEvent?.(
    accessPolicyEvent({ action: 'rule_set', actorUserId, subject: rule.subject, resource: rule.resource, effect: rule.effect }),
  );
  return done(span, out);
}
