import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  DSL_V2_SCHEMA_KEYS,
  DSL_V2_XML_TREE_LIMITS,
  validateDslV2Spec,
  validateXmlTreeV2,
} from '../scripts/adapter-schema-and-docs.mjs';

// The same case table drives TestDSLV2XMLTreeValidation in Go, so the manifest compiler and the Go runtime
// validator must accept and reject exactly the same `source.xml` tree specs, with the same message.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const dslDir = resolve(hubRoot, '..', 'internal', 'extract', 'dsl');
const casesPath = resolve(dslDir, 'testdata', 'xml_tree_validation_cases.json');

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

// Returns the `source.xml` object of a case spec, looking inside the first variant when the spec dispatches.
function xmlOf(spec: Record<string, unknown>): unknown {
  const variants = spec.variants as { extract: Record<string, unknown> }[] | undefined;
  const body = variants?.length ? variants[0].extract : spec;
  return (body.source as Record<string, unknown>).xml;
}

const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as Case[];

test('xml tree case table is present', () => {
  assert.ok(cases.length >= 20, `expected the shared case table, got ${cases.length}`);
  assert.ok(DSL_V2_SCHEMA_KEYS.xmlSource.has('tree'));
  assert.deepEqual(
    [...DSL_V2_SCHEMA_KEYS.xmlTree].sort(),
    ['alwaysArray', 'foldCase', 'keyAttr', 'maxAttrs', 'maxBytes', 'maxDepth', 'maxNodes', 'mixedText', 'namespaces', 'select'],
  );
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.xmlTreeSelect].sort(), ['ancestorFields', 'maxItems', 'tags']);
  assert.deepEqual([...DSL_V2_SCHEMA_KEYS.xmlTreeAncestorField].sort(), ['field', 'tag']);
});

test('xml tree limits match the Go constants', () => {
  const tree = readFileSync(resolve(dslDir, 'xml_tree.go'), 'utf8');
  const types = readFileSync(resolve(dslDir, 'types.go'), 'utf8');
  const frag = readFileSync(resolve(dslDir, 'html_fragments.go'), 'utf8');
  const goConst = (src: string, name: string): number => {
    const m = new RegExp(`\\b${name}\\s*=\\s*(\\d+)\\b`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return Number(m[1]);
  };
  // MaxXMLTreeBytes = MaxJSONBytes (4 MiB), written as a shift.
  assert.match(tree, /\bMaxXMLTreeBytes\s*=\s*MaxJSONBytes\b/);
  assert.match(types, /\bMaxJSONBytes\s*=\s*4\s*<<\s*20\b/);
  assert.deepEqual(
    { ...DSL_V2_XML_TREE_LIMITS },
    {
      maxBytes: 4 * 1024 * 1024,
      maxDepth: goConst(tree, 'MaxXMLTreeDepth'),
      maxNodes: goConst(tree, 'MaxXMLTreeNodes'),
      maxAttrs: goConst(tree, 'MaxXMLTreeAttrs'),
      maxNameLen: goConst(tree, 'MaxXMLTreeNameLen'),
      maxNames: goConst(tree, 'MaxXMLTreeNames'),
      maxNamespaces: goConst(tree, 'MaxXMLTreeNamespaces'),
      maxSelects: goConst(tree, 'MaxXMLTreeSelects'),
      maxAncestorFields: goConst(tree, 'MaxXMLTreeAncestorFields'),
      maxSelectItems: goConst(types, 'MaxXMLItems'),
      maxSepLen: goConst(tree, 'MaxXMLTreeSepLen'),
      maxOutputNameLen: goConst(frag, 'MaxHTMLFragmentNameLen'),
    },
  );
});

for (const tc of cases) {
  test(`xml tree validation: ${tc.name}`, () => {
    const run = () => validateDslV2Spec(structuredClone(tc.spec), 't', assertKeys);
    if (tc.valid) {
      assert.equal(validateXmlTreeV2(structuredClone(xmlOf(tc.spec))), '');
      assert.doesNotThrow(run);
      return;
    }
    assert.ok(tc.error, 'invalid cases carry the expected message');
    assert.equal(validateXmlTreeV2(structuredClone(xmlOf(tc.spec))), tc.error);
    assert.throws(run, (err: Error) => err.message.endsWith(`.${tc.error}`));
  });
}

test('xml tree rejects unknown keys at compile time', () => {
  const spec = (tree: Record<string, unknown>) => ({
    source: { kind: 'xml', xml: { mode: 'tree', tree } },
    emit: { titleTemplate: 'T' },
  });
  assert.throws(() => validateDslV2Spec(spec({ maxDepth: 4, entities: true }), 't', assertKeys), /unknown key "entities"/);
  assert.throws(() => validateDslV2Spec(spec({ select: { recs: { tags: ['a'], limit: 3 } } }), 't', assertKeys), /unknown key "limit"/);
  assert.throws(
    () => validateDslV2Spec({ source: { kind: 'xml', xml: { mode: 'graph' } }, emit: { titleTemplate: 'T' } }, 't', assertKeys),
    /source\.xml\.mode "graph" is invalid/,
  );
});
