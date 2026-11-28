import assert from 'node:assert/strict';
import test from 'node:test';

import { RequestTracer } from '../src/otel';
import {
  cloudflareOverflowFetch,
  encodeBodyForWire,
  resetOverflowRobotsCacheForTests,
} from '../src/overflow';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';

test('M7 Task 3: encodeBodyForWire and Hub scrape/extract decode ISO-8859-1 HTML while still rejecting real binary payloads', async () => {
  // Windows-1252 / ISO-8859-1 bytes: 0x97 em-dash, 0xae registered, 0xe9 e-acute
  const latinHtmlBytes = Uint8Array.from(
    [
      ...'<!doctype html><html><head><title>Caf',
      0xe9,
      ...' Converter ',
      0x97,
      ...' Pro',
      0xae,
      ...'</title></head><body><main><h1>HDMI to USB',
      0xae,
      ...' Converter</h1><p>High fidelity video capture device for legacy hardware with clean specifications and clear technical documentation.</p></main></body></html>',
    ].map((c) => (typeof c === 'string' ? c.charCodeAt(0) : c)),
  );

  // Without contentType, invalid UTF-8 bytes keep base64 wire encoding.
  const untyped = encodeBodyForWire(new Uint8Array([0xff, 0xfe]));
  assert.equal(untyped.bodyEncoding, 'base64');

  // With text/html; charset=ISO-8859-1 and zero binary control bytes, decode cleanly to UTF-8.
  const encoded = encodeBodyForWire(latinHtmlBytes, 'text/html; charset=ISO-8859-1');
  assert.equal(encoded.bodyEncoding, 'utf-8');
  assert.match(encoded.body, /Café Converter — Pro®/);

  // Real binary bytes (PNG magic + NUL) mislabeled as text/html MUST remain base64 and be rejected as 422.
  const binaryMislabeled = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe]);
  const binWire = encodeBodyForWire(binaryMislabeled, 'text/html');
  assert.equal(binWire.bodyEncoding, 'base64');

  resetOverflowRobotsCacheForTests();
  const makeFetch = (payloadBytes: Uint8Array, ct: string): typeof fetch => async (input) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    return new Response(payloadBytes, {
      status: 200,
      headers: { 'content-type': ct },
    });
  };

  const makeHubFetch = (fetchFn: typeof fetch) => async (_t: string, body: string) => {
    const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
      fetchFn,
      useSharedRobotsCache: false,
    });
    return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
  };

  const scrapeOk = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/p/hdmi-u3.htm', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeHubFetch(makeFetch(latinHtmlBytes, 'text/html; charset=ISO-8859-1')),
    selfHost: 'hub.test.local',
  });
  assert.equal(scrapeOk.status, 200);
  assert.equal(scrapeOk.body.ok, true);
  assert.match(String(scrapeOk.body.markdown ?? ''), /HDMI to USB® Converter/);

  const scrapeBin = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/p/broken-binary.htm', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeHubFetch(makeFetch(binaryMislabeled, 'text/html')),
    selfHost: 'hub.test.local',
  });
  assert.equal(scrapeBin.status, 422);
  assert.equal(scrapeBin.body.outcome, 'skip');
  assert.match(String(scrapeBin.body.problem ?? ''), /Unsupported binary payload/);

  // Node returning base64-encoded ISO-8859-1 HTML also decodes cleanly in executeScrapeCall & executeExtractCall.
  const b64Latin = Buffer.from(latinHtmlBytes).toString('base64');
  const nodeMockHub = async (_t: string, body: string) => {
    const reqs = (JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> }).requests ?? [];
    return {
      status: 200,
      via: 'agent',
      bodyText: JSON.stringify({
        results: reqs.map((r) => ({
          id: r.id,
          url: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'text/html; charset=ISO-8859-1',
          body: b64Latin,
          bodyEncoding: 'base64',
        })),
      }),
    };
  };
  const extractLatin = await executeExtractCall({
    payload: { urls: ['https://shop.example.com/p/hdmi-u3.htm'], noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: nodeMockHub,
    selfHost: 'hub.test.local',
  });
  assert.equal(extractLatin.status, 200);
  const extRes = (extractLatin.body.results as Array<Record<string, unknown>>) ?? [];
  assert.equal(extRes.length, 1);
  assert.match(String(extRes[0]?.title ?? ''), /Café Converter — Pro®/);
});

test('M7 Task 4: executeExtractCall preserves Crawl-delay / minIntervalMs parity after executeScrapeCall', async () => {
  resetOverflowRobotsCacheForTests();
  const realDateNow = Date.now;
  let fakeNow = 1_700_000_000_000;
  Date.now = () => fakeNow;
  const sleeps: number[] = [];
  const trailHtml =
    '<html><head><title>Buffehr Creek Trail</title></head><body><main><h1>Buffehr Creek Trail</h1><p>' +
    'Singletrack trail details with elevation gain and difficulty rating. '.repeat(20) +
    '</p></main></body></html>';

  try {
    const mockFetch: typeof fetch = async (input) => {
      const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (u.endsWith('/robots.txt')) {
        return new Response('User-agent: *\nCrawl-delay: 60\nDisallow: /data*\n', { status: 200 });
      }
      return new Response(trailHtml, {
        status: 200,
        headers: { 'content-type': 'text/html; charset=UTF-8' },
      });
    };

    const hubFetch = async (_t: string, body: string) => {
      const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
        fetchFn: mockFetch,
        useSharedRobotsCache: true,
        sleepFn: async (ms) => {
          sleeps.push(ms);
          fakeNow += ms;
        },
      });
      return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
    };

    const scrapeRes = await executeScrapeCall({
      payload: { url: 'https://www.mtbproject.com/trail/12376/buffehr-creek-trail', noCache: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
    });
    assert.equal(scrapeRes.status, 200);
    assert.equal(scrapeRes.body.ok, true);

    fakeNow += 25;
    const extractRes = await executeExtractCall({
      payload: { urls: ['https://www.mtbproject.com/trail/12376/buffehr-creek-trail'], noCache: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
    });
    assert.equal(extractRes.status, 200);
    assert.equal(extractRes.body.ok, true);
    assert.equal((extractRes.body.failedResults as unknown[])?.length ?? 0, 0);
    const extResults = (extractRes.body.results as Array<Record<string, unknown>>) ?? [];
    assert.equal(extResults.length, 1);
    assert.ok(sleeps.some((ms) => ms >= 59_000), `expected politeness sleep >= 59s, got ${JSON.stringify(sleeps)}`);
  } finally {
    Date.now = realDateNow;
    resetOverflowRobotsCacheForTests();
  }
});

test('M7 Task 5: oversized Greenhouse board retries ?content=false and preserves greenhouse-board adapter attribution', async () => {
  const liteBoardJson = JSON.stringify({
    jobs: [
      {
        id: 7001,
        title: 'Systems Engineer',
        absolute_url: 'https://job-boards.greenhouse.io/cloudflare/jobs/7001',
        location: { name: 'Austin, TX' },
        company_name: 'Cloudflare',
        updated_at: '2026-11-24T12:00:00Z',
      },
    ],
    meta: { total: 1 },
  });

  const fetchedUrls: string[] = [];
  const hubFetch = async (_t: string, body: string) => {
    const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
    const results = (parsed.requests ?? []).map((r) => {
      fetchedUrls.push(r.url ?? '');
      if (r.url === 'https://boards-api.greenhouse.io/v1/boards/cloudflare/jobs?content=true') {
        return {
          id: r.id,
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'error',
          truncated: true,
          problem: 'response exceeded 4194304 bytes limit',
        };
      }
      if (r.url === 'https://boards-api.greenhouse.io/v1/boards/cloudflare/jobs') {
        return {
          id: r.id,
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: liteBoardJson,
        };
      }
      return {
        id: r.id,
        url: r.url,
        status: 500,
        outcome: 'error',
        problem: `unexpected fallback URL ${r.url}`,
      };
    });
    return { status: 200, via: 'hub:overflow', bodyText: JSON.stringify({ results }) };
  };

  const tracer = RequestTracer.fromRequest(new Request('https://hub.test.local/v1/scrape'), {
    authenticated: true,
  });
  const scrapeRes = await tracer.withSpan('edgefetch.scrape', { kind: 1 }, async (_sp, ct) =>
    executeScrapeCall({
      payload: { url: 'https://job-boards.greenhouse.io/cloudflare', noCache: true, ephemeral: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
      tracer: ct,
    }),
  );
  assert.equal(scrapeRes.status, 200);
  assert.equal(scrapeRes.body.ok, true);
  assert.equal(scrapeRes.body.extractorId, 'greenhouse-board');
  assert.match(String(scrapeRes.body.markdown ?? ''), /Systems Engineer/);
  const adapterSpan = tracer
    .getRecordedSpans()
    .find((s) => s.attributes?.['edgefetch.adapter_id'] === 'greenhouse-board');
  assert.ok(adapterSpan, 'expected edgefetch.adapter_id=greenhouse-board on scrape span');
  assert.ok(
    fetchedUrls.includes('https://boards-api.greenhouse.io/v1/boards/cloudflare/jobs'),
    'expected fallback to /jobs (?content=false)',
  );
  assert.ok(
    !fetchedUrls.includes('https://job-boards.greenhouse.io/cloudflare'),
    'must not drop to generic HTML scrape when lite board succeeds',
  );

  // Verify executeExtractCall also performs the lite board fallback and emits greenhouse-board.
  const extractTracer = RequestTracer.fromRequest(new Request('https://hub.test.local/v1/extract'), {
    authenticated: true,
  });
  const extractRes = await extractTracer.withSpan('edgefetch.extract', { kind: 1 }, async (_sp, ct) =>
    executeExtractCall({
      payload: { urls: ['https://job-boards.greenhouse.io/cloudflare'], noCache: true, ephemeral: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
      tracer: ct,
    }),
  );
  assert.equal(extractRes.status, 200);
  const extResults = (extractRes.body.results as Array<Record<string, unknown>>) ?? [];
  assert.equal(extResults.length, 1);
  assert.ok(
    extractTracer
      .getRecordedSpans()
      .some((s) => s.attributes?.['edgefetch.adapter_id'] === 'greenhouse-board'),
    'expected edgefetch.adapter_id=greenhouse-board on extract span',
  );
});
