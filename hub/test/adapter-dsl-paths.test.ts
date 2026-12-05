import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { isDslV2PathKey, validateDslV2PathExpr, validateDslV2Spec } from '../scripts/adapter-schema-and-docs.mjs';

// PRIMITIVES-RFC P5 path bounds. The same case table drives TestDSLV2PathValidation in Go, so the manifest
// compiler and the Go runtime validator must accept and reject exactly the same specs.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const casesPath = resolve(hubRoot, '..', 'internal', 'extract', 'dsl', 'testdata', 'path_validation_cases.json');

interface Case {
  name: string;
  valid: boolean;
  spec: Record<string, unknown>;
}

function assertKeys(obj: unknown, allowed: Set<string>, ctxPath: string): void {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return;
  for (const k of Object.keys(obj)) {
    if (!allowed.has(k)) throw new Error(`${ctxPath}: unknown key "${k}"`);
  }
}

const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as Case[];

test('path validation case table is present', () => {
  assert.ok(cases.length >= 6, `expected the shared case table, got ${cases.length}`);
});

for (const tc of cases) {
  test(`path validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.doesNotThrow(run);
    } else {
      assert.throws(run, /\[\*\]/);
    }
  });
}

test('path-ish keys match the Go isDSLV2PathField rule', () => {
  for (const k of ['path', 'paths', 'lenOf', 'arrayPath', 'arrayPaths', 'totalPath', 'singleObjectPath']) {
    assert.ok(isDslV2PathKey(k), k);
  }
  for (const k of ['pathEquals', 'template', 'join', 'pathParam', 'keyVar']) {
    assert.ok(!isDslV2PathKey(k), k);
  }
});

test('validateDslV2PathExpr bounds', () => {
  for (const ok of ['', 'a.b', 'a[-1]', '*.data', 'a[*].b[*].c']) {
    assert.doesNotThrow(() => validateDslV2PathExpr(ok, 't'));
  }
  assert.throws(() => validateDslV2PathExpr('a[*].b[*].c[*]', 't'), /fan-outs/);
  assert.throws(() => validateDslV2PathExpr('a[*][*]', 't'), /chains/);
});
