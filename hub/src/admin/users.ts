/** Role changes, disabling and deletion of hub users. The rules are in Go (`internal/hubrules/userchange.go`). */
import { purgeMcpServerShares, purgeUserAccessPolicyRules } from '../access-policy';
import { mirrorUserToD1, settingsForRules } from '../github-auth';
import type { HubUserRecord, UserRole } from '../oauth';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, refuseAdmin } from './http';

interface UserChange {
  userId: string;
  role?: UserRole;
  disable: boolean;
  delete: boolean;
  promotedBy?: string;
  byFounder: boolean;
  founderUserId: string;
}

/** Reads the request and the user, and decides whether the caller may make the change. */
async function readUserChange(c: AdminSessionContext): Promise<{ change: UserChange; user: HubUserRecord } | { refusal: AdminRefusal }> {
  const body = await readAdminJsonObject(c.request);
  if (!body.ok) return { refusal: body };
  const { change, refusal } = callCoreWasm<{ change: UserChange; refusal: AdminRefusal | null }>('read_user_change', {
    settings: settingsForRules(c.ghEnv),
    op: c.op,
    fields: body.value,
    queryUserId: c.url.searchParams.get('userId') ?? '',
    callerId: c.session.userId,
  });
  if (refusal) return { refusal };
  const user = await c.deps.oauthStore.getUser(change.userId);
  return checkUserChange(change, user) ?? { change, user: user! };
}

/** `storeReason` is why the store did not save the change. */
function checkUserChange(change: UserChange, user: HubUserRecord | null, storeReason?: string): { refusal: AdminRefusal } | null {
  const { refusal } = callCoreWasm<{ refusal: AdminRefusal | null }>('check_user_change', { change, user, storeReason });
  return refusal && { refusal };
}

/** Disables the user everywhere (hub store, D1), which ends their grants, then deletes their connectors. */
async function disableUser(c: AdminSessionContext, change: UserChange, user: HubUserRecord): Promise<{ refusal: AdminRefusal } | null> {
  const { deps } = c;
  const saved = await deps.oauthStore.upsertUser({
    ...user,
    mutationKind: 'admin_disable',
    callerIsImmutableFounder: change.byFounder,
    configuredFounderUserId: change.founderUserId || null,
    allowAlreadyDisabled: change.delete,
  });
  if (saved.mutationAborted) return checkUserChange(change, saved, saved.disableFailedReason ?? 'not_found');
  await mirrorUserToD1(deps.metaDb, saved);
  if (deps.vaultStore) {
    try {
      const servers = await deps.vaultStore.listServers(user.userId);
      const failedSlugs: string[] = [];
      for (const s of servers) {
        try {
          await deps.vaultStore.deleteServer(user.userId, s.slug);
        } catch (err) {
          failedSlugs.push(s.slug);
          console.warn('admin_disable_delete_connector_failed', {
            userId: user.userId,
            slug: s.slug,
            error: err instanceof Error ? err.message : String(err),
          });
        }
      }
      if (failedSlugs.length > 0 && deps.onEvent) {
        await Promise.resolve(
          deps.onEvent({
            level: 'warn',
            category: 'admin',
            event: 'connector_purge_failed',
            summary: `Failed to purge ${failedSlugs.length} MCP connector(s) for disabled user ${user.userId}`,
            details: { userId: user.userId, failedSlugs },
          }),
        ).catch(() => undefined);
      }
    } catch (err) {
      console.warn('admin_disable_list_connectors_failed', {
        userId: user.userId,
        error: err instanceof Error ? err.message : String(err),
      });
    }
  }
  if (deps.accessPolicyStore) {
    await purgeMcpServerShares(deps.accessPolicyStore, { userId: user.userId }).catch((err) => {
      console.warn('admin_disable_purge_shares_failed', {
        userId: user.userId,
        error: err instanceof Error ? err.message : String(err),
      });
    });
    await purgeUserAccessPolicyRules(deps.accessPolicyStore, user.userId).catch((err) => {
      console.warn('admin_disable_purge_policies_failed', {
        userId: user.userId,
        error: err instanceof Error ? err.message : String(err),
      });
    });
  }
  if (deps.apiKeyVaultStore) {
    try {
      const keys = await deps.apiKeyVaultStore.listUserKeys(user.userId);
      for (const k of keys) {
        await deps.apiKeyVaultStore.deleteUserKey(user.userId, k.provider);
      }
    } catch (err) {
      console.warn('admin_disable_purge_api_keys_failed', {
        userId: user.userId,
        error: err instanceof Error ? err.message : String(err),
      });
    }
  }
  return null;
}

async function setRole(c: AdminSessionContext, span: AdminAuditSpan, change: UserChange, user: HubUserRecord): Promise<Response> {
  const { deps } = c;
  const { promotedBy } = change;
  const role = change.role!;
  const saved = await deps.oauthStore.upsertUser({ ...user, role, promotedByOwnerId: promotedBy, mutationKind: 'admin_role' });
  const doneInfo = callCoreWasm<{ updated: boolean; status: number; outcome: string; body: Record<string, unknown> }>(
    'check_user_change',
    { change, user: saved, completed: true, mutationAborted: Boolean(saved.mutationAborted) },
  );
  if (doneInfo.updated) await mirrorUserToD1(deps.metaDb, saved);
  span.setAttributes({ 'admin.target_role': role, 'admin.outcome': doneInfo.outcome, 'http.response.status_code': doneInfo.status });
  return adminJson(doneInfo.body, doneInfo.status);
}

export async function changeUser(c: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const read = await readUserChange(c);
  if ('refusal' in read) return refuseAdmin(span, read.refusal);
  const { change, user } = read;
  span.setAttribute('admin.target_user_id', change.userId);
  if (!change.delete && !change.disable) return setRole(c, span, change, user);
  const failed = await disableUser(c, change, user);
  if (failed) return refuseAdmin(span, failed.refusal);
  const doneInfo = callCoreWasm<{ outcome: string; body: Record<string, unknown> }>('check_user_change', {
    change,
    completed: true,
  });
  return done(span, doneInfo.body, doneInfo.outcome);
}
