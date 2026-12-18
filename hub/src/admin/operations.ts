/** Owner-only operations: clear the log and cooldowns, toggle telemetry, refresh the tracker list. */
import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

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
      const capped = await readBodyTextCapped(request, 65_536);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      let body: { siteId?: string } = {};
      if (capped.text.trim()) {
        let parsed: unknown;
        try {
          parsed = JSON.parse(capped.text);
        } catch {
          parsed = {};
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          span.setAttributes({ 'admin.outcome': 'bad_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'bad_json');
          return adminJson({ error: 'bad_json' }, 400);
        }
        body = parsed as { siteId?: string };
      }
      await deps.clearAffinities(body.siteId);
      span.setAttributes({
        'admin.site_id': typeof body.siteId === 'string' && body.siteId.trim() ? body.siteId.trim() : 'all',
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
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ error: 'telemetry_settings_unavailable' }, 501);
      }
      const capped = await readBodyTextCapped(request, 4_096);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      let body: { enabled?: unknown } = {};
      try {
        const parsed = JSON.parse(capped.text) as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          span.setAttributes({ 'admin.outcome': 'bad_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'bad_json');
          return adminJson({ error: 'bad_json' }, 400);
        }
        body = parsed as { enabled?: unknown };
      } catch {
        span.setAttributes({ 'admin.outcome': 'invalid_json', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_json');
        return adminJson({ error: 'invalid_json' }, 400);
      }
      if (typeof body.enabled !== 'boolean') {
        span.setAttributes({ 'admin.outcome': 'invalid_enabled_flag', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_enabled_flag');
        return adminJson({ error: 'invalid_enabled_flag' }, 400);
      }
      const devTelemetry = await deps.setTelemetryOptIn(body.enabled);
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

export async function handleTrackerRefresh(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, session } = c;

  if (path === '/admin/api/tracker-list/refresh') {
    return withAdminAuditSpan('tracker_refresh', async (span) => {
      if (!deps.refreshTrackerList) {
        span.setAttributes({ 'admin.outcome': 'unsupported', 'http.response.status_code': 501 });
        span.setStatus(false, 'unsupported');
        return adminJson({ error: 'tracker_refresh_unavailable' }, 501);
      }
      const capped = await readBodyTextCapped(request, 4_096);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      const out = await deps.refreshTrackerList();
      span.setAttributes({
        'admin.user_id': session.userId,
        'admin.updated': out.updated,
        'admin.outcome': out.ok ? (out.updated ? 'updated' : 'unchanged') : 'failed',
        'http.response.status_code': out.ok ? 200 : 502,
      });
      if (!out.ok) span.setStatus(false, out.reason ?? 'refresh_failed');
      return adminJson(out, out.ok ? 200 : 502);
    });
  }

  return null;
}
