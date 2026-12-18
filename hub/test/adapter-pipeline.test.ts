import assert from 'node:assert/strict';
import test from 'node:test';
import { adapterCategories, recordedFixtures } from './helpers/adapter-layout';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

// Every adapter fixture goes through the Worker's whole scrape and extract paths, not only through the engine:
// TestAdapterGoldens in Go holds what each adapter prints, and adapters.test.ts checks the fixtures against the engine calls.

interface ContentResult {
  extractorId?: string;
  contentState?: string;
  visibility?: string;
  total?: number;
  error?: string;
}

// gem-ats answers through the jobs path, which reports the board's own id.
const REPORTED_ID: Record<string, string> = { 'gem-ats': 'gem-board' };

// Recorded pages with so little text that the classifier calls them empty although the adapter read them.
const TOO_SHORT_TO_BE_ACTIVE = new Set([
  'farcaster-hub/profile-page.json',
  'laserfiche-weblink/missing-repository.json',
  'public-booking/html.json',
  'square-online/shop-links-only.json',
]);

// Pages that the named adapter refuses, but that the general extractor can read.
const READ_BY_GENERAL_EXTRACTOR = new Set(['litespeed/default.json article-jsonld-but-no-body']);

function contentTypeOf(payload: string, html: boolean): string {
  const head = payload.replace(/^\uFEFF/, '').trimStart().slice(0, 200).toLowerCase();
  if (html) return 'text/html';
  if (head.startsWith('{') || head.startsWith('[')) return 'application/json';
  if (head.startsWith('<!doctype html') || head.startsWith('<html')) return 'text/html';
  return head.startsWith('<') ? 'application/xml' : 'text/plain';
}

interface Reply {
  status: number;
  body: string;
  contentType: string;
  finalUrl?: string;
  redirectTo?: string;
}

// nodeReply answers as a node would: each request gets the same recorded page.
function nodeReply(reply: Reply) {
  return async (_target: unknown, body: string) => ({
    status: 200,
    via: 'node:test',
    bodyText: JSON.stringify({
      results: (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests.map((req) => ({
        id: req.id,
        url: req.url,
        ...(reply.finalUrl ? { finalUrl: reply.finalUrl } : {}),
        outcome:
          reply.status >= 200 && reply.status < 300
            ? 'ok'
            : reply.status === 404
              ? 'not_found'
              : reply.status === 410
                ? 'gone'
                : 'error',
        status: reply.status,
        contentType: reply.contentType,
        body: reply.body,
      })),
    }),
  });
}

// Both entry points for one URL, with the adapter id that each one's span recorded.
async function runBoth(url: string, reply: Reply, opts: { apiKeys?: Record<string, string>; allowPageKeyTwins?: boolean }) {
  const { apiKeys } = opts;
  let nodeCalls = 0;
  let sent: Array<{ url: string; method: string; body?: string }> = [];
  const env = {
    SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
      const target = new URL(input instanceof Request ? input.url : String(input));
      if (target.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      sent.push({ url: target.href, method: init?.method ?? 'GET', body: init?.body as string | undefined });
      if (reply.redirectTo) {
        return new Response(null, { status: 302, headers: { location: reply.redirectTo } });
      }
      return new Response(reply.body, { status: reply.status, headers: { 'content-type': reply.contentType } });
    }) as typeof fetch,
  };
  const executeHubFetch = async (target: unknown, body: string) => {
    nodeCalls++;
    for (const req of (JSON.parse(body) as { requests: Array<{ url: string; method?: string; requestBody?: string }> }).requests) {
      sent.push({ url: req.url, method: req.method ?? 'GET', body: req.requestBody });
    }
    return nodeReply(reply)(target, body);
  };
  const common = { noCache: true, ...(apiKeys ? { apiKeys } : {}), ...(opts.allowPageKeyTwins ? { allowPageKeyTwins: true } : {}) };
  const run = async (span: string, call: (tracer: RequestTracer) => Promise<{ status: number; body: unknown }>) => {
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    let res!: { status: number; body: unknown };
    nodeCalls = 0;
    sent = [];
    resetOverflowRobotsCacheForTests(); // otherwise the call waits for the host's crawl delay
    await tracer.withSpan(span, async () => {
      res = await call(tracer);
    });
    const spans = tracer.getRecordedSpans();
    const body = res.body as ContentResult & { results?: ContentResult[] };
    return {
      status: res.status,
      result: body.results?.[0] ?? body,
      spanAdapterId: spans.find((s) => s.name === span)?.attributes?.['edgefetch.adapter_id'],
      nodeCalls,
      sent,
      everything: JSON.stringify([body, spans]),
    };
  };
  return {
    scrape: await run('edgefetch.scrape', (tracer) =>
      executeScrapeCall({
        payload: { url, formats: ['markdown', 'records'], discoverLlmsTxt: false, ...common },
        env: env as never,
        tracer,
        executeHubFetch,
      }),
    ),
    extract: await run('edgefetch.extract', (tracer) =>
      executeExtractCall({ payload: { urls: [url], ...common }, env: env as never, tracer, executeHubFetch }),
    ),
  };
}

// An API key under the adapter's own name, and the second secrets that some providers need.
function testKeysFor(adapterId: string): Record<string, string> {
  const secret = (name: string) => `test-secret-${name}-0123456789abcdef`;
  return {
    [adapterId]: secret(adapterId),
    PODCASTINDEX_API_SECRET: secret('podcastindex-second'),
    TWITCH_CLIENT_ID: secret('twitch-client'),
  };
}

for (const category of adapterCategories()) {
  test(`scrape and extract return each ${category} adapter's recorded page, and nothing for its error pages`, async () => {
    resetIsolateBudgetForTests();
    const problems: string[] = [];
    const check = (ok: boolean, message: string) => {
      if (!ok) problems.push(message);
    };
    for (const { file, fx } of recordedFixtures(category)) {
      const opts = { allowPageKeyTwins: fx.allowPageKeyTwins };
      const keysFor = (url: string) => {
        const twin = resolveSiteExtractorTwin(url, opts);
        return fx.mode === 'twin' && twin?.id === fx.adapterId && twin.authMode === 'key' ? testKeysFor(fx.adapterId) : undefined;
      };

      const apiKeys = keysFor(fx.inputUrl);
      // A twin may have an id of its own, such as neogov-rss; adapters.test.ts checks that it belongs to the adapter.
      const twin = fx.mode === 'twin' ? resolveSiteExtractorTwin(fx.inputUrl, opts) : null;
      const wantId = REPORTED_ID[fx.adapterId] ?? twin?.id ?? fx.adapterId;
      const good = await runBoth(
        fx.inputUrl,
        {
          status: 200,
          body: fx.mockPayload,
          contentType: contentTypeOf(fx.mockPayload, fx.mode === 'html'),
          finalUrl: fx.mode === 'twin' ? fx.expectedFetchUrl : undefined,
        },
        { ...opts, apiKeys },
      );
      for (const [name, got] of Object.entries(good)) {
        const at = `${file} ${name}`;
        check(got.status === 200, `${at}: status ${got.status} ${got.result.error ?? ''}`);
        check(got.spanAdapterId === wantId, `${at}: span names adapter ${got.spanAdapterId}`);
        if (twin) {
          const api = new URL(twin.fetchUrl);
          check(
            got.sent.some((req) => {
              const url = new URL(req.url);
              return url.origin === api.origin && decodeURIComponent(url.pathname) === decodeURIComponent(api.pathname) && req.method === (twin.method ?? 'GET') && (req.body || undefined) === (twin.requestBody || undefined);
            }),
            `${at}: expected ${twin.method ?? 'GET'} ${twin.fetchUrl}, sent ${JSON.stringify(got.sent)}`,
          );
        }
        if (name === 'scrape') {
          // A list with no results may be reported either way.
          const mayBeEmpty = got.result.total === 0 || TOO_SHORT_TO_BE_ACTIVE.has(file);
          check(got.result.extractorId === wantId, `${at}: extractorId ${got.result.extractorId}`);
          check(
            got.result.contentState === 'active' || (mayBeEmpty && got.result.contentState === 'empty_shell'),
            `${at}: contentState ${got.result.contentState}`,
          );
        }
        if (apiKeys) {
          check(got.nodeCalls === 0, `${at}: an API call with a key went through the nodes`);
          check(
            Object.values(apiKeys).every((secret) => !got.everything.includes(secret)),
            `${at}: the API key is in the reply or the spans`,
          );
          check(name !== 'scrape' || got.result.visibility === 'private', `${at}: visibility ${got.result.visibility}`);
        }
      }

      for (const nc of fx.negativeCases ?? []) {
        const url = nc.inputUrl || fx.inputUrl;
        const bad = await runBoth(
          url,
          { status: nc.status ?? 200, body: nc.payload, contentType: contentTypeOf(nc.payload, fx.mode === 'html'), finalUrl: nc.finalUrl, redirectTo: nc.finalUrl },
          { ...opts, apiKeys: keysFor(url) },
        );
        if (READ_BY_GENERAL_EXTRACTOR.has(`${file} ${nc.name}`)) continue;
        for (const [name, got] of Object.entries(bad)) {
          check(got.result.contentState !== 'active', `${file} ${name} "${nc.name}": an error page is reported as active`);
        }
      }
    }
    assert.deepEqual(problems, []);
  });
}

test('the telemetry service accepts every adapter id', () => {
  const adapters = getDeclarativeSiteAdapters();
  assert.ok(adapters.length > 400, `found ${adapters.length} adapters`);
  const rejected = adapters.filter(
    ({ id }) =>
      !validateSingleErrorEvent({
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
  );
  assert.deepEqual(rejected.map((a) => a.id), []);
});
