import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_LINE_READER_LIMITS,
  DSL_V2_PARSE_JSON_FIELDS_LIMITS,
  DSL_V2_RECORD_OBJECT_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'batch36_validation_cases.json');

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

test('batch 36 shared validation case table and bounds match Go constants', () => {
  assert.ok(cases.length >= 20, `expected >= 20 cases, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.jsonSource.has('parseJsonFields'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('tupleRows'));
  assert.ok(DSL_V2_SCHEMA_KEYS.delimitedSource.has('disableQuotes'));
  assert.ok(DSL_V2_SCHEMA_KEYS.delimitedSource.has('skipShortRows'));
  assert.ok(DSL_V2_SCHEMA_KEYS.delimitedSource.has('nullValues'));
  assert.ok(DSL_V2_SCHEMA_KEYS.autoColumns.has('labelField'));
  assert.ok(DSL_V2_SCHEMA_KEYS.autoColumnsRecords.has('keepEmptyValues'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('paths'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('steps'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('unwrapField'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('unlessField'));

  const typesSrc = readFileSync(resolve(dslDir, 'types.go'), 'utf8');
  const lineSrc = readFileSync(resolve(dslDir, 'line_readers.go'), 'utf8');
  const recSrc = readFileSync(resolve(dslDir, 'records_typed.go'), 'utf8');
  const goInt = (src: string, name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*([0-9_]+)`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1].replaceAll('_', ''));
  };

  assert.equal(DSL_V2_PARSE_JSON_FIELDS_LIMITS.maxFields, goInt(typesSrc, 'MaxParseJSONFields'));
  assert.equal(DSL_V2_LINE_READER_LIMITS.maxDelimitedNullValues, goInt(lineSrc, 'MaxDelimitedNullValues'));
  assert.equal(DSL_V2_LINE_READER_LIMITS.maxDelimitedNullValueBytes, goInt(lineSrc, 'MaxDelimitedNullValueBytes'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxPaths, goInt(recSrc, 'MaxRecordTypePaths'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxSteps, goInt(recSrc, 'MaxRecordTypeSteps'));
});

for (const tc of cases) {
  test(`batch 36 validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}
