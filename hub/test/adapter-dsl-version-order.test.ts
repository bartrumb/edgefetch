import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_AGGREGATE_TYPES,
  DSL_V2_CONDITION_OPS,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_SORT_TYPES,
  DSL_V2_STEP_OPS,
  DSL_V2_VERSION_LIMITS,
  validateDslV2Spec,
  validatePaginationV2,
  validateSortKeysV2,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2VersionOrderValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same PRIMITIVES-RFC P9 specs (`sort` keys incl. `type: version`,
// collection `scalarRows`, the `prerelease` condition op, `pagination.totalOnly` and the `max` / `min` steps),
// with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'version_validation_cases.json');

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

test('version-order case table is present and the new keys are registered', () => {
  assert.ok(cases.length >= 25, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_CONDITION_OPS.has('prerelease'));
  assert.ok(DSL_V2_SORT_TYPES.has('version') && DSL_V2_SORT_TYPES.has('semverCore'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('scalarRows'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('reverse') && DSL_V2_SCHEMA_KEYS.collection.has('pinFirst'));
  assert.ok(DSL_V2_SCHEMA_KEYS.sortKey.has('paths') && DSL_V2_SCHEMA_KEYS.sortKey.has('when') && DSL_V2_SCHEMA_KEYS.sortKey.has('order') && DSL_V2_SCHEMA_KEYS.sortKey.has('pattern') && DSL_V2_SCHEMA_KEYS.sortKey.has('plainMaxChars'));
  assert.ok(DSL_V2_SCHEMA_KEYS.pagination.has('totalOnly'));
  // P9 extension (batch 23): `max` / `min` list aggregation with a `type` order.
  assert.ok(DSL_V2_STEP_OPS.has('max') && DSL_V2_STEP_OPS.has('min'));
  assert.ok(DSL_V2_SCHEMA_KEYS.step.has('type'));
  assert.deepEqual([...DSL_V2_AGGREGATE_TYPES], ['str', 'num', 'date', 'version', 'semverCore']);
});

test('version-order limits match the Go constants', () => {
  const src = readFileSync(resolve(dslDir, 'version.go'), 'utf8');
  const goConst = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*(\\d+)`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1]);
  };
  assert.deepEqual(
    { ...DSL_V2_VERSION_LIMITS },
    {
      maxVersionBytes: goConst('MaxVersionBytes'),
      maxVersionSegments: goConst('MaxVersionSegments'),
      maxVersionSegmentBytes: goConst('MaxVersionSegmentBytes'),
      maxVersionTagParts: goConst('MaxVersionTagParts'),
      maxSortKeys: goConst('MaxSortKeys'),
    },
  );
});

for (const tc of cases) {
  test(`version-order validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.endsWith(tc.error as string));
  });
}

test('validateSortKeysV2 and validatePaginationV2 return "" for unused options', () => {
  assert.equal(validateSortKeysV2(undefined), '');
  assert.equal(validateSortKeysV2([{ field: 'v', dir: 'desc', type: 'version' }]), '');
  assert.equal(validatePaginationV2(undefined), '');
  assert.equal(validatePaginationV2({ totalPath: 't' }), '');
});

test('sort keys reject unknown keys at compile time', () => {
  const spec = {
    source: { kind: 'json' },
    collections: { vers: { arrayPath: 'versions', scalarRows: true, sort: [{ field: '_value', type: 'version', nulls: 'last' }] } },
    emit: { titleTemplate: 'T' },
  };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /unknown key "nulls"/);
});
