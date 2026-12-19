import type { FetchTarget } from '../agent-hub';
import { redactUrl } from '../otlp-export';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, done, readAdminJsonObject, refuseAdmin } from './http';

const PREVIEW_CHARS = 32_768;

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

/** The dashboard's crawl tester. Owner only. */
export async function testFetch({ request, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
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
  const call = { maxSeconds: 60, options: { includeBody, respectRobots, pauseMs, pauseJitterMs }, requests: [{ id: 'admin-1', url, kind }] };
  const { status, via, bodyText } = await deps.executeFetch({ target, ...(site ? { site } : {}), body: JSON.stringify(call) });
  span.setAttribute('crawler.via', via);
  return done(span, { status, via, reply: preview(bodyText) });
}

/** The reply with long bodies cut. This is not in Go, because a reply can be larger than what the engine takes. */
function preview(bodyText: string): unknown {
  try {
    const reply = JSON.parse(bodyText) as { results?: Array<{ body?: unknown }> } | null;
    for (const r of Array.isArray(reply?.results) ? reply.results : []) {
      if (typeof r.body === 'string' && r.body.length > PREVIEW_CHARS) {
        r.body = `${r.body.slice(0, PREVIEW_CHARS)}\n... [truncated in Admin UI preview]`;
      }
    }
    return reply;
  } catch {
    return bodyText;
  }
}
