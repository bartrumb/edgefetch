import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_FIND_ARRAY_LIMITS,
  DSL_V2_LISTING_PRIMITIVE_ERRORS,
  DSL_V2_ROW_NUMBER_VAR_MAX_LEN,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// PRIMITIVES-RFC P19-P22. The same case table drives TestDSLV2ListingPrimitivesValidation in Go, so the manifest
// compiler and the Go runtime validator accept and reject the same specs, and both messages contain `error`.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'listing_primitives_validation_cases.json');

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

test('listing-primitives case table and schema keys are present', () => {
  assert.ok(cases.length >= 15, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.condition.has('caseInsensitive'));
  assert.ok(DSL_V2_SCHEMA_KEYS.section.has('limitAfterRequire'));
  assert.ok(DSL_V2_SCHEMA_KEYS.section.has('rowNumberVar'));
  assert.ok(DSL_V2_SCHEMA_KEYS.section.has('limitVar'));
  assert.ok(DSL_V2_SCHEMA_KEYS.section.has('listStyle'));
  assert.ok(DSL_V2_SCHEMA_KEYS.pagination.has('pageSize'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('findArray'));
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.findArray].sort(), ['descend', 'itemKeys', 'keys', 'maxDepth']);
});

test('listing-primitives messages and bounds match the Go constants', () => {
  const src = readFileSync(resolve(dslDir, 'listing_primitives.go'), 'utf8') + readFileSync(resolve(dslDir, 'find_array.go'), 'utf8');
  const goConst = (name: string): string => {
    const m = new RegExp(`\\b${name}\\s*=\\s*"([^"]*)"`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return m[1];
  };
  assert.deepEqual(
    { ...DSL_V2_LISTING_PRIMITIVE_ERRORS },
    {
      conditionCaseInsensitive: goConst('ConditionCaseInsensitiveErr'),
      limitAfterRequire: goConst('LimitAfterRequireErr'),
      pageSizeRange: goConst('PageSizeErrRange'),
      pageSizeCombo: goConst('PageSizeErrCombo'),
      findArrayKeys: goConst('FindArrayErrKeys'),
      findArrayTooMany: goConst('FindArrayErrTooMany'),
      findArrayKey: goConst('FindArrayErrKey'),
      findArrayDepth: goConst('FindArrayErrDepth'),
      findArraySource: goConst('FindArrayErrSource'),
      rowNumberVarName: goConst('RowNumberVarErrName'),
      rowNumberVarRender: goConst('RowNumberVarErrRender'),
      limitVarName: goConst('LimitVarErrName'),
      limitVarCombo: goConst('LimitVarErrCombo'),
      listStyleValue: goConst('ListStyleErrValue'),
      listStyleItemTemplate: goConst('ListStyleErrItemTemplate'),
    },
  );
  assert.match(src, new RegExp(`MaxFindArrayDepth\\s*=\\s*${DSL_V2_FIND_ARRAY_LIMITS.maxDepth}\\b`));
  assert.match(src, new RegExp(`MaxFindArrayKeys\\s*=\\s*${DSL_V2_FIND_ARRAY_LIMITS.maxKeys}\\b`));
  assert.match(src, new RegExp(`MaxRowNumberVarLen\\s*=\\s*${DSL_V2_ROW_NUMBER_VAR_MAX_LEN}\\b`));
});

for (const tc of cases) {
  test(`listing-primitives validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}

test('findArray rejects unknown keys', () => {
  const spec = {
    source: { kind: 'json' },
    collections: { rows: { findArray: { keys: ['jobs'], itemKeys: ['title'], depth: 3 } } },
    emit: { titleTemplate: 'Jobs' },
  };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /findArray: unknown key "depth"/);
});
