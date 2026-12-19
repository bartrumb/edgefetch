/** Dashboard-issued node tokens. Owner only. */
import { clearNodeTokenCache, generateNodeToken } from '../node-tokens';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, readTexts, refuseAdmin } from './http';

const UNAVAILABLE: AdminRefusal = { status: 501, error: 'node_tokens_unavailable' };

export async function listNodeTokens({ deps }: AdminSessionContext): Promise<Response> {
  if (!deps.nodeTokenStore) return adminJson({ ok: false, error: UNAVAILABLE.error }, UNAVAILABLE.status);
  return adminJson({ ok: true, tokens: await deps.nodeTokenStore.listNodeTokenRows() });
}

export async function changeNodeToken(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, session, deps } = c;
  const store = deps.nodeTokenStore;
  if (!store) return refuseAdmin(span, UNAVAILABLE);
  const revoke = op.name === 'node_token_revoke';
  let typed = op.id;
  if (!revoke) {
    const body = await readAdminJsonObject(request, 1_024);
    if (!body.ok) return refuseAdmin(span, body);
    typed = readTexts(body.value, 'siteId').siteId;
  }
  const rows = await store.listNodeTokenRows();
  const { siteId, hasToken, refusal } = callCoreWasm<{ siteId: string; hasToken: boolean; refusal: AdminRefusal | null }>(
    'check_node_token',
    { siteId: typed, sites: rows.map((t) => t.siteId), revoke },
  );
  span.setAttribute('admin.site_id', siteId);
  if (refusal) return refuseAdmin(span, refusal);
  const actor = session.userId;
  if (revoke) {
    await store.deleteNodeTokenRow(siteId);
    clearNodeTokenCache();
    await deps.retireNodeSite?.(siteId, 'node token revoked');
    await c.audit('node_token_revoke', { siteId, prefix: rows.find((t) => t.siteId === siteId)?.prefix, actor });
    return done(span, { ok: true, siteId });
  }
  const { token, tokenHash, prefix } = await generateNodeToken();
  await store.putNodeTokenRow({ siteId, tokenHash, prefix, createdAt: Date.now(), createdBy: actor });
  clearNodeTokenCache();
  // A rotated token ends the node's current session; it reconnects once it has the new token.
  if (hasToken) await deps.retireNodeSite?.(siteId, 'node token rotated');
  span.setAttribute('admin.rotated', hasToken);
  await c.audit('node_token_create', { siteId, prefix, rotated: hasToken, actor });
  return done(span, { ok: true, siteId, token, prefix, rotated: hasToken });
}
