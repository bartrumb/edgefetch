#!/usr/bin/env node
/**
 * WASM first-manifest-hit linear memory budget (runs after `check-wasm-startup-memory.mjs` in `npm run wasm:check-budget`).
 *
 * Instantiates `hub/src/edgefetch-core.wasm`, runs `_initialize()`, then makes one `keyed_api_for_page` call, which loads
 * the embedded adapter manifest registry (`loadBaselineRegistry`). WebAssembly.Memory never shrinks, so the linear
 * memory after that first manifest lookup is what every warm isolate keeps. `dslV2` specs stay raw JSON until a
 * route runs them (`dsl.LazySpec`), so this figure should not grow as adapters migrate to DSL v2:
 *   - `<= 26 MiB`: OK (exit 0)
 *   - `> 26 MiB` and `<= 32 MiB`: emits `::warning::` (exit 0)
 *   - `> 32 MiB`: emits `::error::` and fails CI (exit 1). Decoding every spec eagerly measured 38 MiB.
 *
 * Supports `--simulate-bytes=<int>` for deterministic threshold checks.
 */
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { createMinimalWasiImports } from './wasm-minimal-wasi.mjs';

export const WASM_FIRST_HIT_WARN_BYTES = 26 * 1024 * 1024; // 27,262,976 B
export const WASM_FIRST_HIT_HARD_LIMIT_BYTES = 32 * 1024 * 1024; // 33,554,432 B

const mibOf = (bytes) => (bytes / (1024 * 1024)).toFixed(2);

function main() {
  const simArg = process.argv.slice(2).find((a) => a.startsWith('--simulate-bytes='));
  let firstHitBytes = 0;
  let startupBytes = 0;
  let firstHitMs = 0;

  if (simArg) {
    firstHitBytes = Number(simArg.slice('--simulate-bytes='.length));
    if (!Number.isFinite(firstHitBytes) || firstHitBytes <= 0) {
      console.error(`Invalid --simulate-bytes value: ${simArg}`);
      return 2;
    }
  } else {
    const mod = new WebAssembly.Module(readFileSync(ensureCoreWasmBuilt()));
    let instanceRef = null;
    const instance = new WebAssembly.Instance(mod, createMinimalWasiImports(() => instanceRef.exports.memory));
    instanceRef = instance;
    const ex = instance.exports;
    ex._initialize();
    startupBytes = ex.memory.buffer.byteLength;

    const req = new TextEncoder().encode(JSON.stringify({ op: 'keyed_api_for_page', payload: { url: 'https://example.com/' } }));
    const inPtr = ex.ef_in_ptr(req.byteLength);
    if (!inPtr) {
      console.error('[WASM First-Hit Budget] ef_in_ptr refused the request buffer');
      return 2;
    }
    new Uint8Array(ex.memory.buffer, inPtr, req.byteLength).set(req);
    const t0 = performance.now();
    const outLen = ex.ef_call(req.byteLength);
    firstHitMs = performance.now() - t0;
    const out = JSON.parse(new TextDecoder().decode(new Uint8Array(ex.memory.buffer, ex.ef_out_ptr(), outLen)));
    if (out.error) {
      console.error(`[WASM First-Hit Budget] keyed_api_for_page failed: ${out.error}`);
      return 2;
    }
    firstHitBytes = ex.memory.buffer.byteLength;
  }

  const detail =
    `linearMemory after first manifest lookup = ${mibOf(firstHitBytes)} MiB (${firstHitBytes} B)` +
    (startupBytes > 0 ? `, startup ${mibOf(startupBytes)} MiB, growth ${mibOf(firstHitBytes - startupBytes)} MiB, ${firstHitMs.toFixed(1)} ms` : '');

  if (firstHitBytes > WASM_FIRST_HIT_HARD_LIMIT_BYTES) {
    const msg = `WASM ${detail} exceeds the ${mibOf(WASM_FIRST_HIT_HARD_LIMIT_BYTES)} MiB first-hit budget (are dslV2 specs decoded eagerly again?).`;
    console.log(`::error title=WASM First-Hit Memory Budget Exceeded::${msg}`);
    console.log(`[WASM First-Hit Budget] FAIL: ${msg}`);
    return 1;
  }
  if (firstHitBytes > WASM_FIRST_HIT_WARN_BYTES) {
    const msg = `WASM ${detail} exceeds the ${mibOf(WASM_FIRST_HIT_WARN_BYTES)} MiB first-hit warning threshold.`;
    console.log(`::warning title=WASM First-Hit Memory Headroom Low::${msg}`);
    console.log(`[WASM First-Hit Budget] WARN: ${msg}`);
    return 0;
  }
  console.log(
    `[WASM First-Hit Budget] OK: ${detail} (warn > ${mibOf(WASM_FIRST_HIT_WARN_BYTES)} MiB, fail > ${mibOf(WASM_FIRST_HIT_HARD_LIMIT_BYTES)} MiB)`,
  );
  return 0;
}

const isMain =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/check-wasm-first-hit-memory.mjs');
if (isMain) process.exit(main());
