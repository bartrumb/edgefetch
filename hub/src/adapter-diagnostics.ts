/**
 * Startup switch for adapter diagnostics on the Worker: set the variable `EDGEFETCH_ADAPTER_DIAGNOSTICS=1`.
 *
 * Go decides what is worth reporting (`internal/extract/adapter_diagnostics.go`); this only turns it on and writes the
 * entries to the logs and the active span. Off by default, and then no extra work is done.
 */
import { getActiveRequestTracer } from './otel';
import { setAdapterDiagnosticsSink } from './wasm-bridge';

export interface AdapterDiagnostic {
  adapterId: string;
  routeId?: string;
  stage: 'twin' | 'html';
  outcome: string;
  host?: string;
}

function report(entries: AdapterDiagnostic[]): void {
  const tracer = getActiveRequestTracer();
  for (const d of entries) {
    console.log(
      JSON.stringify({
        event: 'adapter_diagnostic',
        adapter: d.adapterId,
        route: d.routeId ?? '',
        stage: d.stage,
        outcome: d.outcome,
        host: d.host ?? '',
        ...(tracer ? { traceId: tracer.traceId } : {}),
      }),
    );
  }
  tracer?.setAttribute('edgefetch.adapter_diagnostics', entries.map((d) => `${d.adapterId}:${d.outcome}`).join(','));
}

export function configureAdapterDiagnostics(env: { EDGEFETCH_ADAPTER_DIAGNOSTICS?: string } | undefined): void {
  const on = /^(1|true|yes|on)$/i.test(String(env?.EDGEFETCH_ADAPTER_DIAGNOSTICS ?? '').trim());
  setAdapterDiagnosticsSink(on ? report : null);
}
