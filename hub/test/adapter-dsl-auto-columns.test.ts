import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_AUTO_COLUMNS_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
  validateSectionAutoColumnsV2,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2AutoColumnsValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same PRIMITIVES-RFC P7 `autoColumns` specs, with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'auto_columns_validation_cases.json');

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

test('autoColumns case table is present', () => {
  assert.ok(cases.length >= 20, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.section.has('autoColumns'));
  assert.ok(DSL_V2_SCHEMA_KEYS.pagination.has('returnedVar'));
});

test('autoColumns limits match the Go constants', () => {
  const src = readFileSync(resolve(dslDir, 'auto_columns.go'), 'utf8');
  const goConst = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*(\\d+)`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1]);
  };
  assert.deepEqual(
    { ...DSL_V2_AUTO_COLUMNS_LIMITS },
    {
      maxCols: goConst('MaxAutoColumns'),
      maxFirstN: goConst('MaxAutoColumnsFirstN'),
      maxListEntries: goConst('MaxAutoColumnsListEntries'),
      maxChars: goConst('MaxAutoColumnsChars'),
      maxRecordFields: goConst('MaxAutoColumnsRecordFields'),
    },
  );
});

for (const tc of cases) {
  test(`autoColumns validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    const sections = (tc.spec.emit as { sections: Record<string, unknown>[] }).sections;
    assert.equal(validateSectionAutoColumnsV2(structuredClone(sections[0])), tc.error);
    assert.throws(run, (err: Error) => err.message.endsWith(`.${tc.error}`));
  });
}

test('autoColumns rejects unknown keys at compile time', () => {
  const spec = (ac: Record<string, unknown>) => ({
    source: { kind: 'json' },
    emit: { titleTemplate: 'T', sections: [{ heading: 'Rows', arrayPath: 'rows', autoColumns: ac }] },
  });
  assert.throws(() => validateDslV2Spec(spec({ from: 'firstRowKeys', sortKeys: true }), 't', assertKeys), /unknown key "sortKeys"/);
  assert.throws(
    () => validateDslV2Spec(spec({ from: 'firstRowKeys', records: { keys: 'row', sort: true } }), 't', assertKeys),
    /unknown key "sort"/,
  );
  assert.throws(
    () => validateDslV2Spec(spec({ from: 'firstRowKeys', fallback: { from: 'labels', labelsPath: 'x' } }), 't', assertKeys),
    /unknown key "labelsPath"/,
  );
});

test('htmlTable minCols and rowHrefField compile-time validation parity', () => {
  const htmlSpec = (tb: Record<string, unknown>) => ({
    source: { kind: 'html', html: { tables: { tbl: tb } } },
    emit: { titleTemplate: 'T' },
  });
  assert.doesNotThrow(() => validateDslV2Spec(htmlSpec({ css: 'table', hasHeader: false, minCols: 2, rowHrefField: '_href' }), 't', assertKeys));
  assert.throws(() => validateDslV2Spec(htmlSpec({ minCols: 33 }), 't', assertKeys), /minCols must be 0\.\.32/);
  assert.throws(() => validateDslV2Spec(htmlSpec({ mode: 'kv', minCols: 2 }), 't', assertKeys), /minCols is not valid with mode "kv"/);
  assert.throws(() => validateDslV2Spec(htmlSpec({ mode: 'kv', rowHrefField: '_href' }), 't', assertKeys), /rowHrefField is not valid with mode "kv"/);
  assert.throws(() => validateDslV2Spec(htmlSpec({ rowHrefField: 'bad-key' }), 't', assertKeys), /rowHrefField must be a 1\.\.64-char ASCII identifier/);
  assert.throws(() => validateDslV2Spec(htmlSpec({ rowHrefField: '__proto__' }), 't', assertKeys), /rowHrefField must be a 1\.\.64-char ASCII identifier/);
});
