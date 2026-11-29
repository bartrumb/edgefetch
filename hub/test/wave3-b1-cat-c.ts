import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer } from '../src/otel';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

export const WAVE3_B1_CAT_C_IDS = [
  'neogov',
  'bullhorn-career-portal',
  'taleo-full',
  'paradox-olivia',
  'staffing-ats-pack',
  'smb-ats-full',
  'edu-job-boards',
  'healthcare-careers',
] as const;

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B1CatCTests(): void {
  test('Wave 3 B1 Category C: All 8 adapter IDs registered in manifests and telemetry allowlists, zero careers.<x>.com claims, and sap-rmk-jibe compatibility', () => {
    const registered = new Map(DECLARATIVE_SITE_ADAPTERS.map((a) => [a.id, a]));
    for (const id of WAVE3_B1_CAT_C_IDS) {
      assert.ok(registered.has(id), `Missing Wave 3 B1 Cat C manifest: ${id}`);
      assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing KNOWN_TELEMETRY_ADAPTER_IDS entry: ${id}`);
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
      const adapter = registered.get(id)!;
      for (const d of adapter.domains) {
        assert.equal(
          /^careers\.[^*]+\.com$/i.test(d),
          false,
          `${id} must NEVER claim careers.<x>.com domain ${d} (sap-rmk-jibe owns careers.*.com)`,
        );
      }
    }

    // sap-rmk-jibe still owns careers.symplr.com Jibe API & careers.rivian.com
    assert.equal(resolveSiteExtractorTwin('https://careers.symplr.com/api/jobs?page=1&limit=5')?.id, 'jibe-careers');
    assert.equal(resolveSiteExtractorTwin('https://careers.rivian.com/api/jobs?page=1&limit=25')?.id, 'jibe-careers');

    // Cat C exempted jobs.*.com hosts resolve to Cat C, not sap-rmk-jibe
    assert.equal(resolveSiteExtractorTwin('https://jobs.chronicle.com/jobsrss/?countrycode=US')?.id, 'edu-job-boards');
    assert.equal(resolveSiteExtractorTwin('https://jobs.crelate.com/portal/promotive/rss')?.id, 'staffing-ats-pack-crelate-rss');
    assert.equal(resolveSiteExtractorTwin('https://jobs.manatal.com/manatal')?.id, 'smb-ats-full-manatal');
  });

  test('Wave 3 B1 Category C: All 8 golden fixtures pass positive & >=4 negative checks', () => {
    for (const slug of WAVE3_B1_CAT_C_IDS) {
      const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as {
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
        assert.ok(twin && (twin.id === slug || twin.id.startsWith(`${slug}-`)), `${slug}: expected twin for ${fx.inputUrl}`);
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
        const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
        assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
        if (fx.expectTitleIncludes) {
          assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
        }
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
        }
        for (const nc of fx.negativeCases) {
          if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
            const isErrRedirect = isTwinRedirectedToErrorPage(fx.inputUrl, { finalUrl: nc.finalUrl });
            const negOut = postExtractHtml(nc.payload, nc.finalUrl, '');
            assert.ok(isErrRedirect || negOut === null, `${slug}:${nc.name} redirect/negative HTML must not be active`);
          } else {
            const negOut = postExtractHtml(nc.payload, fx.inputUrl, '');
            assert.equal(negOut, null, `${slug}:${nc.name} must return null`);
          }
        }
      }
    }
  });

  test('Wave 3 B1 Category C: End-to-end scrape/extract RequestTracer adapter_id, Taleo POST, Chronicle RSS, & negative contentState checks', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    // 1. Taleo POST twin contract + SSR FreeMarker HTML fallback
    const taleoTwin = resolveSiteExtractorTwin(
      'https://chicago.taleo.net/careersection/rest/jobboard/searchjobs?lang=en&portal=101430233',
    );
    assert.ok(taleoTwin && taleoTwin.id.startsWith('taleo-full'));
    assert.equal(taleoTwin.method, 'POST');
    assert.ok(taleoTwin.requestBody && taleoTwin.requestBody.includes('"pageNo":1'));
    const taleoSsr = postExtractHtml(
      '<!doctype html><html><head><title>Job Description - Municipal Budget Analyst</title></head><body><h1 class="titlepage">Municipal Budget Analyst</h1><div class="mastercontentpanel3"><p>Prepare and monitor multi-year municipal capital budgets across city departments.</p></div></body></html>',
      'https://chicago.taleo.net/careersection/100/jobdetail.ftl?job=40128',
      '',
    );
    assert.equal(taleoSsr?.extractorId, 'taleo-full');

    // 2. All 8 fixtures positive + negative end-to-end via executeScrapeCall & executeExtractCall
    for (const slug of WAVE3_B1_CAT_C_IDS) {
      const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as {
        mode: 'twin' | 'html';
        inputUrl: string;
        expectedFetchUrl?: string;
        mockPayload: string;
        expectMarkdownIncludes: string[];
        negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
      };
      const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
      const contentType = fx.mode === 'twin' ? 'application/json' : 'text/html';

      const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
      await sTracer.withSpan('edgefetch.scrape', async () => {
        const res = await executeScrapeCall({
          payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
          env: {},
          tracer: sTracer,
          executeHubFetch: async (_t, body) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
              }),
            };
          },
        });
        assert.equal(res.status, 200, `${slug} scrape failed`);
        assert.equal(res.body.extractorId, slug, `${slug} extractorId mismatch`);
        for (const needle of fx.expectMarkdownIncludes) {
          assert.ok(String(res.body.markdown).includes(needle), `${slug} scrape markdown missing "${needle}"`);
        }
      });
      assert.equal(
        sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
        slug,
      );

      const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
      await eTracer.withSpan('edgefetch.extract', async () => {
        const res = await executeExtractCall({
          payload: { urls: [fx.inputUrl], noCache: true },
          env: {},
          tracer: eTracer,
          executeHubFetch: async (_t, body) => {
            const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
            return {
              status: 200,
              via: 'hub:overflow',
              bodyText: JSON.stringify({
                results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType, body: fx.mockPayload }],
              }),
            };
          },
        });
        assert.equal(res.status, 200, `${slug} extract failed`);
      });
      assert.equal(
        eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
        slug,
      );

      // Every negativeCase must never yield contentState === 'active'
      for (const nc of fx.negativeCases) {
        const ncStatus = nc.status ?? 200;
        const ncFinal = nc.finalUrl || fetchUrl;
        const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;
        const hubMock = async (_target: unknown, body: string) => {
          const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
          const req = parsed.requests?.[0];
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [
                {
                  id: req?.id ?? 'neg-cat-c',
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

    // 3. Chronicle RSS twin formatting test
    const chrRssTwin = resolveSiteExtractorTwin('https://jobs.chronicle.com/jobsrss/?countrycode=US');
    assert.ok(chrRssTwin);
    const chrXml = '<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Chronicle</title><item><title>Assistant Professor of Biology</title><link>https://jobs.chronicle.com/job/999001/bio</link><category>Biology</category><pubDate>Thu, 19 Nov 2026 12:00:00 GMT</pubDate></item></channel></rss>';
    const chrOut = chrRssTwin.formatTwin(chrXml, 'https://jobs.chronicle.com/jobsrss/?countrycode=US', noopHtmlToMd);
    assert.ok(chrOut && chrOut.markdown.includes('Assistant Professor of Biology'));

    // 4. NeoGov strict_robots: true policy & careers.symplr.com isolation
    const neoPolicy = resolveAdapterPolicyForUrl('https://www.governmentjobs.com/careers/lacounty');
    assert.equal(neoPolicy.strictRobots, true);
    const symplrOut = postExtractHtml(
      '<!doctype html><html><head><title>symplr Careers</title><script type="application/ld+json">{"@type":"JobPosting","title":"Senior DevOps Engineer","description":"Manage cloud systems."}</script></head><body><h1>Senior DevOps Engineer</h1></body></html>',
      'https://careers.symplr.com/jobs/2662',
      '',
    );
    assert.notEqual(symplrOut?.extractorId, 'healthcare-careers');

    // 5. #233 healthcare-careers must NOT hijack #229 paradox-olivia when a stray "symplr" mention appears on custom host
    const paradoxWithSymplrMention =
      '<!doctype html><html lang="en"><head><title>Registered Nurse | Memorial Health</title>' +
      '<script src="https://cdn.paradox.ai/olivia.js"></script>' +
      '<script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Registered Nurse","hiringOrganization":{"@type":"Organization","name":"Memorial Health"},"description":"<p>Provide patient care across inpatient units.</p>"}</script>' +
      '</head><body><h1>Registered Nurse</h1><div>Powered by symplr legacy link</div></body></html>';
    const memorialOut = postExtractHtml(
      paradoxWithSymplrMention,
      'https://careers.memorialhealth.org/jobs/123',
      '',
    );
    assert.equal(memorialOut?.extractorId, 'paradox-olivia', '#233 healthcare-careers must not hijack #229 paradox-olivia');
  });
}
