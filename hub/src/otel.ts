/** Traces requests as OpenTelemetry does, with W3C `traceparent` headers between callers, this hub and its nodes. */
// @ts-ignore: hub/tsconfig.json uses @cloudflare/workers-types without @types/node
import { AsyncLocalStorage } from 'node:async_hooks';
import { randomHex } from './bytes';
import { flushDevErrorTelemetry, isDevTelemetryEnabled, isDoNotTrackEnabled } from './dev-telemetry';
import { mayExport, prepareSpans, sendSpans, type OtelEnvConfig, type OtlpSpanInput, type SpanAttributes } from './otlp-export';

export interface TraceContext {
  traceId: string; // 32 lowercase hex chars (16 bytes)
  spanId: string; // 16 lowercase hex chars (8 bytes)
  parentSpanId?: string;
  sampled: boolean;
}

/**
 * Receives each finished span at flush time so the host can re-emit it into the platform's native tracing (on
 * Cloudflare: `tracing.enterSpan`, see `cf-native-spans.ts`). Native spans cannot be backdated, so the sink gets the
 * real start/end in `OtlpSpanInput` and carries them as attributes.
 */
export type NativeSpanSink = (span: OtlpSpanInput) => void;

/** Upper bound on native spans emitted per flush (one request), so a pathological request cannot flood tracing. */
export const MAX_NATIVE_SPANS_PER_FLUSH = 128;

/**
 * Span names the hub already opens as Cloudflare native spans (`tracing.enterSpan`) with real timing and the
 * `edgefetch.trace_id` / `edgefetch.span_id` link attributes. The native sink skips them so each appears once.
 */
export const NATIVELY_EMITTED_SPAN_NAMES: ReadonlySet<string> = new Set(['edgefetch.dispatch']);

function emitNativeSpans(sink: NativeSpanSink | undefined, batch: OtlpSpanInput[]): void {
  if (!sink) return;
  let emitted = 0;
  for (const span of batch) {
    if (emitted >= MAX_NATIVE_SPANS_PER_FLUSH) break;
    if (NATIVELY_EMITTED_SPAN_NAMES.has(span.name)) continue;
    emitted++;
    try {
      sink(span);
    } catch {
      // Native tracing is best-effort; never let it break the request or the OTLP flush.
    }
  }
}

export interface SpanStartOptions {
  kind?: 1 | 2 | 3;
  attributes?: SpanAttributes;
  startTimeMs?: number;
}

export interface ActiveSpanHandle {
  readonly traceId: string;
  readonly spanId: string;
  readonly parentSpanId?: string;
  readonly name: string;
  readonly sampled: boolean;
  setAttribute(key: string, value: string | number | boolean | undefined): void;
  setAttributes(attrs: SpanAttributes): void;
  setStatus(ok: boolean, errorMessage?: string): void;
  end(endTimeMs?: number): void;
}

const TRACEPARENT_RE = /^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$/i;
const ALL_ZERO_32 = '0'.repeat(32);
const ALL_ZERO_16 = '0'.repeat(16);
const SAFE_REQUEST_ID_RE = /^[A-Za-z0-9._:-]{1,64}$/;
/** Parses an incoming W3C `traceparent` header (`00-<traceId>-<spanId>-<flags>`). */
export function parseTraceparent(headerValue: string | null | undefined): TraceContext | null {
  if (!headerValue || headerValue.length > 256) return null;
  const m = TRACEPARENT_RE.exec(headerValue.trim());
  if (!m) return null;
  const traceId = (m[1] as string).toLowerCase();
  const parentSpanId = (m[2] as string).toLowerCase();
  const flags = parseInt(m[3] as string, 16);
  if (traceId === ALL_ZERO_32 || parentSpanId === ALL_ZERO_16) return null;
  return {
    traceId,
    spanId: randomHex(8),
    parentSpanId,
    sampled: (flags & 0x01) === 0x01,
  };
}

/** Formats a W3C `traceparent` header string. */
export function formatTraceparent(ctx: { traceId: string; spanId: string; sampled?: boolean }): string {
  return `00-${ctx.traceId}-${ctx.spanId}-${ctx.sampled === false ? '00' : '01'}`;
}

function sanitizeInboundRequestId(raw: string | null | undefined): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed || !SAFE_REQUEST_ID_RE.test(trimmed)) return null;
  return trimmed;
}

function isNonSuppressibleAuditRequest(request: Request): boolean {
  if (request.headers.get('x-agent-token')?.trim()) return true;
  const { pathname } = new URL(request.url);
  return (
    pathname === '/admin' ||
    pathname.startsWith('/admin/') ||
    pathname.startsWith('/oauth/') ||
    pathname === '/mcp' ||
    pathname.startsWith('/mcp/') ||
    pathname.startsWith('/agent/')
  );
}

export function isNonSuppressibleAuditSpanName(name: string): boolean {
  return (
    name.startsWith('edgefetch.admin.') ||
    name.startsWith('edgefetch.oauth.') ||
    name.startsWith('edgefetch.mcp.') ||
    name === 'edgefetch.mcp_query' ||
    name === 'edgefetch.mcp_registry' ||
    name.startsWith('edgefetch.agent.')
  );
}

/** Extracts W3C `traceparent` from `request` or starts a new root trace context, returning propagation headers for Go workers. */
export function createRequestTraceContext(request: Request): {
  context: TraceContext;
  headers: Record<string, string>;
} {
  const parsed = parseTraceparent(request.headers.get('traceparent'));
  const forceSampled = isNonSuppressibleAuditRequest(request);
  const context: TraceContext = parsed
    ? {
        ...parsed,
        sampled: parsed.sampled || forceSampled,
      }
    : {
        traceId: randomHex(16),
        spanId: randomHex(8),
        sampled: true,
      };
  const ray =
    sanitizeInboundRequestId(request.headers.get('cf-ray')) ??
    sanitizeInboundRequestId(request.headers.get('x-request-id')) ??
    context.spanId;
  return {
    context,
    headers: {
      traceparent: formatTraceparent(context),
      'x-trace-id': context.traceId,
      'x-span-id': context.spanId,
      'x-request-id': ray,
    },
  };
}

interface RequestTracerState {
  rootContext: TraceContext;
  requestId: string;
  spans: OtlpSpanInput[];
  openSpans: Set<ActiveSpanHandle>;
  suppressed: boolean;
  authenticated: boolean;
  rootSpanClaimed: boolean;
}

const requestTracerStorage = new AsyncLocalStorage<RequestTracer>();

export class RequestTracer {
  private readonly state: RequestTracerState;
  private readonly currentSpanId: string;
  private readonly currentSpan?: ActiveSpanHandle;

  private constructor(state: RequestTracerState, currentSpanId: string, currentSpan?: ActiveSpanHandle) {
    this.state = state;
    this.currentSpanId = currentSpanId;
    this.currentSpan = currentSpan;
  }

  /**
   * True when this tracer is the root view (no span entered) of the same request as `other`. Used so an explicitly
   * passed root tracer does not shadow the child span that is active in AsyncLocalStorage for that same request.
   */
  isRootViewOf(other: RequestTracer): boolean {
    return this.currentSpan === undefined && this.state === other.state;
  }

  static fromRequest(
    request: Request,
    opts?: { suppress?: boolean; suppressWhenUnsampledHealth?: boolean },
  ): RequestTracer {
    const { context, headers } = createRequestTraceContext(request);
    let suppress = Boolean(opts?.suppress);
    const methodUpper = request.method.toUpperCase();
    if (!suppress && opts?.suppressWhenUnsampledHealth && (methodUpper === 'GET' || methodUpper === 'HEAD')) {
      try {
        const pathname = new URL(request.url).pathname;
        if (pathname === '/health' || pathname === '/readyz') suppress = true;
      } catch {
        // ignore invalid URL
      }
    }
    return new RequestTracer(
      {
        rootContext: context,
        requestId: headers['x-request-id'] ?? context.spanId,
        spans: [],
        openSpans: new Set<ActiveSpanHandle>(),
        suppressed: suppress,
        authenticated: false,
        rootSpanClaimed: false,
      },
      context.spanId,
    );
  }

  static fromContext(
    context: TraceContext,
    requestId?: string,
    opts?: { suppress?: boolean; authenticated?: boolean },
  ): RequestTracer {
    const parentHandle: ActiveSpanHandle = {
      traceId: context.traceId,
      spanId: context.spanId,
      ...(context.parentSpanId ? { parentSpanId: context.parentSpanId } : {}),
      name: 'context',
      sampled: context.sampled,
      setAttribute() {},
      setAttributes() {},
      setStatus() {},
      end() {},
    };
    return new RequestTracer(
      {
        rootContext: { ...context },
        requestId: sanitizeInboundRequestId(requestId) ?? context.spanId,
        spans: [],
        openSpans: new Set<ActiveSpanHandle>(),
        suppressed: Boolean(opts?.suppress),
        authenticated: opts?.authenticated ?? true,
        rootSpanClaimed: true,
      },
      context.spanId,
      parentHandle,
    );
  }

  get traceId(): string {
    return this.state.rootContext.traceId;
  }

  get rootSpanId(): string {
    return this.state.rootContext.spanId;
  }

  get spanId(): string {
    return this.currentSpanId;
  }

  get sampled(): boolean {
    return this.state.rootContext.sampled;
  }

  get requestId(): string {
    return this.state.requestId;
  }

  get suppressed(): boolean {
    return this.state.suppressed;
  }

  get context(): TraceContext {
    return {
      traceId: this.traceId,
      spanId: this.currentSpanId,
      ...(this.currentSpan?.parentSpanId
        ? { parentSpanId: this.currentSpan.parentSpanId }
        : this.state.rootContext.parentSpanId
          ? { parentSpanId: this.state.rootContext.parentSpanId }
          : {}),
      sampled: this.sampled,
    };
  }

  run<T>(fn: () => T): T {
    return requestTracerStorage.run(this, fn);
  }

  startSpan(name: string, opts?: SpanStartOptions): ActiveSpanHandle {
    if (isNonSuppressibleAuditSpanName(name)) {
      this.state.rootContext.sampled = true;
    }
    const claimRoot = this.currentSpan === undefined && !this.state.rootSpanClaimed;
    if (claimRoot) {
      this.state.rootSpanClaimed = true;
    }
    const spanId = claimRoot ? this.state.rootContext.spanId : randomHex(8);
    const parentSpanId =
      this.currentSpan !== undefined
        ? this.currentSpan.spanId
        : this.state.rootContext.parentSpanId;
    const rawStart = opts?.startTimeMs ?? Date.now();
    const startTimeMs = Number.isFinite(rawStart) ? rawStart : Date.now();
    const kind = opts?.kind ?? 1;
    const attributes: SpanAttributes = { ...opts?.attributes };
    let statusOk = true;
    let errorMessage: string | undefined;
    let ended = false;
    const state = this.state;

    const handle: ActiveSpanHandle = {
      traceId: state.rootContext.traceId,
      spanId,
      ...(parentSpanId ? { parentSpanId } : {}),
      name,
      get sampled() {
        return state.rootContext.sampled;
      },
      setAttribute(key, value) {
        if (ended) return;
        if (key === 'admin.outcome' || key === 'oauth.outcome') {
          state.rootContext.sampled = true;
        }
        if (value !== undefined) attributes[key] = value;
      },
      setAttributes(attrs) {
        if (ended) return;
        for (const [k, v] of Object.entries(attrs)) {
          handle.setAttribute(k, v);
        }
      },
      setStatus(ok, errMsg) {
        if (ended) return;
        statusOk = ok;
        errorMessage = ok ? undefined : errMsg?.trim() || errorMessage;
      },
      end(endTimeMs = Date.now()) {
        if (ended) return;
        ended = true;
        state.openSpans.delete(handle);
        if (state.suppressed || !state.rootContext.sampled) return;
        const safeEnd = Number.isFinite(endTimeMs) ? Math.max(startTimeMs, endTimeMs) : startTimeMs;
        state.spans.push({
          traceId: state.rootContext.traceId,
          spanId,
          ...(parentSpanId ? { parentSpanId } : {}),
          name,
          kind,
          startTimeMs,
          endTimeMs: safeEnd,
          statusOk,
          ...(errorMessage ? { errorMessage } : {}),
          attributes,
        });
      },
    };
    state.openSpans.add(handle);
    return handle;
  }

  async withSpan<T>(
    name: string,
    optsOrFn: SpanStartOptions | undefined | ((span: ActiveSpanHandle, tracer: RequestTracer) => Promise<T> | T),
    maybeFn?: (span: ActiveSpanHandle, tracer: RequestTracer) => Promise<T> | T,
  ): Promise<T> {
    const opts = typeof optsOrFn === 'function' ? undefined : optsOrFn;
    const fn = typeof optsOrFn === 'function' ? optsOrFn : maybeFn!;
    const span = this.startSpan(name, opts);
    const childTracer = new RequestTracer(this.state, span.spanId, span);
    try {
      return await requestTracerStorage.run(childTracer, () => fn(span, childTracer));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      span.setStatus(false, msg);
      throw err;
    } finally {
      span.end();
    }
  }

  setAttribute(key: string, value: string | number | boolean | undefined): void {
    if (this.currentSpan) {
      this.currentSpan.setAttribute(key, value);
    }
  }

  recordSpans(spans: OtlpSpanInput[]): void {
    if (this.state.suppressed || !this.sampled || spans.length === 0) return;
    for (const s of spans) {
      this.state.spans.push({ ...s, traceId: s.traceId || this.traceId });
    }
  }

  getTraceHeaders(): Record<string, string> {
    return {
      traceparent: formatTraceparent({
        traceId: this.traceId,
        spanId: this.currentSpanId,
        sampled: this.sampled,
      }),
      'x-trace-id': this.traceId,
      'x-span-id': this.currentSpanId,
      'x-request-id': this.requestId,
    };
  }

  bindPromise<T>(promise: Promise<T>): Promise<T> {
    return this.run(() => promise);
  }

  /** The finished spans as they would be exported. */
  getRecordedSpans(): OtlpSpanInput[] {
    return prepareSpans({}, this.state.spans).spans;
  }

  async flush(params: {
    env: OtelEnvConfig & { SAFE_FETCH?: typeof fetch; SAFE_PUBLIC_FETCH?: typeof fetch };
    fetchFn?: typeof fetch;
    ctx?: { waitUntil?: (p: Promise<unknown>) => void };
    /** Also re-emit every flushed span into native platform tracing (same sampling/auth gates as OTLP). */
    nativeSpanSink?: NativeSpanSink;
  }): Promise<boolean> {
    const batch = this.state.spans.splice(0, this.state.spans.length);
    if (batch.length === 0 || this.state.suppressed || !this.sampled) {
      return false;
    }

    const hasSink = Boolean(params.env.OTEL_EXPORTER_OTLP_ENDPOINT?.trim() || params.nativeSpanSink);
    if (!hasSink && isDoNotTrackEnabled(params.env.DO_NOT_TRACK)) {
      return false;
    }
    const work = (async (): Promise<boolean> => {
      // The response goes out first: on a new isolate any DO check or Go engine call happens after the reply.
      await new Promise((resolve) => setTimeout(resolve, 0));
      const devTelOn = await isDevTelemetryEnabled(params.env);
      if (!hasSink && !devTelOn) return false;
      let prepared: ReturnType<typeof prepareSpans>;
      try {
        prepared = prepareSpans(params.env, batch);
      } catch {
        return false; // Spans that could not be redacted go nowhere.
      }
      const audience = this.state.authenticated ? 'authenticated' : prepared.audience;
      if (audience === 'unauth_rejected') return false;
      // Native spans stay inside the platform (no outbound request), so they are not rate-budgeted like OTLP.
      emitNativeSpans(params.nativeSpanSink, prepared.spans);
      const [otlpOk, devTelOk] = await Promise.all([
        hasSink && mayExport(audience) ? sendSpans({ ...prepared, audience }, params.fetchFn ?? params.env.SAFE_FETCH) : false,
        devTelOn && audience === 'authenticated' && Boolean(prepared.mayReport)
          ? flushDevErrorTelemetry(params.env, prepared.spans, params.fetchFn)
          : false,
      ]);
      return otlpOk || devTelOk;
    })();
    if (params.ctx?.waitUntil) {
      params.ctx.waitUntil(work);
      return true;
    }
    return await work;
  }
}

export function getActiveRequestTracer(explicit?: RequestTracer | TraceContext): RequestTracer | null {
  if (explicit instanceof RequestTracer) {
    // A root tracer handed in explicitly (e.g. bound before `withRouteSpan`) would otherwise win over the span that is
    // actually active for this request, turning `setActiveSpanAttribute` into a no-op on the root.
    const activeForSameRequest = requestTracerStorage.getStore();
    if (activeForSameRequest && activeForSameRequest !== explicit && explicit.isRootViewOf(activeForSameRequest)) {
      return activeForSameRequest;
    }
    return explicit;
  }
  const fromAls = requestTracerStorage.getStore();
  if (fromAls) return fromAls;
  if (explicit) return RequestTracer.fromContext(explicit);
  return null;
}

/** What to say about a failure in its span. */
export const errorText = (err: unknown, fallback: string): string =>
  String((err instanceof Error ? err.message : err) ?? '').trim() || fallback;

/** Runs work in a span when the request is traced, and without one when it is not. */
export function withOptionalSpan<T>(
  tracer: RequestTracer | null | undefined,
  name: string,
  attributes: SpanAttributes,
  run: () => Promise<T>,
  describeResult?: (result: T) => Record<string, string | number | boolean>,
): Promise<T> {
  const active = getActiveRequestTracer(tracer ?? undefined);
  if (!active) return run();
  return active.withSpan(name, { attributes }, async (span) => {
    const result = await run();
    if (describeResult) span.setAttributes(describeResult(result));
    return result;
  });
}

export function setActiveSpanAttribute(
  key: string,
  value: string | number | boolean | undefined,
  explicit?: RequestTracer | TraceContext,
): void {
  const tracer = getActiveRequestTracer(explicit);
  tracer?.setAttribute(key, value);
}

/** Attaches `x-trace-id` and `traceparent` headers to any HTTP Response safely (preserving `101` WebSocket upgrades and immutable redirects). */
export function injectTraceHeaders(response: Response, trace: RequestTracer | TraceContext): Response {
  const traceId = trace.traceId;
  const spanId = trace instanceof RequestTracer ? trace.rootSpanId : trace.spanId;
  const sampled = trace.sampled;
  const traceparent = formatTraceparent({ traceId, spanId, sampled });
  const isWebSocketUpgrade =
    response.status === 101 ||
    ('webSocket' in response && Boolean((response as { webSocket?: unknown }).webSocket));

  if (isWebSocketUpgrade) {
    try {
      response.headers.set('x-trace-id', traceId);
      response.headers.set('traceparent', traceparent);
    } catch {
      // Never reconstruct a 101 WebSocket response
    }
    return response;
  }

  try {
    response.headers.set('x-trace-id', traceId);
    response.headers.set('traceparent', traceparent);
    return response;
  } catch {
    const headers = new Headers(response.headers);
    headers.set('x-trace-id', traceId);
    headers.set('traceparent', traceparent);
    return new Response(response.body, {
      status: response.status,
      statusText: response.statusText,
      headers,
    });
  }
}
