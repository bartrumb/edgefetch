/** Spans, trace export and background work of one request. */
import { cloudflareNativeSpanSink } from '../cf-native-spans';
import { DEV_TELEMETRY_SETTING_KEY, isTruthyTelemetryFlag } from '../dev-telemetry';
import type { Env } from '../env';
import { getActiveRequestTracer, type RequestTracer } from '../otel';
import { getActiveAdapterPackSeq } from '../pack-verify';
import { AccessPolicyDeniedSignal } from './access';
import type { Shards } from './shards';

export const devTelemetrySettingCache = new WeakMap<object, { value: string | null; expiresAt: number }>();

interface TelemetryParams {
  env: Env;
  ctx: ExecutionContext | undefined;
  rootTracer: RequestTracer;
  hub: Shards['hub'];
}

export type RequestTelemetry = ReturnType<typeof createRequestTelemetry>;

export function createRequestTelemetry({ env, ctx, rootTracer, hub }: TelemetryParams) {
  const getCachedDevTelemetrySetting = async (): Promise<string | null> => {
    if (isTruthyTelemetryFlag(env.DO_NOT_TRACK)) return null;
    const cacheKey = (env.AGENT_HUB as unknown as object | undefined) ?? null;
    const now = Date.now();
    if (cacheKey) {
      const hit = devTelemetrySettingCache.get(cacheKey);
      if (hit && hit.expiresAt > now) return hit.value;
    }
    try {
      const stub = hub() as unknown as { getHubSetting?: (k: string) => Promise<string | null> };
      const val = typeof stub.getHubSetting === 'function' ? await stub.getHubSetting(DEV_TELEMETRY_SETTING_KEY) : null;
      if (cacheKey) {
        devTelemetrySettingCache.set(cacheKey, { value: val, expiresAt: now + 30_000 });
      }
      return val;
    } catch {
      return null;
    }
  };

  const flushTracerWithTelemetry = async (tracer: RequestTracer): Promise<boolean> => {
    const devTelemetrySetting = await getCachedDevTelemetrySetting();
    const nativeSpanSink = cloudflareNativeSpanSink(env);
    return tracer.flush({ env, fetchFn: env.SAFE_FETCH, devTelemetrySetting, ...(nativeSpanSink ? { nativeSpanSink } : {}) });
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
          ctx.passThroughOnException?.();
        },
      } as unknown as ExecutionContext)
    : undefined;

  /** Runs a route in its own span and turns an access-policy denial into its 403. */
  const withRouteSpan = async (
    name: string,
    attrs: Record<string, string | number | boolean | undefined>,
    fn: () => Promise<Response>,
  ): Promise<Response> => {
    const packSeqSpanNames =
      name === 'edgefetch.fetch' ||
      name === 'edgefetch.scrape' ||
      name === 'edgefetch.extract' ||
      name === 'edgefetch.crawl' ||
      name === 'edgefetch.map' ||
      name === 'edgefetch.batch_scrape';
    const initialAttrs = packSeqSpanNames ? { 'edgefetch.pack_seq': getActiveAdapterPackSeq(env), ...attrs } : attrs;
    return (getActiveRequestTracer() ?? rootTracer).withSpan(name, { kind: 1, attributes: initialAttrs }, async (routeSpan) => {
      let res: Response;
      try {
        res = await fn();
      } catch (err) {
        if (!(err instanceof AccessPolicyDeniedSignal)) throw err;
        res = err.response;
      }
      if (packSeqSpanNames) {
        routeSpan.setAttribute('edgefetch.pack_seq', getActiveAdapterPackSeq(env));
      }
      routeSpan.setAttribute('http.response.status_code', res.status);
      routeSpan.setStatus(res.status < 500);
      return res;
    });
  };

  return { getCachedDevTelemetrySetting, flushTracerWithTelemetry, trackedCtx, withRouteSpan };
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
