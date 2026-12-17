import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { DSL_V2_SCHEMA_KEYS, validateDslV2Spec } from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2CollectLinksValidation in Go, so the manifest compiler and the Go
// runtime validator must accept and reject exactly the same `collectLinks` specs.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const casesPath = resolve(hubRoot, '..', 'internal', 'extract', 'dsl', 'testdata', 'collect_links_validation_cases.json');

interface Case {
  name: string;
  valid: boolean;
  spec: Record<string, unknown>;
}

function assertKeys(obj: unknown, allowed: Set<string>, ctxPath: string): void {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return;
  for (const k of Object.keys(obj)) {
    if (!allowed.has(k)) throw new Error(`${ctxPath}: unknown key "${k}"`);
  }
}

const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as Case[];

test('collectLinks case table is present', () => {
  assert.ok(cases.length >= 5, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.varSpec.has('collectLinks'));
});

for (const tc of cases) {
  test(`collectLinks validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
    } else {
      assert.throws(run, /collectLinks/);
    }
  });
}
