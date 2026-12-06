import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_RECORD_OBJECT_LIMITS,
  DSL_V2_RECORD_TYPES,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// PRIMITIVES-RFC P1 `type: objects`. The same case table drives TestDSLV2RecordObjectsValidation in Go, so the
// manifest compiler and the Go runtime validator accept and reject the same specs, and both messages contain `error`.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'record_objects_validation_cases.json');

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

test('record objects case table, type list and schema keys are present', () => {
  assert.ok(cases.length >= 30, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_RECORD_TYPES.has('objects'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('fields'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('maxItems'));
});

test('record objects type list and bounds match the Go constants', () => {
  const src = readFileSync(resolve(dslDir, 'records_typed.go'), 'utf8');
  const goInt = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*([0-9_]+)`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1].replaceAll('_', ''));
  };
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxFields, goInt('MaxRecordObjectFields'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxDepth, goInt('MaxRecordObjectDepth'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxItems, goInt('MaxRecordArrayItems'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxKeyBytes, goInt('MaxRecordObjectKeyBytes'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxCells, goInt('MaxRecordObjectCells'));
  const m = /var RecordTypes = \[\]string\{([^}]*)\}/.exec(src);
  assert.ok(m, 'Go RecordTypes table not found');
  const goTypes = [...m[1].matchAll(/"([a-z]+)"/g)].map((x) => x[1]);
  assert.deepEqual([...DSL_V2_RECORD_TYPES], goTypes);
});

for (const tc of cases) {
  test(`record objects validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}

test('objects sub-fields reject unknown keys', () => {
  const spec = {
    source: { kind: 'json' },
    emit: {
      titleTemplate: 'T',
      recordTypes: { v: { type: 'objects', path: 'v', fields: { s: { path: 's', css: 'a' } } } },
    },
  };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /unknown key "css"/);
});
