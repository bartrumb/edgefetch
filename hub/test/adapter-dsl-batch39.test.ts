import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_URL_ESCAPE_MODES,
  DSL_V2_URL_QUERY_MODES,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'batch39_validation_cases.json');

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

test('batch 39 shared validation case table and schema keys match Go', () => {
  assert.ok(cases.length >= 26, `expected >= 26 cases, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.guard.has('rejectStrictJsonError'));
  assert.ok(DSL_V2_SCHEMA_KEYS.jsonSource.has('resolveRefs'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('treeWalk'));
  assert.ok(DSL_V2_SCHEMA_KEYS.collection.has('join'));
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlFieldRead.has('dlKv'));
  assert.ok(DSL_V2_SCHEMA_KEYS.htmlFieldRead.has('cssAllAttr'));
  for (const key of ['key', 'ifAbsent', 'publicHttpsImagesOnly']) {
    assert.ok(DSL_V2_SCHEMA_KEYS.step.has(key), `step missing ${key}`);
  }
  for (const mode of ['get', 'set', 'delete']) {
    assert.ok(DSL_V2_URL_QUERY_MODES.has(mode), `urlQuery missing mode ${mode}`);
  }
  assert.ok(DSL_V2_URL_ESCAPE_MODES.has('component'), 'urlEncode/urlDecode missing mode component');
});

for (const tc of cases) {
  test(`batch 39 validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry expected message');
    assert.throws(run, (err: Error) => err.message.includes(tc.error as string));
  });
}
