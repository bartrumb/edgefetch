#!/usr/bin/env node
/**
 * EdgeFetch Fast Live Adapter Watcher & Single-Pass Evaluator (`hub/scripts/dev-adapter.mjs`).
 *
 * Zero Go Rebuild Architecture:
 *   1. Ensures `edgefetch-core.wasm` exists once on startup (`ensureCoreWasmBuilt()`) and keeps the WASI
 *      reactor warm in memory across saves.
 *   2. Parses & validates the single YAML manifest with `LineCounter` + Levenshtein `file:line:col` diagnostics (< 15 ms).
 *   3. Hot-evaluates every positive & negative case in the adapter's fixture(s) against Go WASM's
 *      `eval_adapter_fixture` (`dsl: 1`, `dsl: 2`, twin, HTML, and negative-shell/redirect guards) with zero network I/O.
 *   4. Prints per-case latency (`ms`) and colored unified line diffs (`- expected` / `+ actual`) for
 *      Markdown, Metadata (`title`, `description`, `author`, `publishedTime`), and Structured `records[]`.
 *
 * Usage:
 *   npm run adapter:dev <adapter-id>                 # Live watch mode on YAML manifest + fixture JSON(s)
 *   npm run adapter:dev <adapter-id> -- --once       # Single evaluation pass (exit 0 on pass, 1 on failure)
 *   npm run adapter:dev <adapter-id> -- --no-color   # Disable ANSI terminal colors
 */

import { existsSync, readdirSync, readFileSync, watch } from 'node:fs';
import { basename, dirname, join, relative, resolve } from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { discoverManifestFiles, parseAndValidateManifestYaml } from './compile-manifests.mjs';

const SAFE_ID_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
const scriptsDir = dirname(fileURLToPath(import.meta.url));
const defaultHubRoot = process.env.EDGEFETCH_HUB_ROOT
  ? resolve(process.env.EDGEFETCH_HUB_ROOT)
  : resolve(scriptsDir, '..');
const defaultRepoRoot = process.env.EDGEFETCH_REPO_ROOT
  ? resolve(process.env.EDGEFETCH_REPO_ROOT)
  : resolve(defaultHubRoot, '..');

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();

let cachedReactor = null;
let cachedWasmPath = null;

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
    environ_get: () => 0,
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

function getWarmReactor(wasmPathOverride = null) {
  const targetWasmPath = wasmPathOverride || process.env.EDGEFETCH_WASM_PATH || ensureCoreWasmBuilt();
  if (cachedReactor && cachedWasmPath === targetWasmPath) {
    return cachedReactor;
  }
  const wasmBytes = readFileSync(targetWasmPath);
  const mod = new WebAssembly.Module(wasmBytes);
  let inst = null;
  inst = new WebAssembly.Instance(mod, createMinimalWasiImports(() => inst.exports.memory));
  inst.exports._initialize();
  cachedReactor = inst.exports;
  cachedWasmPath = targetWasmPath;
  return cachedReactor;
}

export function evalAdapterFixtureWasm(payload, { wasmPath = null } = {}) {
  const reactor = getWarmReactor(wasmPath);
  const { body = '', ...meta } = payload;
  const metaBytes = utf8Encoder.encode(JSON.stringify({ op: 'eval_adapter_fixture', meta }));
  const bodyBytes = utf8Encoder.encode(String(body ?? ''));
  const totalLen = metaBytes.byteLength + bodyBytes.byteLength;
  const inPtr = reactor.ef_in_ptr(totalLen) >>> 0;
  if (!inPtr && totalLen > 0) {
    throw new Error(`WASM ef_in_ptr(${totalLen}) allocation failed`);
  }
  const mem = new Uint8Array(reactor.memory.buffer);
  mem.set(metaBytes, inPtr);
  if (bodyBytes.byteLength > 0) {
    mem.set(bodyBytes, inPtr + metaBytes.byteLength);
  }
  const outLen = reactor.ef_call_raw(metaBytes.byteLength, totalLen) >>> 0;
  const outPtr = reactor.ef_out_ptr() >>> 0;
  const rawJson = outLen > 0 ? utf8Decoder.decode(new Uint8Array(reactor.memory.buffer, outPtr, outLen)) : '{}';
  const parsed = JSON.parse(rawJson);
  if (parsed && typeof parsed.error === 'string' && !('ok' in parsed)) {
    throw new Error(parsed.error);
  }
  return parsed;
}

function makePalette(useColor) {
  if (!useColor) {
    return {
      bold: (s) => s,
      dim: (s) => s,
      red: (s) => s,
      green: (s) => s,
      yellow: (s) => s,
      cyan: (s) => s,
      passBadge: '[PASS]',
      failBadge: '[FAIL]',
    };
  }
  return {
    bold: (s) => `\x1b[1m${s}\x1b[0m`,
    dim: (s) => `\x1b[2m${s}\x1b[0m`,
    red: (s) => `\x1b[31m${s}\x1b[0m`,
    green: (s) => `\x1b[32m${s}\x1b[0m`,
    yellow: (s) => `\x1b[33m${s}\x1b[0m`,
    cyan: (s) => `\x1b[36m${s}\x1b[0m`,
    passBadge: '\x1b[32m\x1b[1m[PASS]\x1b[0m',
    failBadge: '\x1b[31m\x1b[1m[FAIL]\x1b[0m',
  };
}

function normalizeTextLines(str) {
  const norm = String(str ?? '').replace(/\r\n/g, '\n').trimEnd();
  return norm === '' ? [] : norm.split('\n');
}

/**
 * Computes a standard unified line diff (`--- expected`, `+++ actual`, `@@ -a,b +c,d @@`, `-`/`+` lines).
 */
export function computeUnifiedLineDiff(
  expectedStr,
  actualStr,
  { expectedLabel = 'expected', actualLabel = 'actual', useColor = false, contextLines = 3 } = {},
) {
  const a = normalizeTextLines(expectedStr);
  const b = normalizeTextLines(actualStr);
  if (a.length === b.length && a.every((ln, idx) => ln === b[idx])) {
    return '';
  }

  const pal = makePalette(useColor);
  const ops = [];

  if (a.length * b.length <= 1_000_000) {
    const n = a.length;
    const m = b.length;
    const dp = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        if (a[i] === b[j]) dp[i][j] = dp[i + 1][j + 1] + 1;
        else dp[i][j] = dp[i + 1][j] >= dp[i][j + 1] ? dp[i + 1][j] : dp[i][j + 1];
      }
    }
    let i = 0;
    let j = 0;
    while (i < n && j < m) {
      if (a[i] === b[j]) {
        ops.push({ type: 'equal', text: a[i], aLine: i + 1, bLine: j + 1 });
        i++;
        j++;
      } else if (dp[i + 1][j] >= dp[i][j + 1]) {
        ops.push({ type: 'del', text: a[i], aLine: i + 1 });
        i++;
      } else {
        ops.push({ type: 'add', text: b[j], bLine: j + 1 });
        j++;
      }
    }
    while (i < n) {
      ops.push({ type: 'del', text: a[i], aLine: i + 1 });
      i++;
    }
    while (j < m) {
      ops.push({ type: 'add', text: b[j], bLine: j + 1 });
      j++;
    }
  } else {
    for (let i = 0; i < a.length; i++) ops.push({ type: 'del', text: a[i], aLine: i + 1 });
    for (let j = 0; j < b.length; j++) ops.push({ type: 'add', text: b[j], bLine: j + 1 });
  }

  const changeIndices = [];
  for (let idx = 0; idx < ops.length; idx++) {
    if (ops[idx].type !== 'equal') changeIndices.push(idx);
  }
  if (changeIndices.length === 0) return '';

  const hunks = [];
  let curStart = Math.max(0, changeIndices[0] - contextLines);
  let curEnd = Math.min(ops.length - 1, changeIndices[0] + contextLines);
  for (let k = 1; k < changeIndices.length; k++) {
    const nextStart = Math.max(0, changeIndices[k] - contextLines);
    const nextEnd = Math.min(ops.length - 1, changeIndices[k] + contextLines);
    if (nextStart <= curEnd + 1) {
      curEnd = Math.max(curEnd, nextEnd);
    } else {
      hunks.push([curStart, curEnd]);
      curStart = nextStart;
      curEnd = nextEnd;
    }
  }
  hunks.push([curStart, curEnd]);

  const outLines = [
    pal.bold(`--- ${expectedLabel}`),
    pal.bold(`+++ ${actualLabel}`),
  ];

  for (const [s, e] of hunks) {
    let aStart = 0;
    let aCount = 0;
    let bStart = 0;
    let bCount = 0;
    for (let idx = s; idx <= e; idx++) {
      const op = ops[idx];
      if (op.type === 'equal' || op.type === 'del') {
        if (aStart === 0) aStart = op.aLine;
        aCount++;
      }
      if (op.type === 'equal' || op.type === 'add') {
        if (bStart === 0) bStart = op.bLine;
        bCount++;
      }
    }
    outLines.push(pal.cyan(`@@ -${aStart},${aCount} +${bStart},${bCount} @@`));
    for (let idx = s; idx <= e; idx++) {
      const op = ops[idx];
      if (op.type === 'del') outLines.push(pal.red(`- ${op.text}`));
      else if (op.type === 'add') outLines.push(pal.green(`+ ${op.text}`));
      else outLines.push(pal.dim(`  ${op.text}`));
    }
  }
  return outLines.join('\n');
}

export function resolveAdapterFiles(
  adapterId,
  { repoRoot = defaultRepoRoot, hubRoot = defaultHubRoot, manifestPath = null, fixturePaths = null } = {},
) {
  let resolvedManifest = null;
  if (manifestPath) {
    const full = resolve(manifestPath);
    if (!existsSync(full)) {
      throw new Error(`Manifest file not found: ${full}`);
    }
    const rel = relative(repoRoot, full).replace(/\\/g, '/');
    const newMatch = /^(?:internal\/extract\/)?adapters\/([^/]+)\/([^/]+)\/adapter\.yaml$/.exec(rel);
    resolvedManifest = {
      fullPath: full,
      label: rel.startsWith('..') ? basename(full) : rel,
      layout: newMatch ? 'new' : 'legacy',
      expectedCategory: newMatch ? newMatch[1] : null,
      expectedId: newMatch ? newMatch[2] : null,
    };
  } else {
    if (!adapterId || !SAFE_ID_RE.test(adapterId)) {
      throw new Error(`Invalid adapter id "${String(adapterId ?? '')}". Must match ${SAFE_ID_RE}.`);
    }
    const discovered = discoverManifestFiles(repoRoot);
    for (const item of discovered) {
      if (item.expectedId === adapterId || item.label === `${adapterId}.yaml`) {
        resolvedManifest = {
          fullPath: item.fullPath,
          label:
            item.layout === 'new'
              ? `internal/extract/${item.label}`
              : `internal/extract/manifests/${item.label}`,
          layout: item.layout,
          expectedCategory: item.expectedCategory,
          expectedId: item.expectedId,
        };
        break;
      }
    }
    if (!resolvedManifest) {
      // Fallback scan for legacy manifests whose filename differs from `id:`
      for (const item of discovered) {
        try {
          const raw = readFileSync(item.fullPath, 'utf8');
          if (new RegExp(`^id:\\s*${adapterId}\\s*$`, 'm').test(raw)) {
            resolvedManifest = {
              fullPath: item.fullPath,
              label:
                item.layout === 'new'
                  ? `internal/extract/${item.label}`
                  : `internal/extract/manifests/${item.label}`,
              layout: item.layout,
              expectedCategory: item.expectedCategory,
              expectedId: item.expectedId,
            };
            break;
          }
        } catch {
          // Ignore unreadable file
        }
      }
    }
    if (!resolvedManifest) {
      throw new Error(
        `No adapter manifest found for "${adapterId}" in internal/extract/adapters/<cat>/<id>/adapter.yaml or internal/extract/manifests/${adapterId}.yaml`,
      );
    }
  }

  const resolvedFixtures = [];
  if (Array.isArray(fixturePaths) && fixturePaths.length > 0) {
    for (const fp of fixturePaths) {
      const full = resolve(fp);
      if (!existsSync(full)) {
        throw new Error(`Fixture file not found: ${full}`);
      }
      const rel = relative(repoRoot, full).replace(/\\/g, '/');
      resolvedFixtures.push({
        fullPath: full,
        label: rel.startsWith('..') ? basename(full) : rel,
      });
    }
  } else {
    const effectiveId = adapterId || resolvedManifest.expectedId;
    const adaptersRoot = join(repoRoot, 'internal', 'extract', 'adapters');
    if (existsSync(adaptersRoot)) {
      for (const catDirent of readdirSync(adaptersRoot, { withFileTypes: true })) {
        if (!catDirent.isDirectory() || catDirent.name === 'all') continue;
        const fxDir = join(adaptersRoot, catDirent.name, String(effectiveId), 'fixtures');
        if (!existsSync(fxDir)) continue;
        for (const f of readdirSync(fxDir).filter((n) => n.endsWith('.json')).sort()) {
          resolvedFixtures.push({
            fullPath: join(fxDir, f),
            label: `internal/extract/adapters/${catDirent.name}/${effectiveId}/fixtures/${f}`,
          });
        }
      }
    }
    const legacyFixturesDir = join(hubRoot, 'test', 'fixtures', 'adapters');
    const directLegacy = join(legacyFixturesDir, `${effectiveId}.json`);
    if (existsSync(directLegacy)) {
      resolvedFixtures.push({
        fullPath: directLegacy,
        label: `hub/test/fixtures/adapters/${effectiveId}.json`,
      });
    } else if (existsSync(legacyFixturesDir)) {
      for (const f of readdirSync(legacyFixturesDir).filter((n) => n.endsWith('.json')).sort()) {
        const full = join(legacyFixturesDir, f);
        try {
          const parsed = JSON.parse(readFileSync(full, 'utf8'));
          if (parsed?.adapterId === effectiveId) {
            resolvedFixtures.push({
              fullPath: full,
              label: `hub/test/fixtures/adapters/${f}`,
            });
          }
        } catch {
          // Ignore malformed unrelated fixtures
        }
      }
    }
    if (resolvedFixtures.length === 0) {
      const devSeedsDir = join(hubRoot, 'test', 'fixtures', 'adapter-dev');
      const seedCandidate = join(devSeedsDir, `${effectiveId}.json`);
      if (existsSync(seedCandidate)) {
        resolvedFixtures.push({
          fullPath: seedCandidate,
          label: `hub/test/fixtures/adapter-dev/${effectiveId}.json`,
        });
      }
    }
  }

  return { manifest: resolvedManifest, fixtures: resolvedFixtures };
}

function buildMetadataComparison(fx, doc) {
  const fields = ['title', 'description', 'author', 'publishedTime'];
  const exactExpected = {
    ...(fx.expectedMetadata && typeof fx.expectedMetadata === 'object' ? fx.expectedMetadata : {}),
    ...(fx.expectedTitle !== undefined ? { title: fx.expectedTitle } : {}),
    ...(fx.expectedDescription !== undefined ? { description: fx.expectedDescription } : {}),
    ...(fx.expectedAuthor !== undefined ? { author: fx.expectedAuthor } : {}),
    ...(fx.expectedPublishedTime !== undefined ? { publishedTime: fx.expectedPublishedTime } : {}),
  };

  const expLines = [];
  const actLines = [];

  for (const field of fields) {
    const actualVal = String(doc?.[field] ?? '');
    if (exactExpected[field] !== undefined) {
      expLines.push(`${field}: ${String(exactExpected[field] ?? '')}`);
      actLines.push(`${field}: ${actualVal}`);
    } else if (field === 'title' && typeof fx.expectTitleIncludes === 'string' && fx.expectTitleIncludes.length > 0) {
      if (!actualVal.includes(fx.expectTitleIncludes)) {
        expLines.push(`title (includes): ${fx.expectTitleIncludes}`);
        actLines.push(`title: ${actualVal}`);
      }
    }
  }

  return {
    expectedText: expLines.join('\n'),
    actualText: actLines.join('\n'),
  };
}

function buildMarkdownComparison(fx, doc) {
  const actualMd = String(doc?.markdown ?? '').replace(/\r\n/g, '\n').trimEnd();
  if (typeof fx.expectedMarkdown === 'string') {
    const expectedMd = fx.expectedMarkdown.replace(/\r\n/g, '\n').trimEnd();
    return {
      expectedText: expectedMd,
      actualText: actualMd,
      expectedLabel: 'expected markdown',
      actualLabel: 'actual markdown',
    };
  }
  const missingNeedles = [];
  for (const needle of fx.expectMarkdownIncludes ?? []) {
    if (!actualMd.includes(needle)) {
      missingNeedles.push(needle);
    }
  }
  if (missingNeedles.length > 0) {
    // Reconstruct expected lines by substituting missing expected needles against actual markdown
    const expSynth = [...missingNeedles, ...actualMd.split('\n')].join('\n');
    return {
      expectedText: expSynth,
      actualText: actualMd,
      expectedLabel: 'expected markdown (missing required snippets)',
      actualLabel: 'actual markdown',
    };
  }
  return null;
}

function buildRecordsComparison(fx, doc) {
  if (fx.expectedRecords === undefined) return null;
  const expJson = JSON.stringify(fx.expectedRecords, null, 2);
  const actJson = JSON.stringify(doc?.records ?? [], null, 2);
  if (expJson === actJson) return null;
  return {
    expectedText: expJson,
    actualText: actJson,
  };
}

/**
 * Runs a single compile + WASM fixture evaluation pass with zero Go rebuilds and zero network calls.
 */
export function runAdapterDevPass({
  adapterId = null,
  manifestPath = null,
  fixturePaths = null,
  repoRoot = defaultRepoRoot,
  hubRoot = defaultHubRoot,
  wasmPath = null,
  useColor = false,
} = {}) {
  const pal = makePalette(useColor);
  const lines = [];

  // Ensure WASI reactor is warm before starting the manifest compile timer so cold WASM load is separate.
  getWarmReactor(wasmPath);

  let resolved;
  try {
    resolved = resolveAdapterFiles(adapterId, { repoRoot, hubRoot, manifestPath, fixturePaths });
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    lines.push(`${pal.failBadge} ${msg}`);
    return { ok: false, exitCode: 1, output: `${lines.join('\n')}\n`, compileMs: 0, caseResults: [] };
  }

  const rawYaml = readFileSync(resolved.manifest.fullPath, 'utf8');
  const tCompile0 = performance.now();
  let validatedManifest;
  try {
    const parsed = parseAndValidateManifestYaml(rawYaml, resolved.manifest.label, {
      layout: resolved.manifest.layout,
      expectedCategory: resolved.manifest.expectedCategory,
      expectedId: resolved.manifest.expectedId,
      repoRoot,
    });
    validatedManifest = parsed.obj;
  } catch (err) {
    const compileMs = performance.now() - tCompile0;
    const msg = err instanceof Error ? err.message : String(err);
    lines.push(
      `${pal.failBadge} ${pal.bold(resolved.manifest.label)} ${pal.dim(`(${compileMs.toFixed(2)} ms)`)}`,
      `  ${pal.red(msg)}`,
    );
    return { ok: false, exitCode: 1, output: `${lines.join('\n')}\n`, compileMs, caseResults: [] };
  }
  const compileMs = performance.now() - tCompile0;
  const manifestJson = JSON.stringify(validatedManifest);

  lines.push(
    `${pal.cyan('▸')} Compiled ${pal.bold(validatedManifest.id)} (${resolved.manifest.label}) in ${pal.bold(`${compileMs.toFixed(2)} ms`)}`,
  );

  if (resolved.fixtures.length === 0) {
    lines.push(
      `${pal.failBadge} No recorded fixture JSON found for "${validatedManifest.id}" in internal/extract/adapters/<cat>/<id>/fixtures/*.json or hub/test/fixtures/adapters/${validatedManifest.id}.json`,
    );
    return { ok: false, exitCode: 1, output: `${lines.join('\n')}\n`, compileMs, caseResults: [] };
  }

  let allPassed = true;
  const caseResults = [];

  for (const fxFile of resolved.fixtures) {
    let fx;
    try {
      fx = JSON.parse(readFileSync(fxFile.fullPath, 'utf8'));
    } catch (err) {
      allPassed = false;
      const msg = err instanceof Error ? err.message : String(err);
      lines.push(`${pal.failBadge} ${fxFile.label}: invalid fixture JSON: ${pal.red(msg)}`);
      continue;
    }

    const positiveCases = Array.isArray(fx.cases) && fx.cases.length > 0
      ? fx.cases.map((c, idx) => ({ ...fx, ...c, caseName: c.name || `positive[${idx}]` }))
      : [{ ...fx, caseName: `${fxFile.label} (${fx.mode || 'auto'})` }];

    for (const pc of positiveCases) {
      const diffs = [];
      const tCase0 = performance.now();

      if (pc.mode === 'twin' && pc.allowPageKeyTwins === true) {
        const offRes = evalAdapterFixtureWasm(
          {
            manifestJson,
            url: pc.inputUrl,
            body: pc.mockPayload,
            mode: 'twin',
            allowPageKeyTwins: false,
          },
          { wasmPath },
        );
        if (offRes.twinMatched) {
          diffs.push(
            computeUnifiedLineDiff(
              'twinMatched (allowPageKeyTwins=false): false',
              'twinMatched (allowPageKeyTwins=false): true',
              { expectedLabel: 'expected page-key gate', actualLabel: 'actual page-key gate', useColor },
            ),
          );
        }
      }

      const evalRes = evalAdapterFixtureWasm(
        {
          manifestJson,
          url: pc.inputUrl,
          body: pc.mockPayload,
          contentType: pc.contentType || (pc.mode === 'html' ? 'text/html' : ''),
          mode: pc.mode || 'auto',
          allowPageKeyTwins: pc.allowPageKeyTwins,
        },
        { wasmPath },
      );
      const caseMs = performance.now() - tCase0;

      if (!evalRes.ok) {
        diffs.push(
          computeUnifiedLineDiff(
            'validation: ok',
            `validation: ${evalRes.validationError || 'failed'}`,
            { expectedLabel: 'expected Go manifest validation', actualLabel: 'actual Go manifest validation', useColor },
          ),
        );
      } else {
        if (pc.mode === 'twin' && pc.expectedFetchUrl && evalRes.twin?.fetchUrl !== pc.expectedFetchUrl) {
          diffs.push(
            computeUnifiedLineDiff(
              `fetchUrl: ${pc.expectedFetchUrl}`,
              `fetchUrl: ${evalRes.twin?.fetchUrl ?? '(unmatched)'}`,
              { expectedLabel: 'expected twin route', actualLabel: 'actual twin route', useColor },
            ),
          );
        }

        if (!evalRes.extracted || !evalRes.doc) {
          diffs.push(
            computeUnifiedLineDiff(
              'extracted: true (non-empty document)',
              `extracted: false (twinMatched=${Boolean(evalRes.twinMatched)}, htmlRouteMatch=${Boolean(evalRes.htmlRouteMatch)})`,
              { expectedLabel: 'expected extraction', actualLabel: 'actual extraction', useColor },
            ),
          );
        } else {
          const metaCmp = buildMetadataComparison(pc, evalRes.doc);
          if (metaCmp.expectedText !== metaCmp.actualText) {
            const d = computeUnifiedLineDiff(metaCmp.expectedText, metaCmp.actualText, {
              expectedLabel: 'expected metadata',
              actualLabel: 'actual metadata',
              useColor,
            });
            if (d) diffs.push(d);
          }

          const mdCmp = buildMarkdownComparison(pc, evalRes.doc);
          if (mdCmp) {
            const d = computeUnifiedLineDiff(mdCmp.expectedText, mdCmp.actualText, {
              expectedLabel: mdCmp.expectedLabel,
              actualLabel: mdCmp.actualLabel,
              useColor,
            });
            if (d) diffs.push(d);
          }

          const recCmp = buildRecordsComparison(pc, evalRes.doc);
          if (recCmp) {
            const d = computeUnifiedLineDiff(recCmp.expectedText, recCmp.actualText, {
              expectedLabel: 'expected records[]',
              actualLabel: 'actual records[]',
              useColor,
            });
            if (d) diffs.push(d);
          }
        }
      }

      const casePassed = diffs.length === 0;
      if (!casePassed) allPassed = false;
      caseResults.push({ kind: 'positive', name: pc.caseName, ok: casePassed, ms: caseMs });
      lines.push(
        `  ${casePassed ? pal.passBadge : pal.failBadge} ${pc.caseName} ${pal.dim(`(${caseMs.toFixed(2)} ms)`)}`,
      );
      for (const diffBlock of diffs) {
        for (const dl of diffBlock.split('\n')) {
          lines.push(`    ${dl}`);
        }
      }
    }

    for (const nc of fx.negativeCases ?? []) {
      const ncName = nc.name || 'unnamed-negative';
      const ncUrl = nc.inputUrl || fx.inputUrl;
      const ncFinal = nc.finalUrl || ncUrl;
      const ncStatus = typeof nc.status === 'number' ? nc.status : 200;
      const diffs = [];

      const tNeg0 = performance.now();
      const negRes = evalAdapterFixtureWasm(
        {
          manifestJson,
          url: ncUrl,
          finalUrl: ncFinal,
          status: ncStatus,
          body: nc.payload ?? '',
          mode: fx.mode || 'auto',
          allowPageKeyTwins: fx.allowPageKeyTwins,
        },
        { wasmPath },
      );
      const negMs = performance.now() - tNeg0;

      if (fx.mode === 'twin' && nc.finalUrl && nc.finalUrl !== ncUrl) {
        if (negRes.redirectTrusted !== false) {
          diffs.push(
            computeUnifiedLineDiff(
              `redirectTrusted (${ncFinal}): false`,
              `redirectTrusted (${ncFinal}): ${String(negRes.redirectTrusted)}`,
              { expectedLabel: 'expected negative redirect check', actualLabel: 'actual negative redirect check', useColor },
            ),
          );
        }
      } else if (negRes.extracted) {
        diffs.push(
          computeUnifiedLineDiff(
            'extracted: false (negative case must not extract)',
            `extracted: true\n${String(negRes.doc?.markdown ?? '').slice(0, 400)}`,
            { expectedLabel: `expected negative:${ncName}`, actualLabel: `actual negative:${ncName}`, useColor },
          ),
        );
      }

      if (ncStatus >= 200 && ncStatus < 300 && negRes.contentState === 'active') {
        diffs.push(
          computeUnifiedLineDiff(
            'contentState: non-active (blocked/not_found/empty)',
            `contentState: ${negRes.contentState}`,
            { expectedLabel: `expected contentState (${ncName})`, actualLabel: `actual contentState (${ncName})`, useColor },
          ),
        );
      }

      const negPassed = diffs.length === 0;
      if (!negPassed) allPassed = false;
      caseResults.push({ kind: 'negative', name: ncName, ok: negPassed, ms: negMs });
      lines.push(
        `  ${negPassed ? pal.passBadge : pal.failBadge} negative:${ncName} ${pal.dim(`(${negMs.toFixed(2)} ms)`)}`,
      );
      for (const diffBlock of diffs) {
        for (const dl of diffBlock.split('\n')) {
          lines.push(`    ${dl}`);
        }
      }
    }
  }

  const passedCount = caseResults.filter((c) => c.ok).length;
  const totalEvalMs = caseResults.reduce((acc, c) => acc + c.ms, 0);
  lines.push(
    allPassed
      ? `${pal.green('✔')} All ${passedCount}/${caseResults.length} case(s) passed (YAML: ${compileMs.toFixed(2)} ms, WASM eval: ${totalEvalMs.toFixed(2)} ms)`
      : `${pal.red('✖')} ${caseResults.length - passedCount}/${caseResults.length} case(s) failed (YAML: ${compileMs.toFixed(2)} ms, WASM eval: ${totalEvalMs.toFixed(2)} ms)`,
  );

  return {
    ok: allPassed,
    exitCode: allPassed ? 0 : 1,
    output: `${lines.join('\n')}\n`,
    compileMs,
    totalEvalMs,
    caseResults,
  };
}

function parseCliArgs(argv) {
  let adapterId = null;
  let once = false;
  let forceColor = null;
  let manifestPath = null;
  let repoRoot = defaultRepoRoot;
  const fixturePaths = [];

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      return { help: true };
    }
    if (arg === '--once') {
      once = true;
    } else if (arg === '--no-color') {
      forceColor = false;
    } else if (arg === '--color') {
      forceColor = true;
    } else if (arg === '--manifest' && argv[i + 1]) {
      manifestPath = argv[++i];
    } else if (arg.startsWith('--manifest=')) {
      manifestPath = arg.slice('--manifest='.length);
    } else if (arg === '--fixture' && argv[i + 1]) {
      fixturePaths.push(argv[++i]);
    } else if (arg.startsWith('--fixture=')) {
      fixturePaths.push(arg.slice('--fixture='.length));
    } else if (arg === '--repo-root' && argv[i + 1]) {
      repoRoot = resolve(argv[++i]);
    } else if (arg.startsWith('--repo-root=')) {
      repoRoot = resolve(arg.slice('--repo-root='.length));
    } else if (!arg.startsWith('-') && !adapterId) {
      adapterId = arg.trim();
    }
  }

  const useColor =
    forceColor !== null
      ? forceColor
      : Boolean(process.stdout.isTTY && !process.env.NO_COLOR && process.env.TERM !== 'dumb');

  return {
    help: false,
    adapterId,
    once,
    useColor,
    manifestPath,
    fixturePaths: fixturePaths.length > 0 ? fixturePaths : null,
    repoRoot,
  };
}

const isMainModule =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/dev-adapter.mjs') &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href;

if (isMainModule) {
  const opts = parseCliArgs(process.argv.slice(2));
  if (opts.help || (!opts.adapterId && !opts.manifestPath)) {
    console.log(
      [
        'Usage:',
        '  npm run adapter:dev <adapter-id>                 # Watch YAML manifest + fixture JSON(s) with warm Go WASM',
        '  npm run adapter:dev <adapter-id> -- --once       # Single fast pass (exit 0 on pass, 1 on failure)',
        '  npm run adapter:dev <adapter-id> -- --no-color   # Disable ANSI colors',
        '  npm run adapter:dev -- --manifest <path> --fixture <path> --once',
      ].join('\n'),
    );
    process.exit(opts.help ? 0 : 1);
  }

  const initial = runAdapterDevPass(opts);
  process.stdout.write(initial.output);

  if (opts.once) {
    process.exit(initial.exitCode);
  }

  let resolved;
  try {
    resolved = resolveAdapterFiles(opts.adapterId, {
      repoRoot: opts.repoRoot,
      manifestPath: opts.manifestPath,
      fixturePaths: opts.fixturePaths,
    });
  } catch {
    process.exit(1);
  }

  const pal = makePalette(opts.useColor);
  const watchedDirs = new Map();
  const targetFiles = new Set([
    resolved.manifest.fullPath,
    ...resolved.fixtures.map((f) => f.fullPath),
  ]);

  let debounceTimer = null;
  const triggerReload = (changedName) => {
    if (debounceTimer) clearTimeout(debounceTimer);
    debounceTimer = setTimeout(() => {
      const ts = new Date().toLocaleTimeString();
      process.stdout.write(`\n${pal.dim(`── [${ts}] Change detected (${changedName}) ──────────────────────────`)}\n`);
      const res = runAdapterDevPass(opts);
      process.stdout.write(res.output);
    }, 60);
  };

  for (const fullFile of targetFiles) {
    const parentDir = dirname(fullFile);
    if (!watchedDirs.has(parentDir)) {
      const w = watch(parentDir, (_eventType, filename) => {
        if (!filename) {
          triggerReload(basename(fullFile));
          return;
        }
        const candidate = join(parentDir, String(filename));
        if (targetFiles.has(candidate) || String(filename).endsWith('.yaml') || String(filename).endsWith('.json')) {
          triggerReload(String(filename));
        }
      });
      watchedDirs.set(parentDir, w);
    }
  }

  process.stdout.write(
    `${pal.dim(`Watching ${targetFiles.size} file(s) with warm Go WASM (zero Go rebuilds). Press Ctrl+C to stop.`)}\n`,
  );

  const cleanup = () => {
    if (debounceTimer) clearTimeout(debounceTimer);
    for (const w of watchedDirs.values()) w.close();
    process.exit(0);
  };
  process.on('SIGINT', cleanup);
  process.on('SIGTERM', cleanup);
}
