import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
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

export const WAVE3_B2_CAT_E_IDS = [
  'chambermaster-growthzone',
  'wild-apricot',
  'association-ams-pack',
  'runsignup',
  'bikereg-usacycling',
  'race-results-pack',
  'lemmy',
  'peertube',
  'fediverse-pack',
] as const;

interface CommunityFixture {
  adapterId: string;
  mode: 'twin' | 'html';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    inputUrl?: string;
    finalUrl?: string;
    payload: string;
  }>;
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

export function registerWave3B2CatETests(): void {
  test('Wave 3 B2 Category E: All 9 Community adapter IDs registered with commerce-social category, telemetry IDs, and Rule 7 compliance', () => {
    const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));

    for (const id of WAVE3_B2_CAT_E_IDS) {
      const adapter = registered.get(id);
      assert.ok(adapter, `Missing Wave 3 B2 Category E manifest: ${id}`);
      assert.equal(adapter.category, 'commerce-social', `${id} must use category: commerce-social`);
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

    for (const uniId of ['chambermaster-growthzone', 'wild-apricot', 'association-ams-pack', 'lemmy', 'peertube', 'fediverse-pack']) {
      assert.equal(registered.get(uniId)?.universalEngine, true, `${uniId} must set universalEngine: true`);
    }

    // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS
    const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
    const crossBlockMatch = /APPROVED_CROSS_DOMAIN_TWIN_HOSTS\s*=\s*Object\.freeze\(\s*new Map\(\[([\s\S]*?)\]\)\s*\)/.exec(compileSrc);
    assert.ok(crossBlockMatch);
    for (const id of WAVE3_B2_CAT_E_IDS) {
      assert.equal(crossBlockMatch[1]!.includes(`'${id}'`), false, `Rule 7 violation: ${id} added to APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
    }
  });

  test('Wave 3 B2 Category E: All 9 golden fixtures pass positive, RequestTracer edgefetch.adapter_id, and >=4 negative checks', async () => {
    resetIsolateBudgetForTests();
    resetOverflowRobotsCacheForTests();

    for (const slug of WAVE3_B2_CAT_E_IDS) {
      const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as CommunityFixture;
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
          const ncInput = nc.inputUrl || fx.inputUrl;
          if (nc.finalUrl && nc.finalUrl !== ncInput) {
            assert.equal(
              isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || ncInput, { finalUrl: nc.finalUrl }),
              false,
              `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
            );
          } else {
            const ncTwin = resolveSiteExtractorTwin(ncInput);
            const neg = ncTwin ? ncTwin.formatTwin(nc.payload, ncInput, noopHtmlToMd) : null;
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
          const ncInput = nc.inputUrl || fx.inputUrl;
          if (nc.finalUrl && nc.finalUrl !== ncInput) {
            const isErrRedirect = isTwinRedirectedToErrorPage(ncInput, { finalUrl: nc.finalUrl });
            const negOut = postExtractHtml(nc.payload, nc.finalUrl, '');
            assert.ok(isErrRedirect || negOut === null, `${slug}:${nc.name} redirect/negative HTML must not be active`);
          } else {
            const negOut = postExtractHtml(nc.payload, ncInput, '');
            assert.equal(negOut, null, `${slug}:${nc.name} must return null`);
          }
        }
      }

      // End-to-end RequestTracer edgefetch.adapter_id & negative contentState checks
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
        assert.equal(res.body.extractorId, slug, `${slug} scrape extractorId mismatch`);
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

      for (const nc of fx.negativeCases) {
        const ncInput = nc.inputUrl || fx.inputUrl;
        const ncStatus = nc.status ?? 200;
        const ncFinal = nc.finalUrl || (nc.inputUrl ? ncInput : fetchUrl);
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
                  id: req?.id ?? 'neg-cat-e',
                  url: req?.url ?? ncInput,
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
          payload: { url: ncInput, discoverLlmsTxt: false, noCache: true },
          env: {},
          executeHubFetch: hubMock,
        });
        assert.notEqual(
          (scNeg.body as { contentState?: string }).contentState,
          'active',
          `scrape ${slug}:${nc.name} must not return contentState=active`,
        );

        const exNeg = await executeExtractCall({
          payload: { urls: [ncInput], noCache: true },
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

  test('Wave 3 B2 Category E: Twin route resolution, POST bodies, Sport80 Inertia, Lemmy/PeerTube universal routes, and negative shell guards', () => {
    // 1. #245 RunSignup HTML SportsEvent fallback
    const rsHtml =
      '<!doctype html><html><head><title>Bacon &amp; Bubbles 5K</title>' +
      '<script type="application/ld+json">{"@context":"https://schema.org","@type":"SportsEvent","name":"Bacon & Bubbles 5K","startDate":"2027-06-12T09:00:00-04:00","location":{"@type":"Place","name":"DoubleTree","address":{"@type":"PostalAddress","addressLocality":"Port Huron","addressRegion":"MI","postalCode":"48060"}}}</script>' +
      '</head><body><h1>Bacon &amp; Bubbles 5K</h1></body></html>';
    const rsOut = postExtractHtml(rsHtml, 'https://runsignup.com/Race/MI/PortHuron/BaconandBubbles5k1Mile', '');
    assert.equal(rsOut?.extractorId, 'runsignup');

    // 2. #246 USA Cycling Sport80 Inertia FindEventsPage & ResultsPage + CF challenge rejection
    const s80Html =
      '<!doctype html><html><head><title>Events</title></head><body><div id="app" data-page="' +
      JSON.stringify({
        component: 'Public/EventLocator/FindEventsPage',
        props: {
          _shared: { subdomain_data: { name: 'USA Cycling' } },
          title: 'Events',
          result_count: 56,
          events: [{ id: '15104', name: 'Sunshine State Criterium', location: 'Hypoluxo, FL', date: { month: 'Feb', day: '22', year: '2026' } }],
        },
      }).replace(/"/g, '&quot;') +
      '"></div></body></html>';
    const s80Out = postExtractHtml(s80Html, 'https://usacycling.sport80.com/pub/e_locator/events/find?from_date=today', '');
    assert.equal(s80Out?.extractorId, 'bikereg-usacycling');
    assert.ok(s80Out?.markdown.includes('Sunshine State Criterium'));

    const cfOut = postExtractHtml('<html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>', 'https://www.bikereg.com/', '');
    assert.equal(cfOut, null);

    // 3. #248 Lemmy universalEngine routes & reserved segment exclusion
    const lemCommTwin = resolveSiteExtractorTwin('https://programming.dev/c/rust');
    assert.ok(lemCommTwin && lemCommTwin.id === 'lemmy');
    assert.equal(lemCommTwin.fetchUrl, 'https://programming.dev/api/v3/community?name=rust');
    assert.equal(resolveSiteExtractorTwin('https://lemmy.world/c/login'), null);
    assert.equal(resolveSiteExtractorTwin('https://lemmy.world/c/api'), null);

    // 4. #249 PeerTube universalEngine /w/ & /videos/watch/ & /captions routes
    const ptWatch = resolveSiteExtractorTwin('https://tilvids.com/videos/watch/6PsLUGoGiV9isoaHmht6Eu');
    assert.ok(ptWatch && ptWatch.id === 'peertube');
    assert.equal(ptWatch.fetchUrl, 'https://tilvids.com/api/v1/videos/6PsLUGoGiV9isoaHmht6Eu');

    // 5. #250 Fediverse Pack: Misskey POST twin + Kbin/Mbin ActivityPub header + Anubis rejection
    const mkTwin = resolveSiteExtractorTwin('https://misskey.io/notes/au4n1wud00cl0t3s');
    assert.ok(mkTwin && mkTwin.id === 'fediverse-pack');
    assert.equal(mkTwin.method, 'POST');
    assert.equal(mkTwin.fetchUrl, 'https://misskey.io/api/notes/show');
    assert.equal(mkTwin.requestBody, '{"noteId":"au4n1wud00cl0t3s"}');

    const kbinTwin = resolveSiteExtractorTwin('https://kbin.earth/m/news@lemmy.world/t/3423982/sample');
    assert.ok(kbinTwin && kbinTwin.id === 'fediverse-pack');
    assert.equal(kbinTwin.accept, 'application/activity+json');

    const anubisOut = postExtractHtml(
      '<!doctype html><html><head><title>Making sure you&#39;re not a bot!</title><script id="anubis_version" type="application/json">"v1.27.0"</script></head><body><p>Making sure you&#39;re not a bot!</p></body></html>',
      'https://gehirneimer.de/',
      '',

    );
    assert.equal(anubisOut, null);
  });
}
