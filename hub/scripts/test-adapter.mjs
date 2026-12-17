#!/usr/bin/env node
/**
 * EdgeFetch Declarative YAML Adapter Workbench, Live Polite Recorder & Linear-Time Fuzzer:
 *
 *   npm run adapter:test                                    # Compile YAML -> IR, validate + fuzz all adapters & fixtures
 *   npm run adapter:test crates-io                          # Compile + validate + fuzz a single adapter + its fixture
 *   npm run adapter:test crates-io https://crates.io/crates/serde
 *   npm run adapter:test crates-io https://crates.io/crates/serde --record
 */

import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve, sep } from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { build } from 'esbuild';
import { ensureCoreWasmBuilt } from './build-wasm.mjs';
import { createNodeWasmPlugin } from './esbuild-wasm-plugin.mjs';
import { redactFixtureSecrets, scanTextForSecrets } from './fixture-secret-redactor.mjs';
import { checkSuperlinear } from './superlinear-check.mjs';

const SAFE_ID_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
// Per-payload bulkhead budget handed to the adapter sandbox (unchanged runtime semantics).
const MAX_FUZZ_MS_PER_PAYLOAD = 50;
// The superlinear-slowdown assertion uses the same shared scale as `hub/test/perf-budget.ts`: it is meant to catch
// order-of-magnitude blowups, and a single 100k-payload sample on a shared CI runner lands a few ms over 50 ms.
const PERF_SCALE = (() => {
  const fromEnv = Number(process.env.EDGEFETCH_PERF_SCALE);
  if (Number.isFinite(fromEnv) && fromEnv > 0) return fromEnv;
  if (process.env.NODE_V8_COVERAGE) return 4;
  if (process.env.CI) return 3;
  return 1.5;
})();
const FUZZ_ASSERT_MS = MAX_FUZZ_MS_PER_PAYLOAD * PERF_SCALE;
const FUZZ_MAX_TRIALS = 5;
/** Re-runs a trial until one sample fits the assertion budget (or `FUZZ_MAX_TRIALS`), returning the fastest. */
function bestTrialMs(runTrial) {
  let best = runTrial();
  for (let i = 1; i < FUZZ_MAX_TRIALS && best > FUZZ_ASSERT_MS; i++) best = Math.min(best, runTrial());
  return best;
}
// Over the soft budget, a size-scaled payload is judged by growth against a quarter-size baseline measured in the
// same run (busy machines slow both alike); payloads without a generator keep the fixed budget. 10x the soft budget
// fails regardless, so hangs are still caught.
const FUZZ_HARD_CEILING_MS = FUZZ_ASSERT_MS * 10;
function checkFuzzGrowth(dt, payload, runTrial) {
  return checkSuperlinear({
    dt,
    softBudgetMs: FUZZ_ASSERT_MS,
    hardCeilingMs: FUZZ_HARD_CEILING_MS,
    make: payload.make,
    timeBody: runTrial,
  });
}

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const hubRoot = resolve(scriptsDir, '..');
const rawArgs = process.argv.slice(2);
const recordFlag = rawArgs.includes('--record');
const positional = rawArgs.filter((a) => !a.startsWith('--'));

const targetSlug = positional[0] && !positional[0].startsWith('https://') ? positional[0].trim() : null;
const liveUrlArg = positional.find((a) => a.startsWith('https://')) ?? null;

if (rawArgs.includes('--help') || rawArgs.includes('-h')) {
  console.log(
    [
      'Usage:',
      '  npm run adapter:test                                      # Compile YAML, validate, run fixtures & fuzz all adapters',
      '  npm run adapter:test <adapter-id>                         # Compile YAML, validate, run fixture & fuzz one adapter',
      '  npm run adapter:test <adapter-id> <https://url>           # Polite live test (checks robots.txt + SSRF)',
      '  npm run adapter:test <adapter-id> <https://url> --record  # Polite live test + write test/fixtures/adapters/<id>.json',
    ].join('\n'),
  );
  process.exit(0);
}

if (targetSlug && !SAFE_ID_RE.test(targetSlug)) {
  console.error(`Invalid adapter id "${targetSlug}". Must match ${SAFE_ID_RE}.`);
  process.exit(1);
}

// Always compile & schema-validate `internal/extract/manifests/*.yaml` -> `compiled.json` + `edgefetch-core.wasm` first.
execFileSync(process.execPath, [join(scriptsDir, 'compile-manifests.mjs')], { stdio: 'inherit' });
const coreWasmPath = ensureCoreWasmBuilt();

function resolveSafeFixtureWritePath(fixturesRoot, rawId) {
  if (typeof rawId !== 'string' || !SAFE_ID_RE.test(rawId)) {
    throw new Error(`Refusing to write fixture for unsafe id "${String(rawId)}"`);
  }
  const baseDir = resolve(fixturesRoot);
  const candidate = resolve(baseDir, `${rawId}.json`);
  if (!candidate.startsWith(baseDir + sep)) {
    throw new Error(`Path traversal blocked when resolving fixture path for "${rawId}"`);
  }
  return candidate;
}

const tmp = mkdtempSync(join(tmpdir(), 'ef-adapter-workbench-'));
const harnessEntry = join(tmp, 'entry.ts');
const harnessBundle = join(tmp, 'bundle.mjs');

writeFileSync(
  harnessEntry,
  `
export {
  getRawRegisteredSiteAdapters,
  GO_KIND_TEXT_ACCEPT_ALLOWLIST,
  listRegisteredAdapters,
  resolveSiteExtractorTwin,
} from ${JSON.stringify(join(hubRoot, 'src', 'extractors', 'registry.ts'))};
// HTML fixtures run the Go WASM \`post_extract_html\` selector: production candidate order and host guards.
export { postExtractHtml } from ${JSON.stringify(join(hubRoot, 'test', 'post-fetch-wasm.ts'))};
export { runAdapterSyncInBulkhead } from ${JSON.stringify(join(hubRoot, 'src', 'adapter-sandbox.ts'))};
export { extractHtmlDocument, isTrustedTwinRedirectUrl } from ${JSON.stringify(join(hubRoot, 'src', 'scrape.ts'))};
export { classifyContentState } from ${JSON.stringify(join(hubRoot, 'src', 'waf.ts'))};
export { fetchOverflowRobots, isRobotsAllowed } from ${JSON.stringify(join(hubRoot, 'src', 'overflow.ts'))};
`,
  'utf8',
);

try {
  await build({
    entryPoints: [harnessEntry],
    bundle: true,
    platform: 'node',
    target: 'node22',
    format: 'esm',
    banner: {
      js: "import { createRequire as __efCreateRequire } from 'node:module'; const require = __efCreateRequire(import.meta.url);",
    },
    alias: { 'cloudflare:workers': join(hubRoot, 'test', 'cloudflare-workers-stub.ts') },
    loader: { '.sql': 'text', '.yaml': 'text', '.yml': 'text' },
    plugins: [createNodeWasmPlugin({ wasmAbsPath: coreWasmPath })],
    external: ['node:*'],
    outfile: harnessBundle,
  });

  const mod = await import(pathToFileURL(harnessBundle).href);
  const {
    postExtractHtml,
    getRawRegisteredSiteAdapters,
    GO_KIND_TEXT_ACCEPT_ALLOWLIST,
    resolveSiteExtractorTwin,
    runAdapterSyncInBulkhead,
    extractHtmlDocument,
    isTrustedTwinRedirectUrl,
    classifyContentState,
    fetchOverflowRobots,
    isRobotsAllowed,
  } = mod;

  const createSafeOutboundFetch = () => async (rawUrl, init = {}) => {
    let cur = String(rawUrl);
    for (let hop = 0; hop <= 5; hop++) {
      const parsed = new URL(cur);
      if (parsed.protocol !== 'https:' || parsed.username || parsed.password) {
        throw new Error(`Refusing non-HTTPS or credentialed URL: ${cur}`);
      }
      const res = await fetch(cur, { ...init, redirect: 'manual' });
      if (res.status >= 300 && res.status < 400 && res.headers.get('location')) {
        cur = new URL(res.headers.get('location'), cur).toString();
        continue;
      }
      return res;
    }
    throw new Error(`Too many redirects fetching ${rawUrl}`);
  };

  const simpleHtmlToMd = (frag, base) => {
    const doc = extractHtmlDocument(`<!doctype html><html><body>${frag}</body></html>`, {
      baseUrl: base ?? 'https://example.com',
      onlyMainContent: false,
    });
    return { markdown: doc.markdown, links: doc.links };
  };

  const allAdapters = getRawRegisteredSiteAdapters();
  const selected = targetSlug ? allAdapters.filter((a) => a.id === targetSlug) : allAdapters;

  if (selected.length === 0) {
    console.error(`No registered adapter found with id "${targetSlug}".`);
    console.error(`Available IDs (${allAdapters.length}): ${allAdapters.map((a) => a.id).join(', ')}`);
    process.exit(1);
  }

  // Adversarial >100 KB HTML/XML AND valid-JSON payloads (Round 6 M1/M7/Low bulkhead fuzzing).
  // Each payload is a size-scaled generator (`make(1)` is the full payload) so the superlinear check can compare it
  // against the same structure at a smaller size; see `superlinear-check.mjs`.
  const n = (count, scale) => Math.max(1, Math.round(count * scale));
  const deepJsonObj = (scale) => {
    let cur = { leaf: '<'.repeat(n(5_000, scale)) };
    for (let i = 0; i < n(40, scale); i++) cur = { next: cur };
    return cur;
  };

  const adversarialPayloads = [
    { name: 'unclosed-pseudo-tags-50k (R4-H1/M7)', make: (s) => `<p>ok</p>${'<x'.repeat(n(50_000, s))}` },
    { name: 'unquoted-attr-50k (R4-H2)', make: (s) => `<div ${'a'.repeat(n(50_000, s))}>text</div>` },
    { name: 'deep-nested-divs-5k (R6-M1)', make: (s) => `${'<div>'.repeat(n(5_000, s))}leaf${'</div>'.repeat(n(5_000, s))}` },
    { name: 'dl-trailing-colons-50k (R6-M1)', make: (s) => `<dl><dt>Key${':'.repeat(n(50_000, s))}   </dt><dd>Val</dd></dl>` },
    { name: 'unclosed-comments-30k (R3-H1)', make: (s) => '<!--'.repeat(n(30_000, s)) },
    { name: 'truncated-nested-json', make: (s) => `{"data":${'['.repeat(n(4_000, s))}` },
    {
      name: 'valid-json-hostile-angles-100k (R6-Low)',
      make: (s) =>
        JSON.stringify({
          id: 'adv-1',
          name: 'adv-pkg',
          title: `Title ${'<'.repeat(n(35_000, s))}`,
          summary: '<a href="javascript:alert(1)">click</a> '.repeat(n(1_500, s)),
          description: `${'<img src=x onerror=alert(1)>'.repeat(n(1_500, s))}`,
          body_markdown: `---\ntitle: fm\n---\n${'<'.repeat(n(25_000, s))}`,
          message: {
            title: [`Paper ${'<'.repeat(n(20_000, s))}`],
            abstract: `<jats:p>${'<tag "unclosed '.repeat(n(3_000, s))}</jats:p>`,
          },
          crate: { id: 'serde', max_version: '1.0.0', description: '<'.repeat(n(20_000, s)) },
          info: { name: 'pkg', version: '1.0.0', summary: '<'.repeat(n(20_000, s)) },
          deep: deepJsonObj(s),
        }),
    },
    {
      name: 'valid-json-dense-array-600 (R6-Low)',
      make: (s) =>
        JSON.stringify({
          total: 600,
          jobs: Array.from({ length: n(300, s) }, (_, i) => ({
            id: `job-${i}`,
            title: `Engineer ${i} ${':'.repeat(40)}`,
            text: `Role ${i}`,
            location: { name: 'Remote' },
            absolute_url: `https://example.com/jobs/${i}`,
          })),
          items: Array.from({ length: n(300, s) }, (_, i) => ({
            id: `id-${i}`,
            name: `Item ${i}`,
            title: `Role ${i}`,
          })),
          products: Array.from({ length: n(120, s) }, (_, i) => ({
            id: i + 1,
            handle: `prod-${i}`,
            title: `Product ${i}`,
            variants: [{ id: i * 10, title: 'Default', price: '19.99', available: true }],
            images: [{ src: `https://cdn.example.com/p-${i}.jpg` }],
          })),
        }),
    },
  ].map((p) => ({ ...p, body: p.make(1) }));

  const compiledBundlePath = resolve(hubRoot, '..', 'internal', 'extract', 'manifests', 'compiled.json');
  const compiledManifests = JSON.parse(readFileSync(compiledBundlePath, 'utf8')).manifests ?? [];
  const manifestById = new Map(compiledManifests.map((m) => [m.id, m]));

  function setDeepPath(root, dotPath, val) {
    if (!dotPath || dotPath === '.') return;
    const parts = dotPath.split('.').filter(Boolean);
    let cur = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      const nextSeg = parts[i + 1];
      const nextIsIdx = /^\d+$/.test(nextSeg);
      if (Array.isArray(cur) && /^\d+$/.test(seg)) {
        const idx = Number(seg);
        if (!cur[idx] || typeof cur[idx] !== 'object') cur[idx] = nextIsIdx ? [] : {};
        cur = cur[idx];
      } else {
        if (!cur[seg] || typeof cur[seg] !== 'object') cur[seg] = nextIsIdx ? [] : {};
        cur = cur[seg];
      }
    }
    const leaf = parts[parts.length - 1];
    if (Array.isArray(cur) && /^\d+$/.test(leaf)) {
      cur[Number(leaf)] = val;
    } else if (cur[leaf] === undefined) {
      cur[leaf] = val;
    }
  }

  function buildSchemaMatchedExtractPayloads(ext, labelPrefix) {
    if (!ext) return [];
    const seeds = [
      {
        suffix: 'xss-and-js-links',
        str: 'Hostile <script>alert(1)</script> [click](javascript:alert(1)) [tab](java&Tab;script:alert(1)) https://docs.example.com/ok',
        url: 'https://docs.example.com/item-1',
        badUrl: 'http://127.0.0.1/private-feed',
      },
      {
        suffix: 'h9-unclosed-js-dest-20k',
        str: `Heading ${'[x](javascript:a'.repeat(1_200)}`,
        url: 'https://docs.example.com/item-2',
        badUrl: 'javascript:alert(1)',
      },
      {
        suffix: 'fence-tilde-and-nul',
        str: 'Body\n```\ncode\n```~\n<img src=x onerror=alert(1)>\u0000\u{E0041}',
        url: 'https://docs.example.com/item-3',
        badUrl: 'https://localhost/ssrf',
      },
      {
        suffix: 'dense-40-items',
        str: 'Item summary with `inline <svg>` and safe prose '.repeat(8),
        url: 'https://docs.example.com/item-4',
        badUrl: 'data:text/html,<script>alert(1)</script>',
        arrayLen: 40,
      },
      {
        suffix: 'entity-vbscript-and-file-schemes',
        str: 'Ref [v](vbscript:msgbox(1)) [f](file:///etc/passwd) [b](blob:https://evil.example/1) <!-- comment -->',
        url: 'https://docs.example.com/item-5',
        badUrl: 'http://169.254.169.254/latest/meta-data/',
      },
      {
        suffix: 'bidi-and-multiline-backtick-span',
        str: 'Para `open\n2. `<img src=x onerror=alert(1)>`\u202e and ~`<svg onload=alert(1)>`',
        url: 'https://docs.example.com/item-6',
        badUrl: 'https://evil.nip.io/rebind',
      },
    ];

    if (ext.textMode) {
      return seeds.map((sd) => ({
        name: `${labelPrefix}:${sd.suffix}`,
        body:
          ext.textMode === 'frontmatter_card'
            ? `---\npretty_name: ${sd.str.slice(0, 80)}\nlicense: mit\ntags:\n  - nlp\n---\n# Card Title\n\n${sd.str}`
            : ext.textMode === 'git_patch'
              ? `From 0123456789abcdef Mon Sep 17 00:00:00 2001\nSubject: [PATCH] ${sd.str.slice(0, 120)}\n---\n a.txt | 1 +\n---\ndiff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1,2 @@\n+${sd.str.slice(0, 200)}\n`
              : ext.textMode === 'html_document'
                ? `<!doctype html><html><head><title>Twin Doc ${sd.str.slice(0, 60)}</title></head><body><main><h1>Document Heading</h1><p>${sd.str}</p><a href="${sd.url}">Reference</a><a href="${sd.badUrl}">Bad</a></main></body></html>`
                : ext.textMode === 'kml_placemarks'
                  ? `<?xml version="1.0" encoding="UTF-8"?><kml xmlns="http://www.opengis.net/kml/2.2"><Document><name>Map ${sd.str.slice(0, 60)}</name><Folder><name>Layer 1</name><Placemark><name>Spot ${sd.str.slice(0, 60)}</name><description><![CDATA[<p>${sd.str}</p>]]></description><ExtendedData><Data name="gx_media_links"><value>${sd.url} ${sd.badUrl}</value></Data></ExtendedData><Point><coordinates>-105.2705,40.015,0</coordinates></Point></Placemark></Folder></Document></kml>`
                  : `# Markdown Twin\n\n${sd.str}\n`,
      }));
    }

    if (ext.icimsPortal) {
      return seeds.map((sd) => ({
        name: `${labelPrefix}:${sd.suffix}`,
        body: `<!doctype html><html><head><title>Careers ${sd.str.slice(0, 60)}</title></head><body><div class="iCIMS_JobsTable"><div class="row"><a class="iCIMS_Anchor" href="https://careers-acme.icims.com/jobs/101/eng/job"><h3>Senior Engineer ${sd.str.slice(0, 80)}</h3></a><span>Remote</span></div></div></body></html>`,
      }));
    }

    if (ext.xml) {
      const itemTag = ext.xml.itemTag || 'item';
      const reqTags = ext.xml.requireAnyTags ?? [itemTag];
      const itemVarEntries = Object.entries(ext.xml.itemVars ?? {});
      return seeds.map((sd) => {
        const count = sd.arrayLen ? 15 : 3;
        const itemsXml = Array.from({ length: count }, (_, idx) => {
          const innerTags = itemVarEntries
            .map(([vn, vs]) => {
              const tName = vs.tags?.[0] || vn;
              const isLink = /link|url|guid/i.test(vn) || /link|url/i.test(tName);
              const val = isLink ? (idx === 0 ? sd.url : sd.badUrl) : `${vn}:${sd.str.slice(0, 240)}`;
              return `<${tName}><![CDATA[${val}]]></${tName}>`;
            })
            .join('');
          return `<${itemTag}><title><![CDATA[Title ${idx} ${sd.str.slice(0, 120)}]]></title><link>${idx % 2 === 0 ? sd.url : sd.badUrl}</link>${innerTags}</${itemTag}>`;
        }).join('');
        const extraReq = reqTags[0] ? `<${reqTags[0]}></${reqTags[0]}>` : '';
        const xmlBody =
          ext.xml.mode === 'jats_article'
            ? `<article><front><journal-meta><journal-title-group><journal-title>Journal</journal-title></journal-title-group></journal-meta><article-meta><title-group><article-title>${sd.str.slice(0, 200)}</article-title></title-group><contrib-group><contrib contrib-type="author"><name><surname>Doe</surname><given-names>J</given-names></name></contrib></contrib-group><abstract><p>${sd.str}</p></abstract></article-meta></front><body><sec><title>Intro</title><p>${sd.str}</p></sec></body></article>`
            : `<?xml version="1.0"?><rss version="2.0"><channel><title>Feed ${sd.str.slice(0, 80)}</title>${extraReq}${itemsXml}</channel></rss>`;
        return { name: `${labelPrefix}:${sd.suffix}`, body: xmlBody };
      });
    }

    if (ext.commerceMode) {
      return seeds.map((sd) => ({
        name: `${labelPrefix}:${sd.suffix}`,
        body: JSON.stringify({
          product: {
            id: 101,
            title: ` Jacket ${sd.str.slice(0, 180)}`,
            handle: 'jacket',
            vendor: 'Acme',
            body_html: `<p>${sd.str}</p>`,
            variants: [{ id: 1, title: 'M', price: '49.00', available: true, sku: 'SKU-1' }],
            images: [{ src: sd.url }],
          },
          products: [
            {
              id: 101,
              title: `Item ${sd.str.slice(0, 120)}`,
              handle: 'item-1',
              name: `Woo ${sd.str.slice(0, 120)}`,
              permalink: sd.url,
              short_description: `<p>${sd.str.slice(0, 200)}</p>`,
              prices: { price: '1999', currency_code: 'USD', currency_minor_unit: 2 },
              variants: [{ id: 1, title: 'Default', price: '19.99', available: true }],
              images: [{ src: sd.url }],
            },
          ],
        }),
      }));
    }

    if (ext.jsonMode === 'nuget_registration') {
      return seeds.map((sd) => ({
        name: `${labelPrefix}:${sd.suffix}`,
        body: JSON.stringify({
          count: 1,
          items: [
            {
              '@id': sd.url,
              '@type': 'catalog:CatalogPage',
              count: 2,
              lower: '1.0.0',
              upper: '2.0.0',
              items: [
                {
                  catalogEntry: {
                    id: 'Newtonsoft.Json',
                    version: '2.0.0',
                    description: sd.str,
                    authors: `Author ${sd.str.slice(0, 60)}`,
                    licenseExpression: 'MIT',
                    projectUrl: sd.url,
                    licenseUrl: sd.badUrl,
                    published: '2026-01-15T00:00:00Z',
                    listed: true,
                    tags: ['json', sd.str.slice(0, 40)],
                    dependencyGroups: [
                      {
                        targetFramework: 'net8.0',
                        dependencies: [{ id: 'System.Text.Json', range: '[8.0.0, )' }],
                      },
                    ],
                  },
                },
              ],
            },
          ],
        }),
      }));
    }

    return seeds.map((sd) => {
      const obj = {};
      for (const rf of ext.requireFields ?? []) setDeepPath(obj, rf, sd.str);
      for (const raf of ext.requireAnyFields ?? []) setDeepPath(obj, raf, sd.str);
      if (ext.requireFieldEquals) {
        for (const [fk, fv] of Object.entries(ext.requireFieldEquals)) setDeepPath(obj, fk, fv);
      }
      if (ext.codeByPath?.path) setDeepPath(obj, ext.codeByPath.path, sd.str);
      if (ext.objectLinksPath) {
        setDeepPath(obj, ext.objectLinksPath, { Homepage: sd.url, Insecure: sd.badUrl });
      }
      for (const [vn, vs] of Object.entries(ext.vars ?? {})) {
        const p0 = vs.paths?.[0] || vn;
        const isUrl = Boolean(vs.requireHttps || vs.requireHttpPrefix || /url|link|homepage|repo/i.test(vn));
        const val = vs.nestedSubValues
          ? { sub1: { name: sd.str.slice(0, 80), description: sd.str.slice(0, 120) } }
          : vs.findInArrayLang
            ? [{ lang: 'en', value: sd.str }]
            : isUrl
              ? sd.url
              : vs.format === 'usd_compact' || vs.format === 'int_locale' || vs.format === 'duration' || vs.format === 'unix_date'
                ? 1700000000
                : sd.str;
        setDeepPath(obj, p0, val);
      }
      const arrLen = sd.arrayLen ?? 4;
      for (const sec of ext.sections ?? []) {
        if (sec.arrayPath) {
          const items = Array.from({ length: arrLen }, (_, idx) => {
            const it = { id: `id-${idx}`, parent_id: null, depth: 0, title: `${sd.str.slice(0, 120)}`, name: `row-${idx}`, text: sd.str, body: sd.str, url: idx % 2 === 0 ? sd.url : sd.badUrl };
            if (sec.filter?.field) {
              setDeepPath(it, sec.filter.field, sec.filter.equals ?? 'open');
            }
            for (const col of sec.columns ?? []) {
              if (col.paths?.[0]) setDeepPath(it, col.paths[0], col.format === 'usd_compact' ? 12500 : sd.str.slice(0, 120));
              if (col.outcomesField) setDeepPath(it, col.outcomesField, '["Yes","No"]');
              if (col.pricesField) setDeepPath(it, col.pricesField, '["0.65","0.35"]');
            }
            for (const [ivn, ivs] of Object.entries(sec.itemVars ?? {})) {
              if (ivs.paths?.[0]) {
                setDeepPath(it, ivs.paths[0], /url|link/i.test(ivn) ? (idx % 2 === 0 ? sd.url : sd.badUrl) : sd.str.slice(0, 140));
              }
            }
            return it;
          });
          if (sec.arrayPath === '.') {
            obj.__rootArray = items;
          } else {
            setDeepPath(obj, sec.arrayPath, items);
          }
        }
        if (sec.subsectionsArrayPath) {
          setDeepPath(obj, sec.subsectionsArrayPath, [{ title: 'Sub', name: 'Sub', description: sd.str, text: sd.str }]);
        }
        if (sec.listArrayPath) {
          setDeepPath(obj, sec.listArrayPath, [sd.str.slice(0, 120), 'Item B']);
        }
        if (sec.parallelArrays) {
          setDeepPath(obj, sec.parallelArrays.keysPath, ['col_a', 'col_b']);
          setDeepPath(obj, sec.parallelArrays.rowsPath, [[sd.str.slice(0, 80), '42']]);
        }
      }

      let finalRoot = obj.__rootArray ?? obj;
      if (ext.rootPath && ext.rootPath !== '.') {
        const wrapper = {};
        setDeepPath(wrapper, ext.rootPath, finalRoot);
        finalRoot = wrapper;
      }
      if (ext.unwrapFirstArrayElement) {
        finalRoot = [finalRoot];
      }
      if (ext.wrapRootArrayAs && !Array.isArray(finalRoot)) {
        finalRoot = [finalRoot];
      }
      if (ext.jsonSource === 'inertia_Or_json' && sd.suffix === 'xss-and-js-links') {
        const escaped = JSON.stringify({ props: finalRoot }).replace(/"/g, '&quot;');
        return { name: `${labelPrefix}:inertia-html`, body: `<div id="app" data-page="${escaped}"></div>` };
      }
      return { name: `${labelPrefix}:${sd.suffix}`, body: JSON.stringify(finalRoot) };
    });
  }

  function buildSchemaMatchedHtmlPayloads(manifest) {
    const out = [];
    for (const [idx, hr] of (manifest?.htmlRoutes ?? []).entries()) {
      const effectiveMode =
        hr.mode || (typeof hr.uses === 'string' && hr.uses.startsWith('legacy/') ? hr.uses.slice('legacy/'.length) : hr.uses);
      const pfx = `htmlRoute[${idx}]:${effectiveMode}`;
      const hostile = 'Hostile <script>alert(1)</script> [click](javascript:alert(1)) ' + '[x](javascript:a'.repeat(400);
      if (effectiveMode === 'dsl_v2') {
        out.push({
          name: `${pfx}:dsl-v2-structured`,
          body: `<!doctype html><html><head><title>Page ${hostile.slice(0, 80)}</title><meta property="og:title" content="DSL v2 Title" /><script type="application/ld+json">${JSON.stringify({ '@context': 'https://schema.org', '@type': 'Product', name: `Entity ${hostile.slice(0, 120)}`, description: hostile })}</script></head><body><main><h1>Main Heading</h1><table><tr><th>Key</th><td>${hostile.slice(0, 80)}</td></tr></table><dl><dt>Author</dt><dd>EdgeFetch</dd></dl><article><p>${hostile}</p></article></main></body></html>`,
          currentMd: '# Main Heading\n\nBody paragraph.',
        });
      } else if (effectiveMode === 'embedded_json' && hr.extract) {
        for (const ep of buildSchemaMatchedExtractPayloads(hr.extract, pfx)) {
          if (hr.scriptId) {
            out.push({ name: `${ep.name}:script`, body: `<!doctype html><html><body><script id="${hr.scriptId}" type="application/json">${ep.body}</script></body></html>` });
          } else if (hr.dataAttr) {
            const attrSafe = ep.body.replace(/&/g, '&amp;').replace(/"/g, '&quot;');
            out.push({ name: `${ep.name}:attr`, body: `<!doctype html><html><body><div ${hr.dataAttr}="${attrSafe}"></div></body></html>` });
          }
        }
      } else if (hr.mode === 'xml_items_table' && hr.xml) {
        out.push(...buildSchemaMatchedExtractPayloads({ xml: hr.xml }, pfx));
      } else if (hr.mode === 'markdown_clean') {
        out.push({
          name: `${pfx}:clean-hostile`,
          body: '<!doctype html><html><head><meta name="generator" content="MediaWiki 1.43"></head><body><main><p>Wiki</p></main></body></html>',
          currentMd: `# Article [edit]\n\nText with [citation needed] and ${hostile}\n\n^ a b c Ref 1\n\n## Navigation menu\nFooter chrome`,
        });
        out.push({
          name: `${pfx}:clean-spaces-200k`,
          body: '<!doctype html><html><head><meta name="generator" content="MediaWiki 1.43"></head><body></body></html>',
          currentMd: `# Title [edit]\n\n${' '.repeat(200_000)}\n${'\n'.repeat(20_000)}tail`,
        });
      } else if (hr.mode === 'gist_files') {
        out.push({
          name: `${pfx}:gist`,
          body: `<!doctype html><html><head><title>demo.ts · GitHub</title></head><body><div itemprop="about">${hostile}</div><div class="file"><div class="file-header"><strong class="gist-blob-name">demo.ts</strong></div><table><tr><td class="blob-code">const x = 1;</td></tr></table></div></body></html>`,
        });
      } else if (hr.mode === 'stackexchange_html') {
        out.push({
          name: `${pfx}:se`,
          body: `<!doctype html><html><body><div id="question-header"><h1><a class="question-hyperlink">${hostile}</a></h1></div><div id="question" data-score="12"><div class="js-post-body"><p>Question ${hostile}</p></div><a class="post-tag">rust</a></div><div class="answer accepted-answer" data-score="25"><div class="js-post-body"><p>Answer body</p></div></div></body></html>`,
        });
      } else if (hr.mode === 'reddit_shreddit') {
        out.push({
          name: `${pfx}:shreddit`,
          body: `<!doctype html><html><body><shreddit-post post-title="${hostile.slice(0, 180)}" author="alice" subreddit-prefixed-name="r/rust" score="99" comment-count="4"><div slot="text-body"><p>${hostile}</p></div></shreddit-post><shreddit-comment author="bob" score="10"><div slot="comment"><p>Reply ${hostile.slice(0, 120)}</p></div></shreddit-comment></body></html>`,
        });
      } else if (hr.mode === 'icims_portal') {
        out.push(...buildSchemaMatchedExtractPayloads({ icimsPortal: true }, pfx));
      } else if (hr.mode === 'shopify_html' || hr.mode === 'woocommerce_html') {
        out.push({
          name: `${pfx}:ld-product`,
          body: `<!doctype html><html><head><script type="application/ld+json">${JSON.stringify({ '@context': 'https://schema.org', '@type': 'Product', name: `Prod ${hostile.slice(0, 140)}`, description: hostile, brand: { name: 'Acme' }, offers: { '@type': 'Offer', price: '29.99', priceCurrency: 'USD', availability: 'https://schema.org/InStock' } })}</script></head><body><h1>Product</h1></body></html>`,
        });
      } else if (hr.mode === 'dom') {
        const ldType = hr.jsonLdTypes?.[0] || 'Thing';
        const ldObj = {
          '@context': 'https://schema.org',
          '@type': ldType,
          name: `Entity ${hostile.slice(0, 160)}`,
          headline: `Headline ${hostile.slice(0, 160)}`,
          description: hostile,
          url: 'https://docs.example.com/entity',
          author: { name: 'Author' },
          offers: { price: '9.99', priceCurrency: 'USD' },
          aggregateRating: { ratingValue: '4.8', ratingCount: '120' },
          molecularFormula: 'C8H10N4O2',
          molecularWeight: '194.19',
          inChIKey: 'RYYVLZVUVIJVGH-UHFFFAOYSA-N',
        };
        const metaTags = [];
        const domEls = [];
        for (const [vn, vs] of Object.entries(hr.vars ?? {})) {
          for (const mk of vs.metaKeys ?? []) {
            metaTags.push(`<meta name="${mk}" content="${vn} ${hostile.slice(0, 100).replace(/"/g, '&quot;')}">`);
          }
          if (vs.allMetaKey) {
            metaTags.push(`<meta name="${vs.allMetaKey}" content="Alice">`);
          }
          const toSelArr = (x) => (Array.isArray(x) ? x : typeof x === 'string' ? [x] : []);
          for (const sel of [...toSelArr(vs.cssText), ...toSelArr(vs.cssAllText), ...toSelArr(vs.cssHtmlToMd)]) {
            const idm = /^#([A-Za-z0-9_-]+)$/.exec(sel.trim());
            const clm = /^\.([A-Za-z0-9_-]+)$/.exec(sel.trim());
            if (idm) domEls.push(`<div id="${idm[1]}"><p>${hostile}</p></div>`);
            else if (clm) domEls.push(`<div class="${clm[1]}"><p>${hostile}</p></div>`);
          }
        }
        const embScript = hr.embeddedBalancedKey
          ? `<script>window.__DATA = { "${hr.embeddedBalancedKey}": ${JSON.stringify({ name: hostile.slice(0, 120), description: hostile, title: hostile.slice(0, 120) })} };</script>`
          : '';
        out.push({
          name: `${pfx}:dom-structured`,
          body: `<!doctype html><html><head><title>Page ${hostile.slice(0, 80)}</title>${metaTags.join('')}<script type="application/ld+json">${JSON.stringify(ldObj)}</script>${embScript}</head><body><main><h1>Main Heading</h1>${domEls.join('')}<p>Extra body text</p></main></body></html>`,
          currentMd: `# Main Heading\n\nBody paragraph with more than enough extra characters to exercise appendCurrentMdDelta cleanly.`,
        });
      }
    }
    return out;
  }

  function assertSafeFormattedOutput(adapterId, caseName, res) {
    if (!res || typeof res.markdown !== 'string') return;
    const md = res.markdown;
    // An escaped bracket (`\](javascript:`) is text that a person typed, not a link.
    if (/(?<!\\)(?:\\\\)*\]\(\s*(?:javascript|vbscript|data):/i.test(md)) {
      throw new Error(`[${adapterId}] Dangerous URI scheme survived in Markdown on ${caseName}!`);
    }
    // Outside fenced code blocks, raw `<script` must always be escaped
    const lines = md.split('\n');
    let inFence = false;
    for (const ln of lines) {
      if (/^[ ]{0,3}(?:`{3,}|~{3,})/.test(ln)) {
        inFence = !inFence;
        continue;
      }
      if (!inFence && /<script\b/i.test(ln.replace(/`[^`]*`/g, ''))) {
        throw new Error(`[${adapterId}] Unescaped <script> tag survived outside code in ${caseName}!`);
      }
    }
    for (const lk of res.links ?? []) {
      if (!lk.startsWith('https://') || /^https:\/\/(?:127\.|localhost\b|0\.0\.0\.0)/i.test(lk)) {
        throw new Error(`[${adapterId}] Non-HTTPS or private link "${lk}" leaked in links[] on ${caseName}!`);
      }
    }
  }

  // Warm up V8 JIT once before enforcing strict < 50ms per-case bulkhead wall-clock budget
  if (selected[0]?.extractHtml) {
    const warmUrl = new URL(selected[0].exampleUrls[0]);
    for (const warmHtml of [
      '<!doctype html><html><body><h1>Warmup</h1></body></html>',
      adversarialPayloads[6]?.body ?? '',
    ]) {
      selected[0].extractHtml({
        url: warmUrl,
        baseUrl: selected[0].exampleUrls[0],
        host: warmUrl.hostname.toLowerCase(),
        path: warmUrl.pathname,
        parts: warmUrl.pathname.split('/').filter(Boolean),
        rawHtml: warmHtml,
        currentMd: '# Warmup',
        htmlToMd: simpleHtmlToMd,
      });
    }
  }

  let totalFuzzed = 0;
  let formattedFuzzHits = 0;
  let worstMs = 0;
  let worstLabel = '';

  for (const adapter of selected) {
    if (!SAFE_ID_RE.test(adapter.id)) {
      throw new Error(`Adapter id "${adapter.id}" violates ${SAFE_ID_RE}`);
    }
    if (!adapter.exampleUrls?.length || !adapter.exampleUrls[0]?.startsWith('https://')) {
      throw new Error(`[${adapter.id}] Must define at least one https:// exampleUrl`);
    }
    const rawManifest = manifestById.get(adapter.id);
    const manifestRoutes =
      rawManifest?.routes?.length
        ? rawManifest.routes
        : rawManifest?.match && rawManifest?.twin
          ? [
              {
                match: rawManifest.match,
                twin: rawManifest.twin,
                extract: rawManifest.extract,
                dslV2: rawManifest.dslV2,
                uses: rawManifest.uses,
              },
            ]
          : [];

    const isPageKeyManifest = Boolean(
      rawManifest?.auth_mode === 'page-key' ||
        rawManifest?.requires_page_key_opt_in ||
        rawManifest?.twin?.requires_page_key_opt_in ||
        rawManifest?.twin?.auth_mode === 'page-key' ||
        manifestRoutes.some((r) => Boolean(r.twin?.requires_page_key_opt_in || r.twin?.auth_mode === 'page-key')),
    );

    if (typeof adapter.resolveTwin === 'function') {
      let testedTwins = 0;
      const seenTwinIds = new Set();
      for (const sampleUrl of adapter.exampleUrls) {
        const parsedUrl = new URL(sampleUrl);
        const parts = parsedUrl.pathname.split('/').filter(Boolean);
        if (isPageKeyManifest) {
          const offBox = runAdapterSyncInBulkhead(
            adapter.id,
            (ctx) => adapter.resolveTwin(ctx),
            {
              url: parsedUrl,
              urlStr: sampleUrl,
              host: parsedUrl.hostname.toLowerCase(),
              path: parsedUrl.pathname,
              parts,
              allowPageKeyTwins: false,
            },
          );
          if (!offBox.ok) {
            throw new Error(`[${adapter.id}] resolveTwin(allowPageKeyTwins=false) threw in bulkhead: ${offBox.error}`);
          }
          if (offBox.value && (offBox.value.requiresPageKeyOptIn || offBox.value.authMode === 'page-key')) {
            throw new Error(
              `[${adapter.id}] page-key twin unexpectedly resolved with allowPageKeyTwins=false on ${sampleUrl}`,
            );
          }
        }
        const twinBox = runAdapterSyncInBulkhead(
          adapter.id,
          (ctx) => adapter.resolveTwin(ctx),
          {
            url: parsedUrl,
            urlStr: sampleUrl,
            host: parsedUrl.hostname.toLowerCase(),
            path: parsedUrl.pathname,
            parts,
            allowPageKeyTwins: isPageKeyManifest,
          },
        );
        if (!twinBox.ok) {
          throw new Error(`[${adapter.id}] resolveTwin threw in bulkhead: ${twinBox.error}`);
        }
        const twin = twinBox.value;
        if (!twin) continue;
        if (!SAFE_ID_RE.test(twin.id)) {
          throw new Error(`[${adapter.id}] twin.id "${twin.id}" violates ${SAFE_ID_RE}`);
        }
        if (typeof twin.fetchUrl !== 'string' || !twin.fetchUrl.startsWith('https://')) {
          throw new Error(`[${adapter.id}] twin.fetchUrl must start with https:// (got ${JSON.stringify(twin)})`);
        }
        if (twin.kind === 'text' && !GO_KIND_TEXT_ACCEPT_ALLOWLIST.has(twin.accept)) {
          throw new Error(
            `[${adapter.id}] kind="text" accept="${twin.accept}" violates Go allowlist: ${[...GO_KIND_TEXT_ACCEPT_ALLOWLIST].join(', ')}`,
          );
        }
        if (seenTwinIds.has(twin.id)) continue;
        seenTwinIds.add(twin.id);
        testedTwins++;

        const matchedRouteSpec =
          manifestRoutes.find((r) => (r.twin?.id || adapter.id) === twin.id) ?? manifestRoutes[0];
        const routeStructuredPayloads = buildSchemaMatchedExtractPayloads(matchedRouteSpec?.extract, `structured:${twin.id}`);
        const combinedTwinPayloads = [...adversarialPayloads, ...routeStructuredPayloads];

        for (const p of combinedTwinPayloads) {
          let lastBox = null;
          const runTwinTrial = (body = p.body) => {
            const t0 = performance.now();
            const fBox = runAdapterSyncInBulkhead(
              adapter.id,
              (inp) => twin.formatTwin(inp.body, inp.sampleUrl, simpleHtmlToMd),
              { body, sampleUrl },
              MAX_FUZZ_MS_PER_PAYLOAD,
            );
            const elapsed = performance.now() - t0;
            if (!fBox.ok && String(fBox.error).includes('AdapterNetworkForbiddenError')) {
              throw new Error(`[${adapter.id}] Forbidden fetch() call inside formatTwin!`);
            }
            lastBox = fBox;
            return elapsed;
          };
          const dt = bestTrialMs(() => runTwinTrial());
          totalFuzzed++;
          if (lastBox?.ok && lastBox.value?.markdown) {
            formattedFuzzHits++;
            assertSafeFormattedOutput(adapter.id, p.name, lastBox.value);
          }
          if (dt > worstMs) {
            worstMs = dt;
            worstLabel = `${adapter.id}/${twin.id} (twin:${p.name})`;
          }
          const twinGrowth = checkFuzzGrowth(dt, p, runTwinTrial);
          if (!twinGrowth.ok) {
            throw new Error(`[${adapter.id}/${twin.id}] Superlinear slowdown on ${p.name}: ${twinGrowth.reason}`);
          }
        }
      }
      if (testedTwins === 0 && !adapter.extractHtml) {
        throw new Error(`[${adapter.id}] Twin-only adapter did not resolve any of its exampleUrls: ${adapter.exampleUrls.join(', ')}`);
      }
    }

    if (typeof adapter.extractHtml === 'function') {
      const htmlStructuredPayloads = buildSchemaMatchedHtmlPayloads(rawManifest);
      const combinedHtmlPayloads = [...adversarialPayloads, ...htmlStructuredPayloads];
      for (const sampleUrl of adapter.exampleUrls) {
        const parsedUrl = new URL(sampleUrl);
        const parts = parsedUrl.pathname.split('/').filter(Boolean);
        for (const p of combinedHtmlPayloads) {
          let lastBox = null;
          const runHtmlTrial = (body = p.body, currentMd = p.currentMd ?? body.slice(0, 4_000)) => {
            const t0 = performance.now();
            const hBox = runAdapterSyncInBulkhead(
              adapter.id,
              (ctx) => adapter.extractHtml(ctx),
              {
                url: parsedUrl,
                baseUrl: sampleUrl,
                host: parsedUrl.hostname.toLowerCase(),
                path: parsedUrl.pathname,
                parts,
                rawHtml: body,
                currentMd,
                htmlToMd: simpleHtmlToMd,
              },
              MAX_FUZZ_MS_PER_PAYLOAD,
            );
            const elapsed = performance.now() - t0;
            if (!hBox.ok && String(hBox.error).includes('AdapterNetworkForbiddenError')) {
              throw new Error(`[${adapter.id}] Forbidden fetch() call inside extractHtml!`);
            }
            lastBox = hBox;
            return elapsed;
          };
          const dt = bestTrialMs(() => runHtmlTrial());
          totalFuzzed++;
          if (lastBox?.ok && lastBox.value?.markdown) {
            formattedFuzzHits++;
            assertSafeFormattedOutput(adapter.id, p.name, lastBox.value);
          }
          if (dt > worstMs) {
            worstMs = dt;
            worstLabel = `${adapter.id} (html:${p.name})`;
          }
          const htmlGrowth = checkFuzzGrowth(dt, p, (body) => runHtmlTrial(body));
          if (!htmlGrowth.ok) {
            throw new Error(`[${adapter.id}] Superlinear slowdown in extractHtml on ${p.name}: ${htmlGrowth.reason}`);
          }
        }
      }
    }
  }

  if (!targetSlug && formattedFuzzHits < 250) {
    throw new Error(`Adapter fuzz corpus only exercised formatting on ${formattedFuzzHits} cases (expected >= 250)!`);
  }

  // Run matching JSON fixtures across BOTH layouts:
  //   1. `internal/extract/adapters/<category>/<id>/fixtures/*.json`
  //   2. `hub/test/fixtures/adapters/*.json`
  const repoRoot = resolve(hubRoot, '..');
  const adaptersRootDir = resolve(repoRoot, 'internal', 'extract', 'adapters');
  const fixturesDir = resolve(hubRoot, 'test', 'fixtures', 'adapters');
  const discoveredFixtures = [];
  if (existsSync(adaptersRootDir)) {
    for (const catDirent of readdirSync(adaptersRootDir, { withFileTypes: true })) {
      if (!catDirent.isDirectory() || catDirent.name === 'all') continue;
      const catPath = join(adaptersRootDir, catDirent.name);
      for (const idDirent of readdirSync(catPath, { withFileTypes: true })) {
        if (!idDirent.isDirectory()) continue;
        const fxFolder = join(catPath, idDirent.name, 'fixtures');
        if (!existsSync(fxFolder)) continue;
        for (const f of readdirSync(fxFolder).filter((n) => n.endsWith('.json')).sort((a, b) => a.localeCompare(b))) {
          discoveredFixtures.push({
            label: `adapters/${catDirent.name}/${idDirent.name}/fixtures/${f}`,
            fullPath: join(fxFolder, f),
            ownerAdapterId: idDirent.name,
          });
        }
      }
    }
  }
  if (existsSync(fixturesDir)) {
    for (const file of readdirSync(fixturesDir).filter((f) => f.endsWith('.json')).sort((a, b) => a.localeCompare(b))) {
      discoveredFixtures.push({
        label: file,
        fullPath: join(fixturesDir, file),
        ownerAdapterId: null,
      });
    }
  }

  const resolveRecordFixturePath = (adapterOrTwinId) => {
    const ownerManifest =
      manifestById.get(adapterOrTwinId) ??
      compiledManifests.find((m) => (m.routes ?? []).some((r) => r.twin?.id === adapterOrTwinId));
    if (ownerManifest) {
      const newLayoutDir = resolve(adaptersRootDir, ownerManifest.category, ownerManifest.id);
      if (existsSync(join(newLayoutDir, 'adapter.yaml'))) {
        const colocatedDir = resolve(newLayoutDir, 'fixtures');
        mkdirSync(colocatedDir, { recursive: true });
        return resolve(colocatedDir, 'default.json');
      }
    }
    mkdirSync(fixturesDir, { recursive: true });
    return resolveSafeFixtureWritePath(fixturesDir, adapterOrTwinId);
  };

  let fixturesChecked = 0;
  for (const { label: file, fullPath, ownerAdapterId } of discoveredFixtures) {
    {
      const rawFixtureText = readFileSync(fullPath, 'utf8');
      const fx = JSON.parse(rawFixtureText);
      if (targetSlug && fx.adapterId !== targetSlug && ownerAdapterId !== targetSlug) continue;
      const secretHits = scanTextForSecrets(rawFixtureText);
      if (secretHits.length > 0) {
        const summary = secretHits.map((h) => `${h.kind}(len=${h.length})`).join(', ');
        throw new Error(`[fixture ${file}] Unredacted secret-like token(s) detected: ${summary}. Redact with REDACTED placeholders.`);
      }
      fixturesChecked++;
      if (fx.mode === 'twin') {
        if (fx.allowPageKeyTwins === true) {
          const twinOff = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: false });
          if (twinOff) {
            throw new Error(`[fixture ${file}] Expected page-key twin "${fx.adapterId}" to return null when allowPageKeyTwins=false`);
          }
        }
        const twin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: fx.allowPageKeyTwins });
        if (!twin || (twin.id !== fx.adapterId && !twin.id.startsWith(`${fx.adapterId}-`))) {
          throw new Error(`[fixture ${file}] Expected twin "${fx.adapterId}" for ${fx.inputUrl} (got ${twin?.id ?? 'null'})`);
        }
        if (fx.expectedFetchUrl && twin.fetchUrl !== fx.expectedFetchUrl) {
          throw new Error(`[fixture ${file}] Expected twin fetchUrl "${fx.expectedFetchUrl}", got "${twin.fetchUrl}"`);
        }
        const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, simpleHtmlToMd);
        if (!out) throw new Error(`[fixture ${file}] formatTwin returned null`);
        for (const needle of fx.expectMarkdownIncludes ?? []) {
          if (!out.markdown.includes(needle)) {
            throw new Error(`[fixture ${file}] Markdown missing expected "${needle}"`);
          }
        }
      } else if (fx.mode === 'html') {
        const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
        if (!out) throw new Error(`[fixture ${file}] post_extract_html (Go WASM) returned null`);
        for (const needle of fx.expectMarkdownIncludes ?? []) {
          if (!out.markdown.includes(needle)) {
            throw new Error(`[fixture ${file}] HTML Markdown missing expected "${needle}"`);
          }
        }
      }
      for (const nc of fx.negativeCases ?? []) {
        const ncUrl = nc.inputUrl || fx.inputUrl;
        const ncFinal = nc.finalUrl || ncUrl;
        const ncStatus = typeof nc.status === 'number' ? nc.status : 200;
        if (fx.mode === 'twin') {
          if (nc.finalUrl && nc.finalUrl !== ncUrl) {
            const trusted = isTrustedTwinRedirectUrl(fx.adapterId, fx.expectedFetchUrl || ncUrl, { finalUrl: ncFinal });
            if (trusted) {
              throw new Error(`[fixture ${file}] negativeCase "${nc.name}" expected redirect ${ncFinal} to be rejected`);
            }
          } else {
            const twin = resolveSiteExtractorTwin(ncUrl, { allowPageKeyTwins: fx.allowPageKeyTwins });
            const negOut = twin ? twin.formatTwin(nc.payload, ncUrl, simpleHtmlToMd) : null;
            if (negOut && negOut.markdown?.trim()) {
              throw new Error(`[fixture ${file}] negativeCase "${nc.name}" unexpectedly produced twin output`);
            }
          }
        } else if (fx.mode === 'html') {
          const negHtml = postExtractHtml(nc.payload, ncFinal, '');
          if (negHtml && negHtml.extractorId === fx.adapterId) {
            throw new Error(`[fixture ${file}] negativeCase "${nc.name}" unexpectedly matched HTML extractor "${fx.adapterId}"`);
          }
        }
        if (ncStatus >= 200 && ncStatus < 300) {
          const cs = classifyContentState({
            status: ncStatus,
            url: ncUrl,
            finalUrl: ncFinal,
            rawHtml: nc.payload,
            markdown: '',
          });
          if (cs.state === 'active') {
            throw new Error(`[fixture ${file}] negativeCase "${nc.name}" unexpectedly classified as active`);
          }
        }
      }
    }
  }

  console.log(
    `✔ Validated ${selected.length} declarative YAML adapter(s), ${fixturesChecked} fixture(s), and ${totalFuzzed} adversarial bulkhead fuzz cases (${formattedFuzzHits} exercised formatting & sanitization; < ${FUZZ_ASSERT_MS}ms budget (${MAX_FUZZ_MS_PER_PAYLOAD}ms x ${PERF_SCALE}), best of ${FUZZ_MAX_TRIALS}; max: ${worstMs.toFixed(2)}ms on ${worstLabel || 'n/a'}).`,
  );

  // Live polite test + optional `--record`
  if (liveUrlArg) {
    const safeFetch = createSafeOutboundFetch();
    const userAgent = 'EdgeFetch/2.7 (+https://github.com/bartrumb/edgefetch)';
    const checkPoliteRobots = async (uStr) => {
      const u = new URL(uStr);
      const rob = await fetchOverflowRobots(u.origin, userAgent, safeFetch, Date.now() + 8_000);
      if (rob.disallowAiInput) {
        throw new Error(`Blocked by Content-Signal: ai-input=no on ${u.origin}/robots.txt`);
      }
      if (rob.unreachable) {
        throw new Error(rob.reason || `Unable to verify ${u.origin}/robots.txt`);
      }
      const pathAndQuery = `${u.pathname}${u.search}`;
      if (!isRobotsAllowed(rob, pathAndQuery)) {
        throw new Error(
          `Disallowed by ${u.origin}/robots.txt for path "${pathAndQuery}". Use htmlRoutes on a robots-permitted HTML path instead of twin.`,
        );
      }
    };

    await checkPoliteRobots(liveUrlArg);
    const twin = resolveSiteExtractorTwin(liveUrlArg);
    if (twin) {
      if (twin.fetchUrl !== liveUrlArg) {
        await checkPoliteRobots(twin.fetchUrl);
      }
      const res = await safeFetch(twin.fetchUrl, {
        headers: { accept: twin.accept, 'user-agent': userAgent },
      });
      const rawBody = await res.text();
      if (!res.ok) {
        throw new Error(`Live twin fetch returned HTTP ${res.status} from ${twin.fetchUrl}`);
      }
      const fmtBox = runAdapterSyncInBulkhead(
        twin.id,
        (inp) => twin.formatTwin(inp.rawBody, inp.liveUrlArg, simpleHtmlToMd),
        { rawBody, liveUrlArg },
      );
      const formatted = fmtBox.ok ? fmtBox.value : null;
      if (!formatted) {
        throw new Error(`Adapter "${twin.id}" formatTwin() returned null on live response (${rawBody.length} chars)`);
      }
      const savings = rawBody.length > 0 ? ((1 - formatted.markdown.length / rawBody.length) * 100).toFixed(1) : '0.0';
      console.log(`\n── Live Twin Result (${twin.id}) ─────────────────────────────────`);
      console.log(`Input URL:   ${liveUrlArg}`);
      console.log(`Twin URL:    ${twin.fetchUrl} (HTTP ${res.status}, ${rawBody.length.toLocaleString()} chars)`);
      console.log(`Title:       ${formatted.title}`);
      console.log(`Compression: ${formatted.markdown.length.toLocaleString()} Markdown chars (${savings}% reduction)`);
      console.log('──────────────────────────────────────────────────────────────────');
      console.log(formatted.markdown.split('\n').slice(0, 30).join('\n'));

      if (recordFlag) {
        const outPath = resolveRecordFixturePath(twin.id);
        const firstHeading = formatted.markdown.split('\n').find((l) => l.startsWith('# ')) ?? formatted.title;
        const red = redactFixtureSecrets(rawBody.slice(0, 65_536));
        const fxObj = {
          adapterId: twin.id,
          mode: 'twin',
          inputUrl: liveUrlArg,
          expectedFetchUrl: twin.fetchUrl,
          mockPayload: red.redacted,
          expectTitleIncludes: redactFixtureSecrets(formatted.title.slice(0, 40)).redacted,
          expectMarkdownIncludes: [redactFixtureSecrets(firstHeading.slice(0, 60)).redacted],
        };
        writeFileSync(outPath, `${JSON.stringify(fxObj, null, 2)}\n`, 'utf8');
        console.log(
          `\n✔ Recorded fixture: ${outPath}${red.totalRedacted > 0 ? ` (redacted ${red.totalRedacted} secret-like token(s))` : ''}`,
        );
      }
    } else {
      const res = await safeFetch(liveUrlArg, {
        headers: { accept: 'text/html', 'user-agent': userAgent },
      });
      const rawHtml = await res.text();
      const baseDoc = extractHtmlDocument(rawHtml, { baseUrl: liveUrlArg, onlyMainContent: true });
      console.log(`\n── Live HTML Extraction (${baseDoc.extractorId ?? 'generic'}) ─────────────────`);
      console.log(`Input URL: ${liveUrlArg} (HTTP ${res.status}, ${rawHtml.length.toLocaleString()} chars)`);
      console.log(`Title:     ${baseDoc.title ?? '(none)'}`);
      console.log(baseDoc.markdown.split('\n').slice(0, 30).join('\n'));

      if (recordFlag && baseDoc.extractorId) {
        const outPath = resolveRecordFixturePath(baseDoc.extractorId);
        const firstHeading = baseDoc.markdown.split('\n').find((l) => l.startsWith('# ')) ?? (baseDoc.title || '');
        const red = redactFixtureSecrets(rawHtml.slice(0, 65_536));
        const fxObj = {
          adapterId: baseDoc.extractorId,
          mode: 'html',
          inputUrl: liveUrlArg,
          mockPayload: red.redacted,
          expectTitleIncludes: redactFixtureSecrets((baseDoc.title || '').slice(0, 40)).redacted,
          expectMarkdownIncludes: [redactFixtureSecrets(firstHeading.slice(0, 60)).redacted].filter(Boolean),
        };
        writeFileSync(outPath, `${JSON.stringify(fxObj, null, 2)}\n`, 'utf8');
        console.log(
          `\n✔ Recorded HTML fixture: ${outPath}${red.totalRedacted > 0 ? ` (redacted ${red.totalRedacted} secret-like token(s))` : ''}`,
        );
      }
    }
  }
} finally {
  rmSync(tmp, { recursive: true, force: true });
}
