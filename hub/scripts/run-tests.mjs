import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, realpathSync, rmSync } from 'node:fs';
import { availableParallelism, tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build, stop as stopEsbuild } from 'esbuild';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { createNodeWasmPlugin, createWorkerdWasmExternalPlugin } from './esbuild-wasm-plugin.mjs';
import { buildWorkerdBundle } from '../test/e2e/harness.mjs';
import { collectAndPrintCoverage } from './v8-coverage.mjs';
import { printSlowest, runTestFiles } from './run-test-files.mjs';
import { startTestNode } from './test-node.mjs';

const args = process.argv.slice(2);
const coverageEnabled = args.includes('--coverage') || process.env.EDGEFETCH_COVERAGE === '1';
const includeSdk = args.includes('--include-sdk');
const e2eOnly = args.includes('--e2e-only');
const includeE2e = e2eOnly || args.includes('--include-e2e') || process.env.EDGEFETCH_E2E === '1';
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
    alias: {
      'cloudflare:workers': './test/cloudflare-workers-stub.ts',
      'cloudflare:workflows': './test/cloudflare-workflows-stub.ts',
    },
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
  ['test/schema-software-app-header.test.ts', 'schema-software-app-header.test.mjs'],
  ['test/adapter-source-failures.test.ts', 'adapter-source-failures.test.mjs'],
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
  ['test/adapter-dsl-collection-sources.test.ts', 'adapter-dsl-collection-sources.test.mjs'],
  ['test/adapter-dsl-date-layouts.test.ts', 'adapter-dsl-date-layouts.test.mjs'],
  ['test/adapter-dsl-page-state-primitives.test.ts', 'adapter-dsl-page-state-primitives.test.mjs'],
  ['test/adapter-dsl-record-objects.test.ts', 'adapter-dsl-record-objects.test.mjs'],
  ['test/adapter-dsl-rich-text-split-primitives.test.ts', 'adapter-dsl-rich-text-split-primitives.test.mjs'],
  ['test/scrape-chunks-inline-cap.test.ts', 'scrape-chunks-inline-cap.test.mjs'],
  ['test/jobs-coverage.test.ts', 'jobs-coverage.test.mjs'],
  ['test/jobs-company-resolver.test.ts', 'jobs-company-resolver.test.mjs'],
  ['test/jobs-search-backend.test.ts', 'jobs-search-backend.test.mjs'],
  ['test/jobs-fallback-search.test.ts', 'jobs-fallback-search.test.mjs'],
  ['test/jobs-strictpay-unenriched.test.ts', 'jobs-strictpay-unenriched.test.mjs'],
  ['test/adapter-pipeline.test.ts', 'adapter-pipeline.test.mjs'],
  ['test/keyed-adapters.test.ts', 'keyed-adapters.test.mjs'],
  ['test/mcp-connections.test.ts', 'mcp-connections.test.mjs'],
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
  ['test/adapter-tooling.test.ts', 'adapter-tooling.test.mjs'],
  ['test/fleet-plan-and-site-stats.test.ts', 'fleet-plan-and-site-stats.test.mjs'],
  ['test/fixture-secret-redactor.test.ts', 'fixture-secret-redactor.test.mjs'],
  ['test/rerank-models-schema.test.ts', 'rerank-models-schema.test.mjs'],
  ['test/superlinear-check.test.ts', 'superlinear-check.test.mjs'],
  ['test/adapter-dsl-validation-cases.test.ts', 'adapter-dsl-validation-cases.test.mjs'],
  ['test/adapter-politeness.test.ts', 'adapter-politeness.test.mjs'],
  ['test/adapter-request-forwarding.test.ts', 'adapter-request-forwarding.test.mjs'],
  ['test/compiler-errors-and-schema.test.ts', 'compiler-errors-and-schema.test.mjs'],
  ['test/error-pages-and-budgets.test.ts', 'error-pages-and-budgets.test.mjs'],
  ['test/fetch-decoding-and-retries.test.ts', 'fetch-decoding-and-retries.test.mjs'],
  ['test/fetch-fallbacks.test.ts', 'fetch-fallbacks.test.mjs'],
  ['test/large-adapter-pages.test.ts', 'large-adapter-pages.test.mjs'],
  ['test/markdown-link-injection.test.ts', 'markdown-link-injection.test.mjs'],
  ['test/markup-neutralization.test.ts', 'markup-neutralization.test.mjs'],
  ['test/mcp-community-servers.test.ts', 'mcp-community-servers.test.mjs'],
  ['test/nostr-relay.test.ts', 'nostr-relay.test.mjs'],
  ['test/official-api-keys.test.ts', 'official-api-keys.test.mjs'],
  ['test/official-api-requests.test.ts', 'official-api-requests.test.mjs'],
  ['test/page-companion-fetches.test.ts', 'page-companion-fetches.test.mjs'],
  ['test/page-key-twins.test.ts', 'page-key-twins.test.mjs'],
  ['test/private-data-isolation.test.ts', 'private-data-isolation.test.mjs'],
  ['test/request-guards.test.ts', 'request-guards.test.mjs'],
  ['test/response-privacy-headers.test.ts', 'response-privacy-headers.test.mjs'],
  ['test/scrape-cache-consistency.test.ts', 'scrape-cache-consistency.test.mjs'],
  ['test/scrape-content-fallbacks.test.ts', 'scrape-content-fallbacks.test.mjs'],
  ['test/session-cookie-rejection.test.ts', 'session-cookie-rejection.test.mjs'],
  ['test/store-companion-fetches.test.ts', 'store-companion-fetches.test.mjs'],
  ['test/structured-content-precedence.test.ts', 'structured-content-precedence.test.mjs'],
  ['test/twin-redirect-trust.test.ts', 'twin-redirect-trust.test.mjs'],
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

let testNode;
try {
  testNode = await startTestNode(dir);
  // The adapter suites are CPU-heavy, so they run as their own pass after the core suites: run together, the extra load
  // pushed the core files' wall-clock budgets over on 4-vCPU CI runners, and theirs (a 100ms budget measured 122ms).
  const adapterSuiteOutNames = new Set([
    'adapter-pipeline.test.mjs',
    'keyed-adapters.test.mjs',
    'mcp-community-servers.test.mjs',
    'mcp-connections.test.mjs',
    'official-api-requests.test.mjs',
    'page-key-twins.test.mjs',
  ]);
  const isAdapterSuite = (outName) => outName.startsWith('adapter-dsl-') || adapterSuiteOutNames.has(outName);
  // These hold unscaled wall-clock budgets and O(N) scaling ratios (350ms for 40k unclosed tags; 2 MiB within 16x of
  // 256 KiB; 100k unclosed divs < 75ms). Beside other files, test-file parallelism on a 4-vCPU runner moved the first
  // between ~300ms and ~460ms for the same commit, and the last to 76.3ms for unchanged code, so they run one file at
  // a time in their own pass. Budgets are unchanged.
  const perfIsolatedOutNames = new Set([
    'security-audit.test.mjs',
    'sanitizer-extraction.test.mjs',
    'large-adapter-pages.test.mjs',
    'official-api-keys.test.mjs',
    'twin-redirect-trust.test.mjs',
  ]);
  const isPerfIsolated = (outName) => perfIsolatedOutNames.has(outName);
  const activeSpecs = filterSubstr ? suiteSpecs.filter(([e, o]) => e.includes(filterSubstr) || o.includes(filterSubstr)) : suiteSpecs;
  const nodeTestFiles = e2eOnly
    ? []
    : activeSpecs.filter(([, o]) => !isAdapterSuite(o) && !isPerfIsolated(o)).map(([, o]) => join(dir, o));
  const perfIsolatedFiles = e2eOnly ? [] : activeSpecs.filter(([, o]) => isPerfIsolated(o)).map(([, o]) => join(dir, o));
  const adapterSuiteFiles = e2eOnly
    ? []
    : activeSpecs.filter(([, o]) => isAdapterSuite(o) && !isPerfIsolated(o)).map(([, o]) => join(dir, o));
  const e2eOutfile = join(dir, 'workerd-e2e-entry.mjs');
  const e2eDir = resolve('test/e2e');
  const e2eTestFiles =
    includeE2e && existsSync(e2eDir)
      ? readdirSync(e2eDir)
          .filter((name) => name.endsWith('.test.mjs'))
          .sort()
          .map((name) => join(e2eDir, name))
      : [];

  const buildTasks = [];
  if (!e2eOnly) {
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
              external: ['cloudflare:workers', 'cloudflare:workflows', 'node:*'],
              outfile: workerOutfile,
            }),
          ]),
    );
  }
  if (e2eTestFiles.length > 0) {
    buildTasks.push(() => buildWorkerdBundle(e2eOutfile));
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
  if (coverageEnabled && !e2eOnly) {
    mkdirSync(covDir, { recursive: true });
  }

  const childEnv = {
    ...process.env,
    EDGEFETCH_WORKERD_BUNDLE: workerOutfile,
    EDGEFETCH_WASM_PATH: coreWasmPath,
    EDGEFETCH_HUB_ROOT: resolve('.'),
    EDGEFETCH_TEST_NODE_URL: testNode.url,
  };
  if (coverageEnabled && !e2eOnly) {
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
    if (!e2eOnly) {
      await runPass('core suites', nodeTestFiles, testConcurrency);
      await runPass('perf-isolated suites', perfIsolatedFiles, 1);
      if (!filterSubstr) {
        await runPass('workerd e2e', [e2eTestFile], 1);
      }
      await runPass('adapter suites', adapterSuiteFiles, testConcurrency);
    }
    await runPass('e2e', e2eTestFiles, testConcurrency, { ...childEnv, EDGEFETCH_WORKERD_BUNDLE: e2eOutfile });
  } catch (err) {
    testErr = err;
  }
  printSlowest(timings);

  if (coverageEnabled && !e2eOnly) {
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
  testNode?.stop();
  rmSync(dir, { recursive: true, force: true });
}
