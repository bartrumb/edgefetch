/**
 * The Worker no longer bundles `compiled.json`: openapi, telemetry and declarative routing read the embedded bundle's
 * registry view from the Go engine on first use (`src/manifest-view.ts`). These tests pin that
 *   1. importing the hub (every module every route loads) makes no engine call, so nothing is read at module load;
 *   2. everything derived from the view is identical to what the full `compiled.json` produced before.
 *
 * Only `wasm-bridge.ts` is imported statically; the hub modules are imported dynamically after counting starts, so
 * their module-level code is what the first test measures.
 */
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { countWasmCallsForTests } from '../src/wasm-bridge.ts';

interface FullManifest {
  id: string;
  auth_mode?: string;
  exampleUrls?: string[];
  domains?: string[];
  twin?: { id?: string };
  routes?: Array<{ twin?: { id?: string } }>;
  htmlRoutes?: Array<{ id?: string }>;
  [k: string]: unknown;
}

const fullBundle = JSON.parse(
  readFileSync(resolve('..', 'internal', 'extract', 'manifests', 'compiled.json'), 'utf8'),
) as { version: number; manifests: FullManifest[] };

// Functions cannot be compared by value: record that one is there, and compare its behavior separately.
const stableJson = (v: unknown) => JSON.stringify(v, (_k, val) => (typeof val === 'function' ? '[function]' : val));

test('importing the hub, openapi, telemetry and the adapter registry makes no Go engine call', async () => {
  countWasmCallsForTests(true);
  try {
    await import('../src/index.ts');
    await import('../src/openapi.ts');
    await import('../src/dev-telemetry.ts');
    await import('../src/extractors/registry.ts');
    await import('../src/extractors/declarative.ts');
  } finally {
    const calls = countWasmCallsForTests(false);
    assert.deepEqual(Object.fromEntries(calls), {}, 'module load must not call the engine');
  }
});

test('the registry view is asked for once per isolate and is far smaller than compiled.json', async () => {
  const { getBuiltinManifestRegistryView, resetBuiltinManifestRegistryViewForTests } = await import('../src/manifest-view.ts');
  resetBuiltinManifestRegistryViewForTests();
  countWasmCallsForTests(true);
  const first = getBuiltinManifestRegistryView();
  const second = getBuiltinManifestRegistryView();
  const calls = countWasmCallsForTests(false);
  assert.equal(first, second);
  assert.deepEqual(Object.fromEntries(calls), { manifest_registry_view: 1 });
  assert.equal(first.version, fullBundle.version);
  assert.deepEqual(
    first.manifests.map((m) => m.id),
    fullBundle.manifests.map((m) => m.id),
  );
  const viewBytes = JSON.stringify(first).length;
  const fullBytes = JSON.stringify(fullBundle).length;
  assert.ok(viewBytes * 4 < fullBytes, `view ${viewBytes} B vs compiled.json ${fullBytes} B`);
});

test('declarative routing: adapters built from the view match adapters built from the full compiled.json', async () => {
  const { buildAdapterFromValidatedManifest, getDeclarativeSiteAdapters } = await import('../src/extractors/declarative.ts');
  const fromView = getDeclarativeSiteAdapters();
  const fromFull = fullBundle.manifests.map((m) =>
    buildAdapterFromValidatedManifest(m as unknown as Parameters<typeof buildAdapterFromValidatedManifest>[0], true),
  );
  assert.equal(fromView.length, fromFull.length);
  for (let i = 0; i < fromFull.length; i++) {
    const a = fromView[i]!;
    const b = fromFull[i]!;
    assert.equal(stableJson(a), stableJson(b), `adapter ${b.id} differs`);
    const m = fullBundle.manifests[i]!;
    const probes = [
      ...(m.exampleUrls ?? []),
      ...(m.domains ?? []).filter((d) => !d.includes('*')).flatMap((d) => [`https://${d}/`, `https://${d}/jobs/1`]),
    ];
    for (const raw of probes) {
      let u: URL;
      try {
        u = new URL(raw);
      } catch {
        continue;
      }
      if (b.hasHtmlRouteForUrl) {
        assert.equal(a.hasHtmlRouteForUrl!(u), b.hasHtmlRouteForUrl(u), `${b.id} hasHtmlRouteForUrl(${raw})`);
      }
    }
    for (const raw of m.exampleUrls ?? []) {
      if (!b.resolveTwin) continue;
      let u: URL;
      try {
        u = new URL(raw);
      } catch {
        continue;
      }
      const ctx = { url: u, urlStr: raw, host: u.hostname.toLowerCase(), path: u.pathname, parts: u.pathname.split('/').filter(Boolean) };
      assert.equal(stableJson(a.resolveTwin!(ctx)), stableJson(b.resolveTwin(ctx)), `${b.id} resolveTwin(${raw})`);
    }
  }
  const { listRegisteredAdapters } = await import('../src/extractors/registry.ts');
  const listed = listRegisteredAdapters().filter((e) => fromFull.some((b) => b.id === e.id));
  assert.equal(listed.length, fromFull.length);
});

test('telemetry: the adapter id allowlist matches the one derived from the full compiled.json', async () => {
  const { BUILTIN_NON_MANIFEST_TELEMETRY_ADAPTER_IDS, getKnownTelemetryAdapterIds } = await import('../src/dev-telemetry.ts');
  const manifestIds: string[] = [];
  for (const m of fullBundle.manifests) {
    if (m.id) manifestIds.push(m.id);
    if (m.twin?.id) manifestIds.push(m.twin.id);
    for (const r of m.routes ?? []) if (r.twin?.id) manifestIds.push(r.twin.id);
    for (const hr of m.htmlRoutes ?? []) if (hr.id) manifestIds.push(hr.id);
  }
  // The same union the module-level constant used to build from the bundled compiled.json.
  const expected = new Set([...BUILTIN_NON_MANIFEST_TELEMETRY_ADAPTER_IDS, ...manifestIds]);
  assert.deepEqual([...getKnownTelemetryAdapterIds()].sort(), [...expected].sort());
});

test('openapi: the keyless adapter count matches the full compiled.json', async () => {
  const { getKeylessAdapterCount, buildOpenApiSpec } = await import('../src/openapi.ts');
  const expected = fullBundle.manifests.filter((m) => m.auth_mode !== 'key').length;
  assert.equal(getKeylessAdapterCount(), expected);
  const spec = buildOpenApiSpec({ origin: 'https://edgefetch.dev' }) as { info: { description: string } };
  assert.ok(spec.info.description.includes(`and ${expected} keyless site adapters`));
  // docs/openapi.json byte parity for the whole document is pinned in hub.test.ts.
});
