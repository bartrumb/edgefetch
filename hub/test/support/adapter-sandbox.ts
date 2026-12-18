// Test support: not part of the Worker.

export interface DynamicWorkerLoaderLike {
  load(spec: {
    compatibilityDate: string;
    mainModule: string;
    modules: Record<string, string>;
    env?: Record<string, never>;
    globalOutbound?: null;
  }): {
    fetch(input: string | Request, init?: RequestInit): Promise<Response>;
  };
}

export const MAX_ADAPTER_ISOLATE_OUTPUT_BYTES = 4 * 1024 * 1024;

export async function readIsolateJsonCapped(res: Response, maxBytes = MAX_ADAPTER_ISOLATE_OUTPUT_BYTES): Promise<unknown> {
  if (!res.body) return null;
  const reader = res.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (value && value.byteLength > 0) {
      total += value.byteLength;
      if (total > maxBytes) {
        await reader.cancel('Adapter isolate output exceeds byte cap').catch(() => undefined);
        throw new Error(`Adapter isolate output exceeds ${maxBytes} bytes limit`);
      }
      chunks.push(value);
    }
  }
  const merged = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    merged.set(c, off);
    off += c.byteLength;
  }
  return JSON.parse(new TextDecoder().decode(merged));
}

/**
 * Optional Cloudflare Dynamic Worker isolate runner (`worker_loaders`): runs a self-contained ES module transform inside
 * a throwaway V8 isolate with `env: {}` and `globalOutbound: null` (zero secrets, zero network).
 */
export async function runUntrustedAdapterInDynamicWorker<TInput, TOutput>(params: {
  loader: DynamicWorkerLoaderLike;
  adapterModuleSource: string;
  input: TInput;
  timeoutMs?: number;
}): Promise<{ ok: true; output: TOutput } | { ok: false; error: string }> {
  const harnessSource = `
import adapter from './adapter.mjs';
export default {
  async fetch(request) {
    const payload = await request.json();
    const fn = typeof adapter === 'function' ? adapter : adapter?.transform;
    if (typeof fn !== 'function') {
      return Response.json({ ok: false, error: 'missing adapter transform' }, { status: 400 });
    }
    const output = await fn(Object.freeze(payload));
    return Response.json({ ok: true, output });
  }
};
`;
  try {
    const isolate = params.loader.load({
      compatibilityDate: '2026-01-01',
      mainModule: 'entry.mjs',
      modules: {
        'entry.mjs': harnessSource,
        'adapter.mjs': params.adapterModuleSource,
      },
      env: {},
      globalOutbound: null,
    });
    const res = await isolate.fetch('https://adapter-isolate.internal/run', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(params.input),
      signal: AbortSignal.timeout(Math.max(50, Math.min(2_000, params.timeoutMs ?? 500))),
    });
    if (!res.ok) {
      await res.body?.cancel().catch(() => undefined);
      return { ok: false, error: `isolate HTTP ${res.status}` };
    }
    const body = (await readIsolateJsonCapped(res)) as { ok?: boolean; output?: TOutput; error?: string };
    return body?.ok ? { ok: true, output: body.output as TOutput } : { ok: false, error: body?.error ?? 'isolate error' };
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
}
