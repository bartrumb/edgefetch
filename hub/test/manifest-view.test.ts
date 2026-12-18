/**
 * Importing the hub must not call the Go engine: a Worker pays for that at every cold start. And telemetry may only name
 * adapters that exist, because any other id could name a customer's site.
 *
 * Only `wasm-bridge.ts` is imported statically, so that the first test measures the hub's module-level code.
 */
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { countWasmCallsForTests } from '../src/wasm-bridge.ts';

interface FullManifest {
  id: string;
  twin?: { id?: string };
  routes?: Array<{ twin?: { id?: string } }>;
  htmlRoutes?: Array<{ id?: string }>;
}

const fullBundle = JSON.parse(
  readFileSync(resolve('..', 'internal', 'extract', 'manifests', 'compiled.json'), 'utf8'),
) as { manifests: FullManifest[] };

test('importing the hub, openapi and telemetry makes no Go engine call', async () => {
  countWasmCallsForTests(true);
  try {
    await import('../src/index.ts');
    await import('../src/openapi.ts');
    await import('../src/dev-telemetry.ts');
  } finally {
    const calls = countWasmCallsForTests(false);
    assert.deepEqual(Object.fromEntries(calls), {}, 'module load must not call the engine');
  }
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
  const expected = new Set([...BUILTIN_NON_MANIFEST_TELEMETRY_ADAPTER_IDS, ...manifestIds]);
  assert.deepEqual([...getKnownTelemetryAdapterIds()].sort(), [...expected].sort());
});
