import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_RECORD_TYPES,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'batch42_validation_cases.json');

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

test('batch 42 shared validation case table and schema keys match Go', () => {
  assert.ok(cases.length >= 12, `expected >= 12 cases, got ${cases.length}`);
  assert.ok(DSL_V2_RECORD_TYPES.has('object'));
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlJsObject.has('allowArray'));
  assert.ok(DSL_V2_SCHEMA_KEYS.treeWalk.has('walkArrays'));
});

for (const tc of cases) {
  test(`batch 42 validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}
