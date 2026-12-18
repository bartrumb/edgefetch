/** Hub secrets and the robots.txt bypass list. Owner only. */
import { buildHubSecretAuditEvent, deleteHubSecret, listHubSecretStatus, setHubSecret } from '../hub-secrets';
import { validateVaultMasterKey } from '../mcp-vault';
import { buildRobotsBypassAuditEvent, getRobotsBypassSettings, setRobotsBypassSettings } from '../robots-bypass';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

export async function handleSecretList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (path === '/admin/api/secrets' && request.method === 'GET') {
    if (session.role !== 'owner') return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    if (!deps.hubSecretsStore) return adminJson({ ok: false, error: 'hub_secrets_unavailable' }, 501);
    const secrets = await listHubSecretStatus(deps.secretsEnv ?? {}, deps.hubSecretsStore, {
      ...(deps.vaultMasterKey !== undefined ? { vaultMasterKey: deps.vaultMasterKey } : {}),
    });
    return adminJson({ ok: true, vaultConfigured: validateVaultMasterKey(deps.vaultMasterKey).ok, secrets }, 200);
  }

  return null;
}

export async function handleSecretMutation(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  const secretPathMatch = /^\/admin\/api\/secrets(?:\/([A-Za-z0-9_]{1,64}))?$/.exec(path);
  if (secretPathMatch && (request.method === 'POST' || request.method === 'DELETE')) {
    const isDelete = request.method === 'DELETE';
    return withAdminAuditSpan(isDelete ? 'secret_delete' : 'secret_set', async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      if (!deps.hubSecretsStore) {
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ ok: false, error: 'hub_secrets_unavailable' }, 501);
      }
      let name = secretPathMatch[1] ?? '';
      let value = '';
      if (!isDelete || !name) {
        const body = await readAdminJsonObject(request, 16_384);
        if (!body.ok) {
          span.setAttributes({ 'admin.outcome': body.error, 'http.response.status_code': body.status });
          span.setStatus(false, body.error);
          return adminJson({ ok: false, error: body.error }, body.status);
        }
        if (!name && typeof body.value.name === 'string') name = body.value.name.trim();
        value = typeof body.value.value === 'string' ? body.value.value : '';
      }
      const safeName = name.replace(/[^A-Za-z0-9_]/g, '').slice(0, 64);
      span.setAttribute('admin.setting_name', safeName);
      const out = isDelete
        ? await deleteHubSecret({ store: deps.hubSecretsStore, vaultMasterKey: deps.vaultMasterKey, name })
        : await setHubSecret({ store: deps.hubSecretsStore, vaultMasterKey: deps.vaultMasterKey, name, value, actorUserId: session.userId });
      // The submitted value is never echoed: responses carry name/fingerprint/metadata only.
      value = '';
      if (!out.ok) {
        span.setAttributes({ 'admin.outcome': out.error, 'http.response.status_code': out.status });
        span.setStatus(false, out.error);
        await deps.recordAdminEvent?.(
          buildHubSecretAuditEvent({ action: 'rejected', name: safeName, actorUserId: session.userId, error: out.error }),
        );
        return adminJson({ ok: false, error: out.error, message: out.message }, out.status);
      }
      span.setAttributes({ 'admin.outcome': 'ok', 'http.response.status_code': 200 });
      await deps.recordAdminEvent?.(
        buildHubSecretAuditEvent({
          action: isDelete ? 'delete' : 'set',
          name: out.name,
          actorUserId: session.userId,
          ...('fingerprint' in out ? { fingerprint: out.fingerprint } : {}),
        }),
      );
      return adminJson(out, 200);
    });
  }

  return null;
}

export async function handleRobotsBypassRead(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (
    (path === '/admin/settings/robots-bypass' || path === '/admin/api/settings/robots-bypass') &&
    request.method === 'GET'
  ) {
    if (session.role !== 'owner') {
      return adminJson({ error: 'forbidden_role', message: 'Owner role required' }, 403);
    }
    const view = await getRobotsBypassSettings({
      ...(deps.getHubSetting ? { getHubSetting: deps.getHubSetting } : {}),
      ...(deps.setHubSetting ? { setHubSetting: deps.setHubSetting } : {}),
      ...(deps.metaDb ? { metaDb: deps.metaDb } : {}),
      ...(deps.envRobotsBypassHosts !== undefined ? { envRaw: deps.envRobotsBypassHosts } : {}),
      ...(deps.robotsBypassCacheScope !== undefined ? { cacheScope: deps.robotsBypassCacheScope } : {}),
    });
    return adminJson({ ok: true, ...view }, 200);
  }

  return null;
}

export async function handleRobotsBypassUpdate(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  if (
    (path === '/admin/settings/robots-bypass' || path === '/admin/api/settings/robots-bypass') &&
    (request.method === 'PUT' || request.method === 'POST')
  ) {
    return withAdminAuditSpan('robots_bypass_set', async (span) => {
      span.setAttribute('admin.user_id', session.userId);
      const body = await readAdminJsonObject(request, 16_384);
      if (!body.ok) {
        span.setAttributes({ 'admin.outcome': body.error, 'http.response.status_code': body.status });
        span.setStatus(false, body.error);
        return adminJson({ ok: false, error: body.error }, body.status);
      }
      const rawArr =
        body.value.hosts !== undefined
          ? body.value.hosts
          : body.value.adminHosts !== undefined
            ? body.value.adminHosts
            : body.value.robots_bypass_hosts;
      if (!Array.isArray(rawArr) || !rawArr.every((item): item is string => typeof item === 'string')) {
        span.setAttributes({ 'admin.outcome': 'invalid_hosts', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_hosts');
        return adminJson(
          { ok: false, error: 'invalid_hosts', message: 'hosts must be a JSON array of hostname strings.' },
          400,
        );
      }
      const out = await setRobotsBypassSettings({
        deps: {
          ...(deps.getHubSetting ? { getHubSetting: deps.getHubSetting } : {}),
          ...(deps.setHubSetting ? { setHubSetting: deps.setHubSetting } : {}),
          ...(deps.metaDb ? { metaDb: deps.metaDb } : {}),
          ...(deps.envRobotsBypassHosts !== undefined ? { envRaw: deps.envRobotsBypassHosts } : {}),
          ...(deps.robotsBypassCacheScope !== undefined ? { cacheScope: deps.robotsBypassCacheScope } : {}),
        },
        hosts: rawArr,
        actorUserId: session.userId,
      });
      if (!out.ok) {
        span.setAttributes({ 'admin.outcome': out.error, 'http.response.status_code': out.status });
        span.setStatus(false, out.error);
        await deps.recordAdminEvent?.(
          buildRobotsBypassAuditEvent({ action: 'rejected', actorUserId: session.userId, error: out.error }),
        );
        return adminJson({ ok: false, error: out.error, message: out.message }, out.status);
      }
      span.setAttributes({
        'admin.outcome': 'ok',
        'admin.host_count': out.view.adminHosts.length,
        'http.response.status_code': 200,
      });
      await deps.recordAdminEvent?.(
        buildRobotsBypassAuditEvent({
          action: 'updated',
          actorUserId: session.userId,
          adminHosts: out.view.adminHosts,
          effectiveCount: out.view.effectiveHosts.length,
        }),
      );
      return adminJson({ ok: true, ...out.view }, 200);
    });
  }

  return null;
}
