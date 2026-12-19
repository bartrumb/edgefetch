/** Role changes, disabling and deletion of hub users. The rules are in Go (`internal/hubrules/userchange.go`). */
import { mirrorUserToD1, settingsForRules } from '../github-auth';
import type { HubUserRecord, UserRole } from '../oauth';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, type AdminRefusal, adminJson, readAdminJsonObject, refuseAdmin, withAdminAuditSpan } from './http';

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
    const servers = await Promise.resolve(deps.vaultStore.listServers(user.userId)).catch(() => []);
    for (const s of servers) {
      await Promise.resolve(deps.vaultStore.deleteServer(user.userId, s.slug)).catch(() => false);
    }
  }
  return null;
}

async function setRole(c: AdminSessionContext, span: AdminAuditSpan, change: UserChange, user: HubUserRecord): Promise<Response> {
  const { deps } = c;
  const { userId, promotedBy } = change;
  const role = change.role!;
  const saved = await deps.oauthStore.upsertUser({ ...user, role, promotedByOwnerId: promotedBy, mutationKind: 'admin_role' });
  const updated = !saved.mutationAborted && !saved.disabled && saved.role === role;
  if (updated) await mirrorUserToD1(deps.metaDb, saved);
  const status = updated ? 200 : 404;
  span.setAttributes({ 'admin.target_role': role, 'admin.outcome': updated ? 'updated' : 'not_found', 'http.response.status_code': status });
  return adminJson({ ok: updated, userId, role }, status);
}

export async function handleUserChange(c: AdminSessionContext): Promise<Response | null> {
  if (c.op.name !== 'user_role' && c.op.name !== 'user_delete') return null;
  return withAdminAuditSpan(c.op.name, async (span) => {
    const read = await readUserChange(c);
    if ('refusal' in read) return refuseAdmin(span, read.refusal);
    const { change, user } = read;
    span.setAttribute('admin.target_user_id', change.userId);
    if (!change.delete && !change.disable) return setRole(c, span, change, user);
    const failed = await disableUser(c, change, user);
    if (failed) return refuseAdmin(span, failed.refusal);
    const outcome = change.delete ? 'deleted' : 'disabled';
    span.setAttributes({ 'admin.outcome': outcome, 'http.response.status_code': 200 });
    return adminJson({ ok: true, [outcome]: true, userId: change.userId }, 200);
  });
}
