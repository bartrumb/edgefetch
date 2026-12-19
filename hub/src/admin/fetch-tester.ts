import type { FetchTarget } from '../agent-hub';
import { redactUrl } from '../otlp-export';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, refuseAdmin, withAdminAuditSpan } from './http';

interface TestFetch {
  url: string;
  kind: string;
  target: FetchTarget;
  site?: string;
  includeBody: boolean;
  respectRobots: boolean;
  pauseMs: number;
  pauseJitterMs: number;
}

/** `POST /admin/api/fetch`: the dashboard's crawl tester. Owner only. */
export async function handleAdminFetch(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps } = c;

  if (path === '/admin/api/fetch') {
    return withAdminAuditSpan('fetch', async (span) => {
      const body = await readAdminJsonObject(request, 65_536);
      if (!body.ok) return refuseAdmin(span, body);
      const { request: test, problem } = callCoreWasm<{ request: TestFetch; problem: string }>('read_test_fetch', {
        fields: body.value,
        defaultTarget: deps.defaultTarget,
        targets: deps.allowedTargets,
      });
      const { url, kind, target, site, includeBody, respectRobots, pauseMs, pauseJitterMs } = test;
      if (url) span.setAttribute('url.full', redactUrl(url));
      if (problem) return refuseAdmin(span, { status: 400, error: problem });
      span.setAttributes({ 'crawler.target': target, 'crawler.kind': kind });
      const callPayload = JSON.stringify({
        maxSeconds: 60,
        options: { includeBody, respectRobots, pauseMs, pauseJitterMs },
        requests: [{ id: 'admin-1', url, kind }],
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
