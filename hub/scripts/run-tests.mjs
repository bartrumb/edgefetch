import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, realpathSync, rmSync } from 'node:fs';
import { availableParallelism, tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build, stop as stopEsbuild } from 'esbuild';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { createNodeWasmPlugin, createWorkerdWasmExternalPlugin } from './esbuild-wasm-plugin.mjs';
import { buildWorkerdBundle } from '../test/e2e-wave2/harness.mjs';
import { collectAndPrintCoverage } from './v8-coverage.mjs';
import { printSlowest, runTestFiles } from './run-test-files.mjs';

const args = process.argv.slice(2);
const coverageEnabled = args.includes('--coverage') || process.env.EDGEFETCH_COVERAGE === '1';
const includeSdk = args.includes('--include-sdk');
const wave2Only = args.includes('--wave2-only');
const includeWave2 = wave2Only || args.includes('--wave2') || args.includes('--include-wave2') || process.env.EDGEFETCH_E2E_WAVE2 === '1';
const jsonArg = args.find((a) => a.startsWith('--coverage-json='));
const jsonOutPath = jsonArg ? jsonArg.slice('--coverage-json='.length) : process.env.EDGEFETCH_COVERAGE_JSON || null;
const filterArg = args.find((a) => a.startsWith('--filter='));
const filterSubstr = filterArg ? filterArg.slice('--filter='.length) : null;

function resolveRealPath(p) {
  if (typeof realpathSync.native === 'function') {
    try {
      return realpathSync.native(p);
    } catch {
      return realpathSync(p);
    }
  }
  return realpathSync(p);
}

const scriptsDir = dirname(fileURLToPath(import.meta.url));
execFileSync(process.execPath, [join(scriptsDir, 'compile-manifests.mjs')], { stdio: 'inherit' });
const coreWasmPath = ensureCoreWasmBuilt();
const nodeWasmPlugin = createNodeWasmPlugin({ wasmAbsPath: coreWasmPath });
const workerdWasmPlugin = createWorkerdWasmExternalPlugin();

const dir = resolveRealPath(mkdtempSync(join(tmpdir(), 'edgefetch-hub-test-')));
const workerOutfile = join(dir, 'workerd-entry.mjs');
const e2eTestFile = resolve('test/workerd.e2e.test.mjs');

const textAssetLoaders = { '.sql': 'text', '.yaml': 'text', '.yml': 'text' };
const nodeBanner = {
  js: "import { createRequire as __efCreateRequire } from 'node:module'; const require = __efCreateRequire(import.meta.url);",
};

function buildNodeTestBundle(entryPoint, outfile) {
  return build({
    entryPoints: [entryPoint],
    bundle: true,
    ...(coverageEnabled ? { treeShaking: false } : {}),
    platform: 'node',
    format: 'esm',
    banner: nodeBanner,
    alias: { 'cloudflare:workers': './test/cloudflare-workers-stub.ts' },
    loader: textAssetLoaders,
    plugins: [nodeWasmPlugin],
    sourcemap: coverageEnabled ? 'inline' : false,
    outfile,
  });
}

const suiteSpecs = [
  // Schedule the heaviest compiler/pack suites first so 4-vCPU CI runners never idle 3 cores at the tail of `core suites`.
  ['test/schema-vs-compiler-mutations.test.ts', 'schema-vs-compiler-mutations.test.mjs'],
  ['test/adapter-packs.test.ts', 'adapter-packs.test.mjs'],
  ['test/hub.test.ts', 'hub.test.mjs'],
  ['test/adapters.test.ts', 'adapters.test.mjs'],
  ['test/adapter-dsl-collect-links.test.ts', 'adapter-dsl-collect-links.test.mjs'],
  ['test/adapter-dsl-paths.test.ts', 'adapter-dsl-paths.test.mjs'],
  ['test/adapter-dsl-auto-columns.test.ts', 'adapter-dsl-auto-columns.test.mjs'],
  ['test/adapter-dsl-object-entries.test.ts', 'adapter-dsl-object-entries.test.mjs'],
  ['test/adapter-dsl-line-readers.test.ts', 'adapter-dsl-line-readers.test.mjs'],
  ['test/adapter-dsl-version-order.test.ts', 'adapter-dsl-version-order.test.mjs'],
  ['test/adapter-dsl-html-fragments.test.ts', 'adapter-dsl-html-fragments.test.mjs'],
  ['test/adapter-dsl-xml-tree.test.ts', 'adapter-dsl-xml-tree.test.mjs'],
  ['test/adapter-dsl-never-guard.test.ts', 'adapter-dsl-never-guard.test.mjs'],
  ['test/adapter-shared-route-spec.test.ts', 'adapter-shared-route-spec.test.mjs'],
  ['test/adapter-dsl-small-primitives.test.ts', 'adapter-dsl-small-primitives.test.mjs'],
  ['test/adapter-dsl-listing-primitives.test.ts', 'adapter-dsl-listing-primitives.test.mjs'],
  ['test/agent-advanced.test.ts', 'agent-advanced.test.mjs'],
  ['test/security-audit.test.ts', 'security-audit.test.mjs'],
  ['test/github-auth-multiuser.test.ts', 'github-auth-multiuser.test.mjs'],
  ['test/mcp-federation.test.ts', 'mcp-federation.test.mjs'],
  ['test/sanitizer-extraction.test.ts', 'sanitizer-extraction.test.mjs'],
  ['test/updates-telemetry.test.ts', 'updates-telemetry.test.mjs'],
  ...(existsSync(resolve('test/sdk-ts.test.ts')) ? [['test/sdk-ts.test.ts', 'sdk-ts.test.mjs']] : []),
  ['test/live-mcp-audit.test.ts', 'live-mcp-audit.test.mjs'],
  ['test/artifact-search.test.ts', 'artifact-search.test.mjs'],
  ['test/universal-extraction-scale.test.ts', 'universal-extraction-scale.test.mjs'],
  ['test/tracker-blocking.test.ts', 'tracker-blocking.test.mjs'],
  ['test/auth-mcp-isolation.test.ts', 'auth-mcp-isolation.test.mjs'],
  ['test/telemetry-openapi-traces.test.ts', 'telemetry-openapi-traces.test.mjs'],
  ['test/otel-crawl-problem.test.ts', 'otel-crawl-problem.test.mjs'],
  ['test/wasm-memory-budget.test.ts', 'wasm-memory-budget.test.mjs'],
  ['test/m7-core-regressions.test.ts', 'm7-core-regressions.test.mjs'],
  ['test/schema-software-app-header.test.ts', 'schema-software-app-header.test.mjs'],
  ['test/sweep-fixes.test.ts', 'sweep-fixes.test.mjs'],
  ['test/node-tokens.test.ts', 'node-tokens.test.mjs'],
  ['test/scrape-budget-fidelity.test.ts', 'scrape-budget-fidelity.test.mjs'],
  ['test/scrape-jsonfilter-cache.test.ts', 'scrape-jsonfilter-cache.test.mjs'],
  ['test/catalog-market-currency.test.ts', 'catalog-market-currency.test.mjs'],
  ['test/safe-response-headers.test.ts', 'safe-response-headers.test.mjs'],
  ['test/product-market-currency.test.ts', 'product-market-currency.test.mjs'],
  ['test/node-site-doc.test.ts', 'node-site-doc.test.mjs'],
  ['test/challenge-final.test.ts', 'challenge-final.test.mjs'],
  ['test/twin-not-found.test.ts', 'twin-not-found.test.mjs'],
  ['test/artifact-set.test.ts', 'artifact-set.test.mjs'],
  ['test/adapter-dsl-batch36.test.ts', 'adapter-dsl-batch36.test.mjs'],
  ['test/adapter-dsl-batch37.test.ts', 'adapter-dsl-batch37.test.mjs'],
  ['test/adapter-dsl-batch38.test.ts', 'adapter-dsl-batch38.test.mjs'],
  ['test/adapter-dsl-batch39.test.ts', 'adapter-dsl-batch39.test.mjs'],
  ['test/adapter-dsl-batch40.test.ts', 'adapter-dsl-batch40.test.mjs'],
  ['test/adapter-dsl-batch41.test.ts', 'adapter-dsl-batch41.test.mjs'],
  ['test/adapter-dsl-batch42.test.ts', 'adapter-dsl-batch42.test.mjs'],
  ['test/adapter-dsl-collection-sources.test.ts', 'adapter-dsl-collection-sources.test.mjs'],
  ['test/adapter-dsl-date-layouts.test.ts', 'adapter-dsl-date-layouts.test.mjs'],
  ['test/adapter-dsl-page-state-primitives.test.ts', 'adapter-dsl-page-state-primitives.test.mjs'],
  ['test/adapter-dsl-record-objects.test.ts', 'adapter-dsl-record-objects.test.mjs'],
  ['test/adapter-dsl-rich-text-split-primitives.test.ts', 'adapter-dsl-rich-text-split-primitives.test.mjs'],
  ['test/scrape-chunks-inline-cap.test.ts', 'scrape-chunks-inline-cap.test.mjs'],
  ['test/m2-adapters.test.ts', 'm2-adapters.test.mjs'],
  ['test/m3-adapters.test.ts', 'm3-adapters.test.mjs'],
  ['test/m4-adapters.test.ts', 'm4-adapters.test.mjs'],
  ['test/wave2a-guardrails.test.ts', 'wave2a-guardrails.test.mjs'],
  ['test/wave2a-multipliers.test.ts', 'wave2a-multipliers.test.mjs'],
  ['test/wave2b-commerce.test.ts', 'wave2b-commerce.test.mjs'],
  ['test/wave2b-search-reviews-locators.test.ts', 'wave2b-search-reviews-locators.test.mjs'],
  ['test/wave2b-cycling.test.ts', 'wave2b-cycling.test.mjs'],
  ['test/wave2b-help-centers.test.ts', 'wave2b-help-centers.test.mjs'],
  ['test/wave2b-communities.test.ts', 'wave2b-communities.test.mjs'],
  ['test/wave2b-status-changelog-cms.test.ts', 'wave2b-status-changelog-cms.test.mjs'],
  ['test/wave2c-law.test.ts', 'wave2c-law.test.mjs'],
  ['test/wave2c-money.test.ts', 'wave2c-money.test.mjs'],
  ['test/wave2c-econ.test.ts', 'wave2c-econ.test.mjs'],
  ['test/wave2c-health-transport.test.ts', 'wave2c-health-transport.test.mjs'],
  ['test/wave2c-science.test.ts', 'wave2c-science.test.mjs'],
  ['test/wave2c-ip-archives.test.ts', 'wave2c-ip-archives.test.mjs'],
  ['test/wave2d-retail.test.ts', 'wave2d-retail.test.mjs'],
  ['test/wave2d-media-video.test.ts', 'wave2d-media-video.test.mjs'],
  ['test/wave2d-jobs.test.ts', 'wave2d-jobs.test.mjs'],
  ['test/jobs-coverage.test.ts', 'jobs-coverage.test.mjs'],
  ['test/jobs-company-resolver.test.ts', 'jobs-company-resolver.test.mjs'],
  ['test/jobs-search-backend.test.ts', 'jobs-search-backend.test.mjs'],
  ['test/jobs-fallback-search.test.ts', 'jobs-fallback-search.test.mjs'],
  ['test/jobs-strictpay-unenriched.test.ts', 'jobs-strictpay-unenriched.test.mjs'],
  ['test/wave2d-dev.test.ts', 'wave2d-dev.test.mjs'],
  ['test/wave2d-local.test.ts', 'wave2d-local.test.mjs'],
  ['test/wave2d-sports-misc.test.ts', 'wave2d-sports-misc.test.mjs'],
  ['test/wave3-b1-gov-edu-jobs.test.ts', 'wave3-b1-gov-edu-jobs.test.mjs'],
  ['test/wave3-b2-schema-community-store.test.ts', 'wave3-b2-schema-community-store.test.mjs'],
  ['test/wave3-b3-trade-regulators.test.ts', 'wave3-b3-trade-regulators.test.mjs'],
  ['test/wave3-b4-research-security-dev.test.ts', 'wave3-b4-research-security-dev.test.mjs'],
  ['test/wave3-b5-cycling-resale.test.ts', 'wave3-b5-cycling-resale.test.mjs'],
  ['test/wave3-b6-gtin-media-finance-social.test.ts', 'wave3-b6-gtin-media-finance-social.test.mjs'],
  ['test/mcp-part2-wave2e.test.ts', 'mcp-part2-wave2e.test.mjs'],
  ['test/wave2-visibility-schema-where.test.ts', 'wave2-visibility-schema-where.test.mjs'],
  ['test/wave2-security-fixes.test.ts', 'wave2-security-fixes.test.mjs'],
  ['test/hub-secrets-policy.test.ts', 'hub-secrets-policy.test.mjs'],
  ['test/route-gates.test.ts', 'route-gates.test.mjs'],
  ['test/hub-policy-integration.test.ts', 'hub-policy-integration.test.mjs'],
  ['test/manifest-view.test.ts', 'manifest-view.test.mjs'],
  ['test/admin-robots-bypass.test.ts', 'admin-robots-bypass.test.mjs'],
  ['test/vertical-tools.test.ts', 'vertical-tools.test.mjs'],
  ['test/favicon.test.ts', 'favicon.test.mjs'],
  ['test/adapter-diagnostics.test.ts', 'adapter-diagnostics.test.mjs'],
  ['test/prepare-deploy.test.ts', 'prepare-deploy.test.mjs'],
  ['test/node-relay.test.ts', 'node-relay.test.mjs'],
  ['test/node-page.test.ts', 'node-page.test.mjs'],
  ['test/hub-parity.test.ts', 'hub-parity.test.mjs'],
  ['test/jobs-parity.test.ts', 'jobs-parity.test.mjs'],
  ['test/mcp-schema-parity.test.ts', 'mcp-schema-parity.test.mjs'],
  ['test/mcp-session-redeploy.test.ts', 'mcp-session-redeploy.test.mjs'],
  ['test/adapter-dev.test.ts', 'adapter-dev.test.mjs'],
  ['test/template-prompt-injection-guard.test.ts', 'template-prompt-injection-guard.test.mjs'],
  ['test/part-c-compiler-schema-tooling.test.ts', 'part-c-compiler-schema-tooling.test.mjs'],
  ['test/part-e-fleet-wasm-parity.test.ts', 'part-e-fleet-wasm-parity.test.mjs'],
  ['test/fixture-secret-redactor.test.ts', 'fixture-secret-redactor.test.mjs'],
  ['test/rerank-models-schema.test.ts', 'rerank-models-schema.test.mjs'],
  ['test/superlinear-check.test.ts', 'superlinear-check.test.mjs'],
  ['test/unused-code.test.ts', 'unused-code.test.mjs'],
];

// A suite missing from the list above would silently never run, here or in CI.
const listedEntries = new Set(suiteSpecs.map(([entry]) => entry));
const unlisted = readdirSync('test')
  .filter((name) => name.endsWith('.test.ts') && !listedEntries.has(`test/${name}`))
  .sort();
if (unlisted.length > 0) {
  throw new Error(`test files missing from suiteSpecs in scripts/run-tests.mjs: ${unlisted.join(', ')}`);
}

try {
  // Wave 2 adapter suites run as their own pass after the core suites: run together, the extra parallel CPU load
  // pushed the core files' wall-clock perf budgets (e.g. SEC-AUDIT-5 M4) over on 4-vCPU CI runners. The adapter-dsl
  // suites run there for the same reason (R11-M10's 100ms budget measured 122ms beside them).
  const isAdapterSuite = (outName) =>
    outName.startsWith('wave2') ||
    outName.startsWith('wave3') ||
    outName.startsWith('adapter-dsl-') ||
    outName === 'mcp-part2-wave2e.test.mjs';
  // security-audit and sanitizer-extraction hold unscaled wall-clock budgets and O(N) scaling ratios (SEC-AUDIT-5 M4:
  // 350ms for 40k unclosed tags; R7-PI: 2 MiB within 16x of 256 KiB). Beside the other core files, test-file
  // parallelism on a 4-vCPU runner moved M4's best-of-5 between ~300ms and ~460ms for the same commit and pushed R7-PI
  // to 16.06x on an unchanged scanner, so they run one file at a time in their own pass. Budgets are unchanged.
  // The wave3 b4/b5/b6 adapter suites hold the same kind of unscaled budget (h1+unclosed-div-100k < 75ms): inside the
  // 6-wide adapter pass a runner measured 76.3ms for unchanged code, so they join the one-at-a-time pass too.
  const perfIsolatedOutNames = new Set([
    'security-audit.test.mjs',
    'sanitizer-extraction.test.mjs',
    'm7-core-regressions.test.mjs',
    'wave3-b4-research-security-dev.test.mjs',
    'wave3-b5-cycling-resale.test.mjs',
    'wave3-b6-gtin-media-finance-social.test.mjs',
  ]);
  const isPerfIsolated = (outName) => perfIsolatedOutNames.has(outName);
  const activeSpecs = filterSubstr ? suiteSpecs.filter(([e, o]) => e.includes(filterSubstr) || o.includes(filterSubstr)) : suiteSpecs;
  const nodeTestFiles = wave2Only
    ? []
    : activeSpecs.filter(([, o]) => !isAdapterSuite(o) && !isPerfIsolated(o)).map(([, o]) => join(dir, o));
  const perfIsolatedFiles = wave2Only ? [] : activeSpecs.filter(([, o]) => isPerfIsolated(o)).map(([, o]) => join(dir, o));
  const adapterSuiteFiles = wave2Only
    ? []
    : activeSpecs.filter(([, o]) => isAdapterSuite(o) && !isPerfIsolated(o)).map(([, o]) => join(dir, o));
  const wave2Outfile = join(dir, 'workerd-wave2-entry.mjs');
  const wave2Dir = resolve('test/e2e-wave2');
  const wave2TestFiles =
    includeWave2 && existsSync(wave2Dir)
      ? readdirSync(wave2Dir)
          .filter((name) => name.endsWith('.test.mjs'))
          .sort()
          .map((name) => join(wave2Dir, name))
      : [];

  const buildTasks = [];
  if (!wave2Only) {
    buildTasks.push(
      ...activeSpecs.map(([entry, outName]) => () => buildNodeTestBundle(entry, join(dir, outName))),
      ...(filterSubstr
        ? []
        : [
            () => build({
              entryPoints: ['test/workerd-harness-entry.ts'],
              bundle: true,
              platform: 'neutral',
              mainFields: ['module', 'main'],
              conditions: ['workerd', 'worker', 'browser'],
              format: 'esm',
              loader: textAssetLoaders,
              plugins: [workerdWasmPlugin],
              external: ['cloudflare:workers', 'node:*'],
              outfile: workerOutfile,
            }),
          ]),
    );
  }
  if (wave2TestFiles.length > 0) {
    buildTasks.push(() => buildWorkerdBundle(wave2Outfile));
  }

  // Bounded build concurrency, then stop the esbuild service. Started all at once, the ~88 bundles (each with the hub
  // source, the WASM glue and, under --coverage, inline source maps and no tree shaking) took the esbuild process to
  // ~9 GiB, and it kept ~2.6 GiB for the whole test run. On a 16 GiB CI runner that left ~1.2 GiB free before the
  // first test file started, and the runner was shut down mid-suite ("lost communication").
  const buildQueue = [...buildTasks];
  await Promise.all(
    Array.from({ length: Math.min(4, buildQueue.length) }, async () => {
      while (buildQueue.length > 0) await buildQueue.shift()();
    }),
  );
  await stopEsbuild();

  const covDir = join(dir, 'v8-coverage');
  if (coverageEnabled && !wave2Only) {
    mkdirSync(covDir, { recursive: true });
  }

  const childEnv = {
    ...process.env,
    EDGEFETCH_WORKERD_BUNDLE: workerOutfile,
    EDGEFETCH_WASM_PATH: coreWasmPath,
    EDGEFETCH_HUB_ROOT: resolve('.'),
  };
  if (coverageEnabled && !wave2Only) {
    childEnv.NODE_V8_COVERAGE = covDir;
  }

  const testConcurrency = Math.min(6, availableParallelism());
  // Each file runs in its own `node --test` process under a hard wall-clock limit (see run-test-files.mjs), so a hung
  // file is killed and named instead of running until GitHub loses the runner.
  const fileTimeoutMs = Number(process.env.EDGEFETCH_TEST_FILE_TIMEOUT_MS) || (coverageEnabled ? 12 : 8) * 60_000;
  const fmtLimit = `${fileTimeoutMs / 1000}s`;
  const timings = [];
  const runPass = async (label, files, concurrency, env = childEnv) => {
    if (files.length === 0) return;
    const { failed, killed, leaked } = await runTestFiles({ label, files, concurrency, env, fileTimeoutMs, timings });
    if (leaked.length > 0) {
      console.log(`[test-runner] ${label}: file(s) that left processes running: ${leaked.join(', ')}`);
    }
    if (failed.length > 0 || killed.length > 0) {
      const parts = [];
      if (failed.length > 0) parts.push(`failed: ${failed.join(', ')}`);
      if (killed.length > 0) parts.push(`killed (limit ${fmtLimit} or low memory): ${killed.join(', ')}`);
      throw new Error(`${label}: ${parts.join('; ')}`);
    }
  };
  let testErr = null;
  try {
    if (!wave2Only) {
      await runPass('core suites', nodeTestFiles, testConcurrency);
      await runPass('perf-isolated suites', perfIsolatedFiles, 1);
      if (!filterSubstr) {
        await runPass('workerd e2e', [e2eTestFile], 1);
      }
      await runPass('adapter suites', adapterSuiteFiles, testConcurrency);
    }
    await runPass('e2e-wave2', wave2TestFiles, testConcurrency, { ...childEnv, EDGEFETCH_WORKERD_BUNDLE: wave2Outfile });
  } catch (err) {
    testErr = err;
  }
  printSlowest(timings);

  if (coverageEnabled && !wave2Only) {
    const covStart = Date.now();
    const rssMiB = () => (process.memoryUsage().rss / 1024 ** 2).toFixed(0);
    console.log(`[test-runner] merging V8 coverage (rss ${rssMiB()} MiB)`);
    collectAndPrintCoverage({
      hubRoot: resolve('.'),
      bundles: [...nodeTestFiles, ...perfIsolatedFiles],
      covDir,
      jsonOutPath,
      includeSdk,
    });
    console.log(`[test-runner] V8 coverage merged in ${((Date.now() - covStart) / 1000).toFixed(1)}s (rss ${rssMiB()} MiB)`);
  }

  if (testErr) {
    throw testErr;
  }
} finally {
  rmSync(dir, { recursive: true, force: true });
}
