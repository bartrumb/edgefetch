import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_OBJECT_ENTRIES_VALUE_FIELD_MAX,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2ObjectEntriesValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same PRIMITIVES-RFC P24 `objectEntries.valueField` specs.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'object_entries_validation_cases.json');

interface Case {
  name: string;
  valid: boolean;
  error?: string;
  spec: Record<string, unknown>;
}

function assertKeys(obj: unknown, allowed: Set<string>, ctxPath: string): void {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return;
  for (const k of Object.keys(obj)) {
    if (!allowed.has(k)) throw new Error(`${ctxPath}: unknown key "${k}"`);
  }
}

const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as Case[];

test('objectEntries case table is present and the cap matches Go', () => {
  assert.ok(cases.length >= 8, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.objectEntries.has('valueField'));
  const src = readFileSync(resolve(dslDir, 'object_entries.go'), 'utf8');
  const m = /\bMaxObjectEntriesValueField\s*=\s*(\d+)/.exec(src);
  assert.ok(m, 'Go constant MaxObjectEntriesValueField not found');
  assert.equal(DSL_V2_OBJECT_ENTRIES_VALUE_FIELD_MAX, Number(m[1]));
});

for (const tc of cases) {
  test(`objectEntries validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.endsWith(`.${tc.error}`));
  });
}
