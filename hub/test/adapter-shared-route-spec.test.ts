import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import {
  htmlRouteInheritsSharedDslV2,
  manifestSharesRouteDslV2,
  parseAndValidateManifestYaml,
  routeInheritsSharedDslV2,
  SHARED_ROUTE_DSLV2_ERRORS,
} from '../scripts/compile-manifests.mjs';

// Shared route spec (PRIMITIVES-RFC P35). The same case table drives TestSharedRouteSpecValidationCases in Go, so
// the manifest compiler and the Go validator accept and reject exactly the same manifests, with the same message,
// and agree on which routes inherit the manifest's top-level dslV2.
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const repoRoot = resolve(hubRoot, '..');
const extractDir = resolve(repoRoot, 'internal', 'extract');
const casesPath = resolve(extractDir, 'testdata', 'shared_route_spec_validation_cases.json');

interface Case {
  name: string;
  valid: boolean;
  error?: string;
  inherited?: number[];
  inheritedHtml?: number[];
  manifest: Record<string, any>;
}

const cases = JSON.parse(readFileSync(casesPath, 'utf8')) as Case[];

test('shared route spec case table is present', () => {
  assert.ok(cases.length >= 7, `expected the shared case table, got ${cases.length}`);
});

test('shared route spec messages match the Go constants', () => {
  const src = readFileSync(resolve(extractDir, 'shared_route_spec.go'), 'utf8');
  const goConst = (name: string): string => {
    const m = new RegExp(`\\b${name}\\s*=\\s*"([^"]*)"`).exec(src);
    assert.ok(m, `Go constant ${name} not found`);
    return m[1];
  };
  assert.deepEqual(
    { ...SHARED_ROUTE_DSLV2_ERRORS },
    { needsDsl2: goConst('SharedRouteDSLV2ErrNeedsDSL2'), unused: goConst('SharedRouteDSLV2ErrUnused') },
  );
});

for (const tc of cases) {
  test(`shared route spec validation: ${tc.name}`, () => {
    // A JSON document is YAML 1.2, so the compiler parses the case exactly as it parses an adapter.yaml.
    const run = () => parseAndValidateManifestYaml(JSON.stringify(tc.manifest), 'case.yaml', { layout: 'legacy', repoRoot });
    if (!tc.valid) {
      assert.ok(tc.error, 'invalid cases carry the expected message');
      assert.throws(run, (err: Error) => err.message.endsWith(`: ${tc.error}`));
      return;
    }
    const { obj } = run();
    const inherited = manifestSharesRouteDslV2(obj)
      ? ((obj.routes ?? []) as unknown[]).flatMap((r, i) => (routeInheritsSharedDslV2(r) ? [i] : []))
      : [];
    const inheritedHtml = manifestSharesRouteDslV2(obj)
      ? ((obj.htmlRoutes ?? []) as unknown[]).flatMap((hr, i) => (htmlRouteInheritsSharedDslV2(hr) ? [i] : []))
      : [];
    assert.deepEqual(inherited, tc.inherited ?? []);
    assert.deepEqual(inheritedHtml, tc.inheritedHtml ?? []);
  });
}

test('a route without extract, dslV2 or uses still needs a shared spec', () => {
  const m = structuredClone(cases[0].manifest);
  delete m.dslV2;
  assert.throws(
    () => parseAndValidateManifestYaml(JSON.stringify(m), 'case.yaml', { layout: 'legacy', repoRoot }),
    /routes\[0\]: must specify one of extract, dslV2, or uses/,
  );
});

test('an inheriting route cannot carry params or a justification', () => {
  const m = structuredClone(cases[0].manifest);
  m.routes[1].params = { a: 'b' };
  assert.throws(
    () => parseAndValidateManifestYaml(JSON.stringify(m), 'case.yaml', { layout: 'legacy', repoRoot }),
    /routes\[1\]: params\/justification require uses/,
  );
});
