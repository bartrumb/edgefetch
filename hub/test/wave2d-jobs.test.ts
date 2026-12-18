import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';
import { USER_AGENT_PROFILES } from './support/adapter-policy.ts';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer } from '../src/otel';

import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

const WAVE2D_JOBS_IDS = [
  'usajobs',
  'midmarket-career-portals',
  'hourly-smb-ats',
  'enterprise-ats-full',
  'tech-job-boards-jsonld',
  'state-workforce-boards',
] as const;

function createMemoryR2Bucket() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        body: new ReadableStream({
          start(c) {
            c.enqueue(new TextEncoder().encode(hit.body));
            c.close();
          },
        }),
        text: async () => hit.body,
        json: async () => JSON.parse(hit.body),
      };
    },
    async put(key: string, value: string | ArrayBuffer | ArrayBufferView, opts?: { customMetadata?: Record<string, string> }) {
      const body =
        typeof value === 'string'
          ? value
          : new TextDecoder().decode(value instanceof ArrayBuffer ? value : value.buffer);
      objects.set(key, { body, customMetadata: opts?.customMetadata });
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket & { objects: Map<string, { body: string; customMetadata?: Record<string, string> }> };
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2D Category S: All 6 US Jobs adapter IDs registered in manifests and telemetry allowlists, and Rule 7 allowlists untouched', () => {
  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));
  for (const id of WAVE2D_JOBS_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2D Category S manifest: ${id}`);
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
      `Missing telemetry/src/index.ts entry: ${id}`,
    );
  }

  // Rule 7: Zero additions to APPROVED_WILDCARD_DOMAIN_PATTERNS / APPROVED_CROSS_DOMAIN_TWIN_HOSTS
  // and zero careers.* / jobs.*.com collisions in Category S top-level domains.
  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  for (const forbiddenWildcard of ['*.paycomonline.net', '*.paycomonline.com', '*.eightfold.ai', '*.avature.net', '*.csod.com', '*.applicantpro.com', '*.workstream.us', '*.usnlx.com']) {
    assert.equal(compileSrc.includes(`'${forbiddenWildcard}'`), false, `Rule 7 violation: ${forbiddenWildcard}`);
  }
  for (const id of WAVE2D_JOBS_IDS) {
    const adapter = registered.get(id)!;
    for (const d of adapter.domains) {
      assert.equal(d.includes('*'), false, `${id} must not claim wildcard domain ${d}`);
      assert.equal(
        ['careers.phenom.com', 'careers.hireology.com', 'jobs.clearcompany.com', 'jobs.workstream.us', 'jobs.myflorida.com'].includes(d),
        false,
        `${id} must not claim colliding domain ${d} at top level`,
      );
    }
    for (const ex of adapter.exampleUrls) {
      for (const disallowed of ['governmentjobs.com', 'workintexas.com', 'recruitingbypaycor.com', '/api/apply/v2/jobs', '/v4/ats/web.php/jobs']) {
        assert.equal(ex.toLowerCase().includes(disallowed), false, `${id} exampleUrl ${ex} contains disallowed ${disallowed}`);
      }
    }
  }
});

test('Wave 2D Category S: Zero collision with Wave 1 ukg-paylocity-dover, enterprise-ats & sap-rmk-jibe', () => {
  // Wave 1 twins still win on their hosts.
  // A Paylocity board page has no twin (the feed is not keyed by the board's guid); its direct feed URL does.
  assert.equal(resolveSiteExtractorTwin('https://recruiting.paylocity.com/recruiting/api/feed/jobs/aaaa-bbbb-cccc')?.id, 'ukg-paylocity-dover');
  assert.equal(resolveSiteExtractorTwin('https://recruiting.paylocity.com/Recruiting/Jobs/All/aaaa-bbbb-cccc'), null);
  assert.equal(resolveSiteExtractorTwin('https://acme.fa.us2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/requisitions')?.id, 'oracle-hcm-board');
  assert.equal(resolveSiteExtractorTwin('https://careers.rivian.com/api/jobs?page=1&limit=25')?.id, 'jibe-careers');

  // Wave 1 HTML routes still win on their hosts.
  const ukgRes = postExtractHtml(
    '<!doctype html><html><head><title>UKG</title><script>window.__PRELOADED_STATE__ = {"opportunities":[{"Id":"opp-1","Title":"Account Executive","Location":"Austin, TX"}]};</script></head><body><h1>Account Executive</h1></body></html>',
    'https://recruiting.ultipro.com/ACM1001/JobBoard/11111111-2222-3333-4444-555555555555/',
    '',
  );
  assert.equal(ukgRes?.extractorId, 'ukg-paylocity-dover');

  const srRes = postExtractHtml(
    '<!doctype html><html><head><title>Visa</title><script type="application/ld+json">{"@type":"JobPosting","title":"Staff Engineer","hiringOrganization":{"name":"Visa"},"description":"Build payment rails."}</script></head><body><h1 class="job-title">Staff Engineer</h1><div itemprop="description"><p>Build payment rails.</p></div></body></html>',
    'https://jobs.smartrecruiters.com/Visa/744000012345678-staff-engineer',
    '',
  );
  assert.equal(srRes?.extractorId, 'smartrecruiters');

  const jvRes = postExtractHtml(
    '<!doctype html><html><head><title>Jobvite</title></head><body><h2 class="jv-header">Data Analyst</h2><div class="jv-job-detail-description"><p>Analyze metrics.</p></div></body></html>',
    'https://jobs.jobvite.com/acme/job/oABCdef1',
    '',
  );
  assert.equal(jvRes?.extractorId, 'jobvite');

  // Disallowed hosts/paths never match Category S.
  assert.equal(
    postExtractHtml(
      '<html><body><h1>Engineer</h1><main><p>Job posting content that is long enough to extract normally.</p></main></body></html>',
      'https://www.governmentjobs.com/careers/city/jobs/123',
      '',
    ),
    null,
  );
  assert.equal(
    postExtractHtml(
      '<html><body><h1>Engineer</h1><main><p>Job posting content that is long enough to extract normally.</p></main></body></html>',
      'https://www.workintexas.com/vosnet/jobdetails.aspx',
      '',
    ),
    null,
  );
  assert.equal(
    postExtractHtml(
      '<html><body><h1>Engineer</h1><main><p>Job posting content that is long enough to extract normally.</p></main></body></html>',
      'https://www.paycomonline.net/v4/ats/web.php/jobs',
      '',
    ),
    null,
  );
});

test('Wave 2D Category S: All 6 golden fixtures pass positive & >=4 negative checks', () => {
  for (const slug of WAVE2D_JOBS_IDS) {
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

test('Wave 2D Category S: #163 usajobs Authorization-Key + User-Agent + zero secret leak + 422 key_required + redirect block + HTML fallback', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const usaPolicy = resolveAdapterPolicyForUrl('https://data.usajobs.gov/api/search?Keyword=software');
  assert.equal(usaPolicy.userAgentProfile, 'usajobs');
  assert.equal(resolveUserAgentProfile('usajobs'), USER_AGENT_PROFILES.usajobs);

  // 1. Unconfigured API route -> 422 key_required without hitting origin, with RequestTracer adapter_id
  for (const mode of ['scrape', 'extract'] as const) {
    let hubCalls = 0;
    const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com/v1/${mode}`));
    await tracer.withSpan(`edgefetch.${mode}`, async () => {
      const res =
        mode === 'scrape'
          ? await executeScrapeCall({
              payload: { url: 'https://data.usajobs.gov/api/search?Keyword=software', discoverLlmsTxt: false },
              env: {},
              tracer,
              executeHubFetch: async () => {
                hubCalls++;
                throw new Error('unconfigured usajobs must not hit executeHubFetch');
              },
            })
          : await executeExtractCall({
              payload: { urls: ['https://data.usajobs.gov/api/search?Keyword=software'] },
              env: {},
              tracer,
              executeHubFetch: async () => {
                hubCalls++;
                throw new Error('unconfigured usajobs extract must not hit executeHubFetch');
              },
            });
      assert.equal(res.status, 422);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubCalls, 0);
    assert.equal(
      tracer.getRecordedSpans().find((s) => s.name === `edgefetch.${mode}`)?.attributes?.['edgefetch.adapter_id'],
      'usajobs',
    );
  }

  // 2. Configured USAJOBS_API_KEY + USAJOBS_USER_AGENT -> Authorization-Key + User-Agent sent, zero secret leak, private visibility
  const bucket = createMemoryR2Bucket();
  const usaSecret = 'USAJOBS_TEST_AUTH_KEY_SECRET_999';
  const usaCustomUa = 'bot-operator@agency.gov';
  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('usajobs'), 'utf8')) as {
    inputUrl: string;
    mockPayload: string;
  };

  for (const mode of ['scrape', 'extract'] as const) {
    let seenAuthKey = '';
    let seenUa = '';
    const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com/v1/${mode}`));
    let res!: { status: number; body: Record<string, unknown> };
    await tracer.withSpan(`edgefetch.${mode}`, async () => {
      const safeFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) {
          return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        }
        const h = new Headers(init?.headers);
        seenAuthKey = h.get('Authorization-Key') ?? '';
        seenUa = h.get('User-Agent') ?? '';
        return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch;

      res =
        mode === 'scrape'
          ? await executeScrapeCall({
              payload: { url: fx.inputUrl, discoverLlmsTxt: false },
              env: {
                ARTIFACTS: bucket,
                USAJOBS_API_KEY: usaSecret,
                USAJOBS_USER_AGENT: usaCustomUa,
                SAFE_PUBLIC_FETCH: safeFetch,
              } as never,
              userId: 'user-usajobs-1',
              tracer,
              executeHubFetch: async () => {
                throw new Error('keyed usajobs must use fetchWithOfficialApiKey');
              },
            })
          : await executeExtractCall({
              payload: { urls: [fx.inputUrl] },
              env: {
                ARTIFACTS: bucket,
                USAJOBS_API_KEY: usaSecret,
                USAJOBS_USER_AGENT: usaCustomUa,
                SAFE_PUBLIC_FETCH: safeFetch,
              } as never,
              userId: 'user-usajobs-1',
              tracer,
              executeHubFetch: async () => {
                throw new Error('keyed usajobs extract must use fetchWithOfficialApiKey');
              },
            });
    });
    assert.equal(res.status, 200);
    assert.equal(seenAuthKey, usaSecret);
    assert.ok(seenUa === usaCustomUa || seenUa === USER_AGENT_PROFILES.usajobs, `unexpected User-Agent: ${seenUa}`);
    assert.equal(JSON.stringify(res.body).includes(usaSecret), false, 'USAJOBS secret leaked in response body');
    assert.equal(JSON.stringify(tracer.getRecordedSpans()).includes(usaSecret), false, 'USAJOBS secret leaked in spans');
    assert.equal(
      tracer.getRecordedSpans().find((s) => s.name === `edgefetch.${mode}`)?.attributes?.['edgefetch.adapter_id'],
      'usajobs',
    );
  }

  // 3. Cross-origin 302 redirect blocked without leaking Authorization-Key
  let redirectTargetFetched = false;
  const redirRes = await executeScrapeCall({
    payload: { url: fx.inputUrl, apiKeys: { usajobs: usaSecret }, discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (u.includes('evil.example.com')) {
          redirectTargetFetched = true;
          return new Response('leaked', { status: 200 });
        }
        return new Response(null, { status: 302, headers: { location: 'https://evil.example.com/steal' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-usajobs-redir',
    executeHubFetch: async () => {
      throw new Error('keyed redirect check must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(redirectTargetFetched, false);
  assert.notEqual(redirRes.status, 200);
  assert.equal(JSON.stringify(redirRes.body).includes(usaSecret), false);

  // 4. HTML fallback on www.usajobs.gov without API key
  const htmlTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let htmlRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await htmlTracer.withSpan('edgefetch.scrape', async () => {
    htmlRes = await executeScrapeCall({
      payload: { url: 'https://www.usajobs.gov/job/789012300', discoverLlmsTxt: false },
      env: {},
      tracer: htmlTracer,
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                outcome: 'ok',
                status: 200,
                contentType: 'text/html',
                body: '<!doctype html><html><head><title>IT Specialist - USAJOBS</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"IT Specialist (INFOSEC)","hiringOrganization":{"@type":"Organization","name":"Department of Defense"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Fort Meade","addressRegion":"MD","addressCountry":"US"}},"description":"<p>Protect federal defense networks.</p>"}</script></head><body><h1>IT Specialist (INFOSEC)</h1></body></html>',
              },
            ],
          }),
        };
      },
    });
  });
  assert.equal(htmlRes.status, 200);
  assert.equal(htmlRes.body.extractorId, 'usajobs');
  assert.ok(String(htmlRes.body.markdown).includes('Department of Defense'));
  assert.equal(
    htmlTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'usajobs',
  );
});

test('Wave 2D Category S: #166 Eightfold /api/pcsx/position_details & Phenom/Avature, #167 BuiltIn ld&#x2B;json & Turnstile reject, #168 Rule 5 honest fallbacks & RequestTracer across all 6 adapters', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // #166 Eightfold twin routing never uses /api/apply/v2/jobs
  const efJobTwin = resolveSiteExtractorTwin('https://nvidia.eightfold.ai/careers/job/893391708161');
  const efBoardTwin = resolveSiteExtractorTwin('https://nvidia.eightfold.ai/careers');
  assert.equal(efJobTwin?.id, 'enterprise-ats-full');
  assert.equal(efJobTwin?.fetchUrl, 'https://nvidia.eightfold.ai/api/pcsx/position_details?position_id=893391708161');
  assert.equal(efBoardTwin?.id, 'enterprise-ats-full');
  assert.equal(efBoardTwin?.fetchUrl, 'https://nvidia.eightfold.ai/api/pcsx/search?domain=nvidia.com&query=&start=0');

  // #168 Rule 5 honest fallbacks: standalone generic headings rejected; Florida suffix stripped cleanly
  for (const genericTitle of ['Job Details', 'Careers', 'Review Vacancy', 'Job Opportunities', 'Careers Home', 'Open Positions']) {
    const neg = postExtractHtml(
      `<!doctype html><html><head><title>${genericTitle}</title></head><body><h1>${genericTitle}</h1><main><p>Short</p></main></body></html>`,
      'https://jobs.myflorida.com/job/TALLAHASSEE-Role/123/',
      '',
    );
    assert.equal(neg, null, `Generic heading "${genericTitle}" must not extract active job`);
  }

  // RequestTracer edgefetch.adapter_id across remaining 5 adapters (both executeScrapeCall & executeExtractCall)
  const remainingSlugs = [
    'midmarket-career-portals',
    'hourly-smb-ats',
    'enterprise-ats-full',
    'tech-job-boards-jsonld',
    'state-workforce-boards',
  ] as const;

  for (const slug of remainingSlugs) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
      mode: 'twin' | 'html';
      inputUrl: string;
      expectedFetchUrl?: string;
      mockPayload: string;
      expectMarkdownIncludes: string[];
    };
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const contentType = fx.mode === 'twin' ? 'application/json' : 'text/html';

    const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await sTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false },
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
        payload: { urls: [fx.inputUrl] },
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
  }

  // #167 Wellfound Turnstile rejection & #166 Phenom/Avature via executeScrapeCall
  const wfRes = await executeScrapeCall({
    payload: { url: 'https://wellfound.com/jobs', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              outcome: 'ok',
              status: 200,
              contentType: 'text/html',
              body: '<!doctype html><html><head><title>Just a moment...</title></head><body><script src="https://challenges.cloudflare.com/turnstile/v0/api.js?onload=turnstileLoad"></script></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.notEqual(wfRes.body.contentState, 'active');
  assert.notEqual(wfRes.body.extractorId, 'tech-job-boards-jsonld');

  const avRes = await executeScrapeCall({
    payload: { url: 'https://bloomberg.avature.net/careers/JobDetail/Senior-Software-Engineer/46354', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: 'https://bloomberg.avature.net/careers/JobDetail/Senior-Software-Engineer/46354',
              outcome: 'ok',
              status: 200,
              contentType: 'text/html',
              body: '<!doctype html><html><head><title>Senior Software Engineer</title></head><body><article class="article--details"><h1>Senior Software Engineer - Trading</h1><div class="article__content__view__field"><span class="article__content__view__field__label">Location:</span><span class="article__content__view__field__value">New York</span></div><p>Build low-latency financial market data systems.</p></article></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(avRes.status, 200);
  assert.equal(avRes.body.extractorId, 'enterprise-ats-full');
  assert.ok(String(avRes.body.markdown).includes('Senior Software Engineer - Trading'));
});

test('Wave 2D Category S: End-to-end negativeCases (all 6 fixtures) & #167 BuiltIn ld&#x2B;json jobPosting in executeScrapeCall & executeExtractCall', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const usaKey = 'wave2d_jobs_neg_usajobs_key_123';

  // 1. All 6 US Jobs fixtures' negativeCases end-to-end through BOTH executeScrapeCall and executeExtractCall
  for (const slug of WAVE2D_JOBS_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
      mode: 'twin' | 'html';
      inputUrl: string;
      expectedFetchUrl?: string;
      negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
    };
    const defaultCt = fx.mode === 'twin' ? 'application/json' : 'text/html';

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : defaultCt;

      const hubMock = async (_target: unknown, body: string) => {
        const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
        const req = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-job',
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

      const safeFetchMock = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemCt } });
      }) as typeof fetch;

      const envCfg =
        slug === 'usajobs'
          ? ({ ARTIFACTS: bucket, USAJOBS_API_KEY: usaKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
          : ({} as never);

      const scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: envCfg,
        ...(slug === 'usajobs' ? { userId: 'jobs-neg-user' } : {}),
        executeHubFetch: hubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active (status=${scRes.status})`,
      );

      const exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: envCfg,
        ...(slug === 'usajobs' ? { userId: 'jobs-neg-user' } : {}),
        executeHubFetch: hubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active (status=${exRes.status})`,
      );
    }
  }

  // 2. #167 BuiltIn entity-encoded ld&#x2B;json must populate jobPosting.title in BOTH executeScrapeCall & executeExtractCall
  const biUrl = 'https://builtin.com/job/staff-backend-engineer/99887766';
  const biHtml =
    '<!doctype html><html><head><title>Staff Backend Engineer - Built In</title>' +
    '<script type="application/ld&#x2B;json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'JobPosting',
      title: 'Staff Backend Engineer',
      hiringOrganization: { '@type': 'Organization', name: 'CloudScale' },
      jobLocation: { '@type': 'Place', address: { '@type': 'PostalAddress', addressLocality: 'Austin', addressRegion: 'TX', addressCountry: 'US' } },
      description: '<p>Architect distributed Go and TypeScript backend services.</p>',
    }) +
    '</script></head><body><main><h1>Staff Backend Engineer</h1></main></body></html>';

  const biMock = async (_target: unknown, body: string) => {
    const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    return {
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: biHtml }],
      }),
    };
  };

  const scBi = await executeScrapeCall({
    payload: { url: biUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: biMock,
  });
  assert.equal(scBi.status, 200);
  assert.equal(scBi.body.extractorId, 'tech-job-boards-jsonld');
  assert.equal((scBi.body.jobPosting as { title?: string } | undefined)?.title, 'Staff Backend Engineer');

  const exBi = await executeExtractCall({
    payload: { urls: [biUrl], noCache: true },
    env: {},
    executeHubFetch: biMock,
  });
  assert.equal(exBi.status, 200);
  const exBiFirst = ((exBi.body as { results?: Array<{ jobPosting?: { title?: string } }> }).results ?? [])[0];
  assert.equal(exBiFirst?.jobPosting?.title, 'Staff Backend Engineer');
});
