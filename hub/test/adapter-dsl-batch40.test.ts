import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_STEP_OPS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'batch40_validation_cases.json');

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

test('batch 40 shared validation case table and schema keys match Go', () => {
  assert.ok(cases.length >= 10, `expected >= 10 cases, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.guard.has('rejectWafProbe'));
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlSelectAll.has('excludeCss'));
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlSelectAll.has('withinCss'));
  assert.ok(DSL_V2_STEP_OPS.has('rejectNegativeTitle'));
  assert.ok(DSL_V2_STEP_OPS.has('cleanCompositeTitle'));
});

for (const tc of cases) {
  test(`batch 40 validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}
