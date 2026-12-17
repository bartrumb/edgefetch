#!/usr/bin/env node
/**
 * Adapter & Formatter Inspector (`npm run adapter:where -- [--json] <https://url | adapter-id | formatter-name>`).
 *
 * Delegates all candidate evaluation, route match diagnostics, manifest path resolution, and Go symbol lookup
 * to Go's `extract.WhereAdapter` compiled into `edgefetch-core.wasm` (zero duplicated routing logic in JS).
 */

import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { parseDocument } from 'yaml';
import { discoverManifestFiles } from './adapter-schema-and-docs.mjs';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { loadGoEntrySpans } from './go-entry-spans.mjs';

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const defaultHubRoot = process.env.EDGEFETCH_HUB_ROOT
  ? resolve(process.env.EDGEFETCH_HUB_ROOT)
  : resolve(scriptsDir, '..');
const defaultRepoRoot = resolve(defaultHubRoot, '..');
const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();

let cachedReactor = null;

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
      new DataView(buf).setUint32(argvPtr, argvBufPtr, true);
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
      new DataView(getMemory().buffer).setBigUint64(timePtr, BigInt(Math.max(1, Date.now())) * 1_000_000n, true);
      return 0;
    },
    fd_write(_fd, iovsPtr, iovsLen, nwrittenPtr) {
      const dv = new DataView(getMemory().buffer);
      let total = 0;
      for (let i = 0; i < iovsLen; i++) total += dv.getUint32(iovsPtr + i * 8 + 4, true);
      dv.setUint32(nwrittenPtr, total, true);
      return 0;
    },
    fd_read(_fd, _iovsPtr, _iovsLen, nreadPtr) {
      new DataView(getMemory().buffer).setUint32(nreadPtr, 0, true);
      return 0;
    },
    fd_close: () => 0,
    fd_fdstat_get(fd, statPtr) {
      if (fd < 0 || fd > 2) return 8;
      const buf = getMemory().buffer;
      new Uint8Array(buf, statPtr, 24).fill(0);
      new DataView(buf).setUint8(statPtr, 2);
      return 0;
    },
    fd_fdstat_set_flags: () => 0,
    fd_prestat_get: () => 8,
    fd_prestat_dir_name: () => 8,
    path_open: () => 44,
    path_filestat_get: () => 44,
    random_get(bufPtr, bufLen) {
      const target = new Uint8Array(getMemory().buffer, bufPtr, bufLen);
      let off = 0;
      while (off < bufLen) {
        const chunk = Math.min(65_536, bufLen - off);
        crypto.getRandomValues(target.subarray(off, off + chunk));
        off += chunk;
      }
      return 0;
    },
    sched_yield: () => 0,
    poll_oneoff(_inPtr, _outPtr, _nsub, neventsPtr) {
      new DataView(getMemory().buffer).setUint32(neventsPtr, 0, true);
      return 0;
    },
    proc_exit(code) {
      throw new Error(`edgefetch-core.wasm exited unexpectedly with code ${code}`);
    },
  };
  return {
    wasi_snapshot_preview1: new Proxy(baseWasi, {
      get(target, prop) {
        return prop in target ? target[prop] : () => 52;
      },
    }),
  };
}

function getReactor() {
  if (cachedReactor) return cachedReactor;
  const wasmPath = ensureCoreWasmBuilt();
  const wasmBytes = readFileSync(wasmPath);
  const mod = new WebAssembly.Module(wasmBytes);
  let inst = null;
  inst = new WebAssembly.Instance(mod, createMinimalWasiImports(() => inst.exports.memory));
  inst.exports._initialize();
  cachedReactor = inst.exports;
  return cachedReactor;
}

function loadCompactInventoryJson(repoRoot) {
  const invPath = join(repoRoot, 'docs', 'adapters', 'INVENTORY.json');
  if (!existsSync(invPath)) return '';
  try {
    const full = JSON.parse(readFileSync(invPath, 'utf8'));
    // INVENTORY.json no longer stores line spans, and the WASM module cannot read source files; Go supplies them.
    const spans = loadGoEntrySpans(repoRoot);
    const compact = {
      entryPoints: (full.entryPoints ?? []).map((ep) => {
        const span = spans.get(ep.id);
        return {
          id: ep.id,
          kind: ep.kind,
          mode: ep.mode,
          function: ep.function,
          file: ep.file,
          startLine: span?.startLine ?? 0,
          endLine: span?.endLine ?? 0,
          expressibility: ep.expressibility,
          adapters: (ep.adapters ?? []).map((a) => ({ adapterId: a.adapterId })),
        };
      }),
    };
    return JSON.stringify(compact);
  } catch {
    return '';
  }
}

function buildManifestPathsMap(repoRoot) {
  const out = {};
  for (const item of discoverManifestFiles(repoRoot)) {
    const rel =
      item.layout === 'new'
        ? `internal/extract/${item.label}`
        : `internal/extract/manifests/${item.label}`;
    if (item.expectedId) {
      out[item.expectedId] = rel;
      continue;
    }
    try {
      const raw = readFileSync(item.fullPath, 'utf8');
      const doc = parseDocument(raw, { maxAliasCount: 0, merge: false, uniqueKeys: true, schema: 'core' });
      const obj = doc.toJS({ maxAliasCount: 0 });
      if (obj?.id && typeof obj.id === 'string') {
        out[obj.id] = rel;
      }
    } catch {
      // Ignore unreadable YAML
    }
  }
  return out;
}

export function runAdapterWhereWasm(target, { allowPageKeyTwins = true, repoRoot = defaultRepoRoot } = {}) {
  const exports = getReactor();
  const reqBytes = utf8Encoder.encode(
    JSON.stringify({
      op: 'adapter_where',
      payload: {
        target: String(target ?? ''),
        allowPageKeyTwins,
        inventoryJson: loadCompactInventoryJson(repoRoot),
        manifestPaths: buildManifestPathsMap(repoRoot),
      },
    }),
  );
  const inPtr = exports.ef_in_ptr(reqBytes.byteLength) >>> 0;
  if (!inPtr) {
    throw new Error(`WASM ef_in_ptr(${reqBytes.byteLength}) returned 0`);
  }
  new Uint8Array(exports.memory.buffer, inPtr, reqBytes.byteLength).set(reqBytes);
  const outLen = exports.ef_call(reqBytes.byteLength) >>> 0;
  const outPtr = exports.ef_out_ptr() >>> 0;
  const rawOut = outLen > 0 ? utf8Decoder.decode(new Uint8Array(exports.memory.buffer, outPtr, outLen)) : '{}';
  const parsed = JSON.parse(rawOut);
  if (parsed.error && !parsed.ok) {
    throw new Error(parsed.error);
  }
  if (!parsed.ok) {
    throw new Error(`No adapter or formatter matched "${target}"`);
  }
  return { report: parsed.report, text: parsed.text };
}

const isMainModule =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/where-adapter.mjs') &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href;

if (isMainModule) {
  const args = process.argv.slice(2);
  if (args.length === 0 || args.includes('--help') || args.includes('-h')) {
    console.log(
      [
        'Usage:',
        '  npm run adapter:where -- <https://url>',
        '  npm run adapter:where -- <adapter-id | mode-name | GoFunctionName>',
        '  npm run adapter:where -- --json <url-or-identifier>',
      ].join('\n'),
    );
    process.exit(args.length === 0 ? 1 : 0);
  }

  const wantJson = args.includes('--json');
  const allowPageKeyTwins = !args.includes('--no-page-key');
  const target = args.find((a) => !a.startsWith('-')) ?? '';
  if (!target) {
    console.error('Error: missing <https://url | adapter-id | formatter-name> argument.');
    process.exit(2);
  }

  try {
    const res = runAdapterWhereWasm(target, { allowPageKeyTwins });
    if (wantJson) {
      process.stdout.write(`${JSON.stringify(res.report, null, 2)}\n`);
    } else {
      process.stdout.write(res.text);
    }
  } catch (err) {
    console.error(`adapter:where: ${err instanceof Error ? err.message : String(err)}`);
    process.exit(1);
  }
}
