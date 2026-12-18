/** Spans, trace export and background work of one request. */
import { cloudflareNativeSpanSink } from '../cf-native-spans';
import type { Env } from '../env';
import { getActiveRequestTracer, type RequestTracer } from '../otel';
import { AccessPolicyDeniedSignal } from './access';

interface TelemetryParams {
  env: Env;
  ctx: ExecutionContext | undefined;
  rootTracer: RequestTracer;
}

export type RequestTelemetry = ReturnType<typeof createRequestTelemetry>;

export function createRequestTelemetry({ env, ctx, rootTracer }: TelemetryParams) {
  const flushTracerWithTelemetry = async (tracer: RequestTracer): Promise<boolean> => {
    const nativeSpanSink = cloudflareNativeSpanSink(env);
    return tracer.flush({ env, fetchFn: env.SAFE_FETCH, ...(nativeSpanSink ? { nativeSpanSink } : {}) });
  };

  /** `ctx` whose background work keeps the request's trace open and exports it when done. */
  const trackedCtx: ExecutionContext | undefined = ctx
    ? ({
        waitUntil(promise: Promise<unknown>) {
          const active = getActiveRequestTracer() ?? rootTracer;
          const wrapped = active
            .bindPromise(promise)
            .catch(() => undefined)
            .finally(() => flushTracerWithTelemetry(rootTracer).catch(() => false));
          ctx.waitUntil(wrapped);
        },
        passThroughOnException() {
          ctx.passThroughOnException();
        },
      } as unknown as ExecutionContext)
    : undefined;

  /** Runs a route in its own span and turns an access-policy denial into its 403. */
  const withRouteSpan = async (
    name: string,
    attrs: Record<string, string | number | boolean | undefined>,
    fn: () => Promise<Response>,
  ): Promise<Response> => {
    return (getActiveRequestTracer() ?? rootTracer).withSpan(name, { kind: 1, attributes: attrs }, async (routeSpan) => {
      let res: Response;
      try {
        res = await fn();
      } catch (err) {
        if (!(err instanceof AccessPolicyDeniedSignal)) throw err;
        res = err.response;
      }
      routeSpan.setAttribute('http.response.status_code', res.status);
      routeSpan.setStatus(res.status < 500);
      return res;
    });
  };

  return { flushTracerWithTelemetry, trackedCtx, withRouteSpan };
}

export function wrapSseResponseWithFlush(res: Response, onClose: () => void | Promise<unknown>): Response {
  const body = res.body;
  if (!body) return res;
  const reader = body.getReader();
  let closed = false;
  const finish = async () => {
    if (closed) return;
    closed = true;
    await Promise.resolve(onClose()).catch(() => undefined);
  };
  const wrapped = new ReadableStream<Uint8Array>({
    async pull(controller) {
      let streamEnded = false;
      try {
        const { done, value } = await reader.read();
        if (done) {
          streamEnded = true;
          await finish();
          controller.close();
          return;
        }
        if (value) controller.enqueue(value);
      } catch (err) {
        streamEnded = true;
        throw err;
      } finally {
        if (streamEnded) await finish();
      }
    },
    async cancel(reason) {
      await reader.cancel(reason).catch(() => undefined);
      await finish();
    },
  });
  return new Response(wrapped, {
    status: res.status,
    statusText: res.statusText,
    headers: new Headers(res.headers),
  });
}
