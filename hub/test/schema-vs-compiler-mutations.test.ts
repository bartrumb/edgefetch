import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import test from 'node:test';
import { parse, stringify } from 'yaml';
import { discoverManifestFiles } from '../scripts/adapter-schema-and-docs.mjs';
import { getCanonicalAdapterSchemaJson, parseAndValidateManifestYaml } from '../scripts/compile-manifests.mjs';
import { validateAgainstJsonSchema } from './helpers/json-schema-2020.ts';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || process.cwd());
const repoRoot = resolve(hubRoot, '..');

interface MutationSpec {
  name: string;
  mutate: (doc: Record<string, any>) => Record<string, any>;
}

function makeCleanTwinRouteWithUses(usesValue: string, justification?: string): Record<string, any> {
  const route: Record<string, any> = {
    match: { pathPrefix: '/items/' },
    twin: {
      fetchUrl: '{requestUrl}',
      kind: 'json',
      accept: 'application/json',
    },
    uses: usesValue,
  };
  if (justification !== undefined) {
    route.justification = justification;
  }
  return route;
}

const TEN_MUTATIONS: readonly MutationSpec[] = [
  {
    name: '1_unknown_top_key',
    mutate: (doc) => ({ ...doc, unknownExtraTopKey: true }),
  },
  {
    name: '2_unknown_nested_key',
    mutate: (doc) => {
      const clone = structuredClone(doc);
      if (Array.isArray(clone.routes) && clone.routes.length > 0 && clone.routes[0].match) {
        clone.routes[0].match.unknownMatchField = 'bad';
      } else if (clone.match && typeof clone.match === 'object') {
        clone.match.unknownMatchField = 'bad';
      } else if (Array.isArray(clone.htmlRoutes) && clone.htmlRoutes.length > 0 && clone.htmlRoutes[0].match) {
        clone.htmlRoutes[0].match.unknownMatchField = 'bad';
      } else {
        clone.detect_only = { ...(clone.detect_only ?? {}), unknownDetectField: 'bad' };
      }
      return clone;
    },
  },
  {
    name: '3_wrong_type_domains',
    mutate: (doc) => ({ ...doc, domains: 'example.com' }),
  },
  {
    name: '4_wrong_type_min_interval_ms',
    mutate: (doc) => ({ ...doc, min_interval_ms: '1000' }),
  },
  {
    name: '5_missing_required_id',
    mutate: (doc) => {
      const clone = structuredClone(doc);
      delete clone.id;
      return clone;
    },
  },
  {
    name: '6_missing_required_domains',
    mutate: (doc) => {
      const clone = structuredClone(doc);
      delete clone.domains;
      return clone;
    },
  },
  {
    name: '7_invalid_category_enum',
    mutate: (doc) => ({ ...doc, category: 'invalid-category-name' }),
  },
  {
    name: '8_bad_uses_syntax',
    mutate: (doc) => {
      const clone = structuredClone(doc);
      delete clone.match;
      delete clone.twin;
      delete clone.extract;
      delete clone.dslV2;
      delete clone.uses;
      delete clone.justification;
      clone.routes = [makeCleanTwinRouteWithUses('bad_target_no_namespace')];
      return clone;
    },
  },
  {
    name: '9_bad_uses_unknown_legacy_mode',
    mutate: (doc) => {
      const clone = structuredClone(doc);
      delete clone.match;
      delete clone.twin;
      delete clone.extract;
      delete clone.dslV2;
      delete clone.uses;
      delete clone.justification;
      clone.routes = [makeCleanTwinRouteWithUses('legacy/nonexistent_formatter_mode_xyz')];
      return clone;
    },
  },
  {
    name: '10_uses_without_justification',
    mutate: (doc) => {
      const clone = structuredClone(doc);
      delete clone.match;
      delete clone.twin;
      delete clone.extract;
      delete clone.dslV2;
      delete clone.uses;
      delete clone.justification;
      clone.routes = [makeCleanTwinRouteWithUses('engines/schema-org')];
      return clone;
    },
  },
];

test('Part C: adapter.schema.json and compiler agree on all 491 real adapter.yamls and 4,910 (10x) mutations', () => {
  const schemaPath = join(repoRoot, 'docs', 'adapters', 'adapter.schema.json');
  const schemaJson = JSON.parse(readFileSync(schemaPath, 'utf8')) as Record<string, any>;
  assert.equal(
    readFileSync(schemaPath, 'utf8').replace(/\r\n/g, '\n'),
    getCanonicalAdapterSchemaJson(),
    'docs/adapters/adapter.schema.json must be up to date with getCanonicalAdapterSchemaJson()',
  );

  const manifestEntries = discoverManifestFiles(repoRoot);
  assert.ok(manifestEntries.length >= 491, `expected >= 491 adapter.yaml files, got ${manifestEntries.length}`);

  const disagreements: Array<{
    adapterId: string;
    caseName: string;
    schemaValid: boolean;
    compilerValid: boolean;
    schemaError?: string;
    compilerError?: string;
  }> = [];

  let totalEvaluated = 0;

  for (const entry of manifestEntries) {
    const adapterId = entry.expectedId || entry.label;
    const rawYaml = readFileSync(entry.fullPath, 'utf8');
    const parsedObj = parse(rawYaml) as Record<string, any>;

    // 0. Baseline valid manifest: BOTH schema and compiler must accept.
    totalEvaluated++;
    const baseSchemaRes = validateAgainstJsonSchema(schemaJson, parsedObj);
    let baseCompilerValid = true;
    let baseCompilerErr = '';
    try {
      parseAndValidateManifestYaml(rawYaml, entry.label, { layout: entry.layout, repoRoot });
    } catch (err) {
      baseCompilerValid = false;
      baseCompilerErr = err instanceof Error ? err.message : String(err);
    }
    if (!baseSchemaRes.valid || !baseCompilerValid || baseSchemaRes.valid !== baseCompilerValid) {
      disagreements.push({
        adapterId,
        caseName: '0_baseline_valid',
        schemaValid: baseSchemaRes.valid,
        compilerValid: baseCompilerValid,
        schemaError: baseSchemaRes.errors[0],
        compilerError: baseCompilerErr,
      });
    }

    // 1..10. Ten targeted mutations on every real adapter.yaml: BOTH schema and compiler must reject (and agree).
    for (const mut of TEN_MUTATIONS) {
      totalEvaluated++;
      const mutatedObj = mut.mutate(parsedObj);
      const mutatedYaml = stringify(mutatedObj);

      const schemaRes = validateAgainstJsonSchema(schemaJson, mutatedObj);
      let compilerValid = true;
      let compilerErr = '';
      try {
        parseAndValidateManifestYaml(mutatedYaml, entry.label, { layout: entry.layout, repoRoot });
      } catch (err) {
        compilerValid = false;
        compilerErr = err instanceof Error ? err.message : String(err);
      }

      if (schemaRes.valid !== compilerValid || schemaRes.valid || compilerValid) {
        disagreements.push({
          adapterId,
          caseName: mut.name,
          schemaValid: schemaRes.valid,
          compilerValid,
          schemaError: schemaRes.errors[0],
          compilerError: compilerErr,
        });
      }
    }
  }

  console.log(
    `[schema-vs-compiler] Evaluated ${totalEvaluated} cases (${manifestEntries.length} baseline + ${manifestEntries.length * TEN_MUTATIONS.length} mutations): disagreements=${disagreements.length}`,
  );
  if (disagreements.length > 0) {
    const byCase = new Map<string, number>();
    for (const d of disagreements) {
      byCase.set(d.caseName, (byCase.get(d.caseName) ?? 0) + 1);
    }
    console.error('[schema-vs-compiler] Disagreement breakdown:', Object.fromEntries(byCase));
    console.error(
      '[schema-vs-compiler] Baseline disagreements:',
      disagreements.filter((d) => d.caseName === '0_baseline_valid'),
    );
    console.error('[schema-vs-compiler] First 5 disagreements:', disagreements.slice(0, 5));
  }

  assert.equal(disagreements.length, 0, `Expected 0 disagreements across ${totalEvaluated} cases, got ${disagreements.length}`);
});
