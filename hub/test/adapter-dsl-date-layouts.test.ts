import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_DATE_LAYOUTS,
  DSL_V2_MAX_DATE_LAYOUTS,
  DSL_V2_SCHEMA_KEYS,
  validateDateFormatV2,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// DSL v2 batch 16 `formatDate` layout table and range bounds. The same case table drives
// TestDSLV2DateLayoutsValidation in Go, so the manifest compiler and the Go runtime validator accept and reject the
// same specs, and both messages contain `error`.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'date_layouts_validation_cases.json');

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

test('date layout case table and schema keys are present', () => {
  assert.ok(cases.length >= 20, `expected the shared case table, got ${cases.length}`);
  for (const k of ['inputLayouts', 'output', 'epochUnit', 'onInvalid', 'layouts', 'min', 'max']) {
    assert.ok(DSL_V2_SCHEMA_KEYS.dateFormat.has(k), `dateFormat key ${k}`);
  }
});

test('date layout names and bounds match the Go table', () => {
  const src = readFileSync(resolve(dslDir, 'date_layouts.go'), 'utf8');
  const table = /var DateLayoutTable = \[\]DateLayout\{([\s\S]*?)\n\}/.exec(src);
  assert.ok(table, 'Go DateLayoutTable not found');
  const goNames = [...table[1].matchAll(/Name:\s*"([A-Za-z0-9]+)"/g)].map((m) => m[1]);
  assert.deepEqual([...DSL_V2_DATE_LAYOUTS], goNames);
  const max = /\bMaxDateLayouts\s*=\s*(\d+)/.exec(src);
  assert.ok(max, 'Go MaxDateLayouts not found');
  assert.equal(DSL_V2_MAX_DATE_LAYOUTS, Number(max[1]));
});

for (const tc of cases) {
  test(`date layouts validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}

test('date options reject unknown keys and non-list layouts', () => {
  const spec = {
    source: { kind: 'json' },
    vars: { d: { paths: ['t'], steps: [{ op: 'formatDate', date: { layouts: ['epoch'], timezone: 'UTC' } }] } },
    emit: { titleTemplate: '{d}' },
  };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /unknown key "timezone"/);
  assert.equal(validateDateFormatV2({ layouts: 'epoch' }), 'date.layouts must be a list');
});
