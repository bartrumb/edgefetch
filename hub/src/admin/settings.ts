/** Hub secrets and the robots.txt bypass list. Owner only. */
import { deleteHubSecret, listHubSecretStatus, setHubSecret } from '../hub-secrets';
import { validateVaultMasterKey } from '../mcp-vault';
import { getRobotsBypassSettings, robotsBypassEvent, setRobotsBypassSettings } from '../robots-bypass';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import type { AdminPortalDeps } from './deps';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, readTexts, refuseAdmin } from './http';

export async function listSecrets({ deps }: AdminSessionContext): Promise<Response> {
  if (!deps.hubSecretsStore) return adminJson({ ok: false, error: 'hub_secrets_unavailable' }, 501);
  const { vaultMasterKey } = deps;
  const secrets = await listHubSecretStatus(deps.secretsEnv ?? {}, deps.hubSecretsStore, { vaultMasterKey });
  return adminJson({ ok: true, vaultConfigured: validateVaultMasterKey(vaultMasterKey).ok, secrets });
}

/** The answers carry the name and the fingerprint of a secret, never the value. */
export async function changeSecret(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { op, request, session, deps } = c;
  const { hubSecretsStore: store, vaultMasterKey } = deps;
  if (!store) return refuseAdmin(span, { status: 501, error: 'hub_secrets_unavailable' });
  const remove = op.name === 'secret_delete';
  let name = op.id;
  let value = '';
  if (!remove || !name) {
    const body = await readAdminJsonObject(request);
    if (!body.ok) return refuseAdmin(span, body);
    const texts = readTexts(body.value, 'name', 'value');
    name ||= texts.name;
    value = texts.value;
  }
  const actor = session.userId;
  const out = remove
    ? await deleteHubSecret({ store, vaultMasterKey, name })
    : await setHubSecret({ store, vaultMasterKey, name, value, actorUserId: actor });
  if (!out.ok) {
    await c.audit('hub_secret_rejected', { name, actor, error: out.error });
    return refuseAdmin(span, out);
  }
  if (out.name === 'BOT_SIGNING_PRIVATE_KEY' && deps.syncBotAuth) {
    const envFallback = typeof deps.secretsEnv?.BOT_SIGNING_PRIVATE_KEY === 'string' ? deps.secretsEnv.BOT_SIGNING_PRIVATE_KEY : null;
    await deps.syncBotAuth(remove ? envFallback : value.trim());
  }
  span.setAttribute('admin.setting_name', out.name);
  await c.audit(remove ? 'hub_secret_delete' : 'hub_secret_set', {
    name: out.name,
    actor,
    ...('fingerprint' in out ? { fingerprint: out.fingerprint } : {}),
  });
  return done(span, out);
}

const bypassDeps = (deps: AdminPortalDeps) => ({
  getHubSetting: deps.getHubSetting,
  setHubSetting: deps.setHubSetting,
  metaDb: deps.metaDb,
  envRaw: deps.envRobotsBypassHosts,
  cacheScope: deps.robotsBypassCacheScope,
});

export async function readRobotsBypass({ deps }: AdminSessionContext): Promise<Response> {
  return adminJson({ ok: true, ...(await getRobotsBypassSettings(bypassDeps(deps))) });
}

export async function updateRobotsBypass(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const { request, session, deps } = c;
  const body = await readAdminJsonObject(request);
  if (!body.ok) return refuseAdmin(span, body);
  const { hosts, refusal } = callCoreWasm<{ hosts: string[]; refusal: AdminRefusal | null }>('read_bypass_hosts', { fields: body.value });
  if (refusal) return refuseAdmin(span, refusal);
  const actor = session.userId;
  const out = await setRobotsBypassSettings({ deps: bypassDeps(deps), hosts, actorUserId: actor });
  if (!out.ok) {
    await deps.onEvent?.(robotsBypassEvent({ actor, problem: out.error }));
    return refuseAdmin(span, out);
  }
  const { adminHosts, effectiveHosts } = out.view;
  span.setAttribute('admin.host_count', adminHosts.length);
  await deps.onEvent?.(robotsBypassEvent({ actor, adminHosts, effective: effectiveHosts.length }));
  return done(span, { ok: true, ...out.view });
}
