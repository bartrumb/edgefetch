/**
 * The way from the Worker into Go. `edgefetch-core.wasm` (cmd/edgefetch-wasm) is started on first use, once per isolate,
 * and every call runs to its end before the next one.
 */

import type { AdapterDiagnostic } from './adapter-diagnostics';
import coreWasmModule from './edgefetch-core.wasm';

interface CoreReactorExports extends WebAssembly.Exports {
  memory: WebAssembly.Memory;
  _initialize: () => void;
  ef_in_ptr: (size: number) => number;
  ef_out_ptr: () => number;
  ef_out_len: () => number;
  ef_call: (inLen: number) => number;
  ef_call_raw: (metaLen: number, totalLen: number) => number;
  ef_call_raw_str: (metaLen: number, totalLen: number) => number;
}

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();

// An isolate has 128 MiB. A fresh engine takes about 7 MiB, and repeated 2 MiB documents level off at 50 MiB. An engine that
// grew past one of the two limits below is dropped, because WASM memory never shrinks.
export const MAX_WASM_INPUT_BYTES = 4 * 1024 * 1024;
export const WASM_EVICT_OUT_BYTES = 8 * 1024 * 1024;
const WASM_MAX_TOTAL_MEMORY_BYTES = 64 * 1024 * 1024;

export class WasmInputBudgetExceededError extends Error {
  readonly code = 'wasm_input_budget_exceeded';

  constructor(inputBytes: number) {
    super(`Document exceeds 4 MiB edge WASM input budget (${inputBytes} bytes)`);
    this.name = 'WasmInputBudgetExceededError';
  }
}

let cachedReactor: CoreReactorExports | null = null;
let cachedReactorInitMemBytes = 0;
let reactorGeneration = 0;

interface WasmReactorStats {
  active: boolean;
  generation: number;
  memoryBytes: number;
  initialMemoryBytes: number;
}

export function getWasmReactorStatsForTests(): WasmReactorStats {
  return {
    active: cachedReactor !== null,
    generation: reactorGeneration,
    memoryBytes: cachedReactor ? cachedReactor.memory.buffer.byteLength : 0,
    initialMemoryBytes: cachedReactorInitMemBytes,
  };
}

export function resetWasmReactor(): void {
  cachedReactor = null;
  cachedReactorInitMemBytes = 0;
}

function createMinimalWasiImports(getMemory: () => WebAssembly.Memory): WebAssembly.Imports {
  const baseWasi: Record<string, (...args: never[]) => number> = {
    args_sizes_get(argcPtr: number, argvBufSizePtr: number): number {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(argcPtr, 1, true);
      dv.setUint32(argvBufSizePtr, 15, true);
      return 0;
    },
    args_get(argvPtr: number, argvBufPtr: number): number {
      const buf = getMemory().buffer;
      const dv = new DataView(buf);
      dv.setUint32(argvPtr, argvBufPtr, true);
      const name = utf8Encoder.encode('edgefetch-wasm\0');
      new Uint8Array(buf, argvBufPtr, name.byteLength).set(name);
      return 0;
    },
    environ_sizes_get(countPtr: number, bufSizePtr: number): number {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(countPtr, 0, true);
      dv.setUint32(bufSizePtr, 0, true);
      return 0;
    },
    environ_get(): number {
      return 0;
    },
    clock_time_get(_id: number, _precision: bigint, timePtr: number): number {
      const dv = new DataView(getMemory().buffer);
      const ns = BigInt(Math.max(1, Date.now())) * 1_000_000n;
      dv.setBigUint64(timePtr, ns, true);
      return 0;
    },
    fd_write(_fd: number, iovsPtr: number, iovsLen: number, nwrittenPtr: number): number {
      const dv = new DataView(getMemory().buffer);
      let total = 0;
      for (let i = 0; i < iovsLen; i++) {
        total += dv.getUint32(iovsPtr + i * 8 + 4, true);
      }
      dv.setUint32(nwrittenPtr, total, true);
      return 0;
    },
    fd_read(_fd: number, _iovsPtr: number, _iovsLen: number, nreadPtr: number): number {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(nreadPtr, 0, true);
      return 0;
    },
    fd_close(): number {
      return 0;
    },
    fd_fdstat_get(fd: number, statPtr: number): number {
      if (fd < 0 || fd > 2) return 8; // EBADF
      const buf = getMemory().buffer;
      new Uint8Array(buf, statPtr, 24).fill(0);
      const dv = new DataView(buf);
      dv.setUint8(statPtr, 2); // FILETYPE_CHARACTER_DEVICE
      return 0;
    },
    fd_fdstat_set_flags(): number {
      return 0;
    },
    fd_prestat_get(): number {
      return 8; // EBADF -> stops Go's preopen directory scan cleanly
    },
    fd_prestat_dir_name(): number {
      return 8; // EBADF
    },
    path_open(): number {
      return 44; // ENOENT (zero host filesystem access)
    },
    path_filestat_get(): number {
      return 44; // ENOENT
    },
    random_get(bufPtr: number, bufLen: number): number {
      const target = new Uint8Array(getMemory().buffer, bufPtr, bufLen);
      let off = 0;
      while (off < bufLen) {
        const chunk = Math.min(65_536, bufLen - off);
        crypto.getRandomValues(target.subarray(off, off + chunk));
        off += chunk;
      }
      return 0;
    },
    sched_yield(): number {
      return 0;
    },
    poll_oneoff(_inPtr: number, _outPtr: number, _nsubscriptions: number, neventsPtr: number): number {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(neventsPtr, 0, true);
      return 0;
    },
    proc_exit(code: number): never {
      throw new Error(`edgefetch-core.wasm exited unexpectedly with code ${code}`);
    },
  };
  const wasiProxy = new Proxy(baseWasi, {
    get(target, prop: string) {
      if (prop in target) return target[prop];
      return () => 52; // ENOSYS fallback for any unused WASI preview1 import
    },
  });
  return {
    wasi_snapshot_preview1: wasiProxy as unknown as WebAssembly.ModuleImports,
  };
}

let adapterDiagnosticsSink: ((entries: AdapterDiagnostic[]) => void) | null = null;

/** Asks Go for adapter diagnostics on every raw call and hands them to `fn`; `null` turns it off (the default). */
export function setAdapterDiagnosticsSink(fn: ((entries: AdapterDiagnostic[]) => void) | null): void {
  adapterDiagnosticsSink = fn;
}

function getReactor(): CoreReactorExports {
  if (cachedReactor) return cachedReactor;
  let instanceRef: WebAssembly.Instance | null = null;
  const imports = createMinimalWasiImports(() => (instanceRef!.exports as CoreReactorExports).memory);
  instanceRef = new WebAssembly.Instance(coreWasmModule, imports);
  const exports = instanceRef.exports as CoreReactorExports;
  exports._initialize();
  cachedReactor = exports;
  cachedReactorInitMemBytes = exports.memory.buffer.byteLength;
  reactorGeneration++;
  return exports;
}

// Pre-warm the WASI reactor at module load on Node.js so cold `_initialize()` never inflates per-call timers;
// falls back lazily on Cloudflare Workers (`workerd`), which disallows `Date.now()` / `getRandomValues()` in global scope.
if (
  typeof process !== 'undefined' &&
  process.release?.name === 'node' &&
  (typeof navigator === 'undefined' || !String(navigator.userAgent).includes('Cloudflare-Workers'))
) {
  try {
    getReactor();
  } catch {
    cachedReactor = null;
  }
}

export function getWasmMemStatsForTests(): { init: Record<string, number>; current: Record<string, number> } {
  return callCoreWasm<{ init: Record<string, number>; current: Record<string, number> }>('wasm_mem_stats', {});
}

// Off unless a test turns it on: counts engine calls per op, so tests can prove a hot path makes none.
let wasmCallCountsForTests: Map<string, number> | null = null;

/**
 * Test hook: start (true) or stop (false) counting engine calls per op; returns the counts so far. Every way into the
 * engine is counted (`callCoreWasm*`), so a test
 * that sees an empty map has proven the code path never started the Go runtime.
 */
export function countWasmCallsForTests(enable: boolean): Map<string, number> {
  const prev = wasmCallCountsForTests ?? new Map<string, number>();
  wasmCallCountsForTests = enable ? new Map<string, number>() : null;
  return prev;
}

function noteWasmCallForTests(op: string): void {
  if (wasmCallCountsForTests) wasmCallCountsForTests.set(op, (wasmCallCountsForTests.get(op) ?? 0) + 1);
}

type Export = (reactor: CoreReactorExports, headBytes: number, totalBytes: number) => number;

/** Writes `head` and `body`, calls an export of the engine, and returns the length of its reply as the engine gave it. */
function enter(reactor: CoreReactorExports, call: Export, head: Uint8Array, body: Uint8Array): number {
  const size = head.byteLength + body.byteLength;
  const ptr = reactor.ef_in_ptr(size) >>> 0;
  if (ptr === 0) throw new Error(`WASM input buffer allocation failed (${size} bytes)`);
  const input = new Uint8Array(reactor.memory.buffer, ptr, size);
  input.set(head);
  input.set(body, head.byteLength);
  return call(reactor, head.byteLength, size) >>> 0;
}

/** What `ef_call_raw_str` returns in place of a length when the text needed no change. */
const UNCHANGED = 0xffffffff;
/** What `ef_call_raw_str` returns in place of a length when the operation failed or panicked. */
const RAW_STR_ERROR = 0xfffffffe;

/** One call into Go. Returns null when Go left the text as it was. */
function run(op: string, call: Export, head: string, body: string | Uint8Array): string | null {
  noteWasmCallForTests(op);
  // A string has at least as many UTF-8 bytes as characters, so a text that is far too long is not even encoded.
  if (body.length > MAX_WASM_INPUT_BYTES) throw new WasmInputBudgetExceededError(body.length);
  const bodyBytes = typeof body === 'string' ? utf8Encoder.encode(body) : body;
  if (bodyBytes.byteLength > MAX_WASM_INPUT_BYTES) throw new WasmInputBudgetExceededError(bodyBytes.byteLength);
  const headBytes = utf8Encoder.encode(head);

  let reactor = getReactor();
  let length: number;
  try {
    length = enter(reactor, call, headBytes, bodyBytes);
  } catch {
    // An engine that trapped cannot be used again. A second trap is the caller's to see.
    resetWasmReactor();
    reactor = getReactor();
    length = enter(reactor, call, headBytes, bodyBytes);
  }
  if (length === RAW_STR_ERROR) {
    const errLen = typeof reactor.ef_out_len === 'function' ? reactor.ef_out_len() >>> 0 : 0;
    const errPtr = reactor.ef_out_ptr() >>> 0;
    const msg =
      errLen > 0 && errPtr > 0
        ? utf8Decoder.decode(new Uint8Array(reactor.memory.buffer, errPtr, errLen))
        : `WASM raw string op ${op} failed`;
    if (reactor.memory.buffer.byteLength > WASM_MAX_TOTAL_MEMORY_BYTES) {
      resetWasmReactor();
    }
    throw new Error(msg);
  }
  const isUnchanged = length === UNCHANGED;
  const reply = isUnchanged ? null : utf8Decoder.decode(new Uint8Array(reactor.memory.buffer, reactor.ef_out_ptr() >>> 0, length));
  if ((!isUnchanged && length > WASM_EVICT_OUT_BYTES) || reactor.memory.buffer.byteLength > WASM_MAX_TOTAL_MEMORY_BYTES) {
    resetWasmReactor();
  }
  return reply;
}

/** A reply with `error` and no `ok` means that Go could not run the operation. */
function parseReply<T>(reply: string | null): T {
  const parsed = JSON.parse(reply || '{}') as T;
  if (parsed && typeof parsed === 'object' && 'error' in parsed && typeof parsed.error === 'string' && !('ok' in parsed)) {
    throw new Error(parsed.error);
  }
  return parsed;
}

/** Runs an operation on JSON. */
export function callCoreWasm<T = Record<string, unknown>>(op: string, payload: unknown): T {
  return parseReply<T>(run(op, (r, _, total) => r.ef_call(total), '', JSON.stringify({ op, payload })));
}

/** Runs an operation on a large text or body, which is not wrapped in JSON. `meta` holds the small inputs. */
export function callCoreWasmRaw<T = Record<string, unknown>>(op: string, meta: unknown, body: string | Uint8Array): T {
  const sink = adapterDiagnosticsSink;
  const head = JSON.stringify({ op, meta, ...(sink ? { diagnostics: true } : {}) });
  const parsed = parseReply<T>(run(op, (r, headBytes, total) => r.ef_call_raw(headBytes, total), head, body));
  const found = sink && (parsed as { adapterDiagnostics?: AdapterDiagnostic[] }).adapterDiagnostics;
  if (sink && Array.isArray(found) && found.length > 0) sink(found);
  return parsed;
}

/** Runs an operation that turns one text into another. Neither is wrapped in JSON. */
export function callCoreWasmRawString(op: string, meta: unknown, text: string): string {
  return run(op, (r, headBytes, total) => r.ef_call_raw_str(headBytes, total), JSON.stringify({ op, meta }), text) ?? text;
}
