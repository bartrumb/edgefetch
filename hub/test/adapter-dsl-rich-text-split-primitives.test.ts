import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_MAX_NESTING_DEPTH,
  DSL_V2_MAX_RICH_TEXT_CHARS,
  DSL_V2_MAX_RICH_TEXT_ITEMS,
  DSL_V2_REGEX_SPLIT_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_STEP_OPS,
  DSL_V2_TO_INT_MODES,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// PRIMITIVES-RFC P31-P34 (and the depth-4 fallback / variants nesting rule). The same case table drives
// TestDSLV2RichTextSplitPrimitivesValidation in Go, so the manifest compiler and the Go runtime validator accept and
// reject the same specs, and both messages contain `error`.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const extractDir = resolve(hubRoot, '..', 'internal', 'extract');
const dslDir = resolve(extractDir, 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'rich_text_split_primitives_validation_cases.json');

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

test('rich-text / split primitive case table and schema keys are present', () => {
  assert.ok(cases.length >= 40, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlSelectAll.has('keepEmpty'));
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlFieldRead.has('cssRichText'));
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.cssRichText].sort(), ['maxChars', 'selector']);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.regexSplit].sort(), ['limit', 'pattern', 'template']);
  assert.ok(DSL_V2_SCHEMA_KEYS.varSpec.has('regexSplit'));
  assert.ok(DSL_V2_STEP_OPS.has('toInt'));
  assert.deepEqual([...DSL_V2_TO_INT_MODES].sort(), ['strict', 'truncate']);
});

test('rich-text / split primitive bounds match the Go constants', () => {
  const src = ['rich_text.go', 'regex_split.go', 'ops_scalar.go', 'plain_field.go']
    .map((f) => readFileSync(resolve(dslDir, f), 'utf8'))
    .join('\n');
  const goInt = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*([0-9_]+)(?:\\s*<<\\s*([0-9]+))?`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    const base = Number(m[1].replaceAll('_', ''));
    return m[2] ? base * 2 ** Number(m[2]) : base;
  };
  // MaxRichTextChars = MaxPlainFieldChars.
  assert.equal(DSL_V2_MAX_RICH_TEXT_CHARS, goInt('MaxPlainFieldChars'));
  assert.equal(DSL_V2_MAX_RICH_TEXT_ITEMS, goInt('MaxRichTextItems'));
  assert.equal(DSL_V2_REGEX_SPLIT_LIMITS.maxParts, goInt('MaxRegexSplitParts'));
  assert.equal(DSL_V2_REGEX_SPLIT_LIMITS.maxTemplateBytes, goInt('MaxRegexSplitTemplateBytes'));
  assert.equal(DSL_V2_REGEX_SPLIT_LIMITS.maxPatternBytes, goInt('MaxRegexPatternBytes'));
  // validateDSLV2SpecGo rejects `depth > 4`.
  const runtime = readFileSync(resolve(extractDir, 'dsl_v2_runtime.go'), 'utf8');
  const m = /variant\/fallback nesting exceeds depth (\d+)/.exec(runtime);
  assert.ok(m, 'Go nesting depth message not found');
  assert.equal(DSL_V2_MAX_NESTING_DEPTH, Number(m[1]));
});

for (const tc of cases) {
  test(`rich-text / split primitives validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}

test('cssRichText and regexSplit reject unknown keys', () => {
  const rich = {
    source: { kind: 'html', html: { selectAll: { a: { css: 'p', maxItems: 1, fields: { b: { cssRichText: { maxChars: 5, images: true } } } } } } },
    emit: { titleTemplate: 'T' },
  };
  assert.throws(() => validateDslV2Spec(rich, 't', assertKeys), /unknown key "images"/);
  const split = {
    source: { kind: 'json' },
    vars: { p: { regexSplit: { template: '{s}', pattern: ',', limit: 2, flags: 'g' }, each: { paths: ['_value'] } } },
    emit: { titleTemplate: '{p}' },
  };
  assert.throws(() => validateDslV2Spec(split, 't', assertKeys), /unknown key "flags"/);
});
