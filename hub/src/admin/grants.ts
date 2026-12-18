import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

/** Members can revoke only their own grants. */
export async function handleGrantRevoke(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/grants/revoke') {
    return withAdminAuditSpan('grant_revoke', async (span) => {
      const capped = await readBodyTextCapped(request, 65_536);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      let body: { grantId?: string } = {};
      if (capped.text.trim()) {
        let parsed: unknown;
        try {
          parsed = JSON.parse(capped.text);
        } catch {
          parsed = {};
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          span.setAttributes({ 'admin.outcome': 'bad_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'bad_json');
          return adminJson({ error: 'bad_json' }, 400);
        }
        body = parsed as { grantId?: string };
      }
      if (!body.grantId || typeof body.grantId !== 'string') {
        span.setAttributes({ 'admin.outcome': 'missing_grant_id', 'http.response.status_code': 400 });
        span.setStatus(false, 'missing_grant_id');
        return adminJson({ error: 'missing_grant_id' }, 400);
      }
      const scopedUserId = session.role === 'owner' ? undefined : session.userId;
      const revoked = await deps.revokeGrant(body.grantId, scopedUserId);
      span.setAttributes({
        'admin.grant_id': body.grantId,
        'admin.user_id': session.userId,
        'admin.revoked': revoked,
        'admin.outcome': revoked ? 'revoked' : 'not_found',
        'http.response.status_code': 200,
      });
      return adminJson({ ok: true, revoked }, 200);
    });
  }

  return null;
}
