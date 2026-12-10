import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_TREE_TEXT_MODES,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'batch38_validation_cases.json');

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

test('batch 38 shared validation case table and schema keys match Go', () => {
  assert.ok(cases.length >= 26, `expected >= 26 cases, got ${cases.length}`);
  for (const key of ['template', 'defaultEmpty', 'firstOnly', 'whenVar', 'itemVars']) {
    assert.ok(DSL_V2_SCHEMA_KEYS.recordType.has(key), `recordType missing ${key}`);
  }
  assert.ok(DSL_V2_SCHEMA_KEYS.pagination.has('nextCursorVar'));
  assert.ok(DSL_V2_SCHEMA_KEYS.pagination.has('pageInfo'));
  for (const key of ['pageVar', 'limit', 'limitVar', 'nextUrlVar', 'onlyWhenTruncated']) {
    assert.ok(DSL_V2_SCHEMA_KEYS.pagePagination.has(key), `pagePagination missing ${key}`);
  }
  assert.ok(DSL_V2_TREE_TEXT_MODES.has('editorjs'));
});

for (const tc of cases) {
  test(`batch 38 validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}
