import assert from 'node:assert/strict';
import test from 'node:test';
import { checkAdapters, describeHost, parseYaml } from '../scripts/compile-adapters.mjs';

const valid = [
  'id: sample',
  'name: Sample',
  'category: developer',
  'dsl: 2',
  'description: A manifest that only this test uses.',
  'domains:',
  '  - sample.example.com',
  'exampleUrls:',
  '  - https://sample.example.com/items/1',
  'match:',
  '  exactSegments: true',
  '  pathSegments: [items, "1"]',
  'twin:',
  '  fetchUrl: https://sample.example.com/api/items/1.json',
  '  kind: json',
  '  accept: application/json',
  'dslV2:',
  '  source:',
  '    kind: json',
  '  vars:',
  '    slug:',
  '      paths: [slug]',
  '      steps:',
  '        - op: trimPrefix',
  '          prefix: v',
  '  emit:',
  '    titleTemplate: "{slug}"',
].join('\n');

const check = (text: string) => checkAdapters([{ label: 'foo.yaml', path: 'internal/extract/manifests/foo.yaml', text }]);

test('YAML that could mean something else than it seems to is refused, with its place', () => {
  for (const [text, want] of [
    ['a: 1\nb: [1', /^foo\.yaml:2:\d+: YAML syntax error/],
    ['a: 1\na: 2', /^foo\.yaml:2:1: YAML syntax error: .*unique/],
    ['a: &x 1\nb: 2', /^foo\.yaml:1:\d+: YAML anchor \(&x\) is forbidden/],
    ['a: *x', /^foo\.yaml:1:4: /],
    ['a: !!str 1', /^foo\.yaml:1:\d+: explicit YAML tag/],
    ['a:\n  <<: {b: 1}', /^foo\.yaml:2:3: YAML merge key/],
    ['"k\u00e9y": 1', /^foo\.yaml:1:1: non-ASCII YAML key/],
    ['&x a: 1', /^foo\.yaml:1:\d+: YAML anchor or tag on a key/],
  ] as Array<[string, RegExp]>) {
    assert.throws(() => parseYaml(text, 'foo.yaml'), (err: Error) => want.test(err.message), text);
  }
});

test('every value has the place of its key and its own', () => {
  const { manifest, positions } = parseYaml('a: 1\nb:\n  - c: x\n', 'foo.yaml');
  assert.deepEqual(manifest, { a: 1, b: [{ c: 'x' }] });
  assert.deepEqual(positions, { a: [1, 1, 1, 4], b: [2, 1, 3, 3], 'b[0]': [3, 5, 3, 5], 'b[0].c': [3, 5, 3, 8] });
});

test('compile errors name the file, line and column, and suggest the right word', () => {
  check(valid);
  for (const [from, to, want] of [
    ['  fetchUrl:', '  fetch_url:', /foo\.yaml:14:3: unknown or case-mismatched schema key "fetch_url" in twin \(did you mean "fetchUrl"\?\)/],
    ['category: developer', 'category: devloper', /foo\.yaml:3:11: .*invalid category "devloper".*\(did you mean "developer"\?\)/],
    ['op: trimPrefix', 'op: trim_prefix', /foo\.yaml:24:15: .*\(did you mean "trimPrefix"\?\)/],
  ] as Array<[string, string, RegExp]>) {
    assert.throws(() => check(valid.replace(from, to)), want);
  }
});

test('the domain rules describe a host', () => {
  assert.deepEqual(describeHost('docs.example.co.uk'), { registrable: 'example.co.uk', sharedHosting: false, wildcards: [] });
});
