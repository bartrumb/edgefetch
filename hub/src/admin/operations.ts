/** Owner-only operations: clear the log and cooldowns, toggle telemetry, refresh the tracker list. */
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import type { AdminPortalDeps } from './deps';
import { type AdminAuditSpan, adminJson, readAdminJsonObject, refuseAdmin, withAdminAuditSpan } from './http';

export async function handleEventsClear(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps } = c;

  if (path === '/admin/api/events/clear') {
    return withAdminAuditSpan('events_clear', async (span) => {
      await deps.clearEvents?.();
      span.setAttributes({ 'admin.outcome': 'cleared', 'http.response.status_code': 200 });
      return adminJson({ ok: true }, 200);
    });
  }

  return null;
}

export async function handleAffinityClear(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps } = c;

  if (path === '/admin/api/affinity/clear') {
    return withAdminAuditSpan('affinity_clear', async (span) => {
      const body = await readAdminJsonObject(request, 65_536);
      if (!body.ok) return refuseAdmin(span, body);
      // A request that is not understood must not be read as "all sites".
      const { text: siteId, ok } = callCoreWasm<{ text: string; ok: boolean }>('optional_text', { fields: body.value, name: 'siteId' });
      if (!ok) return refuseAdmin(span, { status: 400, error: 'invalid_site' });
      await deps.clearAffinities(siteId || undefined);
      span.setAttributes({
        'admin.site_id': siteId || 'all',
        'admin.outcome': 'cleared',
        'http.response.status_code': 200,
      });
      return adminJson({ ok: true }, 200);
    });
  }

  return null;
}

export async function handleTelemetryToggle(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request } = c;

  if (path === '/admin/api/telemetry') {
    return withAdminAuditSpan('telemetry_toggle', async (span) => {
      if (!deps.setTelemetryOptIn) {
        return refuseAdmin(span, { status: 501, error: 'telemetry_settings_unavailable' });
      }
      const body = await readAdminJsonObject(request, 4_096, true);
      if (!body.ok) return refuseAdmin(span, body);
      const { enabled } = body.value;
      if (typeof enabled !== 'boolean') return refuseAdmin(span, { status: 400, error: 'invalid_enabled_flag' });
      const devTelemetry = await deps.setTelemetryOptIn(enabled);
      span.setAttributes({
        'admin.telemetry_enabled': devTelemetry.enabled,
        'admin.outcome': 'updated',
        'http.response.status_code': 200,
      });
      return adminJson({ ok: true, devTelemetry }, 200);
    });
  }

  return null;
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

export async function handleTrackerRefresh(c: AdminSessionContext): Promise<Response | null> {
  if (c.op.name !== 'tracker_refresh') return null;
  return withAdminAuditSpan(c.op.name, (span) => refreshTrackerList(c.deps, c.session.userId, span));
}
