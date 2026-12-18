import type { FetchTarget } from '../agent-hub';
import { SITE_ID_PATTERN } from '../auth';
import { sanitizeUrlForSpan } from '../span-redaction';
import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

/** `POST /admin/api/fetch`: the dashboard's crawl tester. Owner only. */
export async function handleAdminFetch(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps } = c;

  if (path === '/admin/api/fetch') {
    return withAdminAuditSpan('fetch', async (span) => {
      const capped = await readBodyTextCapped(request, 65_536);
      if (!capped.ok) {
        const st = capped.error === 'too_large' ? 413 : 400;
        span.setAttributes({ 'admin.outcome': 'payload_too_large', 'http.response.status_code': st });
        span.setStatus(false, 'payload_too_large');
        return adminJson({ error: 'payload_too_large' }, st);
      }
      let body: {
        url?: string;
        kind?: string;
        target?: string;
        site?: string;
        pauseMs?: number;
        pauseJitterMs?: number;
        respectRobots?: boolean;
        robots?: boolean;
        includeBody?: boolean;
      } = {};
      if (capped.text.trim()) {
        let parsed: unknown;
        try {
          parsed = JSON.parse(capped.text);
        } catch {
          span.setAttributes({ 'admin.outcome': 'invalid_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'invalid_json');
          return adminJson({ error: 'invalid_json' }, 400);
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          span.setAttributes({ 'admin.outcome': 'bad_json', 'http.response.status_code': 400 });
          span.setStatus(false, 'bad_json');
          return adminJson({ error: 'bad_json' }, 400);
        }
        body = parsed as typeof body;
      }
      if (!body.url || typeof body.url !== 'string') {
        span.setAttributes({ 'admin.outcome': 'missing_url', 'http.response.status_code': 400 });
        span.setStatus(false, 'missing_url');
        return adminJson({ error: 'missing_url' }, 400);
      }
      const sanitizedUrl = sanitizeUrlForSpan(body.url.trim());
      span.setAttribute('url.full', sanitizedUrl);
      const rawTarget = typeof body.target === 'string' ? body.target.toLowerCase() : deps.defaultTarget;
      const target = (rawTarget === 'container' ? 'auto' : rawTarget) as FetchTarget;
      if (!deps.allowedTargets.includes(target)) {
        span.setAttributes({ 'admin.outcome': 'invalid_target', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_target');
        return adminJson({ error: 'invalid_target' }, 400);
      }
      const site = typeof body.site === 'string' && body.site.trim() ? body.site.trim().toLowerCase() : undefined;
      if (site && !SITE_ID_PATTERN.test(site)) {
        span.setAttributes({ 'admin.outcome': 'invalid_site', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_site');
        return adminJson({ error: 'invalid_site' }, 400);
      }

      const respectRobots =
        typeof body.respectRobots === 'boolean' ? body.respectRobots : body.robots !== false;

      const allowedAdminKinds = new Set(['feed', 'page', 'scrape', 'render', 'pdf', 'json']);
      const adminKind = typeof body.kind === 'string' && allowedAdminKinds.has(body.kind) ? body.kind : 'scrape';
      span.setAttributes({ 'crawler.target': target, 'crawler.kind': adminKind });
      const callPayload = JSON.stringify({
        maxSeconds: 60,
        options: {
          includeBody: Boolean(body.includeBody),
          respectRobots,
          pauseMs: Math.min(30_000, Math.max(0, Math.floor(Number(body.pauseMs ?? 1500)))),
          pauseJitterMs: Math.min(15_000, Math.max(0, Math.floor(Number(body.pauseJitterMs ?? 750)))),
        },
        requests: [{ id: 'admin-1', url: body.url.trim(), kind: adminKind }],
      });

      const out = await deps.executeFetch({ target, ...(site ? { site } : {}), body: callPayload });
      span.setAttributes({
        'crawler.via': out.via,
        'admin.outcome': 'ok',
        'http.response.status_code': 200,
      });
      let reply: unknown = out.bodyText;
      try {
        reply = JSON.parse(out.bodyText);
        if (reply && typeof reply === 'object' && Array.isArray((reply as { results?: unknown[] }).results)) {
          for (const r of (reply as { results: Array<Record<string, unknown>> }).results) {
            if (typeof r.body === 'string' && r.body.length > 32_768) {
              r.body = r.body.slice(0, 32_768) + '\n... [truncated in Admin UI preview]';
            }
          }
        }
      } catch {
        // leave raw
      }
      return adminJson({ status: out.status, via: out.via, reply }, 200);
    });
  }

  return null;
}
