/**
 * Cloudflare Workers native tracing sink for EdgeFetch's request tracer spans.
 *
 * Only `edgefetch.dispatch` used `tracing.enterSpan` directly, so every other EdgeFetch span (search providers,
 * search cache, agent router, MCP federation, ...) reached Cloudflare only if an OTLP endpoint was configured. This
 * sink re-emits each flushed span as a native span. Native spans start when emitted, so the real timing is carried
 * as `edgefetch.span.start_ms` / `edgefetch.span.duration_ms` attributes (query those, not the native duration).
 * Disable with `EDGEFETCH_CF_NATIVE_SPANS=off`.
 */
import { tracing } from 'cloudflare:workers';

import type { NativeSpanSink } from './otel';

type NativeSpan = { setAttribute(key: string, value: unknown): void };
type EnterSpan = <T>(name: string, fn: (span: NativeSpan) => T) => T;

export function cloudflareNativeSpanSink(env: { EDGEFETCH_CF_NATIVE_SPANS?: string }): NativeSpanSink | undefined {
  if ((env.EDGEFETCH_CF_NATIVE_SPANS ?? '').trim().toLowerCase() === 'off') return undefined;
  const enter = (tracing as unknown as { enterSpan?: EnterSpan }).enterSpan;
  if (typeof enter !== 'function') return undefined;
  return ({ name, attributes }) => {
    enter.call(tracing, name, (native: NativeSpan) => {
      for (const [k, v] of Object.entries(attributes)) native.setAttribute(k, v);
    });
  };
}
