/** Owner-only operations: clear the log and cooldowns, toggle telemetry, refresh the tracker list. */
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import type { AdminPortalDeps } from './deps';
import { type AdminAuditSpan, type AdminRefusal, adminJson, done, readAdminJsonObject, refuseAdmin } from './http';

export async function clearEvents({ deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  await deps.clearEvents?.();
  return done(span, { ok: true }, 'cleared');
}

export async function clearAffinities({ request, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const body = await readAdminJsonObject(request, 65_536);
  if (!body.ok) return refuseAdmin(span, body);
  // A request that is not understood must not be read as "all sites".
  const plan = callCoreWasm<{ siteId?: string; spanSiteId?: string; refusal?: AdminRefusal }>('read_affinity_clear', {
    fields: body.value,
  });
  if (plan.refusal) return refuseAdmin(span, plan.refusal);
  await deps.clearAffinities(plan.siteId || undefined);
  span.setAttribute('admin.site_id', plan.spanSiteId!);
  return done(span, { ok: true }, 'cleared');
}

export async function toggleTelemetry({ request, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const body = deps.setTelemetryOptIn ? await readAdminJsonObject(request, 4_096, true) : { ok: true as const, value: {} };
  if (!body.ok) return refuseAdmin(span, body);
  const plan = callCoreWasm<{ enabled?: boolean; refusal?: AdminRefusal }>('read_telemetry_toggle', {
    available: Boolean(deps.setTelemetryOptIn),
    fields: body.value,
  });
  if (plan.refusal) return refuseAdmin(span, plan.refusal);
  const devTelemetry = await deps.setTelemetryOptIn!(plan.enabled!);
  span.setAttribute('admin.telemetry_enabled', devTelemetry.enabled);
  return done(span, { ok: true, devTelemetry }, 'updated');
}

export async function refreshTrackerList(deps: AdminPortalDeps, userId: string, span: AdminAuditSpan): Promise<Response> {
  const out = deps.refreshTrackerList ? await deps.refreshTrackerList() : undefined;
  const plan = callCoreWasm<{ status?: number; outcome?: string; failReason?: string; refusal?: AdminRefusal }>(
    'tracker_refresh_outcome',
    {
      available: Boolean(deps.refreshTrackerList),
      ok: Boolean(out?.ok),
      updated: Boolean(out?.updated),
      reason: out?.reason ?? '',
    },
  );
  if (plan.refusal) return refuseAdmin(span, plan.refusal);
  span.setAttributes({
    'admin.user_id': userId,
    'admin.updated': out!.updated,
    'admin.outcome': plan.outcome!,
    'http.response.status_code': plan.status!,
  });
  if (plan.failReason) span.setStatus(false, plan.failReason);
  return adminJson(out!, plan.status!);
}
