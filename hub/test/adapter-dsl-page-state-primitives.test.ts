import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_EACH_MAX_VARS,
  DSL_V2_MAX_PLAIN_FIELD_CHARS,
  DSL_V2_PATH_TYPES,
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_SCRIPT_STATE_LIMITS,
  DSL_V2_SMALL_PAGE_LIMITS,
  DSL_V2_STEP_OPS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// PRIMITIVES-RFC P25-P30 (and the P20 itemBlockTemplate extension). The same case table drives
// TestDSLV2PageStatePrimitivesValidation in Go, so the manifest compiler and the Go runtime validator accept and
// reject the same specs, and both messages contain `error`.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'page_state_primitives_validation_cases.json');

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

test('page-state primitive case table and schema keys are present', () => {
  assert.ok(cases.length >= 40, `expected the shared case table, got ${cases.length}`);
  for (const k of ['jsonLd', 'jsObjects', 'nuxtData']) assert.ok(DSL_V2_SCHEMA_KEYS.htmlSource.has(k), k);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.htmlJsonLd].sort(), ['exactTypes', 'expandItemLists', 'maxNodes', 'microdata', 'nested', 'resolveRefs', 'scriptContains', 'types']);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.htmlJsObject].sort(), ['allowArray', 'locate', 'maxDepth', 'nextFlight', 'requirePaths']);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.jsObjectLocator].sort(), ['anchor', 'assign', 'attribute', 'jsLiteral', 'maxBytes', 'maxOccurrences', 'scriptTag']);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.htmlNuxtData].sort(), ['maxBytes', 'maxObjects', 'scriptId']);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.htmlParentHeading].sort(), ['headingCss', 'intoField', 'parentCss']);
  assert.ok(DSL_V2_SCHEMA_KEYS.guard.has('fallbackUnlessVars'));
  for (const k of ['eachVars', 'cssHtmlToMdNoImages', 'pathTypes']) assert.ok(DSL_V2_SCHEMA_KEYS.varSpec.has(k), k);
  assert.ok(DSL_V2_SCHEMA_KEYS.step.has('noImages'));
  assert.ok(DSL_V2_STEP_OPS.has('plainField'));
});

test('page-state primitive bounds match the Go constants', () => {
  const src = ['script_state.go', 'plain_field.go', 'path_types.go', 'each.go', 'jsonld_graph.go', 'small_page_guard.go']
    .map((f) => readFileSync(resolve(dslDir, f), 'utf8'))
    .join('\n');
  const goInt = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*([0-9_]+)(?:\\s*<<\\s*([0-9]+))?`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    const base = Number(m[1].replaceAll('_', ''));
    return m[2] ? base * 2 ** Number(m[2]) : base;
  };
  const L = DSL_V2_SCRIPT_STATE_LIMITS;
  assert.equal(L.jsonLdSpecs, goInt('MaxJSONLdSpecs'));
  assert.equal(L.jsonLdTypes, goInt('MaxJSONLdTypes'));
  assert.equal(L.jsonLdNodes, goInt('MaxJSONLdNodes'));
  assert.equal(L.jsonLdTokenChars, goInt('MaxJSONLdTokenChars'));
  assert.equal(L.jsonLdRefPaths, goInt('MaxJSONLdRefPaths'));
  assert.equal(L.jsonLdRefPathSegments, goInt('MaxJSONLdRefPathSegments'));
  assert.equal(L.jsonLdRefPathChars, goInt('MaxJSONLdRefPathChars'));
  assert.equal(DSL_V2_SMALL_PAGE_LIMITS.rules, goInt('MaxSmallPageRules'));
  assert.equal(DSL_V2_SMALL_PAGE_LIMITS.needles, goInt('MaxSmallPageNeedles'));
  assert.equal(DSL_V2_SMALL_PAGE_LIMITS.needleChars, goInt('MaxSmallPageNeedleChars'));
  assert.equal(DSL_V2_SMALL_PAGE_LIMITS.bytes, goInt('MaxSmallPageBytes'));
  assert.equal(L.jsObjectSpecs, goInt('MaxJSObjectSpecs'));
  assert.equal(L.jsObjectLocators, goInt('MaxJSObjectLocators'));
  assert.equal(L.jsObjectAnchorChars, goInt('MaxJSObjectAnchorChars'));
  assert.equal(L.jsObjectBytes, goInt('MaxJSObjectBytes'));
  assert.equal(L.jsObjectDepth, goInt('MaxJSObjectDepth'));
  assert.equal(L.jsObjectOccurrences, goInt('MaxJSObjectOccurrences'));
  assert.equal(L.nuxtDataSpecs, goInt('MaxNuxtDataSpecs'));
  assert.equal(L.nuxtDataObjects, goInt('MaxNuxtDataObjects'));
  assert.equal(DSL_V2_MAX_PLAIN_FIELD_CHARS, goInt('MaxPlainFieldChars'));
  assert.equal(DSL_V2_EACH_MAX_VARS, goInt('MaxEachVars'));
  assert.equal(DSL_V2_PATH_TYPES.length, goInt('MaxPathTypes'));
});

for (const tc of cases) {
  test(`page-state primitives validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}

test('jsObjects locators reject unknown keys', () => {
  const spec = {
    source: { kind: 'html', html: { jsObjects: { s: { locate: [{ anchor: 'x', regex: '.*' }] } } } },
    emit: { titleTemplate: 'T' },
  };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /unknown key "regex"/);
});
