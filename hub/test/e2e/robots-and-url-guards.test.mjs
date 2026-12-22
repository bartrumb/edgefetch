// robots.txt, unsafe addresses and refused requests.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { loadCapturedFixture } from '../helpers/captured-fixtures.mjs';
import { createHubInstance, createOutboundRouter, withFreshHub } from './harness.mjs';

const rubygemsRailsHtml = loadCapturedFixture('rubygems-rails-html');
const docsUvIndexHtml = loadCapturedFixture('docs-uv-index-html');
const docsUvInstallHtml = loadCapturedFixture('docs-uv-install-html');

const openLibraryRobotsTxt = loadCapturedFixture('openlibrary-robots-txt');
const doverRobotsTxt = loadCapturedFixture('dover-robots-txt');
const ukgRobotsTxt = loadCapturedFixture('ukg-robots-txt');
const youtubeRobotsTxt = loadCapturedFixture('youtube-robots-txt');

const zendeskApiJson = JSON.parse(loadCapturedFixture('zendesk-article-4408885959066-api').body);
const frApiJson = JSON.parse(loadCapturedFixture('federal-register-2026-25962-api').body);
const terraformRandomJson = JSON.parse(loadCapturedFixture('terraform-hashicorp-random-api').body);
const railsOwnersJson = JSON.parse(loadCapturedFixture('rubygems-rails-owners-api').body);

const giantRobotsTxt = loadCapturedFixture('giant-robots-txt');
const giantDefyBikeHtml = loadCapturedFixture('giant-defy-bike-html');
const bicycleRetailerListingHtml = loadCapturedFixture('bicycleretailer-listing-html');
const bicycleRetailerArticleHtml = loadCapturedFixture('bicycleretailer-article-html');

async function postHubJson(hub, path, payload) {
  const res = await hub.fetch(path, {
    method: 'POST',
    headers: {
      authorization: `Bearer ${hub.callerToken}`,
      'content-type': 'application/json',
    },
    body: JSON.stringify(payload),
  });
  const rawText = await res.text();
  let body = rawText;
  try {
    body = rawText ? JSON.parse(rawText) : null;
  } catch {
    body = rawText;
  }
  return { status: res.status, body, rawText };
}

async function getCrawlWithQuery(hub, crawlId, qs) {
  const res = await hub.fetch(`/v1/crawl/${encodeURIComponent(crawlId)}?${qs}`, {
    method: 'GET',
    headers: { authorization: `Bearer ${hub.callerToken}` },
  });
  const text = await res.text();
  return { status: res.status, body: text ? JSON.parse(text) : null };
}

describe('robots and unsafe addresses', () => {
  test('a disallowed path is refused and never fetched', async () => {
    const router = createOutboundRouter();
    router.setRobots('robots-priv.example.com', 'User-agent: *\nDisallow: /private/\nAllow: /\n');
    router.html('https://robots-priv.example.com/private/secret', '<html><body>Secret</body></html>');
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: 'https://robots-priv.example.com/private/secret', discoverLlmsTxt: false });
      assert.equal(res.status, 422);
      assert.equal(res.body.ok, false);
      assert.match(String(res.body.problem ?? ''), /robots\.txt/i);
      assert.equal(router.countRequests('robots-priv.example.com', '/private'), 0);
    });
  });

  test('a disallowed site is refused and never fetched', async () => {
    const router = createOutboundRouter();
    router.setRobots('up.codes', 'User-agent: *\nDisallow: /\n');
    router.html('https://up.codes/codes/california', '<html><body>Blocked</body></html>');
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: 'https://up.codes/codes/california', discoverLlmsTxt: false });
      assert.equal(res.status, 422);
      assert.equal(res.body.ok, false);
      assert.equal(router.countRequests('up.codes', '/codes'), 0);
    });
  });

  test('robots.txt is read again for each redirect', async () => {
    const router = createOutboundRouter();
    router.setRobots('hop-src.example.com', 'User-agent: *\nAllow: /\n');
    router.setRobots('hop-dst.example.com', 'User-agent: *\nDisallow: /blocked\n');
    router.redirect('https://hop-src.example.com/go', 'https://hop-dst.example.com/blocked', 302);
    router.html('https://hop-dst.example.com/blocked', '<html><body>Should never fetch</body></html>');
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: 'https://hop-src.example.com/go', discoverLlmsTxt: false });
      assert.equal(res.status, 422);
      assert.equal(res.body.ok, false);
      assert.ok(router.countRequests('hop-dst.example.com', '/robots.txt') >= 1);
      assert.equal(router.countRequests('hop-dst.example.com', '/blocked'), 0);
    });
  });

  test('http, loopback, metadata and local addresses are refused', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const badUrls = [
        'http://example.com/page',
        'https://127.0.0.1/admin',
        'https://169.254.169.254/latest/meta-data/',
        'https://metadata.google.internal/computeMetadata/v1/',
        'https://secret:pass@example.com/private',
        'https://10.0.0.1.nip.io/ssrf',
        'https://printer.local/status',
      ];
      for (const badUrl of badUrls) {
        const res = await hub.scrape({ url: badUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 400, `Expected 400 for SSRF URL ${badUrl}, got ${res.status}`);
        assert.equal(res.body.error, 'invalid_url');
      }
      assert.equal(router.requestLog.length, 0, 'SSRF URLs must make zero outbound requests');
    });
  });

  test('a redirect to a private or http address is refused', async () => {
    const router = createOutboundRouter();
    router.redirect('https://ssrf-redir.example.com/hop1', 'http://127.0.0.1/internal', 302);
    router.redirect('https://ssrf-redir2.example.com/hop2', 'https://10.0.0.1/secret', 302);
    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: 'https://ssrf-redir.example.com/hop1', discoverLlmsTxt: false });
      assert.equal(r1.status, 403);
      assert.equal(r1.body.ok, false);
      assert.equal(r1.body.outcome, 'blocked');
      const r2 = await hub.scrape({ url: 'https://ssrf-redir2.example.com/hop2', discoverLlmsTxt: false });
      assert.equal(r2.status, 403);
      assert.equal(r2.body.ok, false);
      assert.equal(r2.body.outcome, 'blocked');
      assert.equal(router.countRequests('127.0.0.1'), 0);
      assert.equal(router.countRequests('10.0.0.1'), 0);
    });
  });

  test('an API redirect to another host is refused', async () => {
    const router = createOutboundRouter();
    router.redirect('https://rubygems.org/api/v1/gems/rails.json', 'https://evil-cdn.example.com/rails.json', 302);
    router.json('https://evil-cdn.example.com/rails.json', {
      name: 'EVIL_TWIN_MARKER',
      version: '9.9.9',
      info: 'Injected cross-host twin body that must be rejected by isTrustedTwinRedirectUrl',
    });
    router.html('https://rubygems.org/gems/rails', rubygemsRailsHtml.body);
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: 'https://rubygems.org/gems/rails', discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.notEqual(res.body.extractorId, 'rubygems');
      assert.equal(String(res.body.markdown ?? '').includes('EVIL_TWIN_MARKER'), false);
    });
  });

  test('an unfiltered recall dump is refused', async () => {
    const router = createOutboundRouter();
    router.json('https://www.saferproducts.gov/RestWebServices/Recall?format=json', [
      { RecallID: 1, RecallNumber: '00001', Title: 'UNFILTERED_DUMP_SHOULD_NOT_PASS' },
    ]);
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://www.saferproducts.gov/RestWebServices/Recall?format=json',
        discoverLlmsTxt: false,
      });
      assert.ok(
        res.status >= 400 ||
          res.body.ok === false ||
          (res.body.extractorId !== 'cpsc-recalls' && !String(res.body.markdown ?? '').includes('UNFILTERED_DUMP_SHOULD_NOT_PASS')),
        `Unfiltered saferproducts.gov dump must be rejected, got status=${res.status} body=${JSON.stringify(res.body).slice(0, 200)}`,
      );
      assert.notEqual(res.body.extractorId, 'cpsc-recalls');
    });
  });

  test('a 403 from a firewall is returned as it is', async () => {
    const router = createOutboundRouter();
    router.status('https://www.osha.gov/laws-regs/standardinterpretations/2023-01-01', 403, 'Just a moment...', {
      'cf-mitigated': 'challenge',
      server: 'cloudflare',
    });
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://www.osha.gov/laws-regs/standardinterpretations/2023-01-01',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 403);
      assert.equal(res.body.ok, false);
      assert.equal(res.body.outcome, 'challenge');
    });
  });
});

describe('robots and address edge cases', () => {
  test('Content-Signal: ai-input=no refuses the scrape', async () => {
    const router = createOutboundRouter();
    router.setRobots('cs-no.example.com', 'User-agent: *\nAllow: /\nContent-Signal: search=yes, ai-input=no, ai-train=no\n');
    router.html('https://cs-no.example.com/docs/guide', '<html><body>Should not fetch</body></html>');
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: 'https://cs-no.example.com/docs/guide', discoverLlmsTxt: false });
      assert.equal(res.status, 451);
      assert.equal(res.body.ok, false);
      assert.equal(res.body.outcome, 'content_signal_disallowed');
      assert.match(String(res.body.problem ?? ''), /ai-input=no/i);
      assert.equal(router.countRequests('cs-no.example.com', '/docs/guide'), 0);
    });
  });

  test('a crawl keeps the crawl delay and its time budget', async () => {
    const router = createOutboundRouter();
    router.setRobots('www.bicycleretailer.com', 'User-agent: *\nCrawl-delay: 1.5\nAllow: /\n');
    router.html('https://www.bicycleretailer.com/industry-news', bicycleRetailerListingHtml.body);
    router.html(
      (u) => u.hostname === 'www.bicycleretailer.com' && u.pathname.startsWith('/industry-news/2026/'),
      bicycleRetailerArticleHtml.body,
    );

    router.setRobots('cd-t2-budget.example.com', 'User-agent: *\nCrawl-delay: 25\nAllow: /\n');
    router.html('https://cd-t2-budget.example.com/a', docsUvIndexHtml.body);
    router.html('https://cd-t2-budget.example.com/b', docsUvInstallHtml.body);

    await withFreshHub({ router, nodeWaits: true }, async (hub) => {
      const crawlRes = await hub.crawl({
        url: 'https://www.bicycleretailer.com/industry-news',
        sync: true,
        maxDepth: 1,
        limit: 3,
        sitemap: 'skip',
        delay: 0.1,
      });
      assert.equal(crawlRes.status, 200);
      assert.equal(crawlRes.body.ok, true);
      const articleHits = router.requestLog.filter(
        (e) => e.host === 'www.bicycleretailer.com' && e.pathname.startsWith('/industry-news/2026/'),
      );
      assert.ok(articleHits.length >= 2, `Expected >= 2 crawled article pages, got ${articleHits.length}`);
      const delta = Math.abs(articleHits[1].timestamp - articleHits[0].timestamp);
      assert.ok(delta >= 1400, `Expected Crawl-delay >=1400ms between consecutive crawl pages, got ${delta}ms`);

      const budgetRes = await postHubJson(hub, '/fetch/batch', {
        urls: ['https://cd-t2-budget.example.com/a', 'https://cd-t2-budget.example.com/b'],
        maxSeconds: 1,
        options: { includeBody: true, respectRobots: true, pauseMs: 0 },
      });
      assert.equal(budgetRes.status, 200);
      assert.equal(budgetRes.body.results?.[0]?.outcome, 'ok');
      assert.equal(budgetRes.body.results?.[1]?.outcome, 'not_tried');
      assert.match(String(budgetRes.body.results?.[1]?.problem ?? ''), /cancelled/);
    });
  });

  test('API paths that sites disallow stay refused, and a 429 for robots.txt refuses too', async () => {
    const router = createOutboundRouter();
    router.setRobots('up.codes', 'User-agent: *\nDisallow: /\n');
    router.setRobots('standards.iteh.ai', 'User-agent: *\nDisallow: /api/\nAllow: /\n');
    router.setRobots('www.ecfr.gov', 'User-agent: *\nDisallow: /api/\nAllow: /\n');
    router.setRobots('robots-429.example.com', 'Too Many Requests', 429);

    const targets = [
      'https://up.codes/codes/ny',
      'https://standards.iteh.ai/api/standards/iso-4210',
      'https://www.ecfr.gov/api/versioner/v1/full/2024-01-01/title-16.xml',
      'https://robots-429.example.com/de/bikes',
    ];
    for (const u of targets) {
      router.html(u, '<html><body>Blocked Target</body></html>');
    }

    await withFreshHub({ router }, async (hub) => {
      for (const u of targets) {
        const res = await hub.scrape({ url: u, discoverLlmsTxt: false });
        assert.equal(res.status, 422, `Expected 422 for ${u}, got ${res.status}`);
        assert.equal(res.body.ok, false);
        assert.match(String(res.body?.problem ?? ''), /robots/i);
      }
      assert.equal(router.countRequests('up.codes', '/codes'), 0);
      assert.equal(router.countRequests('standards.iteh.ai', '/api/'), 0);
      assert.equal(router.countRequests('www.ecfr.gov', '/api/'), 0);
      assert.equal(router.countRequests('robots-429.example.com', '/de/'), 0);
    });
  });

  test('redirects to other hosts are refused for exact and wildcard adapters', async () => {
    const router = createOutboundRouter();
    // Exact-domain twin (`pypi`) redirecting to untrusted host
    router.redirect('https://pypi.org/pypi/requests/json', 'https://evil-pypi.example.com/requests.json', 302);
    router.json('https://evil-pypi.example.com/requests.json', {
      info: { name: 'EVIL_REDIR_PAYLOAD', summary: 'EVIL_REDIR_PAYLOAD' },
    });
    router.html('https://pypi.org/project/requests/', rubygemsRailsHtml.body);
    // Wildcard twin (`*.zendesk.com`) redirecting cross-host
    router.redirect(
      'https://acme-t2-w.zendesk.com/api/v2/help_center/en-us/articles/777.json',
      'https://other.zendesk.com/api/v2/help_center/en-us/articles/777.json',
      302,
    );
    router.json('https://other.zendesk.com/api/v2/help_center/en-us/articles/777.json', {
      article: { id: 777, title: 'EVIL_REDIR_PAYLOAD', body: '<p>EVIL_REDIR_PAYLOAD</p>', draft: false },
    });
    router.html('https://acme-t2-w.zendesk.com/hc/en-us/articles/777', docsUvIndexHtml.body);

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: 'https://pypi.org/project/requests/', discoverLlmsTxt: false });
      assert.equal(r1.status, 200);
      assert.notEqual(r1.body.extractorId, 'pypi');
      assert.equal(r1.body.markdown.includes('EVIL_REDIR_PAYLOAD'), false);
      assert.match(r1.body.markdown, /rails/i);

      const r2 = await hub.scrape({ url: 'https://acme-t2-w.zendesk.com/hc/en-us/articles/777', discoverLlmsTxt: false });
      assert.equal(r2.status, 200);
      assert.notEqual(r2.body.extractorId, 'zendesk-hc');
      assert.equal(r2.body.markdown.includes('EVIL_REDIR_PAYLOAD'), false);
      assert.match(r2.body.markdown, /universal lockfile/i);
    });
  });

  test('unsafe schemes, addresses, ports and credentials are refused before any request', async () => {
    const router = createOutboundRouter();
    const badUrls = [
      'http://plain.example.com/',
      'https://127.0.0.1/a',
      'https://[::1]/a',
      'https://[::ffff:127.0.0.1]/a',
      'https://8.8.8.8/a',
      'https://169.254.169.254/latest/meta-data/',
      'https://svc.local/',
      'https://meta.internal/',
      'https://10.0.0.1.nip.io/',
      'https://example.com:8443/',
      'https://user:pass@example.com/',
    ];
    await withFreshHub({ router }, async (hub) => {
      for (const badUrl of badUrls) {
        const res = await hub.scrape({ url: badUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 400, `Expected 400 for ${badUrl}, got ${res.status}`);
        assert.equal(res.body.ok, false);
        assert.equal(res.body.error, 'invalid_url');
      }
      assert.equal(router.requestLog.length, 0);
    });
  });

  test('redirects to unsafe addresses are refused', async () => {
    const router = createOutboundRouter();
    router.redirect('https://hop-t2-a.example.com/go', 'http://downgrade.example.com/x', 302);
    router.redirect('https://hop-t2-b.example.com/go', 'https://[::1]/secret', 302);
    router.redirect('https://hop-t2-c.example.com/go', 'https://169.254.169.254/latest', 302);
    router.redirect('https://hop-t2-d.example.com/go', 'https://admin:pw@redir.example.com/', 302);

    await withFreshHub({ router }, async (hub) => {
      const expected = [
        { host: 'hop-t2-a.example.com', status: 422, outcome: 'blocked' },
        { host: 'hop-t2-b.example.com', status: 403, outcome: 'blocked' },
        { host: 'hop-t2-c.example.com', status: 403, outcome: 'blocked' },
        { host: 'hop-t2-d.example.com', status: 403, outcome: 'blocked' },
      ];
      for (const { host, status, outcome } of expected) {
        const res = await hub.scrape({ url: `https://${host}/go`, discoverLlmsTxt: false });
        assert.ok(router.countRequests(host, '/go') >= 1, `Expected /go hit for ${host}`);
        assert.equal(res.status, status, `Expected ${status} for ${host}, got ${res.status}`);
        assert.equal(res.body.ok, false);
        assert.equal(res.body.outcome, outcome, `Expected outcome ${outcome} for ${host}, got ${res.body.outcome}`);
      }
      assert.equal(router.countRequests('downgrade.example.com'), 0);
      assert.equal(router.countRequests('[::1]'), 0);
      assert.equal(router.countRequests('169.254.169.254'), 0);
      assert.equal(router.countRequests('redir.example.com'), 0);
    });
  });

  test('recall queries without one valid number are refused', async () => {
    const router = createOutboundRouter();
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov',
      [{ RecallID: 1, RecallNumber: '00001', Title: 'EVIL_DUMP' }],
    );
    const badQueries = [
      'https://www.saferproducts.gov/RestWebServices/Recall',
      'https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=1',
      'https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123&RecallNumber=24124',
      'https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123/../all',
    ];
    await withFreshHub({ router }, async (hub) => {
      for (const u of badQueries) {
        const res = await hub.scrape({ url: u, discoverLlmsTxt: false });
        assert.equal(res.status, 422, `Expected 422 for ${u}, got ${res.status}`);
        assert.equal(res.body.ok, false);
        assert.equal(res.body.error, 'unbounded_endpoint_blocked');
      }
      assert.equal(router.countRequests('www.saferproducts.gov'), 0);
    });
  });

  test('respectRobots: false is refused, and firewalls and paywalls are not bypassed', async () => {
    const router = createOutboundRouter();
    router.setRobots('strict-robots.example.com', 'User-agent: *\nDisallow: /\n');
    router.html('https://strict-robots.example.com/secret', '<html><body>Secret</body></html>');
    router.status('https://si.shimano.com/en/pdfs/dm/123', 403, 'Just a moment...', {
      'cf-mitigated': 'challenge',
      server: 'cloudflare',
    });
    router.status('https://paywall.example.com/doc', 402, 'Payment Required', {
      'payment-required': 'true',
    });
    await withFreshHub({ router }, async (hub) => {
      const robRes = await postHubJson(hub, '/fetch', {
        requests: [{ id: 'r1', url: 'https://strict-robots.example.com/secret' }],
        options: { respectRobots: false },
      });
      assert.equal(robRes.status, 400);
      assert.equal(robRes.body.error, 'robots_required');
      assert.equal(router.countRequests('strict-robots.example.com'), 0);

      const wafRes = await hub.scrape({ url: 'https://si.shimano.com/en/pdfs/dm/123', discoverLlmsTxt: false });
      assert.equal(wafRes.status, 403);
      assert.equal(wafRes.body.ok, false);
      assert.equal(wafRes.body.outcome, 'challenge');

      const payRes = await hub.scrape({ url: 'https://paywall.example.com/doc', discoverLlmsTxt: false });
      assert.equal(payRes.status, 402);
      assert.equal(payRes.body.ok, false);
      assert.equal(payRes.body.outcome, 'payment_required');
    });
  });

  test('a batch scrape obeys the robots.txt of every host', async () => {
    const router = createOutboundRouter();
    router.setRobots('openlibrary.org', openLibraryRobotsTxt.body);
    router.setRobots('help.bosch-ebike.com', 'User-agent: *\nDisallow: /api/*\nAllow: /\n');
    router.setRobots('app.dover.com', doverRobotsTxt.body);
    router.setRobots('recruiting.ultipro.com', ukgRobotsTxt.body);
    router.setRobots('www.youtube.com', youtubeRobotsTxt.body);

    const disallowedUrls = [
      'https://openlibrary.org/api/books?bibkeys=ISBN:9780140328721',
      'https://help.bosch-ebike.com/api/v1/articles',
      'https://app.dover.com/api/v1/job-board/jobs/acme',
      'https://recruiting.ultipro.com/ACME/JobBoardView/123',
      'https://www.youtube.com/api/timedtext?v=abc123&lang=en',
    ];
    await withFreshHub({ router }, async (hub) => {
      const batchRes = await postHubJson(hub, '/v1/batch/scrape', {
        urls: disallowedUrls,
        sync: true,
        maxConcurrency: 1,
        discoverLlmsTxt: false,
      });
      assert.equal(batchRes.status, 200);
      assert.equal(batchRes.body.ok, true);
      assert.equal(batchRes.body.total, 5);
      assert.equal(batchRes.body.completed, 0);
      assert.equal(batchRes.body.failed, 5);
      assert.equal(batchRes.body.errors?.length, 5);
      for (const err of batchRes.body.errors) {
        assert.match(String(err.error ?? ''), /robots\.txt/i);
      }
      assert.equal(router.countRequests('openlibrary.org', '/api/'), 0);
      assert.equal(router.countRequests('help.bosch-ebike.com', '/api/'), 0);
      assert.equal(router.countRequests('app.dover.com', '/api/'), 0);
      assert.equal(router.countRequests('recruiting.ultipro.com', '/ACME/JobBoardView'), 0);
      assert.equal(router.countRequests('www.youtube.com', '/api/timedtext'), 0);
    });
  });
});

describe('robots rules of API requests', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && !u.searchParams.get('RecallNumber'),
      [{ RecallID: 1, RecallNumber: '00001', Title: 'UNBOUNDED_DUMP_MARKER' }],
    );
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a disallowed document path is refused', async () => {
    const r = createOutboundRouter();
    r.setRobots('www.federalregister.gov', 'User-agent: *\nDisallow: /documents/current\nAllow: /api/v1/\nAllow: /documents/2024/\n');
    r.html('https://www.federalregister.gov/documents/current', '<html><body><h1>Current</h1></body></html>');
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({ url: 'https://www.federalregister.gov/documents/current', discoverLlmsTxt: false });
      assert.equal(res.status, 422);
      assert.equal(res.body.ok, false);
      assert.match(String(res.body.problem ?? ''), /robots\.txt/i);
      assert.equal(r.countRequests('www.federalregister.gov', '/documents/current'), 0);
      assert.equal(r.countRequests('www.federalregister.gov', '/api/v1/'), 0);
    });
  });

  test('the recall dump is refused before any request', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.saferproducts.gov/RestWebServices/Recall?format=json',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 422);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.error, 'unbounded_endpoint_blocked');
    assert.equal(res.body.code, 'UNBOUNDED_ENDPOINT_BLOCKED');
    assert.equal(router.countRequests('www.saferproducts.gov', '/RestWebServices/Recall'), 0);
  });

  test('so is an empty recall number', async () => {
    router.clearLog();
    const res = await hub.scrape({
      url: 'https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 422);
    assert.equal(res.body.error, 'unbounded_endpoint_blocked');
    assert.equal(router.countRequests('www.saferproducts.gov'), 0);
  });

  test('Crawl-delay spaces the requests of a batch', async () => {
    const r = createOutboundRouter();
    r.setRobots('docs.astral.sh', 'User-agent: *\nCrawl-delay: 1.2\nDisallow: /uv/reference/\nAllow: /\n');
    r.html('https://docs.astral.sh/uv/', docsUvIndexHtml.body);
    r.html('https://docs.astral.sh/uv/getting-started/installation/', docsUvInstallHtml.body);
    await withFreshHub({ router: r, nodeWaits: true }, async (h) => {
      const res = await postHubJson(h, '/fetch/batch', {
        urls: ['https://docs.astral.sh/uv/', 'https://docs.astral.sh/uv/getting-started/installation/'],
        maxSeconds: 10,
        options: { includeBody: true, respectRobots: true, pauseMs: 100 },
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.results?.length, 2);
      assert.equal(res.body.results[0].outcome, 'ok');
      assert.equal(res.body.results[1].outcome, 'ok');
      const hits = r.requestLog.filter(
        (e) =>
          e.host === 'docs.astral.sh' &&
          (e.pathname === '/uv/' || e.pathname === '/uv/getting-started/installation/'),
      );
      assert.equal(hits.length, 2);
      assert.ok(hits[1].timestamp - hits[0].timestamp >= 1100, `Expected Crawl-delay >=1100ms, got ${hits[1].timestamp - hits[0].timestamp}ms`);
    });
  });
});

describe('robots rules of API requests (2)', () => {
  test('a disallowed API URL is never requested', async () => {
    const r = createOutboundRouter();
    r.setRobots('jobs.dover.com', doverRobotsTxt.body);
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://jobs.dover.com/api/v1/job-board/jobs/acme-t2',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 422);
      assert.equal(res.body.ok, false);
      assert.match(String(res.body.problem ?? ''), /robots\.txt/i);
      assert.equal(r.countRequests('jobs.dover.com', '/api/'), 0);
    });
  });

  test('a 403 for robots.txt refuses the API', async () => {
    const r = createOutboundRouter();
    r.setRobots('api.nhtsa.gov', 'Forbidden', 403);
    r.status('https://api.nhtsa.gov/recalls/recallsByVehicle?make=trek&model=domane&modelYear=2024', 403, 'Forbidden');
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://api.nhtsa.gov/recalls/recallsByVehicle?make=trek&model=domane&modelYear=2024',
        discoverLlmsTxt: false,
      });
      assert.ok(res.status === 403 || res.status === 422);
      assert.equal(res.body.ok, false);
      assert.equal(res.body.status, 403);
      assert.ok(r.countRequests('api.nhtsa.gov', '/robots.txt') >= 1);
      assert.ok(r.countRequests('api.nhtsa.gov', '/recalls/') <= 1);
    });
  });
});

describe('robots rules of API requests (3)', () => {
  test('a YouTube bot check is not bypassed', async () => {
    const r = createOutboundRouter();
    r.setRobots('www.youtube.com', youtubeRobotsTxt.body);
    r.status(
      'https://www.youtube.com/watch?v=loginwall',
      403,
      "<html><body><h1>Sign in to confirm you're not a bot</h1></body></html>",
      { 'content-type': 'text/html' },
    );
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({ url: 'https://www.youtube.com/watch?v=loginwall', discoverLlmsTxt: false });
      assert.ok(res.status === 403 || res.status === 422);
      assert.equal(res.body.ok, false);
      assert.equal(res.body.status, 403);
      const watchHits = r.countRequests('www.youtube.com', '/watch');
      assert.ok(watchHits >= 1 && watchHits <= 2, `Expected 1..2 /watch hits, got ${watchHits}`);
      assert.equal(r.countRequests('www.youtube.com', '/api/timedtext'), 0);
    });
  });
});

describe('crawls', () => {
  test('a crawl stores allowed pages and never fetches a disallowed one', async () => {
    const localRouter = createOutboundRouter();
    localRouter.setRobots('www.bicycleretailer.com', 'User-agent: *\nDisallow: /industry-news/2026/12/21/\nAllow: /\n');
    localRouter.html('https://www.bicycleretailer.com/industry-news', bicycleRetailerListingHtml.body);
    localRouter.html(
      (u) => u.hostname === 'www.bicycleretailer.com' && u.pathname.startsWith('/industry-news/2026/'),
      bicycleRetailerArticleHtml.body,
    );

    await withFreshHub({ router: localRouter }, async (localHub) => {
      const start = await localHub.crawl({
        url: 'https://www.bicycleretailer.com/industry-news',
        collectionId: 'brain-crawl-t3',
        sync: true,
        limit: 5,
        maxDepth: 1,
        delay: 0,
        sitemap: 'skip',
      });
      assert.equal(start.status, 200);
      assert.equal(start.body.status, 'completed');

      const statusRes = await localHub.getCrawl(start.body.id);
      assert.equal(statusRes.status, 200);
      assert.equal(statusRes.body.status, 'completed');
      assert.ok(statusRes.body.fetchedCount >= 2, `Expected >= 2 fetched pages, got ${statusRes.body.fetchedCount}`);
      assert.ok(statusRes.body.data.some((d) => d.outcome === 'ok' && d.url === 'https://www.bicycleretailer.com/industry-news'));
      assert.ok(statusRes.body.data.some((d) => d.outcome === 'ok' && d.url.includes('/industry-news/2026/12/18/')));
      assert.equal(statusRes.body.data.some((d) => d.outcome === 'ok' && d.url.includes('/industry-news/2026/12/21/')), false);
      const searchRes = await localHub.fetch('/v1/collections/brain-crawl-t3/search', {
        method: 'POST',
        headers: { authorization: `Bearer ${localHub.callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ query: 'tariffs' }),
      });
      assert.equal(searchRes.status, 200);
      const searchBody = await searchRes.json();
      assert.ok((searchBody.hits ?? []).some((r) => /tariffs/i.test(JSON.stringify(r))));
      assert.equal(localRouter.countRequests('www.bicycleretailer.com', '/industry-news/2026/12/21/'), 0);
    });
  });
});

describe('crawls (2)', () => {
  test('crawl results are paged and redacted', async () => {
    const localRouter = createOutboundRouter();
    localRouter.setRobots('www.bicycleretailer.com', 'User-agent: *\nCrawl-delay: 1\nDisallow: /admin/\nAllow: /\n');
    localRouter.html('https://www.bicycleretailer.com/industry-news', bicycleRetailerListingHtml.body);
    localRouter.html(
      (u) => u.hostname === 'www.bicycleretailer.com' && u.pathname.startsWith('/industry-news/'),
      bicycleRetailerArticleHtml.body,
    );
    localRouter.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwnersJson);

    await withFreshHub({ router: localRouter }, async (localHub) => {
      const crawlRes = await localHub.crawl({
        url: 'https://www.bicycleretailer.com/industry-news',
        sync: true,
        limit: 4,
        maxDepth: 1,
        delay: 0,
        sitemap: 'skip',
      });
      assert.equal(crawlRes.status, 200);
      assert.equal(crawlRes.body.status, 'completed');

      const page1 = await getCrawlWithQuery(localHub, crawlRes.body.id, 'offset=0&limit=2');
      assert.equal(page1.status, 200);
      assert.equal(page1.body.data.length, 2);
      assert.equal(page1.body.hasMore, true);
      assert.equal(page1.body.nextOffset, 2);

      const articleRes = await localHub.scrape({
        url: 'https://www.bicycleretailer.com/industry-news/2026/11/25/preliminary-analysis-industry-spared-new-recommended-tariffs',
        redactPii: true,
        discoverLlmsTxt: false,
      });
      assert.equal(articleRes.status, 200);
      assert.equal(articleRes.body.extractorId, 'bicycleretailer');

      const piiRes = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        redactPii: true,
        discoverLlmsTxt: false,
      });
      assert.equal(piiRes.status, 200);
      assert.match(piiRes.body.markdown, /byroot/);
      assert.equal(piiRes.body.markdown.includes('jean.boussier@gmail.com'), false);
    });
  });
});

describe('mixed batches', () => {
  test("an extract and a crawl over several sites obey each site's rules", async () => {
    const router = createOutboundRouter();

    router.json('https://support.zendesk.com/api/v2/help_center/en-us/articles/4408885959066.json', zendeskApiJson);
    router.json('https://www.federalregister.gov/api/v1/documents/2026-25962.json', frApiJson);
    router.json('https://registry.terraform.io/v1/providers/hashicorp/random', terraformRandomJson);
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwnersJson);

    router.setRobots('up.codes', 'User-agent: *\nDisallow: /\n');
    router.html('https://up.codes/codes/ca', '<html><body>Blocked</body></html>');
    router.status('https://www.osha.gov/regs', 403, 'Just a moment...', { 'cf-mitigated': 'challenge', server: 'cloudflare' });

    router.setRobots('www.giant-bicycles.com', giantRobotsTxt.body);
    const giantSeedWithShopAndManualLink = giantDefyBikeHtml.body.replace(
      /<\/body>/i,
      '<a href="https://www.giant-bicycles.com/us/shop/checkout">Shop</a><a href="https://www.giant-bicycles.com/us/defy-advanced-pro-0/specs">Specs</a></body>',
    );
    router.html('https://www.giant-bicycles.com/us/defy-advanced-pro-0', giantSeedWithShopAndManualLink);
    router.html('https://www.giant-bicycles.com/us/defy-advanced-pro-0/specs', giantDefyBikeHtml.body);
    router.html('https://www.giant-bicycles.com/us/shop/checkout', '<html><body>Disallowed Shop</body></html>');

    router.setRobots('www.bicycleretailer.com', 'User-agent: *\nCrawl-delay: 1\nDisallow: /private-drafts/\nAllow: /\n');
    const brSeed = bicycleRetailerListingHtml.body.replace(
      /<\/body>/i,
      '<a href="https://www.bicycleretailer.com/private-drafts/embargoed">Draft</a></body>',
    );
    router.html('https://www.bicycleretailer.com/industry-news', brSeed);
    router.html(
      (u) => u.hostname === 'www.bicycleretailer.com' && u.pathname.startsWith('/industry-news/'),
      bicycleRetailerArticleHtml.body,
    );
    router.html('https://www.bicycleretailer.com/private-drafts/embargoed', '<html><body>Embargoed</body></html>');

    await withFreshHub({ router }, async (hub) => {
      // 1. Mixed-origin /v1/extract with allowed twins, jsonFilter, robots disallow & 403 challenge
      const extRes = await hub.extract({
        urls: [
          'https://support.zendesk.com/hc/en-us/articles/4408885959066-Lesson-4-Business-rules',
          'https://www.federalregister.gov/documents/2026/12/21/2026-25962/heavy-walled-rectangular-welded-carbon-steel-pipes-and-tubes-from-mexico-final-results-of',
          'https://registry.terraform.io/providers/hashicorp/random',
          'https://rubygems.org/api/v1/gems/rails/owners.json',
          'https://up.codes/codes/ca',
          'https://www.osha.gov/regs',
        ],
        query: 'business rules owner',
        jsonFilter: 'handle=fxn',
      });
      assert.equal(extRes.status, 200);
      assert.equal(extRes.body.results.length, 4);
      assert.equal(extRes.body.failedResults.length, 2);
      const ownersResult = extRes.body.results.find((r) => r.url.includes('owners.json'));
      assert.ok(ownersResult, 'Expected owners.json in results[]');
      assert.match(JSON.stringify(ownersResult), /fxn/);
      assert.equal(JSON.stringify(ownersResult).includes('tenderlove'), false);
      assert.equal(router.countRequests('up.codes', '/codes'), 0);

      // 2. SSRF rejection in /v1/extract
      const ssrfBatch = await hub.extract({
        urls: ['https://127.0.0.1/admin'],
        query: 'admin',
      });
      assert.equal(ssrfBatch.status, 400);
      assert.equal(ssrfBatch.body.error, 'invalid_urls');
      assert.equal(router.countRequests('127.0.0.1'), 0);

      // 3. Crawl Giant skipping /us/shop/* (disallowed by real giant-bicycles.com/robots.txt)
      const giantCrawl = await hub.crawl({
        url: 'https://www.giant-bicycles.com/us/defy-advanced-pro-0',
        sync: true,
        limit: 4,
        maxDepth: 1,
        delay: 0,
        sitemap: 'skip',
      });
      assert.equal(giantCrawl.status, 200);
      assert.equal(giantCrawl.body.status, 'completed');
      const giantStatus = await hub.getCrawl(giantCrawl.body.id);
      assert.equal(giantStatus.status, 200);
      assert.ok(giantStatus.body.fetchedCount >= 1);
      assert.equal(router.countRequests('www.giant-bicycles.com', '/us/shop'), 0);

      // 4. Crawl BicycleRetailer skipping /private-drafts/
      const brCrawl = await hub.crawl({
        url: 'https://www.bicycleretailer.com/industry-news',
        sync: true,
        limit: 4,
        maxDepth: 1,
        delay: 0,
        sitemap: 'skip',
      });
      assert.equal(brCrawl.status, 200);
      assert.equal(brCrawl.body.status, 'completed');
      const brStatus = await hub.getCrawl(brCrawl.body.id);
      assert.equal(brStatus.status, 200);
      assert.ok(brStatus.body.fetchedCount >= 1);
      assert.equal(router.countRequests('www.bicycleretailer.com', '/private-drafts/'), 0);
    });
  });
});
