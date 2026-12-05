import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_HTML_FRAGMENT_LIMITS,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
  validateJsonHtmlFragmentsV2,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2HTMLFragmentsValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same `source.json.htmlFragments` specs, with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'html_fragments_validation_cases.json');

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

// Returns the `htmlFragments` list of a case spec, looking inside the first variant when the spec dispatches.
function fragmentsOf(spec: Record<string, unknown>): unknown {
  const variants = spec.variants as { extract: Record<string, unknown> }[] | undefined;
  const body = variants?.length ? variants[0].extract : spec;
  return ((body.source as Record<string, unknown>).json as Record<string, unknown>).htmlFragments;
}

const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as Case[];

test('htmlFragments case table is present', () => {
  assert.ok(cases.length >= 20, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.jsonSource.has('htmlFragments'));
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.htmlFragment].sort(), ['dlKv', 'maxBytes', 'path', 'selectAll', 'tables']);
});

test('htmlFragments limits match the Go constants', () => {
  const frag = readFileSync(resolve(dslDir, 'html_fragments.go'), 'utf8');
  const types = readFileSync(resolve(dslDir, 'types.go'), 'utf8');
  const goConst = (src: string, name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*(\\d+)`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1]);
  };
  // MaxHTMLFragmentBytes = MaxHTMLBytes (2 MiB) and DefaultHTMLFragmentBytes are written as shifts.
  assert.match(frag, /\bMaxHTMLFragmentBytes\s*=\s*MaxHTMLBytes\b/);
  assert.match(types, /\bMaxHTMLBytes\s*=\s*2\s*<<\s*20\b/);
  assert.deepEqual(
    { ...DSL_V2_HTML_FRAGMENT_LIMITS },
    {
      maxFragments: goConst(frag, 'MaxHTMLFragments'),
      maxBytes: 2 * 1024 * 1024,
      maxOutputs: goConst(frag, 'MaxHTMLFragmentOutputs'),
      maxNameLen: goConst(frag, 'MaxHTMLFragmentNameLen'),
      maxPathLen: goConst(frag, 'MaxHTMLFragmentPathLen'),
      maxSelectAllItems: goConst(types, 'MaxSelectAllItems'),
      maxTableRows: goConst(types, 'MaxTableRows'),
      maxTableCols: goConst(types, 'MaxTableCols'),
    },
  );
});

for (const tc of cases) {
  test(`htmlFragments validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.equal(validateJsonHtmlFragmentsV2(structuredClone(fragmentsOf(tc.spec))), '');
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.equal(validateJsonHtmlFragmentsV2(structuredClone(fragmentsOf(tc.spec))), tc.error);
    assert.throws(run, (err: Error) => err.message.endsWith(`.${tc.error}`));
  });
}

test('htmlFragments rejects unknown keys at compile time', () => {
  const spec = (frag: Record<string, unknown>) => ({
    source: { kind: 'json', json: { htmlFragments: [frag] } },
    emit: { titleTemplate: 'T' },
  });
  assert.throws(
    () => validateDslV2Spec(spec({ path: 'html', selector: 'p', selectAll: { x: { css: 'p' } } }), 't', assertKeys),
    /unknown key "selector"/,
  );
  assert.throws(
    () => validateDslV2Spec(spec({ path: 'html', selectAll: { x: { css: 'p', limit: 3 } } }), 't', assertKeys),
    /unknown key "limit"/,
  );
  assert.throws(
    () =>
      validateDslV2Spec(spec({ path: 'html', selectAll: { x: { css: 'p', fields: { t: { cssAttr: { attr: 'href', join: ',' } } } } } }), 't', assertKeys),
    /unknown key "join"/,
  );
  assert.throws(
    () => validateDslV2Spec(spec({ path: 'html', tables: { t: { css: 'table', columns: 3 } } }), 't', assertKeys),
    /unknown key "columns"/,
  );
});
