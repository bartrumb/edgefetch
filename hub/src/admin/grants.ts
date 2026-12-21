import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, done, readAdminJsonObject, readTexts, refuseAdmin } from './http';

/** Members can revoke only their own grants. */
export async function revokeGrant({ request, session, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const body = await readAdminJsonObject(request, 65_536);
  if (!body.ok) return refuseAdmin(span, body);
  const { grantId } = readTexts(body.value, 'grantId');
  if (!grantId) return refuseAdmin(span, { status: 400, error: 'missing_grant_id' });
  const revoked = await deps.revokeGrant(grantId, session.role === 'owner' ? undefined : session.userId);
  span.setAttributes({ 'admin.grant_id': grantId, 'admin.revoked': revoked });
  return done(span, { ok: true, revoked }, revoked ? 'revoked' : 'not_found');
}
