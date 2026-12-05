#!/usr/bin/env node
/**
 * Single-command WASM startup memory budget verifier & GitHub Actions warning emitter.
 *
 * Instantiates `hub/src/edgefetch-core.wasm` (building via `build-wasm.mjs` if missing),
 * runs Go `_initialize()`, measures exact `exports.memory.buffer.byteLength` and raw `.wasm` size:
 *   - `<= 11.75 MiB` (12,320,768 B): OK (exit 0)
 *   - `> 11.75 MiB` and `<= 12.00 MiB` (12,582,912 B): emits `::warning::` on stdout (exit 0)
 *   - `> 12.00 MiB`: emits `::error::` on stdout and fails CI (exit 1)
 *
 * Supports `--simulate-bytes=<int>` for deterministic CI/test verification of the warning/error thresholds.
 */
import { readFileSync, statSync } from 'node:fs';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { createMinimalWasiImports } from './wasm-minimal-wasi.mjs';

export const WASM_STARTUP_WARN_BYTES = Math.round(11.75 * 1024 * 1024); // 12,320,768 B
export const WASM_STARTUP_HARD_LIMIT_BYTES = 12 * 1024 * 1024; // 12,582_912 B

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
  const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 12.00 MiB (${WASM_STARTUP_HARD_LIMIT_BYTES} B) hard startup budget.${rawSuffix}`;
  console.log(`::error title=WASM Startup Memory Budget Exceeded::${msg}`);
  console.error(`[WASM Startup Budget] FAIL: ${msg}`);
  process.exit(1);
}

if (initialMemoryBytes > WASM_STARTUP_WARN_BYTES) {
  const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 11.75 MiB (${WASM_STARTUP_WARN_BYTES} B) warning threshold (only ${headroomKiB} KiB headroom below 12.00 MiB ceiling).${rawSuffix}`;
  console.log(`::warning title=WASM Startup Memory Headroom Low::${msg}`);
  console.warn(`[WASM Startup Budget] WARN: ${msg}`);
  process.exit(0);
}

console.log(
  `[WASM Startup Budget] OK: linearMemory=${mib} MiB (${initialMemoryBytes} B, ${initialMemoryBytes / 65536} pages) headroom=${headroomKiB} KiB / 12.00 MiB (warn > 11.75 MiB)${rawSuffix}`,
);
