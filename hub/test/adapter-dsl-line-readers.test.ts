import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_LINE_READER_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_TEXT_MODES,
  validateDslV2Spec,
  validateLineReaderSourceV2,
  validateSectionRecordLimitV2,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2LineReadersValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same PRIMITIVES-RFC P11 line-reader specs, with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'line_readers_validation_cases.json');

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

test('line-reader case table is present', () => {
  assert.ok(cases.length >= 40, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.textSource.has('lines'));
  assert.ok(DSL_V2_SCHEMA_KEYS.section.has('recordLimit'));
  assert.ok(DSL_V2_SCHEMA_KEYS.pagination.has('truncatedVar'));
  assert.ok(DSL_V2_SCHEMA_KEYS.guard.has('rejectAnyProbe'));
  assert.deepEqual([...DSL_V2_TEXT_MODES].sort(), ['code_or_markdown_by_path', 'keyValue', 'lines', 'plain', 'yaml_frontmatter_card']);
});

test('line-reader limits match the Go constants', () => {
  const src = ['types.go', 'line_readers.go'].map((f) => readFileSync(resolve(dslDir, f), 'utf8')).join('\n');
  // Integer constants, optionally written as a shift (`2 << 20`).
  const goConst = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*(\\d+)(?:\\s*<<\\s*(\\d+))?`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1]) * 2 ** Number(m[2] ?? 0);
  };
  assert.deepEqual(
    { ...DSL_V2_LINE_READER_LIMITS },
    {
      maxDelimitedRows: goConst('MaxDelimitedRows'),
      maxDelimitedBytes: goConst('MaxDelimitedBytes'),
      maxDelimitedCols: goConst('MaxDelimitedCols'),
      maxDelimitedSkipRows: goConst('MaxDelimitedSkipRows'),
      maxDelimitedNullValues: goConst('MaxDelimitedNullValues'),
      maxDelimitedNullValueBytes: goConst('MaxDelimitedNullValueBytes'),
      maxDelimitedHeaderFirstCells: goConst('MaxDelimitedHeaderFirstCells'),
      maxDelimitedHeaderFallbackKeys: goConst('MaxDelimitedHeaderFallbackKeys'),
      maxTextLines: goConst('MaxTextLines'),
      maxListEntries: goConst('MaxLineReaderListEntries'),
      maxPrefixBytes: goConst('MaxLineReaderPrefixBytes'),
      maxSkipBlocks: goConst('MaxLineReaderSkipBlocks'),
      maxFields: goConst('MaxLineReaderFields'),
      maxAllowKeys: goConst('MaxLineReaderAllowKeys'),
      maxLineBytes: goConst('MaxLineReaderLineBytes'),
      maxRejectChars: goConst('MaxLineReaderRejectChars'),
      maxSectionRecordLimit: goConst('MaxSectionRecordLimit'),
    },
  );
});

for (const tc of cases) {
  test(`line-reader validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    const emit = tc.spec.emit as { sections?: Record<string, unknown>[] };
    if (tc.error.startsWith('source.')) {
      assert.equal(validateLineReaderSourceV2(structuredClone(tc.spec.source)), tc.error);
    } else {
      assert.equal(validateSectionRecordLimitV2(structuredClone(emit.sections?.[0])), tc.error);
    }
    assert.throws(run, (err: Error) => err.message.endsWith(`.${tc.error}`));
  });
}

test('line readers reject unknown keys at compile time', () => {
  const kv = (lines: Record<string, unknown>) => ({
    source: { kind: 'text', text: { mode: 'keyValue', lines } },
    emit: { titleTemplate: 'T' },
  });
  assert.throws(() => validateDslV2Spec(kv({ sep: '=', trim: true }), 't', assertKeys), /unknown key "trim"/);
  assert.throws(() => validateDslV2Spec(kv({ skipBlocks: [{ start: 'a', stop: 'b' }] }), 't', assertKeys), /unknown key "stop"/);
  assert.throws(
    () => validateDslV2Spec({ source: { kind: 'delimited', delimited: { lazyQuotes: true } }, emit: { titleTemplate: 'T' } }, 't', assertKeys),
    /unknown key "lazyQuotes"/,
  );
  assert.throws(
    () => validateDslV2Spec({ source: { kind: 'delimited', delimited: { where: { var: 'x', op: 'truthy' } } }, emit: { titleTemplate: 'T' } }, 't', assertKeys),
  );
});
