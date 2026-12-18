/** Role changes, disabling and deletion of hub users. Owner only, and the founder cannot be changed. */
import { ensureD1ColumnsIfMissing } from '../d1-schema';
import { USERS_PROMOTED_BY_MIGRATION } from '../github-auth';
import type { HubUserRecord, UserRole } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import { type AdminSessionContext, matchUserItemPath } from './context';
import { adminJson, withAdminAuditSpan } from './http';

/** The founder rules for this request: who is immutable, and whether the caller is. */
function resolveFounder(c: AdminSessionContext) {
  const { ghEnv, session } = c;

  const envOwnerId = (ghEnv.GITHUB_OWNER_ID ?? '').trim();
  const configuredFounderUserId = /^[1-9][0-9]{0,19}$/.test(envOwnerId) ? `gh_${envOwnerId}` : null;
  const isImmutableFounderCaller =
    session.userId === 'owner' || (configuredFounderUserId !== null && session.userId === configuredFounderUserId);
  const isImmutableFounderTarget = (targetId: string): boolean =>
    targetId === 'owner' || (configuredFounderUserId !== null && targetId === configuredFounderUserId);
  return { envOwnerId, configuredFounderUserId, isImmutableFounderCaller, isImmutableFounderTarget };
}

/** Disables the user everywhere (hub store, D1), then revokes their grants and deletes their connectors. */
async function disableAndRevokeTargetUser(
  c: AdminSessionContext,
  existingUser: HubUserRecord,
  opts?: { allowAlreadyDisabled?: boolean },
): Promise<{ ok: true } | { ok: false; status: number; error: string; message?: string }> {
  const { deps } = c;
  const { configuredFounderUserId, isImmutableFounderCaller } = resolveFounder(c);
  if (deps.oauthStore.upsertUser) {
    const saved = await deps.oauthStore.upsertUser({
      ...existingUser,
      role: 'member',
      disabled: true,
      admittedVia: undefined,
      admittedOrg: undefined,
      encryptedGhToken: undefined,
      orgVerifiedAt: undefined,
      mutationKind: 'admin_disable',
      callerIsImmutableFounder: isImmutableFounderCaller,
      configuredFounderUserId,
      allowAlreadyDisabled: opts?.allowAlreadyDisabled === true,
    });
    if (saved.mutationAborted) {
      if (saved.disableFailedReason === 'founder_protected') {
        return {
          ok: false,
          status: 403,
          error: 'founder_protected',
          message: 'Immutable founder/owner cannot be disabled, demoted, or modified',
        };
      }
      if (saved.disableFailedReason === 'owner_protected' || (saved.role === 'owner' && !isImmutableFounderCaller)) {
        return {
          ok: false,
          status: 403,
          error: 'owner_protected',
          message: 'Only the immutable founder may promote, disable, demote, or delete an owner account',
        };
      }
      return { ok: false, status: 404, error: 'user_not_found' };
    }
  }
  if (deps.metaDb) {
    await deps.metaDb
      .prepare(
        `UPDATE users
            SET role = 'member',
                promoted_by_owner_id = NULL,
                disabled = 1,
                session_epoch = COALESCE(session_epoch, 1) + 1,
                admitted_via = NULL,
                admitted_org = NULL,
                encrypted_gh_token = NULL,
                org_verified_at = NULL
          WHERE user_id = ?1
            AND user_id != 'owner'
            AND (?2 = '' OR user_id != ?2)
            AND (?3 = 1 OR role != 'owner')`,
      )
      .bind(existingUser.userId, configuredFounderUserId ?? '', isImmutableFounderCaller ? 1 : 0)
      .run()
      .catch(() => undefined);
  }
  const userGrants = await Promise.resolve(deps.oauthStore.listGrants(Date.now(), existingUser.userId)).catch(() => []);
  for (const g of userGrants) {
    await Promise.resolve(deps.revokeGrant(g.grantId, existingUser.userId)).catch(() => false);
  }
  if (deps.vaultStore) {
    const userServers = await Promise.resolve(deps.vaultStore.listServers(existingUser.userId)).catch(() => []);
    for (const s of userServers) {
      await Promise.resolve(deps.vaultStore.deleteServer(existingUser.userId, s.slug)).catch(() => false);
    }
  }
  return { ok: true };
}

export async function handleUserRole(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, session, deps } = c;

  const { userIdPathMatch, isUserItemPatch } = matchUserItemPath(path, request.method);
  const { envOwnerId, configuredFounderUserId, isImmutableFounderCaller, isImmutableFounderTarget } = resolveFounder(c);
  if ((path === '/admin/api/users/role' && request.method === 'POST') || isUserItemPatch) {
    return withAdminAuditSpan('user_role', async (span) => {
      const capped = await readBodyTextCapped(request, 16_384);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      let body: { userId?: string; role?: string; disabled?: boolean } = {};
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          span.setAttributes({ 'admin.outcome': 'bad_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'bad_json');
          return adminJson({ error: 'bad_json' }, 400);
        }
        body = parsed as typeof body;
      } catch {
        body = {};
      }
      let pathUserId = '';
      if (isUserItemPatch && userIdPathMatch?.[1]) {
        try {
          pathUserId = decodeURIComponent(userIdPathMatch[1]).trim();
        } catch {
          return adminJson({ error: 'invalid_params' }, 400);
        }
      }
      const targetUserId = pathUserId || (typeof body.userId === 'string' ? body.userId.trim() : '');
      const wantsDisable = body.disabled === true;
      const targetRole: UserRole | null = body.role === 'owner' ? 'owner' : body.role === 'member' ? 'member' : null;
      if (!targetUserId || (!targetRole && !wantsDisable)) {
        span.setAttributes({ 'admin.outcome': 'invalid_params', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_params');
        return adminJson({ error: 'invalid_params' }, 400);
      }
      if (targetUserId === session.userId) {
        span.setAttributes({ 'admin.outcome': 'self_modification_forbidden', 'http.response.status_code': 400 });
        span.setStatus(false, 'self_modification_forbidden');
        return adminJson({ ok: false, error: 'self_modification_forbidden', message: 'Cannot modify your own role' }, 400);
      }
      if (isImmutableFounderTarget(targetUserId)) {
        span.setAttributes({ 'admin.outcome': 'founder_protected', 'http.response.status_code': 403 });
        span.setStatus(false, 'founder_protected');
        return adminJson(
          { ok: false, error: 'founder_protected', message: 'Immutable founder/owner cannot be disabled, demoted, or modified' },
          403,
        );
      }
      const existingTarget = (await deps.oauthStore.getUser?.(targetUserId)) ?? null;
      if (!existingTarget || existingTarget.disabled) {
        span.setAttributes({ 'admin.target_user_id': targetUserId, 'admin.outcome': 'not_found', 'http.response.status_code': 404 });
        return adminJson({ ok: false, error: 'user_not_found' }, 404);
      }
      if ((existingTarget.role === 'owner' || targetRole === 'owner') && !isImmutableFounderCaller) {
        span.setAttributes({ 'admin.outcome': 'owner_protected', 'http.response.status_code': 403 });
        span.setStatus(false, 'owner_protected');
        return adminJson(
          {
            ok: false,
            error: 'owner_protected',
            message: 'Only the immutable founder may promote, disable, demote, or delete an owner account',
          },
          403,
        );
      }
      if (wantsDisable) {
        const disRes = await disableAndRevokeTargetUser(c, existingTarget);
        if (!disRes.ok) {
          span.setAttributes({
            'admin.target_user_id': targetUserId,
            'admin.outcome': disRes.error,
            'http.response.status_code': disRes.status,
          });
          span.setStatus(false, disRes.error);
          return adminJson(
            { ok: false, error: disRes.error, ...(disRes.message ? { message: disRes.message } : {}) },
            disRes.status,
          );
        }
        span.setAttributes({
          'admin.target_user_id': targetUserId,
          'admin.outcome': 'disabled',
          'http.response.status_code': 200,
        });
        return adminJson({ ok: true, disabled: true, userId: targetUserId }, 200);
      }
      const promotedByOwnerId =
        targetRole === 'owner'
          ? session.userId === 'owner'
            ? 'owner'
            : configuredFounderUserId !== null && session.userId === configuredFounderUserId
              ? envOwnerId
              : 'owner'
          : null;
      let updated = false;
      if (deps.oauthStore.upsertUser) {
        const saved = await deps.oauthStore.upsertUser({
          ...existingTarget,
          role: targetRole!,
          promotedByOwnerId: promotedByOwnerId ?? undefined,
          mutationKind: 'admin_role',
        });
        updated = !saved.mutationAborted && !saved.disabled && saved.role === targetRole!;
      } else if (deps.oauthStore.updateUserRole) {
        updated = await deps.oauthStore.updateUserRole(targetUserId, targetRole!, promotedByOwnerId);
      }
      if (updated && deps.metaDb) {
        await ensureD1ColumnsIfMissing({ db: deps.metaDb, table: 'users', columns: USERS_PROMOTED_BY_MIGRATION });
        await deps.metaDb
          .prepare(
            'UPDATE users SET role = ?1, promoted_by_owner_id = ?2, session_epoch = COALESCE(session_epoch, 1) + 1 WHERE user_id = ?3',
          )
          .bind(targetRole!, promotedByOwnerId, targetUserId)
          .run()
          .catch(() => undefined);
      }
      span.setAttributes({
        'admin.target_user_id': targetUserId,
        'admin.target_role': targetRole!,
        'admin.outcome': updated ? 'updated' : 'not_found',
        'http.response.status_code': updated ? 200 : 404,
      });
      return adminJson({ ok: updated, userId: targetUserId, role: targetRole! }, updated ? 200 : 404);
    });
  }

  return null;
}

export async function handleUserDelete(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, url, session, deps } = c;

  const { userIdPathMatch, isUserItemDelete } = matchUserItemPath(path, request.method);
  const { isImmutableFounderCaller, isImmutableFounderTarget } = resolveFounder(c);
  if (
    (path === '/admin/api/users/delete' && request.method === 'POST') ||
    (path === '/admin/api/users' && request.method === 'DELETE') ||
    isUserItemDelete
  ) {
    return withAdminAuditSpan('user_delete', async (span) => {
      const capped = await readBodyTextCapped(request, 16_384);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      let body: { userId?: string } = {};
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          span.setAttributes({ 'admin.outcome': 'bad_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'bad_json');
          return adminJson({ ok: false, error: 'bad_json' }, 400);
        }
        body = parsed as typeof body;
      } catch {
        body = {};
      }
      let pathUserId = '';
      if (isUserItemDelete && userIdPathMatch?.[1]) {
        try {
          pathUserId = decodeURIComponent(userIdPathMatch[1]).trim();
        } catch {
          return adminJson({ ok: false, error: 'invalid_params' }, 400);
        }
      }
      const targetUserId = (
        pathUserId ||
        (typeof body.userId === 'string' && body.userId.trim()
          ? body.userId.trim()
          : (url.searchParams.get('userId') ?? '').trim())
      );
      if (!targetUserId) {
        span.setAttributes({ 'admin.outcome': 'invalid_params', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_params');
        return adminJson({ ok: false, error: 'invalid_params' }, 400);
      }
      if (targetUserId === session.userId) {
        span.setAttributes({ 'admin.outcome': 'self_modification_forbidden', 'http.response.status_code': 400 });
        span.setStatus(false, 'self_modification_forbidden');
        return adminJson({ ok: false, error: 'self_modification_forbidden', message: 'Cannot delete your own account' }, 400);
      }
      if (isImmutableFounderTarget(targetUserId)) {
        span.setAttributes({ 'admin.outcome': 'founder_protected', 'http.response.status_code': 403 });
        span.setStatus(false, 'founder_protected');
        return adminJson({ ok: false, error: 'founder_protected', message: 'Immutable founder/owner cannot be deleted' }, 403);
      }
      const existingUser = (await deps.oauthStore.getUser?.(targetUserId)) ?? null;
      if (!existingUser) {
        span.setAttributes({ 'admin.target_user_id': targetUserId, 'admin.outcome': 'not_found', 'http.response.status_code': 404 });
        return adminJson({ ok: false, error: 'user_not_found' }, 404);
      }
      if (existingUser.role === 'owner' && !isImmutableFounderCaller) {
        span.setAttributes({ 'admin.outcome': 'owner_protected', 'http.response.status_code': 403 });
        span.setStatus(false, 'owner_protected');
        return adminJson(
          { ok: false, error: 'owner_protected', message: 'Only the immutable founder may disable or delete another owner account' },
          403,
        );
      }
      const delRes = await disableAndRevokeTargetUser(c, existingUser, { allowAlreadyDisabled: true });
      if (!delRes.ok) {
        span.setAttributes({
          'admin.target_user_id': targetUserId,
          'admin.outcome': delRes.error,
          'http.response.status_code': delRes.status,
        });
        span.setStatus(false, delRes.error);
        return adminJson(
          { ok: false, error: delRes.error, ...(delRes.message ? { message: delRes.message } : {}) },
          delRes.status,
        );
      }
      span.setAttributes({
        'admin.target_user_id': targetUserId,
        'admin.outcome': 'deleted',
        'http.response.status_code': 200,
      });
      return adminJson({ ok: true, deleted: true, userId: targetUserId }, 200);
    });
  }

  return null;
}
