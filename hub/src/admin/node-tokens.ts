/** Dashboard-issued node tokens. Owner only: the read checks the role itself, the mutations sit behind the owner gate. */
import { clearNodeTokenCache, generateNodeToken, MAX_NODE_TOKENS, normalizeNodeSiteId } from '../node-tokens';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

export async function handleNodeTokenList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/node-tokens' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    if (!deps.nodeTokenStore) return adminJson({ ok: false, error: 'node_tokens_unavailable' }, 501);
    return adminJson({ ok: true, tokens: await deps.nodeTokenStore.listNodeTokenRows() }, 200);
  }

  return null;
}

export async function handleNodeTokenMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  const nodeTokenPathMatch = /^\/admin\/api\/node-tokens(?:\/([^/]{1,64}))?$/.exec(path);
  const nodeTokenOp =
    nodeTokenPathMatch && request.method === 'POST' && !nodeTokenPathMatch[1]
      ? ('node_token_create' as const)
      : nodeTokenPathMatch && request.method === 'DELETE' && nodeTokenPathMatch[1]
        ? ('node_token_revoke' as const)
        : null;
  if (nodeTokenPathMatch && nodeTokenOp) {
    return withAdminAuditSpan(nodeTokenOp, async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      const store = deps.nodeTokenStore;
      if (!store) {
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ ok: false, error: 'node_tokens_unavailable' }, 501);
      }
      let rawSite: unknown = '';
      if (nodeTokenOp === 'node_token_revoke') {
        try {
          rawSite = decodeURIComponent(nodeTokenPathMatch[1] ?? '');
        } catch {
          rawSite = '';
        }
      } else {
        const body = await readAdminJsonObject(request, 1_024);
        if (!body.ok) {
          span.setAttributes({ 'admin.outcome': body.error, 'http.response.status_code': body.status });
          span.setStatus(false, body.error);
          return adminJson({ ok: false, error: body.error }, body.status);
        }
        rawSite = body.value.siteId;
      }
      const siteId = normalizeNodeSiteId(rawSite);
      if (!siteId) {
        span.setAttributes({ 'admin.outcome': 'invalid_site_id', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_site_id');
        return adminJson(
          {
            ok: false,
            error: 'invalid_site_id',
            message: 'Site ID: 1-32 lowercase letters, digits, "-" or "_", starting with a letter or digit.',
          },
          400,
        );
      }
      span.setAttribute('admin.site_id', siteId);
      const existing = (await store.listNodeTokenRows()).find((t) => t.siteId === siteId);
      if (nodeTokenOp === 'node_token_revoke') {
        const removed = await store.deleteNodeTokenRow(siteId);
        clearNodeTokenCache();
        if (!removed) {
          span.setAttributes({ 'admin.outcome': 'not_found', 'http.response.status_code': 404 });
          return adminJson({ ok: false, error: 'node_token_not_found' }, 404);
        }
        await deps.retireNodeSite?.(siteId, 'node token revoked');
        span.setAttributes({ 'admin.outcome': 'ok', 'http.response.status_code': 200 });
        await deps.recordAdminEvent?.({
          level: 'info',
          category: 'admin',
          event: 'node_token_revoke',
          summary: `Node token for "${siteId}" revoked`,
          details: { siteId, prefix: existing?.prefix ?? '', actor: session.userId },
        });
        return adminJson({ ok: true, siteId }, 200);
      }
      if (!existing && (await store.listNodeTokenRows()).length >= MAX_NODE_TOKENS) {
        span.setAttributes({ 'admin.outcome': 'limit', 'http.response.status_code': 409 });
        return adminJson({ ok: false, error: 'node_token_limit', message: `At most ${MAX_NODE_TOKENS} node tokens.` }, 409);
      }
      const issued = await generateNodeToken();
      await store.putNodeTokenRow({
        siteId,
        tokenHash: issued.tokenHash,
        prefix: issued.prefix,
        createdAt: Date.now(),
        createdBy: session.userId,
      });
      clearNodeTokenCache();
      // A rotated token ends the node's current session; it reconnects once it has the new token.
      if (existing) await deps.retireNodeSite?.(siteId, 'node token rotated');
      span.setAttributes({ 'admin.outcome': 'ok', 'admin.rotated': Boolean(existing), 'http.response.status_code': 200 });
      await deps.recordAdminEvent?.({
        level: 'info',
        category: 'admin',
        event: 'node_token_create',
        summary: existing ? `Node token for "${siteId}" rotated` : `Node token for "${siteId}" created`,
        details: { siteId, prefix: issued.prefix, rotated: Boolean(existing), actor: session.userId },
      });
      return adminJson({ ok: true, siteId, token: issued.token, prefix: issued.prefix, rotated: Boolean(existing) }, 200);
    });
  }

  return null;
}
