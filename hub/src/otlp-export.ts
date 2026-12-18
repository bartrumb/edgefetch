/**
 * Sends finished spans to the collector that OTEL_EXPORTER_OTLP_ENDPOINT names, as OTLP over HTTP with JSON.
 * OTEL_EXPORTER_OTLP_HEADERS and OTEL_SERVICE_NAME work as the OpenTelemetry specification says.
 */
import hubPkg from '../package.json';
import type { DevTelemetryEnvConfig } from './dev-telemetry';

export interface OtlpSpanInput {
  traceId: string;
  spanId: string;
  parentSpanId?: string;
  name: string;
  kind?: 1 | 2 | 3; // 1=INTERNAL, 2=SERVER, 3=CLIENT
  startTimeMs: number;
  endTimeMs: number;
  statusOk?: boolean;
  errorMessage?: string;
  attributes?: Record<string, string | number | boolean | undefined>;
}

export interface OtelEnvConfig extends DevTelemetryEnvConfig {
  OTEL_EXPORTER_OTLP_ENDPOINT?: string;
  OTEL_EXPORTER_OTLP_HEADERS?: string;
  OTEL_SERVICE_NAME?: string;
}

const RFC_HEADER_NAME_RE = /^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$/;
const FORBIDDEN_OTLP_HEADER_NAMES = new Set([
  '__proto__',
  'constructor',
  'prototype',
  'host',
  ':authority',
  'content-length',
  'transfer-encoding',
  'connection',
  'keep-alive',
  'upgrade',
  'te',
  'trailer',
  'proxy-connection',
]);

// Whose request the spans come from decides how much of the export it may take up.
export type ExportPriority = 'authenticated' | 'security_audit' | 'public_unauth';

export const MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP = 8;
const MAX_SECURITY_AUDIT_INFLIGHT_OTLP = 24;
const MAX_INFLIGHT_OTLP_EXPORTS = 32;
export const SECURITY_AUDIT_OTLP_CAPACITY = 120;
export const PUBLIC_UNAUTH_OTLP_CAPACITY = 30;

const inflight: Record<ExportPriority, number> = { authenticated: 0, security_audit: 0, public_unauth: 0 };

/** Allows a number of exports per minute. */
class ExportBudget {
  private tokens: number;
  private filledAt = Date.now();

  constructor(private readonly perMinute: number) {
    this.tokens = perMinute;
  }

  take(now = Date.now()): boolean {
    this.tokens = Math.min(this.perMinute, this.tokens + (Math.max(0, now - this.filledAt) * this.perMinute) / 60_000);
    this.filledAt = now;
    if (this.tokens < 1) return false;
    this.tokens -= 1;
    return true;
  }

  refill(): void {
    this.tokens = this.perMinute;
    this.filledAt = Date.now();
  }
}

const budgets = {
  security_audit: new ExportBudget(SECURITY_AUDIT_OTLP_CAPACITY),
  public_unauth: new ExportBudget(PUBLIC_UNAUTH_OTLP_CAPACITY),
};

export const mayExport = (priority: ExportPriority): boolean => priority === 'authenticated' || budgets[priority].take();

export function resetOtlpExportLimitersForTests(): void {
  budgets.security_audit.refill();
  budgets.public_unauth.refill();
}

/** Parses standard `OTEL_EXPORTER_OTLP_HEADERS` (`key1=val1,key2=val2` with URL-encoded value support). */
export function parseOtlpHeaders(raw?: string): Record<string, string> {
  const out: Record<string, string> = Object.create(null) as Record<string, string>;
  if (!raw || !raw.trim()) return { ...out };
  for (const entry of raw.split(',')) {
    const eq = entry.indexOf('=');
    if (eq <= 0) continue;
    const key = entry.slice(0, eq).trim();
    const rawVal = entry.slice(eq + 1).trim();
    if (!key || !RFC_HEADER_NAME_RE.test(key)) continue;
    if (FORBIDDEN_OTLP_HEADER_NAMES.has(key.toLowerCase())) continue;
    if (/[\r\n\0]/.test(key) || /[\r\n\0]/.test(rawVal)) continue;
    let decoded = rawVal;
    try {
      decoded = decodeURIComponent(rawVal);
    } catch {
      // Not encoded: take it as it is.
    }
    if (/[\r\n\0]/.test(decoded)) continue;
    out[key] = decoded;
  }
  return { ...out };
}

/** Normalizes `OTEL_EXPORTER_OTLP_ENDPOINT` to its `/v1/traces` HTTP endpoint. */
export function resolveOtlpTracesUrl(endpoint?: string): string | null {
  const trimmed = (endpoint ?? '').trim().replace(/\/+$/, '');
  if (!trimmed) return null;
  let u: URL;
  try {
    u = new URL(trimmed);
  } catch {
    return null;
  }
  if (u.protocol !== 'https:' && u.protocol !== 'http:') return null;
  if (u.username || u.password || u.hash) return null;
  if (!u.pathname || u.pathname === '/') {
    u.pathname = '/v1/traces';
  } else if (!u.pathname.endsWith('/v1/traces')) {
    u.pathname = `${u.pathname.replace(/\/+$/, '')}/v1/traces`;
  }
  return u.toString();
}

function toOtlpAttribute(key: string, value: string | number | boolean) {
  if (typeof value === 'boolean') {
    return { key, value: { boolValue: value } };
  }
  if (typeof value === 'number') {
    if (Number.isInteger(value)) {
      return { key, value: { intValue: String(value) } };
    }
    return { key, value: { doubleValue: value } };
  }
  return { key, value: { stringValue: value } };
}

/** Builds a standard OTLP/HTTP JSON `ExportTraceServiceRequest` payload (`application/json`). */
export function buildOtlpTracePayload(params: {
  serviceName?: string;
  spans: OtlpSpanInput[];
}): Record<string, unknown> {
  const serviceName = params.serviceName?.trim() || 'edgefetch-hub';
  return {
    resourceSpans: [
      {
        resource: {
          attributes: [
            toOtlpAttribute('service.name', serviceName),
            toOtlpAttribute('service.version', hubPkg.version),
            toOtlpAttribute('telemetry.sdk.name', 'edgefetch-otlp'),
          ],
        },
        scopeSpans: [
          {
            scope: { name: 'edgefetch.tracer', version: hubPkg.version },
            spans: params.spans.map((s) => {
              const attrs: Array<Record<string, unknown>> = [];
              for (const [k, v] of Object.entries(s.attributes ?? {})) {
                if (v !== undefined) attrs.push(toOtlpAttribute(k, v));
              }
              const safeStartMs = Number.isFinite(s.startTimeMs) ? Math.max(0, Math.floor(s.startTimeMs)) : 0;
              const safeEndMs = Number.isFinite(s.endTimeMs)
                ? Math.max(safeStartMs, Math.floor(s.endTimeMs))
                : safeStartMs;
              return {
                traceId: s.traceId,
                spanId: s.spanId,
                ...(s.parentSpanId ? { parentSpanId: s.parentSpanId } : {}),
                name: s.name.slice(0, 128),
                kind: s.kind ?? 2,
                startTimeUnixNano: `${BigInt(safeStartMs) * 1_000_000n}`,
                endTimeUnixNano: `${BigInt(safeEndMs) * 1_000_000n}`,
                attributes: attrs,
                status:
                  s.statusOk === false
                    ? { code: 2, ...(s.errorMessage ? { message: s.errorMessage.slice(0, 256) } : {}) }
                    : { code: 1 },
              };
            }),
          },
        ],
      },
    ],
  };
}

function isExportFull(priority: ExportPriority): boolean {
  const { authenticated, security_audit: audit, public_unauth: open } = inflight;
  return (
    authenticated + audit + open >= MAX_INFLIGHT_OTLP_EXPORTS ||
    (priority === 'public_unauth' && open >= MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP) ||
    (priority === 'security_audit' && audit + open >= MAX_SECURITY_AUDIT_INFLIGHT_OTLP)
  );
}

/** Never throws: a collector that fails must not affect the request. */
export async function flushOtlpSpans(params: {
  env: OtelEnvConfig;
  spans: OtlpSpanInput[];
  fetchFn?: typeof fetch;
  priority?: ExportPriority;
}): Promise<boolean> {
  const { env, spans, fetchFn, priority = 'authenticated' } = params;
  const tracesUrl = resolveOtlpTracesUrl(env.OTEL_EXPORTER_OTLP_ENDPOINT);
  if (spans.length === 0 || !tracesUrl || isExportFull(priority)) return false;
  const send = fetchFn ?? fetch;
  inflight[priority]++;
  try {
    const res = await send(tracesUrl, {
      method: 'POST',
      redirect: 'manual',
      headers: { 'content-type': 'application/json', ...parseOtlpHeaders(env.OTEL_EXPORTER_OTLP_HEADERS) },
      body: JSON.stringify(buildOtlpTracePayload({ serviceName: env.OTEL_SERVICE_NAME, spans })),
      signal: AbortSignal.timeout(4_000),
    });
    await res.body?.cancel().catch(() => undefined);
    return res.ok;
  } catch {
    return false;
  } finally {
    inflight[priority]--;
  }
}

const PROTECTED_ROUTE_SPAN_NAMES: ReadonlySet<string> = new Set([
  'edgefetch.scrape',
  'edgefetch.batch_scrape',
  'edgefetch.ingest_tab',
  'edgefetch.extract',
  'edgefetch.search',
  'edgefetch.collection_search',
  'edgefetch.jobs',
  'edgefetch.catalog',
  'edgefetch.map',
  'edgefetch.crawl',
  'edgefetch.interact',
  'edgefetch.agent',
  'edgefetch.agents',
  'edgefetch.fetch',
  'edgefetch.capabilities',
  'edgefetch.extractors',
  'edgefetch.mcp_registry',
  'edgefetch.mcp_query',
  'edgefetch.hosts',
  'edgefetch.artifacts',
  'edgefetch.mcp.tool',
  'edgefetch.dispatch',
]);

/** Decides whose spans these are. `unauth_rejected` ones are not exported at all. */
export function classifyBatchAuthStatus(
  batch: OtlpSpanInput[],
  explicitAuthenticated: boolean,
): ExportPriority | 'unauth_rejected' {
  if (explicitAuthenticated) return 'authenticated';
  const serverHttpSpan = batch.find((s) => s.name === 'edgefetch.http' && s.kind === 2);
  if (!serverHttpSpan) {
    // Non-HTTP background / direct unit-test tracer spans are caller-controlled programmatic traces
    return 'authenticated';
  }
  const httpStatus = Number(serverHttpSpan.attributes?.['http.response.status_code'] ?? 0);
  const hasAuthenticatedWork = batch.some(
    (s) =>
      s.kind === 3 ||
      s.name === 'edgefetch.dispatch' ||
      s.name.startsWith('edgefetch.fetch.') ||
      s.name.startsWith('edgefetch.mcp.') ||
      s.name.startsWith('edgefetch.agent.') ||
      s.attributes?.['admin.outcome'] === 'authenticated' ||
      s.attributes?.['admin.outcome'] === 'logged_out' ||
      (s.name.startsWith('edgefetch.admin.') &&
        s.name !== 'edgefetch.admin.login' &&
        s.name !== 'edgefetch.admin.github_login' &&
        s.name !== 'edgefetch.admin.github_callback' &&
        httpStatus !== 401 &&
        s.attributes?.['admin.outcome'] !== 'unauthorized') ||
      (s.name === 'edgefetch.oauth.authorize' && s.attributes?.['oauth.outcome'] === 'approved') ||
      ((s.name === 'edgefetch.oauth.token' ||
        s.name === 'edgefetch.oauth.refresh' ||
        s.name === 'edgefetch.oauth.revoke') &&
        ((httpStatus >= 200 && httpStatus < 300) || s.attributes?.['oauth.outcome'] === 'replay_detected')) ||
      (httpStatus !== 401 && httpStatus !== 403 && PROTECTED_ROUTE_SPAN_NAMES.has(s.name)),
  );
  if (hasAuthenticatedWork) return 'authenticated';
  const hasAdminAuthenticated =
    httpStatus >= 200 &&
    httpStatus < 400 &&
    typeof serverHttpSpan.attributes?.['url.path'] === 'string' &&
    (serverHttpSpan.attributes['url.path'].startsWith('/admin/api/') ||
      serverHttpSpan.attributes['url.path'].startsWith('/admin/mcp/'));
  if (hasAdminAuthenticated) return 'authenticated';

  // Isolate `/admin/*` and `/oauth/*` security audit spans onto a dedicated security-audit budget so public
  // discovery traffic (`/openapi.json`, `/.well-known/*`, `/health`, `401` floods) can NEVER drain audit exports!
  const hasSecurityAuditSpan = batch.some(
    (s) => s.name.startsWith('edgefetch.admin.') || s.name.startsWith('edgefetch.oauth.'),
  );
  if (hasSecurityAuditSpan) {
    return 'security_audit';
  }
  if (httpStatus === 401 || httpStatus === 403) {
    return 'unauth_rejected';
  }
  return 'public_unauth';
}
