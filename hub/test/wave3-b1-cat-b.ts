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

import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

const WAVE3_B1_EDU_IDS = [
  'finalsite',
  'blackboard-wcm',
  'edlio-thrillshare',
  'acalog',
  'courseleaf',
  'coursedog',
  'canvas-public-courses',
  'edx-coursera',
  'schema-course',
] as const;

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B1CatBTests(): void {
  test('Wave 3 B1 Category B: All 9 Education adapters registered with public-records category, telemetry IDs, and policy constraints', () => {
    const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

    for (const id of WAVE3_B1_EDU_IDS) {
      const adapter = registered.get(id);
      assert.ok(adapter, `Missing Wave 3 B1 Category B manifest: ${id}`);
      assert.equal(adapter.category, 'public-records', `${id} must use category: public-records`);
      assert.notEqual(adapter.authMode, 'detect-only', `${id} must not be detect-only`);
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
      assert.ok(adapter.exampleUrls.length >= 1, `${id} missing exampleUrls`);
    }

    // #220 acalog policy: strict_robots + min_interval_ms >= 2000 + no /ajax/
    const acalogPolicy = resolveAdapterPolicyForUrl('https://csulb.catalog.acalog.com/index.php');
    assert.equal(acalogPolicy.strictRobots, true);
    assert.ok((acalogPolicy.minIntervalMs ?? 0) >= 2000);
    assert.equal(
      registered.get('acalog')!.exampleUrls.some((u) => u.includes('/ajax/')),
      false,
    );

    // #217 finalsite policy: strict_robots + min_interval_ms >= 5000
    const fsPolicy = resolveAdapterPolicyForUrl('https://www.greenwichschools.org/calendar');
    assert.equal(fsPolicy.strictRobots, true);
    assert.ok((fsPolicy.minIntervalMs ?? 0) >= 5000);

    // #223 canvas-public-courses avoids canvas.instructure.com root (503)
    const canvasAdapter = registered.get('canvas-public-courses')!;
    assert.equal(
      canvasAdapter.exampleUrls.some((u) => u === 'https://canvas.instructure.com/' || u === 'https://canvas.instructure.com'),
      false,
    );

    // #225 schema-course universalEngine: true
    assert.equal(registered.get('schema-course')!.universalEngine, true);

    // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS
    const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
    const crossBlockMatch = /APPROVED_CROSS_DOMAIN_TWIN_HOSTS\s*=\s*Object\.freeze\(\s*new Map\(\[([\s\S]*?)\]\)\s*\)/.exec(compileSrc);
    assert.ok(crossBlockMatch);
    for (const id of WAVE3_B1_EDU_IDS) {
      assert.equal(crossBlockMatch[1]!.includes(`'${id}'`), false, `Rule 7 violation: ${id} added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
    }
  });

  test('Wave 3 B1 Category B: #218 blackboard-wcm excludes Finalsite /fs/ markers and #222 coursedog handles SSR + JSON API', () => {
    const finalsiteHtml =
      '<!doctype html><html><head><title>Calendar | District</title><link rel="stylesheet" href="https://resources.finalsite.net/app.css"></head>' +
      '<body><h1>District Calendar</h1><div class="fsElement fsCalendar"><div class="fsCalendarEvent"><a href="/fs/resource-manager/view/1">Calendar PDF</a></div></div></body></html>';
    const fsOut = postExtractHtml(finalsiteHtml, 'https://migrated-district.k12.example.org/calendar', '');
    assert.equal(fsOut?.extractorId, 'finalsite');

    // Coursedog public JSON API twin + 401 Unauthenticated rejection
    const cdTwin = resolveSiteExtractorTwin('https://app.coursedog.com/api/v1/cm/umn/courses/search');
    assert.ok(cdTwin && cdTwin.id === 'coursedog');
    const cdGood = cdTwin.formatTwin(
      JSON.stringify({
        data: [{ code: 'CSCI 1133', longName: 'Introduction to Computing and Programming Concepts', credits: { creditHours: { min: 4 } } }],
      }),
      'https://app.coursedog.com/api/v1/cm/umn/courses/search',
      noopHtmlToMd,
    );
    assert.ok(cdGood && cdGood.markdown.includes('CSCI 1133'));
    const cdBad = cdTwin.formatTwin(
      JSON.stringify({ error: 'Unauthenticated' }),
      'https://app.coursedog.com/api/v1/cm/umn_umntc/courses/search',
      noopHtmlToMd,
    );
    assert.equal(cdBad, null);
  });

  test('Wave 3 B1 Category B: #225 schema-course universalEngine handles Course, CourseInstance, EducationalOccupationalProgram with edgefetch.adapter_id', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    const payloads = [
      {
        url: 'https://online.univ.edu/courses/ml-101',
        needle: 'Stanford Online',
        html:
          '<!doctype html><html><head><title>Machine Learning</title><script type="application/ld+json">' +
          JSON.stringify({
            '@context': 'https://schema.org',
            '@type': 'Course',
            name: 'Machine Learning Specialization',
            courseCode: 'ML-101',
            provider: { '@type': 'CollegeOrUniversity', name: 'Stanford Online' },
            hasCourseInstance: { '@type': 'CourseInstance', courseMode: 'Online', startDate: '2026-03-01' },
          }) +
          '</script></head><body><h1>Machine Learning Specialization</h1></body></html>',
      },
      {
        url: 'https://online.univ.edu/instances/sp26',
        needle: 'Hybrid',
        html:
          '<!doctype html><html><head><title>Spring Cohort</title><script type="application/ld+json">' +
          JSON.stringify({
            '@context': 'https://schema.org',
            '@type': 'CourseInstance',
            name: 'Compilers Spring 2026',
            courseMode: 'Hybrid',
            startDate: '2026-02-10',
            instructor: { '@type': 'Person', name: 'Grace Hopper' },
          }) +
          '</script></head><body><h1>Spring Cohort</h1></body></html>',
      },
      {
        url: 'https://online.univ.edu/programs/mscs',
        needle: 'Graduate Algorithms',
        html:
          '<!doctype html><html><head><title>MSCS</title><script type="application/ld+json">' +
          JSON.stringify({
            '@context': 'https://schema.org',
            '@type': 'EducationalOccupationalProgram',
            name: 'Master of Science in Computer Science',
            provider: { '@type': 'CollegeOrUniversity', name: 'Georgia Tech' },
            numberOfCredits: '30',
            hasCourse: [{ '@type': 'Course', courseCode: 'CS 6515', name: 'Graduate Algorithms' }],
          }) +
          '</script></head><body><h1>MSCS</h1></body></html>',
      },
    ];

    for (const tc of payloads) {
      const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
      let res!: { status: number; body: Record<string, unknown> };
      await tracer.withSpan('edgefetch.scrape', async () => {
        res = await executeScrapeCall({
          payload: { url: tc.url, discoverLlmsTxt: false, noCache: true },
          env: {},
          tracer,
          executeHubFetch: async (_target: unknown, body: string) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: tc.html }],
              }),
            };
          },
        });
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.extractorId, 'schema-course');
      assert.ok(String(res.body.markdown ?? '').includes(tc.needle));
      assert.equal(
        tracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
        'schema-course',
      );
    }

    // Verify extract endpoint also tags edgefetch.adapter_id = schema-course
    const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    let exRes!: { status: number; body: { results?: Array<{ extractorId?: string; markdown?: string }> } };
    await exTracer.withSpan('edgefetch.extract', async () => {
      exRes = (await executeExtractCall({
        payload: { urls: [payloads[0]!.url], noCache: true },
        env: {},
        tracer: exTracer,
        executeHubFetch: async (_target: unknown, body: string) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: payloads[0]!.html }],
            }),
          };
        },
      })) as typeof exRes;
    });
    assert.equal(exRes.status, 200);
    assert.equal(exRes.body.results?.[0]?.extractorId, 'schema-course');
  });

  test('Wave 3 B1 Category B: #223 canvas-public-courses classifies SAML SSO as login_wall and 503 maintenance as non-active', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    const samlHtml =
      '<!doctype html><html><head><title>Sign In | University SSO</title></head>' +
      '<body><h1>University Web Login</h1><form action="/idp/profile/SAML2/Redirect/SSO"><input type="hidden" name="SAMLRequest" value="xyz"/><input type="password" name="password"/></form></body></html>';
    const samlRes = await executeScrapeCall({
      payload: { url: 'https://canvas.harvard.edu/courses/101', discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_target: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: 'https://fed.harvard.edu/idp/profile/SAML2/Redirect/SSO',
                outcome: 'ok',
                status: 200,
                contentType: 'text/html',
                body: samlHtml,
              },
            ],
          }),
        };
      },
    });
    assert.equal(samlRes.body.contentState, 'login_wall');

    const maintHtml =
      '<!doctype html><html><head><title>503 Service Unavailable</title></head>' +
      '<body><h1>Free-for-Teacher Platform</h1><p>This service is temporarily unavailable due to scheduled maintenance. Please check back soon.</p></body></html>';
    const maintRes = await executeScrapeCall({
      payload: { url: 'https://canvas.instructure.com/courses/101', discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_target: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                outcome: 'ok',
                status: 503,
                contentType: 'text/html',
                body: maintHtml,
              },
            ],
          }),
        };
      },
    });
    assert.notEqual(maintRes.body.contentState, 'active');

    // #223 SAML/IdP SSO redirect with > 110 words of explanatory login copy -> login_wall
    const longSsoCopy = 'Use your university single sign-on credentials and multi-factor authentication token to access campus courses and library resources. '.repeat(12);
    const longSamlHtml =
      '<!doctype html><html><head><title>University Web Login</title></head>' +
      `<body><h1>University Web Login</h1><form action="/idp/profile/SAML2/Redirect/SSO"><input type="hidden" name="SAMLRequest" value="xyz"/><input type="password" name="password"/></form><p>${longSsoCopy}</p></body></html>`;
    const longSamlRes = await executeScrapeCall({
      payload: { url: 'https://canvas.univ.edu/courses/101', discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_target: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: 'https://idp.univ.edu/idp/profile/SAML2/Redirect/SSO',
                outcome: 'ok',
                status: 200,
                contentType: 'text/html',
                body: longSamlHtml,
              },
            ],
          }),
        };
      },
    });
    assert.equal(longSamlRes.body.contentState, 'login_wall', '#223 SAML >110 words must classify as login_wall');

    // #218 blackboard-wcm vs #217 finalsite with >180 KB header padding before /fs/ fsElement markers -> finalsite
    const largeHeaderPad = '<!-- pad-0123456789abcdef -->'.repeat(7200); // ~194 KB
    const lateFinalsiteHtml =
      `<!doctype html><html><head><title>District News | Oakridge</title>${largeHeaderPad}</head>` +
      '<body><div class="sw-content-layout">Header</div><div class="fsElement fsCalendar"><h1>District News</h1><div class="fsCalendarEvent"><a href="/fs/pages/99">Board Meeting</a></div></div></body></html>';
    const lateFsOut = postExtractHtml(lateFinalsiteHtml, 'https://www.oakridgek12.org/news', '');
    assert.equal(lateFsOut?.extractorId, 'finalsite', '#218 blackboard-wcm must yield to #217 finalsite even past 180 KB');
  });

  test('Wave 3 B1 Category B: All 9 golden fixtures pass positive & >=4 negative checks across extractors and scrape/extract', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    for (const slug of WAVE3_B1_EDU_IDS) {
      const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
        adapterId: string;
        mode: 'twin' | 'html';
        inputUrl: string;
        expectedFetchUrl?: string;
        mockPayload: string;
        expectTitleIncludes?: string;
        expectMarkdownIncludes: string[];
        negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
      };
      assert.equal(fx.adapterId, slug);
      assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

      if (fx.mode === 'twin') {
        const twin = resolveSiteExtractorTwin(fx.inputUrl);
        assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
        if (fx.expectedFetchUrl) {
          assert.equal(twin.fetchUrl, fx.expectedFetchUrl);
        }
        const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
        assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin failed`);
        if (fx.expectTitleIncludes) {
          assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
        }
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
      } else {
        const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
        assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
        if (fx.expectTitleIncludes) {
          assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
        }
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
      }

      for (const nc of fx.negativeCases) {
        const ncStatus = nc.status ?? 200;
        const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
        const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : 'application/json';

        if (fx.mode === 'twin') {
          if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
            assert.equal(
              isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
              false,
              `${slug}:${nc.name} redirect must be rejected`,
            );
          } else {
            const twin = resolveSiteExtractorTwin(fx.inputUrl);
            const neg = twin ? twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd) : null;
            assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must not produce twin markdown`);
          }
        } else {
          if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
            const isErrRedirect = isTwinRedirectedToErrorPage(fx.inputUrl, { finalUrl: nc.finalUrl });
            const negOut = postExtractHtml(nc.payload, nc.finalUrl, '');
            assert.ok(isErrRedirect || negOut === null, `${slug}:${nc.name} redirect/negative HTML must not match`);
          } else {
            const negOut = postExtractHtml(nc.payload, fx.inputUrl, '');
            assert.equal(negOut, null, `${slug}:${nc.name} must return null`);
          }
        }

        const hubMock = async (_target: unknown, body: string) => {
          const req = (JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> }).requests?.[0];
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [
                {
                  id: req?.id ?? 'neg-edu',
                  url: req?.url ?? fx.inputUrl,
                  finalUrl: ncFinal,
                  outcome: 'ok',
                  status: ncStatus,
                  contentType: itemCt,
                  body: nc.payload,
                },
              ],
            }),
          };
        };

        const scRes = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        assert.notEqual(
          (scRes.body as { contentState?: string }).contentState,
          'active',
          `scrape ${slug}:${nc.name} must not return contentState=active`,
        );

        const exRes = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
        assert.notEqual(
          exFirst?.contentState,
          'active',
          `extract ${slug}:${nc.name} must not return contentState=active`,
        );
      }
    }
  });
}
