import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_HEADING_TEMPLATE_MAX_BYTES,
  DSL_V2_REGEX_FIND_ALL_MAX,
  DSL_V2_REGEX_MODES,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_SMALL_PRIMITIVE_ERRORS,
  DSL_V2_STEP_OPS,
  DSL_V2_URL_SLUG_STOP_WORDS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// PRIMITIVES-RFC P14-P17. The same case table drives TestDSLV2SmallPrimitivesValidation in Go, so the manifest
// compiler and the Go runtime validator accept and reject the same specs, and both messages contain `error`.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'small_primitives_validation_cases.json');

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

test('small-primitives case table and schema keys are present', () => {
  assert.ok(cases.length >= 15, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_REGEX_MODES.has('findAll'));
  assert.ok(DSL_V2_STEP_OPS.has('sanitizeUntrusted'));
  assert.ok(DSL_V2_STEP_OPS.has('urlSlugTitle'));
  for (const k of ['when', 'fallbackFirst']) assert.ok(DSL_V2_SCHEMA_KEYS.preferWhere.has(k), k);
  assert.ok(DSL_V2_SCHEMA_KEYS.unnest.has('keepParent'));
  for (const k of ['dedupe', 'maxMatches']) assert.ok(DSL_V2_SCHEMA_KEYS.step.has(k), k);
  assert.ok(DSL_V2_SCHEMA_KEYS.varSpec.has('caseInsensitive'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('caseInsensitive'));
  assert.ok(DSL_V2_SCHEMA_KEYS.emit.has('headingTemplate'));
});

test('small-primitives messages and bounds match the Go constants', () => {
  const src =
    readFileSync(resolve(dslDir, 'ops_scalar.go'), 'utf8') +
    readFileSync(resolve(dslDir, 'small_primitives.go'), 'utf8') +
    readFileSync(resolve(dslDir, 'url_slug_title.go'), 'utf8') +
    readFileSync(resolve(dslDir, 'prefer_where.go'), 'utf8');
  const goConst = (name: string): string => {
    const m = new RegExp(`\\b${name}\\s*=\\s*"([^"]*)"`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return m[1];
  };
  assert.deepEqual(
    { ...DSL_V2_SMALL_PRIMITIVE_ERRORS },
    {
      findAllLimit: goConst('RegexFindAllErrLimit'),
      findAllMaxMatches: goConst('RegexFindAllErrMaxMatches'),
      findAllCase: goConst('RegexFindAllErrCase'),
      findAllOnly: goConst('RegexFindAllErrOnly'),
      caseInsensitiveVar: goConst('CaseInsensitiveErrVar'),
      caseInsensitiveCollection: goConst('CaseInsensitiveErrCollection'),
      headingTemplateLen: goConst('HeadingTemplateErrLen'),
      omitTruncated: goConst('OmitTruncatedErr'),
      urlSlugTitleValues: goConst('URLSlugTitleErrValues'),
      urlSlugTitleMaxChars: goConst('URLSlugTitleErrMaxChars'),
      preferWhereMatcher: goConst('PreferWhereErrMatcher'),
      preferWhereWhenConflict: goConst('PreferWhereErrWhenConflict'),
      preferWhereFallback: goConst('PreferWhereErrFallback'),
    },
  );
  const stopSrc = readFileSync(resolve(dslDir, 'url_slug_title.go'), 'utf8');
  const stopBlock = /var defaultURLSlugStopWords = \[\]string\{([\s\S]*?)\n\}/.exec(stopSrc);
  assert.ok(stopBlock, 'Go defaultURLSlugStopWords not found');
  const goStops = [...stopBlock[1].matchAll(/"([a-z0-9]+)"/g)].map((m) => m[1]);
  assert.deepEqual([...DSL_V2_URL_SLUG_STOP_WORDS], goStops);
  assert.match(src, new RegExp(`MaxRegexReplacements\\s*=\\s*${DSL_V2_REGEX_FIND_ALL_MAX}\\b`));
  assert.match(src, new RegExp(`MaxHeadingTemplateBytes\\s*=\\s*${DSL_V2_HEADING_TEMPLATE_MAX_BYTES}\\b`));
});

for (const tc of cases) {
  test(`small-primitives validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}

test('caseInsensitive must be a boolean', () => {
  const spec = { source: { kind: 'json' }, vars: { t: { paths: ['a'], caseInsensitive: 'yes' } }, emit: { titleTemplate: '{t}' } };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /caseInsensitive: must be a boolean/);
});
