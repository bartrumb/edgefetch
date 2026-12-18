import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_LINE_READER_LIMITS,
  DSL_V2_PARSE_JSON_FIELDS_LIMITS,
  DSL_V2_RECORD_OBJECT_LIMITS,
  DSL_V2_RECORD_TYPES,
  DSL_V2_SCALAR_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_STEP_OPS,
  DSL_V2_TREE_TEXT_MODES,
  DSL_V2_URL_ESCAPE_MODES,
  DSL_V2_URL_QUERY_MODES,
  DSL_V2_XML_TREE_LIMITS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// The manifest compiler must accept and refuse the same specs as the Go engine. Both read the same case tables; the Go
// side is dsl_v2_batch*_validation_test.go.

const dslDir = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd(), '..', 'internal', 'extract', 'dsl');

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

const tables = readdirSync(resolve(dslDir, 'testdata'))
  .filter((name) => /^batch\d+_validation_cases\.json$/.test(name))
  .map((name) => ({ name, cases: JSON.parse(readFileSync(resolve(dslDir, 'testdata', name), 'utf8')) as Case[] }));

test('the shared case tables are found', () => {
  assert.ok(tables.length >= 7, `found ${tables.length} tables`);
  const total = tables.reduce((n, t) => n + t.cases.length, 0);
  assert.ok(total >= 128, `found ${total} cases`);
});

for (const { name, cases } of tables) {
  for (const tc of cases) {
    test(`${name}: ${tc.name}`, () => {
      const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
      if (tc.valid) {
        assert.doesNotThrow(run);
        return;
      }
      assert.ok(tc.error, 'a refused case names the expected message');
      assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
    });
  }
}

test('the compiler knows the keys and modes the engine reads', () => {
  const keys: Record<string, string[]> = {
    jsonSource: ['parseJsonFields', 'resolveRefs'],
    collection: ['tupleRows', 'keepLast', 'treeWalk', 'join'],
    delimitedSource: [
      'disableQuotes',
      'skipShortRows',
      'nullValues',
      'headerFirstCell',
      'preambleField',
      'headerFallbackKeys',
    ],
    autoColumns: ['labelField'],
    autoColumnsRecords: ['keepEmptyValues'],
    recordType: [
      ...['paths', 'steps', 'unwrapField', 'unlessField', 'keyField', 'valuePaths', 'excludeKeys', 'mergePaths'],
      ...['template', 'defaultEmpty', 'firstOnly', 'whenVar', 'itemVars'],
    ],
    unnest: ['includeParent'],
    step: ['textKey', 'childrenKey', 'key', 'ifAbsent', 'publicHttpsImagesOnly'],
    xmlTreeSelect: ['ancestorFields'],
    pagination: ['nextCursorVar', 'pageInfo'],
    pagePagination: ['pageVar', 'limit', 'limitVar', 'nextUrlVar', 'onlyWhenTruncated'],
    guard: ['rejectStrictJsonError', 'rejectWafProbe'],
    htmlFieldRead: ['dlKv', 'cssAllAttr'],
    htmlSelectAll: ['excludeCss', 'withinCss'],
    htmlTable: ['allTables', 'slidingPairs'],
    htmlJsObject: ['allowArray'],
    treeWalk: ['walkArrays'],
  };
  for (const [object, wanted] of Object.entries(keys)) {
    const known = (DSL_V2_SCHEMA_KEYS as Record<string, Set<string>>)[object];
    for (const key of wanted) assert.ok(known.has(key), `${object} does not know ${key}`);
  }
  for (const type of ['map', 'object']) assert.ok(DSL_V2_RECORD_TYPES.has(type), type);
  for (const op of ['treeText', 'rejectNegativeTitle', 'cleanCompositeTitle']) assert.ok(DSL_V2_STEP_OPS.has(op), op);
  for (const mode of ['get', 'set', 'delete']) assert.ok(DSL_V2_URL_QUERY_MODES.has(mode), mode);
  assert.ok(DSL_V2_TREE_TEXT_MODES.has('editorjs'));
  assert.ok(DSL_V2_URL_ESCAPE_MODES.has('component'));
});

test('the compiler has the same limits as the engine', () => {
  const limits: Array<[file: string, constant: string, value: number]> = [
    ['types.go', 'MaxParseJSONFields', DSL_V2_PARSE_JSON_FIELDS_LIMITS.maxFields],
    ['line_readers.go', 'MaxDelimitedNullValues', DSL_V2_LINE_READER_LIMITS.maxDelimitedNullValues],
    ['line_readers.go', 'MaxDelimitedNullValueBytes', DSL_V2_LINE_READER_LIMITS.maxDelimitedNullValueBytes],
    ['line_readers.go', 'MaxDelimitedHeaderFirstCells', DSL_V2_LINE_READER_LIMITS.maxDelimitedHeaderFirstCells],
    ['line_readers.go', 'MaxDelimitedHeaderFallbackKeys', DSL_V2_LINE_READER_LIMITS.maxDelimitedHeaderFallbackKeys],
    ['records_typed.go', 'MaxRecordTypePaths', DSL_V2_RECORD_OBJECT_LIMITS.maxPaths],
    ['records_typed.go', 'MaxRecordTypeSteps', DSL_V2_RECORD_OBJECT_LIMITS.maxSteps],
    ['records_typed.go', 'MaxRecordMapKeys', DSL_V2_RECORD_OBJECT_LIMITS.maxMapKeys],
    ['records_typed.go', 'MaxRecordMapExcludeKeys', DSL_V2_RECORD_OBJECT_LIMITS.maxMapExcludeKeys],
    ['ops_scalar.go', 'MaxTreeTextDepth', DSL_V2_SCALAR_LIMITS.treeTextDepth],
    ['ops_scalar.go', 'MaxTreeTextKeyBytes', DSL_V2_SCALAR_LIMITS.treeTextKeyBytes],
    ['xml_tree.go', 'MaxXMLTreeAncestorFields', DSL_V2_XML_TREE_LIMITS.maxAncestorFields],
  ];
  for (const [file, constant, value] of limits) {
    const m = new RegExp(`\\b${constant}\\s*=\\s*([0-9_]+)`).exec(readFileSync(resolve(dslDir, file), 'utf8'));
    assert.ok(m, `Go constant ${constant} not found in ${file}`);
    assert.equal(value, Number(m[1].replaceAll('_', '')), constant);
  }
});
