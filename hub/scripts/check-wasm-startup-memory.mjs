#!/usr/bin/env node
/**
 * Single-command WASM startup memory budget verifier & GitHub Actions warning emitter.
 *
 * Instantiates `hub/src/edgefetch-core.wasm` (building via `build-wasm.mjs` if missing),
 * runs Go `_initialize()`, measures exact `exports.memory.buffer.byteLength` and raw `.wasm` size:
 *   - `<= 14.00 MiB` (14,680,064 B): OK (exit 0)
 *   - `> 14.00 MiB` and `<= 16.00 MiB` (16,777,216 B): emits `::warning::` on stdout (exit 0)
 *   - `> 16.00 MiB`: emits `::error::` on stdout and fails CI (exit 1)
 *
 * Supports `--simulate-bytes=<int>` for deterministic CI/test verification of the warning/error thresholds.
 */
import { readFileSync, statSync } from 'node:fs';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';

export const WASM_STARTUP_WARN_BYTES = Math.round(14 * 1024 * 1024); // 14,680,064 B
export const WASM_STARTUP_HARD_LIMIT_BYTES = 16 * 1024 * 1024; // 16,777,216 B

const utf8Encoder = new TextEncoder();

function createMinimalWasiImports(getMemory) {
  const baseWasi = {
    args_sizes_get(argcPtr, argvBufSizePtr) {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(argcPtr, 1, true);
      dv.setUint32(argvBufSizePtr, 15, true);
      return 0;
    },
    args_get(argvPtr, argvBufPtr) {
      const buf = getMemory().buffer;
      const dv = new DataView(buf);
      dv.setUint32(argvPtr, argvBufPtr, true);
      const name = utf8Encoder.encode('edgefetch-wasm\0');
      new Uint8Array(buf, argvBufPtr, name.byteLength).set(name);
      return 0;
    },
    environ_sizes_get(countPtr, bufSizePtr) {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(countPtr, 0, true);
      dv.setUint32(bufSizePtr, 0, true);
      return 0;
    },
    environ_get() {
      return 0;
    },
    clock_time_get(_id, _precision, timePtr) {
      const dv = new DataView(getMemory().buffer);
      const ns = BigInt(Math.max(1, Date.now())) * 1_000_000n;
      dv.setBigUint64(timePtr, ns, true);
      return 0;
    },
    fd_write(_fd, iovsPtr, iovsLen, nwrittenPtr) {
      const dv = new DataView(getMemory().buffer);
      let total = 0;
      for (let i = 0; i < iovsLen; i++) {
        total += dv.getUint32(iovsPtr + i * 8 + 4, true);
      }
      dv.setUint32(nwrittenPtr, total, true);
      return 0;
    },
    fd_read(_fd, _iovsPtr, _iovsLen, nreadPtr) {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(nreadPtr, 0, true);
      return 0;
    },
    fd_close: () => 0,
    fd_fdstat_get(_fd, statPtr) {
      const buf = getMemory().buffer;
      new Uint8Array(buf, statPtr, 24).fill(0);
      new DataView(buf).setUint8(statPtr, 2);
      return 0;
    },
    fd_fdstat_set_flags: () => 0,
    fd_prestat_get: () => 8,
    fd_prestat_dir_name: () => 8,
    fd_seek: () => 70,
    path_open: () => 44,
    poll_oneoff: () => 0,
    proc_exit(code) {
      throw new Error(`edgefetch-core.wasm exited with code ${code}`);
    },
    random_get(bufPtr, bufLen) {
      const out = new Uint8Array(getMemory().buffer, bufPtr, bufLen);
      crypto.getRandomValues(out);
      return 0;
    },
    sched_yield: () => 0,
  };
  const proxy = new Proxy(baseWasi, {
    get(target, prop) {
      if (typeof prop === 'string' && prop in target) return target[prop];
      return () => 52; // ENOSYS
    },
  });
  return { wasi_snapshot_preview1: proxy };
}

const simArg = process.argv.slice(2).find((a) => a.startsWith('--simulate-bytes='));
let initialMemoryBytes = 0;
let rawWasmBytes = 0;

if (simArg) {
  initialMemoryBytes = Number(simArg.slice('--simulate-bytes='.length));
  if (!Number.isFinite(initialMemoryBytes) || initialMemoryBytes <= 0) {
    console.error(`Invalid --simulate-bytes value: ${simArg}`);
    process.exit(2);
  }
} else {
  const wasmPath = ensureCoreWasmBuilt();
  rawWasmBytes = statSync(wasmPath).size;
  const wasmBytes = readFileSync(wasmPath);
  const mod = new WebAssembly.Module(wasmBytes);
  let instanceRef = null;
  const instance = new WebAssembly.Instance(
    mod,
    createMinimalWasiImports(() => instanceRef.exports.memory),
  );
  instanceRef = instance;
  instance.exports._initialize();
  initialMemoryBytes = instance.exports.memory.buffer.byteLength;
}

const mib = (initialMemoryBytes / (1024 * 1024)).toFixed(2);
const headroomKiB = ((WASM_STARTUP_HARD_LIMIT_BYTES - initialMemoryBytes) / 1024).toFixed(1);
const rawSuffix = rawWasmBytes > 0 ? ` rawWasm=${(rawWasmBytes / (1024 * 1024)).toFixed(2)} MiB (${rawWasmBytes} B)` : '';

if (initialMemoryBytes > WASM_STARTUP_HARD_LIMIT_BYTES) {
  const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 16.00 MiB (${WASM_STARTUP_HARD_LIMIT_BYTES} B) hard startup budget.${rawSuffix}`;
  console.log(`::error title=WASM Startup Memory Budget Exceeded::${msg}`);
  console.error(`[WASM Startup Budget] FAIL: ${msg}`);
  process.exit(1);
}

if (initialMemoryBytes > WASM_STARTUP_WARN_BYTES) {
  const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 14.00 MiB (${WASM_STARTUP_WARN_BYTES} B) warning threshold (only ${headroomKiB} KiB headroom below 16.00 MiB ceiling).${rawSuffix}`;
  console.log(`::warning title=WASM Startup Memory Headroom Low::${msg}`);
  // stdout (not stderr) so callers/tests capturing stdout see the warning; exit stays 0.
  console.log(`[WASM Startup Budget] WARN: ${msg}`);
  process.exit(0);
}

console.log(
  `[WASM Startup Budget] OK: linearMemory=${mib} MiB (${initialMemoryBytes} B, ${initialMemoryBytes / 65536} pages) headroom=${headroomKiB} KiB / 16.00 MiB (warn > 14.00 MiB)${rawSuffix}`,
);
