import { randomHex } from './bytes';
import type { OtlpSpanInput } from './otlp-export';
import { sanitizeErrorMessageForSpan, sanitizeSpanAttributes, sanitizeUrlForSpan } from './span-redaction';

/** The same limit as Go's otel.MaxSpanProblemBytes. */
export const MAX_SPAN_PROBLEM_CHARS = 200;
const CONTROL_CHARS_RE = new RegExp('[\\u0000-\\u001f\\u007f]+', 'g');
const MAX_SPANS = 32;

/** A fetch in a node's reply. Nothing in it is trusted to have the right type. */
interface FetchResult {
  url?: unknown;
  kind?: unknown;
  status?: unknown;
  outcome?: unknown;
  problem?: unknown;
  contentType?: unknown;
  body?: unknown;
  bodyEncoding?: unknown;
  durationMs?: unknown;
  rendered?: unknown;
  blockedTrackers?: unknown;
  waf?: { vendor?: unknown };
  trace?: unknown;
  timing?: Partial<Record<'dnsMs' | 'connectMs' | 'tlsMs' | 'ttfbMs' | 'reused' | 'proto', unknown>>;
}

const textOf = (value: unknown) => (typeof value === 'string' ? value : '');

function wholeNumber(value: unknown, max = Number.MAX_SAFE_INTEGER): number {
  const n = Number(value);
  return Number.isFinite(n) ? Math.max(0, Math.min(max, Math.floor(n))) : 0;
}

function resultsOf(replyText: string): FetchResult[] {
  try {
    const { results } = JSON.parse(replyText) as { results?: unknown };
    return Array.isArray(results) ? results.filter((r) => r && typeof r === 'object').slice(0, MAX_SPANS) : [];
  } catch {
    return [];
  }
}

function bypassedHosts(trace: unknown): string[] {
  const steps = (Array.isArray(trace) ? trace : []) as Array<{ step?: unknown; host?: unknown } | null>;
  const hosts = steps.map((s) => (s?.step === 'robots_bypass' ? textOf(s.host).trim().toLowerCase() : ''));
  return [...new Set(hosts.filter(Boolean))];
}

/** Turns the fetches of a node's reply into spans, so that a trace shows them even if the node itself exports none. */
export function buildCrawlChildSpans(params: {
  traceId: string;
  parentSpanId: string;
  via: string;
  endTimeMs: number;
  replyText: string;
  /** Says whether a failed fetch is an expected miss, such as the 422 of a guessed Workday site. */
  isExpectedMiss?: (item: { status: number; outcome: string; contentType: string; body: string }) => boolean;
}): OtlpSpanInput[] {
  const endTimeMs = wholeNumber(params.endTimeMs) || Date.now();
  const isMiss = (r: FetchResult, status: number, outcome: string) => {
    if (!params.isExpectedMiss || outcome === 'ok') return false;
    try {
      return params.isExpectedMiss({
        status,
        outcome,
        contentType: textOf(r.contentType),
        body: r.bodyEncoding === 'base64' ? '' : textOf(r.body),
      });
    } catch {
      return false;
    }
  };
  return resultsOf(params.replyText).map((r) => {
    const timing = r.timing ?? {};
    const durationMs = Math.max(1, wholeNumber(r.durationMs ?? timing.ttfbMs, 86_400_000));
    const kind = textOf(r.kind).trim().toLowerCase();
    const status = wholeNumber(r.status, 999);
    const reported = textOf(r.outcome) || 'unknown';
    const expectedMiss = isMiss(r, status, reported);
    const outcome = expectedMiss ? 'not_found' : reported;
    const vendor = textOf(r.waf?.vendor);
    const problem = textOf(r.problem).trim();
    const bypassed = bypassedHosts(r.trace);
    return {
      traceId: params.traceId,
      spanId: randomHex(8),
      parentSpanId: params.parentSpanId,
      name: `edgefetch.fetch.${/^[a-z0-9_-]{1,24}$/.test(kind) ? kind : 'page'}`,
      kind: 3,
      startTimeMs: Math.max(0, endTimeMs - durationMs),
      endTimeMs,
      statusOk: ['ok', 'gone', 'not_found', 'skip'].includes(outcome) || (status === 404 && !vendor),
      attributes: sanitizeSpanAttributes({
        'url.full': sanitizeUrlForSpan(textOf(r.url)),
        'http.response.status_code': status,
        'crawler.via': params.via,
        'crawler.outcome': outcome,
        'crawler.problem': problem
          ? sanitizeErrorMessageForSpan(problem.replace(CONTROL_CHARS_RE, ' ')).slice(0, MAX_SPAN_PROBLEM_CHARS).trim()
          : undefined,
        'edgefetch.expected_miss': expectedMiss || undefined,
        'crawler.rendered': Boolean(r.rendered),
        'browser.blocked_trackers': typeof r.blockedTrackers === 'number' ? wholeNumber(r.blockedTrackers) : undefined,
        'edgefetch.waf.vendor': vendor || undefined,
        'edgefetch.robots.bypassed': bypassed.length > 0 || undefined,
        'edgefetch.robots.bypass_host': bypassed.join(',') || undefined,
        'net.dns_ms': wholeNumber(timing.dnsMs),
        'net.connect_ms': wholeNumber(timing.connectMs),
        'net.tls_ms': wholeNumber(timing.tlsMs),
        'net.ttfb_ms': wholeNumber(timing.ttfbMs),
        'net.conn_reused': Boolean(timing.reused),
        'network.protocol.name': textOf(timing.proto) || undefined,
      }),
    };
  });
}
