/** Owner-only operations: clear the log and cooldowns, toggle telemetry, refresh the tracker list. */
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import type { AdminPortalDeps } from './deps';
import { type AdminAuditSpan, adminJson, done, readAdminJsonObject, refuseAdmin } from './http';

export async function clearEvents({ deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  await deps.clearEvents?.();
  return done(span, { ok: true }, 'cleared');
}

export async function clearAffinities({ request, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const body = await readAdminJsonObject(request, 65_536);
  if (!body.ok) return refuseAdmin(span, body);
  // A request that is not understood must not be read as "all sites".
  const { text: siteId, ok } = callCoreWasm<{ text: string; ok: boolean }>('optional_text', { fields: body.value, name: 'siteId' });
  if (!ok) return refuseAdmin(span, { status: 400, error: 'invalid_site' });
  await deps.clearAffinities(siteId || undefined);
  span.setAttribute('admin.site_id', siteId || 'all');
  return done(span, { ok: true }, 'cleared');
}

export async function toggleTelemetry({ request, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  if (!deps.setTelemetryOptIn) return refuseAdmin(span, { status: 501, error: 'telemetry_settings_unavailable' });
  const body = await readAdminJsonObject(request, 4_096, true);
  if (!body.ok) return refuseAdmin(span, body);
  const { enabled } = body.value;
  if (typeof enabled !== 'boolean') return refuseAdmin(span, { status: 400, error: 'invalid_enabled_flag' });
  const devTelemetry = await deps.setTelemetryOptIn(enabled);
  span.setAttribute('admin.telemetry_enabled', devTelemetry.enabled);
  return done(span, { ok: true, devTelemetry }, 'updated');
}

export async function refreshTrackerList(deps: AdminPortalDeps, userId: string, span: AdminAuditSpan): Promise<Response> {
  if (!deps.refreshTrackerList) return refuseAdmin(span, { status: 501, error: 'tracker_refresh_unavailable' });
  const out = await deps.refreshTrackerList();
  span.setAttributes({
    'admin.user_id': userId,
    'admin.updated': out.updated,
    'admin.outcome': out.ok ? (out.updated ? 'updated' : 'unchanged') : 'failed',
    'http.response.status_code': out.ok ? 200 : 502,
  });
  if (!out.ok) span.setStatus(false, out.reason ?? 'refresh_failed');
  return adminJson(out, out.ok ? 200 : 502);
}
