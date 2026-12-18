import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';


import { callCoreWasm } from '../src/wasm-bridge';
import {
  getCanonicalAdapterSchemaJson,
  parseAndValidateManifestYaml,
  renderAdapterReadme,
  validateManifest,
  validateManifestSet,
} from '../scripts/compile-manifests.mjs';

const repoRoot = resolve(process.env.EDGEFETCH_HUB_ROOT || '.', '..');

test('the adapter schema is valid, stable and up to date', () => {
  const schemaPath = join(repoRoot, 'docs', 'adapters', 'adapter.schema.json');
  const onDisk = readFileSync(schemaPath, 'utf8').replace(/\r\n/g, '\n');
  const expected = getCanonicalAdapterSchemaJson();
  assert.equal(onDisk, expected, 'docs/adapters/adapter.schema.json must match getCanonicalAdapterSchemaJson()');

  const parsed = JSON.parse(onDisk) as Record<string, any>;
  assert.equal(parsed.$schema, 'https://json-schema.org/draft/2020-12/schema');
  assert.equal(parsed.additionalProperties, false);
  assert.deepEqual(parsed.properties.dsl.enum, [1, 2]);
  assert.ok(parsed.$defs?.DslV2Spec, 'expected DslV2Spec in $defs');
  assert.ok(parsed.$defs?.RouteUsesRef?.pattern?.includes('(shared|engines|self|legacy)'), 'expected RouteUsesRef pattern');
  assert.equal(parsed.properties.formatters, undefined, 'top-level formatters must not exist (route-level uses is sole source of truth)');
});

test('compile errors name the file, line and column, and suggest the right key', () => {
  const badKeyYaml = [
    'id: sample-typo',
    'name: Sample Typo',
    'category: developer',
    'description: Verifies exact line/col and Levenshtein key suggestions.',
    'domains:',
    '  - sample.example.com',
    'exampleUrls:',
    '  - https://sample.example.com/items/1',
    'match:',
    '  exactSegments: true',
    '  pathSegments: [items, "1"]',
    'twin:',
    '  fetch_url: https://sample.example.com/api/items/1.json',
    '  kind: json',
    '  accept: application/json',
    'dslV2:',
    '  source:',
    '    kind: json',
    '  emit:',
    '    titleTemplate: "Hi"',
  ].join('\n');

  assert.throws(
    () => parseAndValidateManifestYaml(badKeyYaml, 'foo.yaml'),
    /foo\.yaml:13:3: unknown or case-mismatched schema key "fetch_url" in twin \(did you mean "fetchUrl"\?\)/,
  );

  const badCategoryYaml = badKeyYaml
    .replace('category: developer', 'category: devloper')
    .replace('fetch_url:', 'fetchUrl:');
  assert.throws(
    () => parseAndValidateManifestYaml(badCategoryYaml, 'foo.yaml'),
    /foo\.yaml:3:11: invalid category "devloper" \(did you mean "developer"\?\)/,
  );

  const badStepOpYaml = [
    'id: step-typo',
    'name: Step Typo',
    'category: developer',
    'dsl: 2',
    'description: Verifies DSL v2 step op Levenshtein suggestion.',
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
    '        - op: trim_prefix',
    '          prefix: v',
    '  emit:',
    '    titleTemplate: "{slug}"',
  ].join('\n');

  assert.throws(
    () => parseAndValidateManifestYaml(badStepOpYaml, 'foo.yaml'),
    /foo\.yaml:24:15: step op .* \(did you mean "trimPrefix"\?\)/,
  );
});

test('adapters that share Go code must name it, and the files must exist', () => {
  const tempRepo = mkdtempSync(join(tmpdir(), 'ef-wave2a-uses-'));
  try {
    mkdirSync(join(tempRepo, 'internal', 'extract', 'formatters', 'shared-demo'), { recursive: true });
    mkdirSync(join(tempRepo, 'internal', 'extract', 'adapters', 'public-records', 'demo-gov'), { recursive: true });
    writeFileSync(
      join(tempRepo, 'internal', 'extract', 'adapters', 'public-records', 'demo-gov', 'formatter.go'),
      'package demogov\n',
      'utf8',
    );

    const validNewLayoutYaml = [
      'id: demo-gov',
      'name: Demo Gov',
      'category: public-records',
      'description: Co-located adapter declaring Go formatters via route-level uses.',
      'domains:',
      '  - demo.example.gov',
      'exampleUrls:',
      '  - https://demo.example.gov/bill/1',
      'routes:',
      '  - match:',
      '      pathPrefix: /bill/',
      '    twin:',
      '      id: demo-gov-shared',
      '      fetchUrl: https://demo.example.gov/api/bill/1.json',
      '      kind: json',
      '      accept: application/json',
      '    uses: shared/shared-demo',
      '    justification: Shared multi-agency statutory AST normalizer.',
      '  - match:',
      '      pathPrefix: /archive/',
      '    twin:',
      '      id: demo-gov-self',
      '      fetchUrl: https://demo.example.gov/api/archive/1.json',
      '      kind: json',
      '      accept: application/json',
      '    uses: self/parse_archive',
      '    justification: Custom length-prefixed docket envelope.',
      'htmlRoutes:',
      '  - id: demo-gov-html',
      '    match:',
      '      pathPrefix: /bill/',
      '    uses: legacy/congress_gov_html',
    ].join('\n');

    const { obj } = parseAndValidateManifestYaml(validNewLayoutYaml, 'adapters/public-records/demo-gov/adapter.yaml', {
      layout: 'new',
      expectedCategory: 'public-records',
      expectedId: 'demo-gov',
      repoRoot: tempRepo,
    });
    assert.equal(obj.id, 'demo-gov');

    // Mutual exclusion: uses + extract on twin route
    const bothTwin = validNewLayoutYaml.replace(
      '    uses: shared/shared-demo',
      '    uses: shared/shared-demo\n    extract:\n      jsonMode: congress_gov_json',
    );
    assert.throws(
      () => parseAndValidateManifestYaml(bothTwin, 'adapters/public-records/demo-gov/adapter.yaml', { layout: 'new', repoRoot: tempRepo }),
      /mutual exclusion/i,
    );

    // Mutual exclusion: uses + mode on htmlRoutes
    const bothHtml = validNewLayoutYaml.replace(
      '    uses: legacy/congress_gov_html',
      '    mode: dom\n    uses: legacy/congress_gov_html',
    );
    assert.throws(
      () => parseAndValidateManifestYaml(bothHtml, 'adapters/public-records/demo-gov/adapter.yaml', { layout: 'new', repoRoot: tempRepo }),
      /mutual exclusion/i,
    );

    // Coexistence rule: new layout rejects legacy extract.jsonMode (must use `uses:`)
    const legacyJsonModeInNewLayout = [
      'id: demo-gov',
      'name: Demo Gov',
      'category: public-records',
      'description: Rejects legacy jsonMode inside adapters/<cat>/<id>/adapter.yaml.',
      'domains:',
      '  - demo.example.gov',
      'exampleUrls:',
      '  - https://demo.example.gov/bill/1',
      'match:',
      '  pathPrefix: /bill/',
      'twin:',
      '  fetchUrl: https://demo.example.gov/api/bill/1.json',
      '  kind: json',
      '  accept: application/json',
      'extract:',
      '  jsonMode: congress_gov_json',
    ].join('\n');
    assert.throws(
      () =>
        parseAndValidateManifestYaml(legacyJsonModeInNewLayout, 'adapters/public-records/demo-gov/adapter.yaml', {
          layout: 'new',
          expectedCategory: 'public-records',
          expectedId: 'demo-gov',
          repoRoot: tempRepo,
        }),
      /must declare Go formatters via uses:/,
    );

    // Missing shared/<pkg> directory on disk fails validation
    const missingShared = validNewLayoutYaml.replace('uses: shared/shared-demo', 'uses: shared/does-not-exist');
    assert.throws(
      () => parseAndValidateManifestYaml(missingShared, 'adapters/public-records/demo-gov/adapter.yaml', { layout: 'new', repoRoot: tempRepo }),
      /does not exist on disk/,
    );

    // Duplicate ID across legacy and new layout rejected by validateManifestSet
    assert.throws(
      () =>
        validateManifestSet([
          { obj, label: 'adapters/public-records/demo-gov/adapter.yaml', layout: 'new', repoRoot: tempRepo },
          { obj: { ...obj, domains: ['other.example.gov'] }, label: 'demo-gov.yaml', layout: 'legacy', repoRoot: tempRepo },
        ]),
      /duplicate manifest id "demo-gov"/,
    );
  } finally {
    rmSync(tempRepo, { recursive: true, force: true });
  }
});

test('adapter READMEs link to the code', () => {
  const readmeGo = renderAdapterReadme(
    {
      id: 'congress-demo',
      name: 'Congress Demo',
      category: 'public-records',
      description: 'Demonstrates generated README links and expressibility hints.',
      domains: ['congress.example.gov'],
      exampleUrls: ['https://congress.example.gov/bill/1'],
      routes: [
        {
          match: { pathPrefix: '/bill/' },
          twin: {
            id: 'congress-demo-bill',
            fetchUrl: 'https://congress.example.gov/api/bill/1.json',
            kind: 'json',
            accept: 'application/json',
          },
          uses: 'legacy/sec_xbrl_frames_json',
        },
      ],
    },
    { repoRoot },
  );
  assert.match(readmeGo, /\*\*Go-Backed\*\*/);
  // sec_xbrl_frames_json is a needs-code streaming entry point that stays in Go (congress_gov_json and ecfr_api_json
  // moved to dslV2 specs), so the route links its own formatter (never formatJSONBytesTwin) and carries a plain note.
  assert.match(
    readmeGo,
    /`legacy\/sec_xbrl_frames_json` \(\[financeFormatSECCompanyFactsStream\]\(\.\.\/\.\.\/\.\.\/finance\.go#L\d+-L\d+\)\)/,
  );
  assert.match(readmeGo, /\| `needs-code:[a-z0-9-]+` \|/);
  assert.doesNotMatch(readmeGo, /declarative\.go#L/);

  // "Migrate me" hints belong to needs-primitive entry points. Pick one from the inventory rather than pinning a
  // mode name, because migration batches keep moving named modes to dslV2 specs.
  const inventory = JSON.parse(readFileSync(join(repoRoot, 'docs', 'adapters', 'INVENTORY.json'), 'utf8')) as {
    entryPoints: Array<{ id: string; mode?: string; file?: string; expressibility?: string }>;
  };
  const primitiveEp = inventory.entryPoints.find(
    (ep) =>
      ep.id.startsWith('jsonMode:') &&
      ep.expressibility?.startsWith('needs-primitive:') &&
      /^internal\/extract\/[a-z0-9_]+\.go$/.test(ep.file ?? '') &&
      ep.file !== 'internal/extract/declarative.go',
  );
  assert.ok(primitiveEp, 'INVENTORY.json lists at least one needs-primitive jsonMode entry point');
  const primitiveMode = primitiveEp.id.slice('jsonMode:'.length);
  const readmeMigrate = renderAdapterReadme(
    {
      id: 'migrate-demo',
      name: 'Migrate Demo',
      category: 'developer',
      description: 'Demonstrates Migrate me hints for needs-primitive entry points.',
      domains: ['migrate.example.com'],
      exampleUrls: ['https://migrate.example.com/item/1'],
      routes: [
        {
          match: { pathPrefix: '/item/' },
          twin: { id: 'migrate-demo-item', fetchUrl: 'https://migrate.example.com/api/item/1.json', kind: 'json', accept: 'application/json' },
          uses: `legacy/${primitiveMode}`,
        },
      ],
    },
    { repoRoot },
  );
  assert.match(readmeMigrate, /Migrate me: `needs-primitive:/);
  assert.ok(readmeMigrate.includes(`../../../${String(primitiveEp.file).slice('internal/extract/'.length)}#L`), readmeMigrate);

  const readmePure = renderAdapterReadme(
    {
      id: 'pure-v2-demo',
      name: 'Pure V2 Demo',
      category: 'developer',
      dsl: 2,
      description: 'Pure-data DSL v2 adapter README check.',
      domains: ['pure-v2.example.com'],
      exampleUrls: ['https://pure-v2.example.com/pkg/demo'],
      match: { exactSegments: true, pathSegments: ['pkg', { param: 'name', charset: 'slug' }] },
      twin: { fetchUrl: 'https://pure-v2.example.com/api/{name}.json', kind: 'json', accept: 'application/json' },
      dslV2: { source: { kind: 'json' }, emit: { titleTemplate: '{name}' } },
    },
    { repoRoot },
  );
  assert.match(readmePure, /\*\*Pure Data \(YAML DSL\)\*\*/);
  assert.match(readmePure, /Pure Data \(`DSL v2`, `json` twin\)/);
});

test('adapters written in the current format run in the Worker, and adapter_where explains them', () => {

  // Verify WASM `adapter_where` op
  const whereRuby = callCoreWasm<{ ok: boolean; report?: any; text?: string }>('adapter_where', {
    target: 'https://rubygems.org/gems/rails',
  });
  assert.equal(whereRuby.ok, true);
  assert.equal(whereRuby.report?.winningTwin?.adapterId, 'rubygems');
  assert.equal(whereRuby.report?.winningTwin?.fetchUrl, 'https://rubygems.org/api/v1/gems/rails.json');
  assert.match(whereRuby.text ?? '', /Pure Data/);
});

test('the compiler checks key modes, User-Agents, pacing and cache limits', () => {
  const pageKeyManifest = {
    id: 'test-pagekey-compiler',
    name: 'Test PageKey Adapter',
    category: 'commerce-social',
    description: 'Verifies Wave 2A schema keys in compile-manifests and declarative adapter compiler.',
    domains: ['shop.example.com'],
    exampleUrls: ['https://shop.example.com/search?q=bikes'],
    auth_mode: 'page-key',
    requires_page_key_opt_in: true,
    user_agent_profile: 'openstreetmap',
    min_interval_ms: 1000,
    max_cache_ttl_ms: 86400000,
    match: { pathPrefix: '/search' },
    twin: {
      fetchUrl: 'https://shop.example.com/api/search?q=bikes',
      kind: 'json',
      accept: 'application/json',
      requires_page_key_opt_in: true,
      auth_mode: 'page-key',
    },
    extract: {
      titleTemplate: 'Search',
      vars: { summary: { paths: ['summary'] } },
      bodyVar: 'summary',
    },
  };
  validateManifest(pageKeyManifest, 'test-pagekey.yaml');

  const detectOnlyManifest = {
    id: 'test-detect-only-compiler',
    name: 'Test DetectOnly Stub',
    category: 'public-records',
    description: 'Verifies detect_only manifests pass route-count and schema checks without twin routes.',
    domains: ['blocked-portal.example.gov'],
    exampleUrls: ['https://blocked-portal.example.gov/records'],
    auth_mode: 'detect-only',
    detect_only: {
      official_api: 'Official Portal API',
      recommended_mcp: 'portal-mcp',
      handoff_adapter: 'courtlistener',
      allow_json_ld_fallback: false,
      reason: 'Disallows automated scraping.',
      guidance: 'Use the official API or user-authorized MCP.',
    },
  };
  validateManifestSet([
    { obj: pageKeyManifest, label: 'test-pagekey.yaml' },
    { obj: detectOnlyManifest, label: 'test-detect-only.yaml' },
  ]);

  assert.throws(
    () =>
      validateManifest(
        {
          ...pageKeyManifest,
          auth_mode: 'invalid-mode',
        },
        'bad-auth-mode.yaml',
      ),
    /auth_mode/,
  );

  assert.throws(
    () =>
      validateManifest(
        {
          ...detectOnlyManifest,
          detect_only: { ...detectOnlyManifest.detect_only, unknown_key: true },
        },
        'bad-detect-only.yaml',
      ),
    /unknown or case-mismatched schema key/,
  );
});

test('a trailing dot does not hide a duplicate or shared-hosting domain', () => {
  const manifest = (id: string, domains: string[]) => ({
    id,
    name: `Test ${id}`,
    category: 'developer',
    description: 'Declarative test manifest for domain checks.',
    domains,
    exampleUrls: ['https://rubygems.org/gems/rack'],
    match: { pathSegments: ['gems', { param: 'gem' }] },
    twin: { fetchUrl: 'https://rubygems.org/api/v1/gems/{gem}.json', kind: 'json' },
    extract: { titleTemplate: '{gem}', vars: { gem: { paths: ['name'] } } },
  });
  const duplicate = /duplicate domain "rubygems\.org"/i;
  assert.throws(
    () => validateManifestSet([{ obj: manifest('a', ['rubygems.org']), label: 'a.yaml' }, { obj: manifest('b', ['rubygems.org.']), label: 'b.yaml' }]),
    duplicate,
  );
  assert.throws(() => validateManifestSet([{ obj: manifest('a', ['rubygems.org', 'rubygems.org.']), label: 'a.yaml' }]), duplicate);
  assert.throws(() => validateManifestSet([{ obj: manifest('a', ['github.io.']), label: 'a.yaml' }]), /public or private shared-hosting suffix/i);
});
