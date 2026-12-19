/** MCP server shares (any user, own servers) and access-policy rules (owner only). */
import {
  buildAccessPolicyAuditEvent,
  deleteAccessPolicyRule,
  deleteMcpServerShare,
  listAccessPolicyRules,
  listMcpServerShares,
  putAccessPolicyRule,
  putMcpServerShare,
} from '../access-policy';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

/** /v1 routes offered in the access-policy resource picker (UI hint only; any valid /v1 path is accepted). */
const ADMIN_POLICY_ROUTE_HINTS = [
  '/v1/*',
  '/v1/scrape',
  '/v1/search',
  '/v1/extract',
  '/v1/interact',
  '/v1/map',
  '/v1/crawl*',
  '/v1/crawl/params-preview',
  '/v1/batch/scrape*',
  '/v1/agent*',
  '/v1/jobs',
  '/v1/company',
  '/v1/salaries',
  '/v1/catalog*',
  '/v1/collections/*',
  '/v1/artifacts/*',
  '/v1/ingest-tab',
  '/v1/mcp/query',
  '/v1/mcp/registry',
  '/v1/mcp/shared',
  '/v1/capabilities',
  '/v1/extractors',
  '/v1/hosts*',
] as const;

export async function handleShareList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, userId, session } = c;

  if (path === '/admin/api/mcp/shares' && request.method === 'GET') {
    if (!deps.accessPolicyStore) return adminJson({ ok: false, error: 'access_policy_unavailable' }, 501);
    const all = await listMcpServerShares(deps.accessPolicyStore);
    const own = all.filter((s) => s.ownerUserId === userId);
    const servers = deps.vaultStore
      ? (await deps.vaultStore.listServers(userId)).map((r) => ({ slug: r.slug, name: r.name, enabled: r.enabled }))
      : [];
    return adminJson(
      { ok: true, userId, servers, shares: own, ...(session.role === 'owner' ? { allShares: all } : {}) },
      200,
    );
  }

  return null;
}

export async function handleShareMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps, userId } = c;

  if (path === '/admin/api/mcp/shares' && (request.method === 'POST' || request.method === 'DELETE')) {
    const isDelete = request.method === 'DELETE';
    return withAdminAuditSpan(isDelete ? 'share_delete' : 'share_set', async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      if (!deps.accessPolicyStore) {
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ ok: false, error: 'access_policy_unavailable' }, 501);
      }
      const body = await readAdminJsonObject(request);
      if (!body.ok) {
        span.setAttributes({ 'admin.outcome': body.error, 'http.response.status_code': body.status });
        span.setStatus(false, body.error);
        return adminJson({ ok: false, error: body.error }, body.status);
      }
      const requestedOwner = typeof body.value.ownerUserId === 'string' ? body.value.ownerUserId.trim() : '';
      // Members may only share/unshare their OWN servers; hub owners may manage any user's shares.
      if (session.role !== 'owner' && requestedOwner && requestedOwner !== userId) {
        span.setAttributes({ 'admin.outcome': 'forbidden_role', 'http.response.status_code': 403 });
        span.setStatus(false, 'forbidden_role');
        return adminJson({ ok: false, error: 'forbidden_role', message: 'Members can only share their own MCP servers.' }, 403);
      }
      const ownerUserId = session.role === 'owner' && requestedOwner ? requestedOwner : userId;
      const slug = typeof body.value.slug === 'string' ? body.value.slug : '';
      const subject = typeof body.value.subject === 'string' ? body.value.subject : '';
      const out = isDelete
        ? await deleteMcpServerShare({ store: deps.accessPolicyStore, ownerUserId, slug, subject })
        : await putMcpServerShare({
            store: deps.accessPolicyStore,
            ...(deps.vaultStore ? { vaultStore: deps.vaultStore } : {}),
            ownerUserId,
            slug,
            subject,
          });
      if (!out.ok) {
        span.setAttributes({ 'admin.outcome': out.error, 'http.response.status_code': out.status });
        span.setStatus(false, out.error);
        return adminJson(out, out.status);
      }
      span.setAttributes({ 'admin.outcome': 'ok', 'admin.share_owner': ownerUserId, 'http.response.status_code': 200 });
      await deps.recordAdminEvent?.(
        buildAccessPolicyAuditEvent({
          action: isDelete ? 'share_delete' : 'share_set',
          actorUserId: session.userId,
          subject,
          ownerUserId,
          slug,
        }),
      );
      return adminJson(out, 200);
    });
  }

  return null;
}

export async function handlePolicyList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/policies' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    if (!deps.accessPolicyStore) return adminJson({ ok: false, error: 'access_policy_unavailable' }, 501);
    const rules = await listAccessPolicyRules(deps.accessPolicyStore);
    return adminJson(
      {
        ok: true,
        rules,
        toolNames: callCoreWasm<{ names: string[] }>('mcp_tool_names', {}).names.sort(),
        routeHints: [...ADMIN_POLICY_ROUTE_HINTS],
        defaults: { tool: 'allow', route: 'allow', mcp_server: 'deny' },
        ownerBypass: true,
      },
      200,
    );
  }

  return null;
}

export async function handlePolicyMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/policies' && (request.method === 'POST' || request.method === 'DELETE')) {
    const isDelete = request.method === 'DELETE';
    return withAdminAuditSpan(isDelete ? 'policy_delete' : 'policy_set', async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      if (!deps.accessPolicyStore) {
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ ok: false, error: 'access_policy_unavailable' }, 501);
      }
      const body = await readAdminJsonObject(request);
      if (!body.ok) {
        span.setAttributes({ 'admin.outcome': body.error, 'http.response.status_code': body.status });
        span.setStatus(false, body.error);
        return adminJson({ ok: false, error: body.error }, body.status);
      }
      const subject = typeof body.value.subject === 'string' ? body.value.subject : '';
      const resource = typeof body.value.resource === 'string' ? body.value.resource : '';
      const effect = typeof body.value.effect === 'string' ? body.value.effect : '';
      if (isDelete) {
        const out = await deleteAccessPolicyRule({ store: deps.accessPolicyStore, subject, resource });
        if (!out.ok) {
          span.setAttributes({ 'admin.outcome': out.error, 'http.response.status_code': out.status });
          span.setStatus(false, out.error);
          return adminJson(out, out.status);
        }
        span.setAttributes({ 'admin.outcome': 'ok', 'http.response.status_code': 200 });
        await deps.recordAdminEvent?.(
          buildAccessPolicyAuditEvent({ action: 'rule_delete', actorUserId: session.userId, subject: out.subject, resource: out.resource }),
        );
        return adminJson(out, 200);
      }
      const out = await putAccessPolicyRule({ store: deps.accessPolicyStore, subject, resource, effect, actorUserId: session.userId });
      if (!out.ok) {
        span.setAttributes({ 'admin.outcome': out.error, 'http.response.status_code': out.status });
        span.setStatus(false, out.error);
        return adminJson(out, out.status);
      }
      span.setAttributes({ 'admin.outcome': 'ok', 'http.response.status_code': 200 });
      await deps.recordAdminEvent?.(
        buildAccessPolicyAuditEvent({
          action: 'rule_set',
          actorUserId: session.userId,
          subject: out.rule.subject,
          resource: out.rule.resource,
          effect: out.rule.effect,
        }),
      );
      return adminJson(out, 200);
    });
  }

  return null;
}
