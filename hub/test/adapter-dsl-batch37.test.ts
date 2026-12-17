import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_LINE_READER_LIMITS,
  DSL_V2_RECORD_OBJECT_LIMITS,
  DSL_V2_RECORD_TYPES,
  DSL_V2_SCALAR_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_STEP_OPS,
  DSL_V2_XML_TREE_LIMITS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'batch37_validation_cases.json');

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

test('batch 37 shared validation case table and bounds match Go constants', () => {
  assert.ok(cases.length >= 24, `expected >= 24 cases, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.unnest.has('includeParent'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('keepLast'));
  assert.ok(DSL_V2_RECORD_TYPES.has('map'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('keyField'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('valuePaths'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('excludeKeys'));
  assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has('mergePaths'));
  assert.ok(DSL_V2_STEP_OPS.has('treeText'));
  assert.ok(DSL_V2_SCHEMA_KEYS.step.has('textKey'));
  assert.ok(DSL_V2_SCHEMA_KEYS.step.has('childrenKey'));
  assert.ok(DSL_V2_SCHEMA_KEYS.xmlTreeSelect.has('ancestorFields'));
  assert.ok(DSL_V2_SCHEMA_KEYS.delimitedSource.has('headerFirstCell'));
  assert.ok(DSL_V2_SCHEMA_KEYS.delimitedSource.has('preambleField'));
  assert.ok(DSL_V2_SCHEMA_KEYS.delimitedSource.has('headerFallbackKeys'));

  const lineSrc = readFileSync(resolve(dslDir, 'line_readers.go'), 'utf8');
  const recSrc = readFileSync(resolve(dslDir, 'records_typed.go'), 'utf8');
  const scalarSrc = readFileSync(resolve(dslDir, 'ops_scalar.go'), 'utf8');
  const xmlSrc = readFileSync(resolve(dslDir, 'xml_tree.go'), 'utf8');
  const goInt = (src: string, name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*([0-9_]+)`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1].replaceAll('_', ''));
  };

  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxMapKeys, goInt(recSrc, 'MaxRecordMapKeys'));
  assert.equal(DSL_V2_RECORD_OBJECT_LIMITS.maxMapExcludeKeys, goInt(recSrc, 'MaxRecordMapExcludeKeys'));
  assert.equal(DSL_V2_SCALAR_LIMITS.treeTextDepth, goInt(scalarSrc, 'MaxTreeTextDepth'));
  assert.equal(DSL_V2_SCALAR_LIMITS.treeTextKeyBytes, goInt(scalarSrc, 'MaxTreeTextKeyBytes'));
  assert.equal(DSL_V2_XML_TREE_LIMITS.maxAncestorFields, goInt(xmlSrc, 'MaxXMLTreeAncestorFields'));
  assert.equal(DSL_V2_LINE_READER_LIMITS.maxDelimitedHeaderFirstCells, goInt(lineSrc, 'MaxDelimitedHeaderFirstCells'));
  assert.equal(DSL_V2_LINE_READER_LIMITS.maxDelimitedHeaderFallbackKeys, goInt(lineSrc, 'MaxDelimitedHeaderFallbackKeys'));
});

for (const tc of cases) {
  test(`batch 37 validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}
