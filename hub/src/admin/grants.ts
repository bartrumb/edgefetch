import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, done, readAdminJsonObject, refuseAdmin } from './http';

/** Members can revoke only their own grants. */
export async function revokeGrant({ request, session, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const body = await readAdminJsonObject(request, 65_536);
  if (!body.ok) return refuseAdmin(span, body);
  const plan = callCoreWasm<{ grantId?: string; scopeUserId?: string; refusal?: AdminRefusal }>('read_grant_revoke', {
    fields: body.value,
    callerId: session.userId,
    role: session.role,
  });
  if (plan.refusal) return refuseAdmin(span, plan.refusal);
  const grantId = plan.grantId!;
  const revoked = await deps.revokeGrant(grantId, plan.scopeUserId || undefined);
  span.setAttributes({ 'admin.grant_id': grantId, 'admin.revoked': revoked });
  return done(span, { ok: true, revoked }, revoked ? 'revoked' : 'not_found');
}
