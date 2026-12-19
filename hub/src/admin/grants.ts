import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, refuseAdmin, withAdminAuditSpan } from './http';

/** Members can revoke only their own grants. */
export async function handleGrantRevoke(c: AdminSessionContext): Promise<Response | null> {
  const { op, request, session, deps } = c;
  if (op.name !== 'grant_revoke') return null;
  return withAdminAuditSpan(op.name, async (span) => {
    const body = await readAdminJsonObject(request, 65_536);
    if (!body.ok) return refuseAdmin(span, body);
    const { grantId } = body.value;
    if (!grantId || typeof grantId !== 'string') return refuseAdmin(span, { status: 400, error: 'missing_grant_id' });
    const scopedUserId = session.role === 'owner' ? undefined : session.userId;
    const revoked = await deps.revokeGrant(grantId, scopedUserId);
    span.setAttributes({
      'admin.grant_id': grantId,
      'admin.user_id': session.userId,
      'admin.revoked': revoked,
      'admin.outcome': revoked ? 'revoked' : 'not_found',
      'http.response.status_code': 200,
    });
    return adminJson({ ok: true, revoked }, 200);
  });
}
