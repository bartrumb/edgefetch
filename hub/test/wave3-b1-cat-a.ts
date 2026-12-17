import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';

import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

export const WAVE3_B1_CAT_A_IDS = [
  'civicplus',
  'granicus-govdelivery',
  'municipal-cms-pack',
  'boarddocs',
  'civicclerk',
  'primegov',
  'agenda-portal-pack',
  'laserfiche-weblink',
  'accela-citizen-access',
  'tyler-energov',
  'opengov-portals',
  'public-bid-portals',
  'arcgis-hub',
  'dkan',
  'opendatasoft',
  'junar-tyler-data',
] as const;

interface GovFixture {
  adapterId: string;
  mode: 'twin' | 'html';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B1CatATests(): void {
  test('Wave 3 B1 Category A: All 16 Local Gov adapter IDs registered with Rule 7 & domain separation intact', () => {
    const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
    for (const id of WAVE3_B1_CAT_A_IDS) {
      assert.ok(registered.has(id), `Missing Wave 3 B1 Category A manifest: ${id}`);
      assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing getKnownTelemetryAdapterIds() entry: ${id}`);
      assert.equal(
        validateSingleErrorEvent({
          schemaVersion: 1,
          version: '2.8.32',
          runtime: 'workers',
          os: 'cloudflare',
          arch: 'v8',
          mode: 'hub',
          spanName: 'edgefetch.scrape',
          adapterId: id,
          wafVendor: '',
          httpStatus: 500,
          errorClass: 'timeout',
        }).ok,
        true,
        `Collector validateSingleErrorEvent rejected adapterId: ${id}`,
      );
    }

    const arcgis = getDeclarativeSiteAdapters().find((a) => a.id === 'arcgis');
    assert.ok(arcgis);
    assert.deepEqual(arcgis.domains, ['services.arcgis.com'], 'arcgis.yaml must be narrowed to services.arcgis.com');
    assert.equal(arcgis.universalEngine, true, 'arcgis.yaml must preserve universalEngine: true');

    const dkan = getDeclarativeSiteAdapters().find((a) => a.id === 'dkan');
    assert.ok(dkan);
    assert.equal(dkan.universalEngine, true);
    for (const forbiddenDkan of ['data.cms.gov', 'healthdata.gov']) {
      assert.equal(dkan.domains.includes(forbiddenDkan), false, `#214 dkan must NOT claim ${forbiddenDkan}`);
    }

    const ods = getDeclarativeSiteAdapters().find((a) => a.id === 'opendatasoft');
    assert.ok(ods);
    assert.equal(ods.strictRobots, true, '#215 opendatasoft must enforce strictRobots');
    assert.equal(
      resolveSiteExtractorTwin('https://public.opendatasoft.com/explore/assets/geonames-all-cities-with-a-population-1000/'),
      null,
      '#215 opendatasoft must NOT rewrite HTML /explore/ URLs to robots-disallowed /api/',
    );

    const govdeliv = getDeclarativeSiteAdapters().find((a) => a.id === 'granicus-govdelivery');
    assert.ok(govdeliv);
    assert.equal(
      resolveSiteExtractorTwin('https://content.govdelivery.com/accounts/ILEVANSTON/bulletins/4345149'),
      null,
      '#202 granicus-govdelivery must NOT rewrite HTML bulletins to .rss',
    );

    const junar = getDeclarativeSiteAdapters().find((a) => a.id === 'junar-tyler-data');
    assert.ok(junar);
    assert.equal(
      junar.domains.some((d) => d.includes('socrata.com')),
      false,
      '#216 junar-tyler-data must NOT claim *.socrata.com',
    );

    for (const strictId of ['primegov', 'agenda-portal-pack', 'public-bid-portals', 'boarddocs', 'opendatasoft']) {
      const a = getDeclarativeSiteAdapters().find((x) => x.id === strictId);
      assert.ok(a?.strictRobots, `${strictId} must enforce strictRobots: true`);
    }

    const arcHubPol = resolveAdapterPolicyForUrl('https://hub.arcgis.com/api/v3/datasets');
    assert.equal(arcHubPol.adapterId, 'arcgis-hub');
    const arcHubTwin = resolveSiteExtractorTwin('https://opendata.dc.gov/api/v3/datasets?page[size]=1');
    assert.ok(arcHubTwin && arcHubTwin.id === 'arcgis-hub');
    assert.ok(arcHubTwin.fetchUrl.includes('fields%5Bdatasets%5D='), '#213 arcgis-hub must project sparse fields[datasets]');

    const ccTwin = resolveSiteExtractorTwin('https://mauicounty.portal.civicclerk.com/');
    assert.ok(ccTwin && ccTwin.fetchUrl === 'https://mauicounty.api.civicclerk.com/v1/Events?$top=25');

    const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
    for (const forbidden of [
      '*.civicclerk.com',
      '*.primegov.com',
      '*.escribemeetings.com',
      '*.novusagenda.com',
      '*.civicweb.net',
      '*.opengov.com',
      '*.bonfirehub.com',
      '*.hub.arcgis.com',
      '*.opendata.arcgis.com',
      '*.opendatasoft.com',
      '*.junar.com',
    ]) {
      const crossBlock = compileSrc.slice(
        compileSrc.indexOf('APPROVED_CROSS_DOMAIN_TWIN_HOSTS'),
        compileSrc.indexOf('APPROVED_WILDCARD_DOMAIN_PATTERNS'),
      );
      assert.equal(crossBlock.includes(forbidden), false, `Rule 7 violation: ${forbidden} must never be in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
    }
  });

  test('Wave 3 B1 Category A: All 16 fixtures pass positive, RequestTracer edgefetch.adapter_id, and >=4 negative checks', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    for (const slug of WAVE3_B1_CAT_A_IDS) {
      const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as GovFixture;
      assert.equal(fx.adapterId, slug);
      assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

      if (fx.mode === 'twin') {
        const twin = resolveSiteExtractorTwin(fx.inputUrl);
        assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
        if (fx.expectedFetchUrl) {
          assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
        }
        const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
        assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
        if (fx.expectTitleIncludes) {
          assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
        }
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
        if (out.records) {
          assert.ok(out.records.length <= 50, `${slug}: records[] exceeds 50`);
        }

        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
        await scTracer.withSpan('edgefetch.scrape', async () => {
          scRes = await executeScrapeCall({
            payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
            env: {},
            tracer: scTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [
                    {
                      id: req.id,
                      url: fx.expectedFetchUrl || fx.inputUrl,
                      outcome: 'ok',
                      status: 200,
                      contentType: 'application/json',
                      body: fx.mockPayload,
                    },
                  ],
                }),
              };
            },
          });
        });
        assert.equal(scRes.status, 200, `${slug} scrape failed: ${JSON.stringify(scRes.body)}`);
        assert.equal(scRes.body.extractorId, slug);
        assert.equal(scRes.body.contentState, 'active');
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
        await exTracer.withSpan('edgefetch.extract', async () => {
          exRes = await executeExtractCall({
            payload: { urls: [fx.inputUrl], noCache: true },
            env: {},
            tracer: exTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [
                    {
                      id: req.id,
                      url: fx.expectedFetchUrl || fx.inputUrl,
                      outcome: 'ok',
                      status: 200,
                      contentType: 'application/json',
                      body: fx.mockPayload,
                    },
                  ],
                }),
              };
            },
          });
        });
        assert.equal(exRes.status, 200);
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);

        for (const nc of fx.negativeCases) {
          if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
            assert.equal(
              isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
              false,
              `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
            );
          } else {
            const neg = twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd);
            assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
          }
        }
      } else {
        const postOut = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
        assert.ok(postOut && postOut.extractorId === slug, `${slug}: postExtractHtml failed`);
        if (fx.expectTitleIncludes && postOut.title) {
          assert.ok(postOut.title.includes(fx.expectTitleIncludes), `${slug}: title "${postOut.title}" missing "${fx.expectTitleIncludes}"`);
        }
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(postOut.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
        if (postOut.records) {
          assert.ok(postOut.records.length <= 50, `${slug}: records[] exceeds 50`);
        }

        const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
        let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
        await scTracer.withSpan('edgefetch.scrape', async () => {
          scRes = await executeScrapeCall({
            payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
            env: {},
            tracer: scTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
                }),
              };
            },
          });
        });
        assert.equal(scRes.status, 200);
        assert.equal(scRes.body.extractorId, slug);
        assert.equal(scRes.body.contentState, 'active', `${slug}: golden HTML case must classify active`);
        assert.equal(scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'], slug);

        const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
        let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
        await exTracer.withSpan('edgefetch.extract', async () => {
          exRes = await executeExtractCall({
            payload: { urls: [fx.inputUrl], noCache: true },
            env: {},
            tracer: exTracer,
            executeHubFetch: async (_target, body) => {
              const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
              return {
                status: 200,
                via: 'hub:overflow',
                bodyText: JSON.stringify({
                  results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
                }),
              };
            },
          });
        });
        assert.equal(exRes.status, 200);
        assert.equal(exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], slug);

        for (const nc of fx.negativeCases) {
          const targetUrl = nc.finalUrl || fx.inputUrl;
          const negPost = postExtractHtml(nc.payload, targetUrl, '');
          assert.equal(negPost, null, `${slug}:${nc.name} must return null`);
        }
      }

      // End-to-end negativeCases through executeScrapeCall and executeExtractCall -> never contentState: "active"
      for (const nc of fx.negativeCases) {
        const ncStatus = nc.status ?? 200;
        const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
        const itemContentType = nc.payload.trimStart().startsWith('<') ? 'text/html' : 'application/json';
        const hubMock = async (_target: unknown, body: string) => {
          const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
          const req = parsed.requests?.[0];
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [
                {
                  id: req?.id ?? 'neg-1',
                  url: req?.url ?? fx.inputUrl,
                  finalUrl: ncFinal,
                  outcome: 'ok',
                  status: ncStatus,
                  contentType: itemContentType,
                  body: nc.payload,
                },
              ],
            }),
          };
        };

        const scNeg = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        assert.notEqual(
          (scNeg.body as { contentState?: string }).contentState,
          'active',
          `scrape ${slug}:${nc.name} must not return contentState=active`,
        );

        const exNeg = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        const exFirst = ((exNeg.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
        assert.notEqual(
          exFirst?.contentState,
          'active',
          `extract ${slug}:${nc.name} must not return contentState=active`,
        );
      }
    }
  });

  test('Wave 3 B1 Category A: Laserfiche ?cr=1, Accela Default.aspx, EnerGov SPA & BidNet login_wall guardrails', async () => {
    resetIsolateBudgetForTests();

    // #208 Laserfiche WebLink ?cr=1 / STR_ERROR_PAGE_TITLE / INDEX_COOKIE_WARNING rejected
    assert.equal(
      postExtractHtml(
        '<!doctype html><html><head><title>STR_ERROR_PAGE_TITLE</title></head><body><p id="ErrorMsg">INDEX_COOKIE_WARNING</p></body></html>',
        'https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1',
        '',
      ),
      null,
    );

    // #209 Accela Default.aspx without permit spans rejected
    assert.equal(
      postExtractHtml(
        '<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><input name="txtSearch" /></form></body></html>',
        'https://aca-prod.accela.com/SANDIEGO/Default.aspx',
        '',
      ),
      null,
    );

    // #210 Tyler EnerGov unhydrated AngularJS shell rejected
    assert.equal(
      postExtractHtml(
        '<!doctype html><html ng-app="app.main"><head><title>SelfService Public Site</title></head><body><h1>Welcome to portal home</h1><div ui-view></div></body></html>',
        'https://energovweb.capecoral.gov/EnerGovProd/selfservice',
        '',
      ),
      null,
    );

    // #212 Public BidNet solicitation with header .loginWindow succeeds as active; gated detail classifies as login_wall
    const bidFx = JSON.parse(readFileSync(resolveAdapterFixturePath('public-bid-portals'), 'utf8')) as GovFixture;
    const gated = bidFx.negativeCases.find((c) => c.name === 'login-wall-gated-detail')!;
    const gatedRes = await executeScrapeCall({
      payload: { url: bidFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: gated.payload }],
          }),
        };
      },
    });
    assert.equal(gatedRes.body.contentState, 'login_wall', '#212 login-gated bid detail must classify as login_wall');
  });

  test('Wave 3 B1 Category A: Challenger regressions (#214 DKAN exclusions, #212 concise BidNet, #208 Laserfiche ?cr=1, #209 Accela Default.aspx)', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    // #214 dkan resolves data.healthcare.gov, #297 medicaid-nadac owns data.medicaid.gov, and dkan NEVER claims data.cms.gov or healthdata.gov
    assert.equal(
      resolveSiteExtractorTwin('https://data.healthcare.gov/dataset/e4rr-zk4i')?.id,
      'dkan',
    );
    assert.equal(
      resolveSiteExtractorTwin('https://data.medicaid.gov/dataset/ae4d5347-5137-5f6c-b66c-3420fa0316d8')?.id,
      'medicaid-nadac',
    );
    for (const u of [
      'https://data.cms.gov/dataset/mj5m-pzi6',
      'https://data.cms.gov/api/1/metastore/schemas/dataset/items/mj5m-pzi6',
      'https://healthdata.gov/dataset/my-dataset',
      'https://healthdata.gov/api/1/metastore/schemas/dataset/items/my-dataset',
      'https://www.healthdata.gov/dataset/my-dataset',
    ]) {
      const twin = resolveSiteExtractorTwin(u);
      assert.notEqual(twin?.id, 'dkan', `#214 dkan must NEVER claim twin for ${u}`);
    }
    const dkanHtmlSample =
      '<!doctype html><html><head><title>Dataset - DKAN</title><script type="application/ld+json">{"@type":"Dataset","name":"Medicaid Rebate","description":"Dataset summary."}</script></head><body><h1>Medicaid Rebate</h1></body></html>';
    for (const u of [
      'https://data.cms.gov/dataset/mj5m-pzi6',
      'https://healthdata.gov/dataset/my-dataset',
      'https://www.healthdata.gov/dataset/my-dataset',
    ]) {
      const ext = postExtractHtml(dkanHtmlSample, u, '');
      assert.notEqual(ext?.extractorId, 'dkan', `#214 dkan must NEVER match HTML on ${u}`);
    }

    // #212 Concise (<65w) public BidNet solicitation with header .loginWindow password input stays active
    const conciseBidHtml =
      '<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body>' +
      '<header><div class="loginWindow"><input type="password" name="pwd"/><a href="/login">Login</a></div></header>' +
      '<main><h1>RFP-2026-101 - Snow Plowing</h1>' +
      '<div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div>' +
      '<div class="mets-field"><div class="mets-field-label">Closing Date</div><div class="mets-field-body">2026-12-20</div></div>' +
      '<div class="mets-field"><div class="mets-field-label">Location</div><div class="mets-field-body">Denver, CO</div></div>' +
      '</main></body></html>';
    const bidRes = await executeScrapeCall({
      payload: { url: 'https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657', discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: conciseBidHtml }],
          }),
        };
      },
    });
    assert.equal(bidRes.body.extractorId, 'public-bid-portals');
    assert.equal(bidRes.body.contentState, 'active', '#212 concise public BidNet solicitation must classify as active');

    // #208 Laserfiche single-marker & >=60w ?cr=1 shells -> empty_shell (never active)
    const lfCases = [
      {
        name: 'STR_ERROR_PAGE_TITLE only',
        url: 'https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1',
        html: '<!doctype html><html><head><title>STR_ERROR_PAGE_TITLE</title></head><body><p>Cookies required.</p></body></html>',
      },
      {
        name: 'INDEX_COOKIE_WARNING only',
        url: 'https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1',
        html: '<!doctype html><html><head><title>WebLink</title></head><body><p id="ErrorMsg">INDEX_COOKIE_WARNING</p></body></html>',
      },
      {
        name: '?cr=1 >=60w cookie help text',
        url: 'https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1',
        html: `<!doctype html><html><head><title>WebLink</title></head><body><h1>Cookies Required</h1><p>${'Please enable browser cookies in your browser preferences to continue using WebLink repository browsing. '.repeat(6)}</p></body></html>`,
      },
    ];
    for (const tc of lfCases) {
      const res = await executeScrapeCall({
        payload: { url: tc.url, discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: tc.url, outcome: 'ok', status: 200, contentType: 'text/html', body: tc.html }],
            }),
          };
        },
      });
      assert.equal(res.body.contentState, 'empty_shell', `#208 ${tc.name} must classify as empty_shell`);
    }

    // #209 Accela Default.aspx "Message Bar" / aspnetForm (short & welcome-copy) -> empty_shell (never active)
    const accelaVariants = [
      '<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><input name="txtSearch"/></form></body></html>',
      `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><p>${'Welcome to the municipal Accela Citizen Access online permitting portal where residents can search records and inspect applications. '.repeat(5)}</p><input name="txtSearch"/></form></body></html>`,
    ];
    for (const html of accelaVariants) {
      const res = await executeScrapeCall({
        payload: { url: 'https://aca-prod.accela.com/SANDIEGO/Default.aspx', discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: html }],
            }),
          };
        },
      });
      assert.equal(res.body.contentState, 'empty_shell', '#209 Accela Default.aspx shell must classify as empty_shell');
    }

    // Iteration 3 Challenger bypass vectors (#212 sign in to download, #212 .loginWindow inside <main>, #208 empty MetadataPanel, #209 <label for="lblPermitNumber">)
    const bidHeaderPlusSignInDownload =
      '<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body>' +
      '<header><div class="loginWindow"><input type="password" name="pwd"/></div></header>' +
      '<main><h1>RFP-2026-101 - Snow Plowing</h1><p>Please sign in to download the RFP package.</p>' +
      '<div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div>' +
      '</main></body></html>';
    const bidMainLoginWindow =
      '<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body>' +
      '<main><h1>RFP-2026-101 - Snow Plowing</h1>' +
      '<div class="loginWindow"><form action="/login"><input type="text" name="user"/><input type="password" name="pwd"/></form></div>' +
      '<div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div>' +
      '</main></body></html>';
    for (const [label, html] of [
      ['header password + sign in to download', bidHeaderPlusSignInDownload],
      ['.loginWindow inside <main>', bidMainLoginWindow],
    ] as const) {
      const res = await executeScrapeCall({
        payload: { url: 'https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657', discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: html }],
            }),
          };
        },
      });
      assert.equal(res.body.contentState, 'login_wall', `#212 ${label} must classify as login_wall`);
    }

    const lfEmptyMetadataPanel =
      '<!doctype html><html><head><title>Cookies Required</title></head><body><h1>Cookies Required</h1><div id="MetadataPanel"></div>' +
      `<p>${'Please enable browser cookies in your browser preferences to continue using WebLink repository browsing. '.repeat(6)}</p></body></html>`;
    const lfEmptyRes = await executeScrapeCall({
      payload: { url: 'https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1&cr=1', discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: lfEmptyMetadataPanel }],
          }),
        };
      },
    });
    assert.equal(lfEmptyRes.body.contentState, 'empty_shell', '#208 ?cr=1 empty MetadataPanel must classify as empty_shell');

    const accelaLabelForHtml =
      '<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1>' +
      '<form id="aspnetForm"><label for="lblPermitNumber">Permit Number</label><input id="lblPermitNumber" name="txtSearch"/></form></body></html>';
    const accelaLabelRes = await executeScrapeCall({
      payload: { url: 'https://aca-prod.accela.com/SANDIEGO/Default.aspx', discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: accelaLabelForHtml }],
          }),
        };
      },
    });
    assert.equal(accelaLabelRes.body.contentState, 'empty_shell', '#209 Default.aspx <label for="lblPermitNumber"> must classify as empty_shell');

    // Iteration 4 Challenger regressions: 75w BidNet gate copy, 75w .loginWindow in <main>, post-</main> .loginWindow (scrape + extract), plus 82w positive stays active
    const bidSummary75w =
      'Qualified civil engineering consulting firms provide roadway design, drainage analysis, signal timing, utility coordination, and public outreach support. '.repeat(4);
    const bidUrl = 'https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443656';
    const iter4Vectors: Array<[string, string]> = [
      [
        '75w login required',
        `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>202686685 - Roadway Improvements</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>${bidSummary75w}Login required to download solicitation attachments.</p></main></body></html>`,
      ],
      [
        '75w register to download',
        `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>202686685 - Roadway Improvements</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>${bidSummary75w}Please register to download the complete RFP package.</p></main></body></html>`,
      ],
      [
        '75w must be logged in',
        `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/></div></header><main><h1>202686685 - Roadway Improvements</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>${bidSummary75w}You must be logged in to view bid documents.</p></main></body></html>`,
      ],
      [
        '75w .loginWindow in <main>',
        `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><main><h1>202686685 - Roadway Improvements</h1><div class="loginWindow"><form action="/login"><input type="text" name="user"/><input type="password" name="pwd"/></form></div><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>${bidSummary75w}</p></main></body></html>`,
      ],
      [
        'post-</main> .loginWindow',
        `<!doctype html><html><head><title>202686685 - Roadway Improvements</title></head><body><main><h1>202686685 - Roadway Improvements</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><p>${bidSummary75w}</p></main><div class="loginWindow"><form><input type="password" name="pwd"/></form></div></body></html>`,
      ],
    ];
    for (const [label, html] of iter4Vectors) {
      const mockBidFetch = async (_t: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: html }],
          }),
        };
      };
      const scVec = await executeScrapeCall({
        payload: { url: bidUrl, discoverLlmsTxt: false, noCache: true },
        env: {},
        executeHubFetch: mockBidFetch,
      });
      assert.equal(scVec.body.contentState, 'login_wall', `scrape #212 ${label} must classify as login_wall`);
      const exVec = await executeExtractCall({
        payload: { urls: [bidUrl], noCache: true },
        env: {},
        executeHubFetch: mockBidFetch,
      });
      const exFirst = ((exVec.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.equal(exFirst?.contentState, 'login_wall', `extract #212 ${label} must classify as login_wall`);
    }

    // Confirm 82w positive BidNet fixture stays active in both executeScrapeCall and executeExtractCall
    const bidFx = JSON.parse(readFileSync(resolveAdapterFixturePath('public-bid-portals'), 'utf8')) as GovFixture;
    const mockPositiveBidFetch = async (_t: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, finalUrl: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: bidFx.mockPayload }],
        }),
      };
    };
    const scPos82 = await executeScrapeCall({
      payload: { url: bidFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: mockPositiveBidFetch,
    });
    assert.equal(scPos82.body.extractorId, 'public-bid-portals');
    assert.equal(scPos82.body.contentState, 'active', 'scrape #212 82w positive BidNet fixture must stay active');
    const exPos82 = await executeExtractCall({
      payload: { urls: [bidFx.inputUrl], noCache: true },
      env: {},
      executeHubFetch: mockPositiveBidFetch,
    });
    const exPosFirst = ((exPos82.body as { results?: Array<{ contentState?: string; extractorId?: string }> }).results ?? [])[0];
    assert.equal(exPosFirst?.extractorId, 'public-bid-portals');
    assert.equal(exPosFirst?.contentState, 'active', 'extract #212 82w positive BidNet fixture must stay active');
  });
}
