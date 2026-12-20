/**
 * Sends finished spans to the collector that OTEL_EXPORTER_OTLP_ENDPOINT names. Go (internal/otlp) takes the secrets out
 * of them, decides whose they are and writes the request.
 */
import hubPkg from '../package.json';
import { randomHex } from './bytes';
import type { DevTelemetryEnvConfig } from './dev-telemetry';
import { callCoreWasm } from './wasm-bridge';

export type SpanAttributes = Record<string, string | number | boolean | undefined>;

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
  attributes?: SpanAttributes;
}

export interface OtelEnvConfig extends DevTelemetryEnvConfig {
  OTEL_EXPORTER_OTLP_ENDPOINT?: string;
  OTEL_EXPORTER_OTLP_HEADERS?: string;
  OTEL_SERVICE_NAME?: string;
}

// Whose request the spans come from decides how much of the export it may take up.
export type ExportPriority = 'authenticated' | 'security_audit' | 'public_unauth';

export const MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP = 8;
const MAX_SECURITY_AUDIT_INFLIGHT_OTLP = 24;
const MAX_INFLIGHT_OTLP_EXPORTS = 32;
const MAX_FETCH_SPANS = 32;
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

export interface PreparedSpans {
  /** Without secrets. */
  spans: OtlpSpanInput[];
  audience: ExportPriority | 'unauth_rejected';
  /** Whether Go errorreport rules consider any span reportable. */
  mayReport?: boolean;
  /** Empty when no collector is set up. */
  url: string;
  headers?: Record<string, string>;
  body?: string;
}

export function prepareSpans(env: OtelEnvConfig, spans: OtlpSpanInput[], authenticated = false): PreparedSpans {
  return callCoreWasm<PreparedSpans>('otlp_prepare', {
    endpoint: env.OTEL_EXPORTER_OTLP_ENDPOINT ?? '',
    headers: env.OTEL_EXPORTER_OTLP_HEADERS ?? '',
    service: env.OTEL_SERVICE_NAME?.trim() || 'edgefetch-hub',
    version: hubPkg.version,
    authenticated,
    spans,
  });
}

/** The requests in a node's reply, as spans. `isExpectedMiss` knows failures that are answers, such as the 422 of a guessed Workday site. */
export function fetchSpans(params: {
  traceId: string;
  parentSpanId: string;
  via: string;
  endTimeMs: number;
  replyText: string;
  isExpectedMiss?: (reply: { status: number; contentType: string; body: string }) => boolean;
}): OtlpSpanInput[] {
  const { traceId, parentSpanId, via, endTimeMs, replyText, isExpectedMiss } = params;
  try {
    const parsed = JSON.parse(replyText) as { results?: unknown };
    const rawResults = Array.isArray(parsed?.results) ? parsed.results : [];
    const objects = rawResults.filter(
      (item): item is Record<string, unknown> => Boolean(item) && typeof item === 'object' && !Array.isArray(item),
    );
    if (objects.length === 0) return [];
    const safeEndMs = Number.isFinite(endTimeMs) && endTimeMs > 0 ? endTimeMs : Date.now();
    // The pages themselves stay here: a trace has no use for them, and they can be large.
    const reports = objects.slice(0, MAX_FETCH_SPANS).map((result) => {
      const { body, bodyEncoding, ...report } = result;
      const status =
        typeof report.status === 'number' && Number.isFinite(report.status)
          ? Math.max(0, Math.min(999, Math.trunc(report.status)))
          : 0;
      const contentType = typeof report.contentType === 'string' ? report.contentType : '';
      const outcome = typeof report.outcome === 'string' ? report.outcome : '';
      let expectedMiss = false;
      if (isExpectedMiss && outcome !== 'ok') {
        try {
          expectedMiss = Boolean(
            isExpectedMiss({
              status,
              contentType,
              body: bodyEncoding === 'base64' ? '' : typeof body === 'string' ? body : '',
            }),
          );
        } catch {
          expectedMiss = false;
        }
      }
      return { ...report, expectedMiss };
    });
    const { spans } = callCoreWasm<{ spans: OtlpSpanInput[] }>('fetch_spans', { results: reports, via, endTimeMs: safeEndMs });
    return spans.map((span) => ({ ...span, traceId, parentSpanId, spanId: randomHex(8) }));
  } catch {
    return [];
  }
}

export const redactUrl = (url: string): string => callCoreWasm<{ text: string }>('redact_url', { text: url }).text;
export const redactText = (text: string): string => callCoreWasm<{ text: string }>('redact_text', { text }).text;

function isExportFull(priority: ExportPriority): boolean {
  const { authenticated, security_audit: audit, public_unauth: open } = inflight;
  return (
    authenticated + audit + open >= MAX_INFLIGHT_OTLP_EXPORTS ||
    (priority === 'public_unauth' && open >= MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP) ||
    (priority === 'security_audit' && audit + open >= MAX_SECURITY_AUDIT_INFLIGHT_OTLP)
  );
}

/** Never throws: a collector that fails must not affect the request. */
export async function sendSpans({ url, headers, body, audience }: PreparedSpans, fetchFn: typeof fetch = fetch): Promise<boolean> {
  if (!url || !body || audience === 'unauth_rejected' || isExportFull(audience)) return false;
  inflight[audience]++;
  try {
    const res = await fetchFn(url, {
      method: 'POST',
      redirect: 'manual',
      headers: { 'content-type': 'application/json', ...headers },
      body,
      signal: AbortSignal.timeout(4_000),
    });
    await res.body?.cancel().catch(() => undefined);
    return res.ok;
  } catch {
    return false;
  } finally {
    inflight[audience]--;
  }
}
