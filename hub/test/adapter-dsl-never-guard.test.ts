import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_NEVER_GUARD_ERRORS,
  DSL_V2_SCHEMA_KEYS,
  validateDslV2Spec,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2NeverGuardValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same `guard: { never: true }` specs, with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'never_guard_validation_cases.json');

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

test('never-guard case table is present', () => {
  assert.ok(cases.length >= 15, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.guard.has('never'));
});

test('never-guard messages match the Go constants', () => {
  const src = readFileSync(resolve(dslDir, 'never_guard.go'), 'utf8');
  const goConst = (name: string): string => {
    const m = new RegExp(`\\b${name}\\s*=\\s*"([^"]*)"`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return m[1];
  };
  assert.deepEqual(
    { ...DSL_V2_NEVER_GUARD_ERRORS },
    {
      otherKeys: goConst('NeverGuardErrOtherKeys'),
      branches: goConst('NeverGuardErrBranches'),
      defaults: goConst('NeverGuardErrDefaults'),
    },
  );
});

for (const tc of cases) {
  test(`never-guard validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.throws(run, (err: Error) => err.message.endsWith(`.${tc.error}`));
  });
}

test('guard.never must be a boolean', () => {
  const spec = { guard: { never: 'yes' }, source: { kind: 'html' }, emit: { titleTemplate: '' } };
  assert.throws(() => validateDslV2Spec(spec, 't', assertKeys), /t\.guard\.never: must be a boolean/);
});
