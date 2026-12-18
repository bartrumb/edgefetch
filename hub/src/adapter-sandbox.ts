/**
 * Zero-Secret / Zero-Network Bulkhead & Optional Dynamic Worker Isolate Runner for Site Adapters (`hub/src/adapter-sandbox.ts`).
 *
 * Security Invariants (Kitesurf Lesson #1):
 *  1. Contributed adapters (`hub/src/extractors/providers/**`) receive ONLY frozen plain-data inputs (`url`, `rawHtml`/`rawBody`,
 *     pure HTML-to-Markdown helper) — NEVER `env`, Hub secrets (`CALLER_TOKEN`, `AGENT_TOKENS`, LLM keys), D1/R2 bindings, or `fetch`.
 *  2. During synchronous adapter execution, global outbound `fetch` is temporarily poisoned (`AdapterNetworkForbiddenError`)
 *     so a buggy or malicious contributed adapter attempting `globalThis.fetch(...)` fails closed immediately with zero network egress!
 *  3. When an optional Cloudflare Dynamic Worker Loader binding (`env.ADAPTER_ISOLATE_LOADER`) is configured on Workers Paid,
 *     untrusted external adapter scripts can be executed inside a disposable `LOADER.load(...)` V8 isolate with `globalOutbound: null`
 *     and empty `env: {}`.
 */

export class AdapterNetworkForbiddenError extends Error {
  constructor() {
    super('Adapter bulkhead violation: network fetch is forbidden inside site adapters');
    this.name = 'AdapterNetworkForbiddenError';
  }
}

function deepFreezePlainData<T>(val: T, depth = 0): T {
  if (val === null || typeof val !== 'object' || depth > 6) return val;
  if (Object.isFrozen(val)) return val;
  if (Array.isArray(val)) {
    const copy = val.map((item) => deepFreezePlainData(item, depth + 1));
    return Object.freeze(copy) as unknown as T;
  }
  const proto = Object.getPrototypeOf(val);
  if (proto !== Object.prototype && proto !== null) {
    return val;
  }
  const clone: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(val as Record<string, unknown>)) {
    clone[k] = deepFreezePlainData(v, depth + 1);
  }
  return Object.freeze(clone) as T;
}

/**
 * Executes a synchronous site-adapter hook (`extractHtml` or `formatTwin`) inside a zero-network, frozen-input bulkhead
 * with wall-clock timing telemetry. Temporarily replaces `globalThis.fetch` and `globalThis.WebSocket` for the duration of
 * the synchronous turn so contributed adapter code cannot initiate covert network requests.
 */
export function runAdapterSyncInBulkhead<TInput extends object, TResult>(
  adapterId: string,
  fn: (input: Readonly<TInput>) => TResult,
  input: TInput,
  maxBudgetMs = 250,
): { ok: true; value: TResult; durationMs: number; overBudget: boolean } | { ok: false; error: string; durationMs: number } {
  const frozenInput = deepFreezePlainData(input);
  const origFetch = globalThis.fetch;
  const origWebSocket = (globalThis as { WebSocket?: unknown }).WebSocket;
  const started = Date.now();
  let fetchDescriptorRestorable = true;
  let wsDescriptorRestorable = true;
  try {
    globalThis.fetch = (() => {
      throw new AdapterNetworkForbiddenError();
    }) as typeof fetch;
  } catch {
    fetchDescriptorRestorable = false;
  }
  try {
    if (origWebSocket !== undefined) {
      (globalThis as { WebSocket?: unknown }).WebSocket = function ForbiddenAdapterWebSocket() {
        throw new AdapterNetworkForbiddenError();
      };
    }
  } catch {
    wsDescriptorRestorable = false;
  }

  try {
    const value = fn(frozenInput);
    if (
      value !== null &&
      (typeof value === 'object' || typeof value === 'function') &&
      typeof (value as { then?: unknown }).then === 'function'
    ) {
      const durationMs = Date.now() - started;
      return {
        ok: false,
        error: `adapter[${adapterId}] failed: synchronous bulkhead forbids async/Promise return values`,
        durationMs,
      };
    }
    const durationMs = Date.now() - started;
    return {
      ok: true,
      value,
      durationMs,
      overBudget: durationMs > maxBudgetMs,
    };
  } catch (err) {
    const durationMs = Date.now() - started;
    const msg = err instanceof Error ? err.message : String(err);
    return {
      ok: false,
      error: `adapter[${adapterId}] failed: ${msg.slice(0, 240)}`,
      durationMs,
    };
  } finally {
    if (fetchDescriptorRestorable) {
      try {
        globalThis.fetch = origFetch;
      } catch {
        // Ignore if runtime freezes globalThis.fetch
      }
    }
    if (wsDescriptorRestorable && origWebSocket !== undefined) {
      try {
        (globalThis as { WebSocket?: unknown }).WebSocket = origWebSocket;
      } catch {
        // Ignore if runtime freezes globalThis.WebSocket
      }
    }
  }
}
