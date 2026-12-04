import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_COLLECTION_LIMITS,
  dslV2CollectionDependencies,
  validateCollectionsV2,
  validateSectionEmptyRecordV2,
} from '../scripts/adapter-schema-and-docs.mjs';

// P6 collection sources: the hub compiler and Go (`dsl.ValidateCollections` / `dsl.ValidateSectionEmptyRecord`)
// read the same case table, so a spec that compiles is a spec the Go runtime accepts, with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const repoRoot = resolve(hubRoot, '..');
const casesPath = join(repoRoot, 'internal', 'extract', 'dsl', 'testdata', 'collection_validation_cases.json');
const goTypesPath = join(repoRoot, 'internal', 'extract', 'dsl', 'types.go');

type CollectionCase = { name: string; collections: Record<string, unknown>; want: string };
type SectionCase = { name: string; section: Record<string, unknown>; want: string };
const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as { collections: CollectionCase[]; sections: SectionCase[] };

test('P6: validateCollectionsV2 matches the shared Go case table', () => {
  assert.ok(cases.collections.length >= 10);
  for (const c of cases.collections) {
    assert.equal(validateCollectionsV2(c.collections), c.want, c.name);
  }
});

test('P6: validateSectionEmptyRecordV2 matches the shared Go case table', () => {
  assert.ok(cases.sections.length >= 4);
  for (const c of cases.sections) {
    assert.equal(validateSectionEmptyRecordV2(c.section), c.want, c.name);
  }
});

test('P6: collection dependencies cover concat and arrayPath(s) first segments', () => {
  const cols = {
    a: { arrayPath: 'x' },
    b: { arrayPaths: ['a.rows', 'response.items'] },
    c: { arrayPath: 'b', concat: ['a'] },
  };
  assert.deepEqual(dslV2CollectionDependencies('a', cols), []);
  assert.deepEqual(dslV2CollectionDependencies('b', cols), ['a']);
  assert.deepEqual(dslV2CollectionDependencies('c', cols), ['a', 'b']);
});

test('P6: DSL_V2_COLLECTION_LIMITS agree with the Go constants in dsl/types.go', () => {
  const src = readFileSync(goTypesPath, 'utf8');
  const goConst = (name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*(\\d+)`).exec(src);
    assert.ok(m, `missing Go constant ${name}`);
    return Number(m[1]);
  };
  assert.equal(DSL_V2_COLLECTION_LIMITS.maxArrayPaths, goConst('MaxCollectionArrayPaths'));
  assert.equal(DSL_V2_COLLECTION_LIMITS.maxUnnestStages, goConst('MaxUnnestStages'));
  assert.equal(DSL_V2_COLLECTION_LIMITS.maxUnnestParentFields, goConst('MaxUnnestParentFields'));
  assert.equal(DSL_V2_COLLECTION_LIMITS.maxConcatSources, goConst('MaxConcatSources'));
  assert.equal(DSL_V2_COLLECTION_LIMITS.maxEmptyRecordFields, goConst('MaxEmptyRecordFields'));
});
