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
import { resolve } from 'node:path';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { createMinimalWasiImports } from './wasm-minimal-wasi.mjs';

export const WASM_STARTUP_WARN_BYTES = Math.round(14 * 1024 * 1024); // 14,680,064 B
export const WASM_STARTUP_HARD_LIMIT_BYTES = 16 * 1024 * 1024; // 16,777,216 B

function main() {
  const simArg = process.argv.slice(2).find((a) => a.startsWith('--simulate-bytes='));
  let initialMemoryBytes = 0;
  let rawWasmBytes = 0;

  if (simArg) {
    initialMemoryBytes = Number(simArg.slice('--simulate-bytes='.length));
    if (!Number.isFinite(initialMemoryBytes) || initialMemoryBytes <= 0) {
      console.error(`Invalid --simulate-bytes value: ${simArg}`);
      return 2;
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
    return 1;
  }

  if (initialMemoryBytes > WASM_STARTUP_WARN_BYTES) {
    const msg = `WASM initial linear memory is ${mib} MiB (${initialMemoryBytes} B), exceeding the 14.00 MiB (${WASM_STARTUP_WARN_BYTES} B) warning threshold (only ${headroomKiB} KiB headroom below 16.00 MiB ceiling).${rawSuffix}`;
    console.log(`::warning title=WASM Startup Memory Headroom Low::${msg}`);
    // stdout (not stderr) so callers/tests capturing stdout see the warning; exit stays 0.
    console.log(`[WASM Startup Budget] WARN: ${msg}`);
    return 0;
  }

  console.log(
    `[WASM Startup Budget] OK: linearMemory=${mib} MiB (${initialMemoryBytes} B, ${initialMemoryBytes / 65536} pages) headroom=${headroomKiB} KiB / 16.00 MiB (warn > 14.00 MiB)${rawSuffix}`,
  );
  return 0;
}

const isMain =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/check-wasm-startup-memory.mjs');
if (isMain) process.exit(main());
