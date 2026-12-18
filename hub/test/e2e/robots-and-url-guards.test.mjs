// robots.txt, unsafe addresses and refused requests.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { createHubInstance, createOutboundRouter, MAX_WASM_INPUT_BYTES, withFreshHub } from './harness.mjs';
import {
  ZENDESK,
  FEDERAL_REGISTER,
  CPSC_RECALLS,
  GOVINFO,
  EURLEX,
  XENFORO,
  TERRAFORM,
  MAVEN_CENTRAL,
  NUGET,
  HOMEBREW,
  UKG_PAYLOCITY_DOVER,
  WIKIDATA_OPENLIBRARY,
  GIANT_LIV,
  BUMM,
  BICYCLE_RETAILER,
  YOUTUBE,
} from './site-fixtures.mjs';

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

const over4Mib = (unit) => unit.repeat(Math.ceil((MAX_WASM_INPUT_BYTES + 64 * 1024) / unit.length));

function exactBytesHtml(targetBytes, titleMarker, bodySnippet = '') {
  const prefix = `<!doctype html><html><head><title>${titleMarker}</title></head><body><main><h1>${titleMarker}</h1>${bodySnippet}<p>`;
  const suffix = '</p></main></body></html>';
  const overhead = Buffer.byteLength(prefix, 'utf8') + Buffer.byteLength(suffix, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < overhead ${overhead}`);
  }
  return `${prefix}${'a'.repeat(targetBytes - overhead)}${suffix}`;
}

function exactBytesJson(baseObj, padKey, targetBytes) {
  const probe = JSON.stringify({ ...baseObj, [padKey]: '' });
  const overhead = Buffer.byteLength(probe, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < json overhead ${overhead}`);
  }
  return JSON.stringify({ ...baseObj, [padKey]: 'x'.repeat(targetBytes - overhead) });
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
    router.redirect('https://rubygems.org/api/v1/gems/rack.json', 'https://evil-cdn.example.com/rack.json', 302);
    router.json('https://evil-cdn.example.com/rack.json', {
      name: 'EVIL_TWIN_MARKER',
      version: '9.9.9',
      info: 'Injected cross-host twin body that must be rejected by isTrustedTwinRedirectUrl',
    });
    router.html('https://rubygems.org/gems/rack', '<html><head><title>rack | RubyGems</title></head><body><main><h1>rack</h1><p>HTML fallback page.</p></main></body></html>');
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: 'https://rubygems.org/gems/rack', discoverLlmsTxt: false });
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
        res.status >= 400 || res.body.ok === false || (res.body.extractorId !== 'cpsc-recalls' && !String(res.body.markdown ?? '').includes('UNFILTERED_DUMP_SHOULD_NOT_PASS')),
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
    router.setRobots('cd-t2.example.com', 'User-agent: *\nCrawl-delay: 1.5\nAllow: /\n');
    router.html(
      'https://cd-t2.example.com/',
      '<!doctype html><html><head><title>Root</title></head><body><main><a href="/p1">P1</a><a href="/p2">P2</a></main></body></html>',
    );
    router.html('https://cd-t2.example.com/p1', '<html><body><main><h1>Page 1</h1></main></body></html>');
    router.html('https://cd-t2.example.com/p2', '<html><body><main><h1>Page 2</h1></main></body></html>');

    router.setRobots('cd-t2-budget.example.com', 'User-agent: *\nCrawl-delay: 25\nAllow: /\n');
    router.html('https://cd-t2-budget.example.com/a', '<html><body>A</body></html>');
    router.html('https://cd-t2-budget.example.com/b', '<html><body>B</body></html>');

    await withFreshHub({ router, nodeWaits: true }, async (hub) => {
      const crawlRes = await hub.crawl({
        url: 'https://cd-t2.example.com/',
        sync: true,
        maxDepth: 1,
        limit: 4,
        sitemap: 'skip',
        delay: 0.1,
      });
      assert.equal(crawlRes.status, 200);
      assert.equal(crawlRes.body.ok, true);
      const p1Hit = router.requestLog.find((e) => e.host === 'cd-t2.example.com' && e.pathname === '/p1');
      const p2Hit = router.requestLog.find((e) => e.host === 'cd-t2.example.com' && e.pathname === '/p2');
      assert.ok(p1Hit && p2Hit, 'Expected both /p1 and /p2 to be fetched');
      const delta = Math.abs(p2Hit.timestamp - p1Hit.timestamp);
      assert.ok(delta >= 1400, `Expected Crawl-delay >=1400ms between /p1 and /p2, got ${delta}ms`);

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
    router.setRobots('kalkhoff-t2.example.com', 'Too Many Requests', 429);

    const targets = [
      'https://up.codes/codes/ny',
      'https://standards.iteh.ai/api/standards/iso-4210',
      'https://www.ecfr.gov/api/versioner/v1/full/2024-01-01/title-16.xml',
      'https://kalkhoff-t2.example.com/de/bikes',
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
      assert.equal(router.countRequests('kalkhoff-t2.example.com', '/de/'), 0);
    });
  });

  test('redirects to other hosts are refused for exact and wildcard adapters', async () => {
    const router = createOutboundRouter();
    // Exact-domain twin (`pypi`) redirecting to untrusted host
    router.redirect('https://pypi.org/pypi/requests/json', 'https://evil-pypi.example.com/requests.json', 302);
    router.json('https://evil-pypi.example.com/requests.json', {
      info: { name: 'EVIL_REDIR_PAYLOAD', summary: 'EVIL_REDIR_PAYLOAD' },
    });
    router.html(
      'https://pypi.org/project/requests/',
      '<!doctype html><html><head><title>Safe Origin HTML</title></head><body><main><h1>Safe Origin HTML</h1></main></body></html>',
    );
    // Wildcard twin (`*.zendesk.com` or `*.readthedocs.io`) redirecting cross-host
    router.redirect(
      'https://acme-t2-w.zendesk.com/api/v2/help_center/en-us/articles/777.json',
      'https://other.zendesk.com/api/v2/help_center/en-us/articles/777.json',
      302,
    );
    router.json('https://other.zendesk.com/api/v2/help_center/en-us/articles/777.json', {
      article: { id: 777, title: 'EVIL_REDIR_PAYLOAD', body: '<p>EVIL_REDIR_PAYLOAD</p>', draft: false },
    });
    router.html(
      'https://acme-t2-w.zendesk.com/hc/en-us/articles/777',
      '<!doctype html><html><head><title>Safe Origin HTML</title></head><body><main><h1>Safe Origin HTML</h1></main></body></html>',
    );

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: 'https://pypi.org/project/requests/', discoverLlmsTxt: false });
      assert.equal(r1.status, 200);
      assert.notEqual(r1.body.extractorId, 'pypi');
      assert.equal(r1.body.markdown.includes('EVIL_REDIR_PAYLOAD'), false);
      assert.match(r1.body.markdown, /Safe Origin HTML/);

      const r2 = await hub.scrape({ url: 'https://acme-t2-w.zendesk.com/hc/en-us/articles/777', discoverLlmsTxt: false });
      assert.equal(r2.status, 200);
      assert.notEqual(r2.body.extractorId, 'zendesk-hc');
      assert.equal(r2.body.markdown.includes('EVIL_REDIR_PAYLOAD'), false);
      assert.match(r2.body.markdown, /Safe Origin HTML/);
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
    router.setRobots('openlibrary.org', WIKIDATA_OPENLIBRARY.openLibraryRobotsTxt);
    router.setRobots('help.bosch-ebike.com', 'User-agent: *\nDisallow: /api/*\nAllow: /\n');
    router.setRobots('app.dover.com', UKG_PAYLOCITY_DOVER.doverRobotsTxt);
    router.setRobots('recruiting.ultipro.com', UKG_PAYLOCITY_DOVER.ukgRobotsTxt);
    router.setRobots('www.youtube.com', YOUTUBE.robotsTxt);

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
    router.json('https://custom-help.example.org/api/v2/help_center/en-us/articles/105.json', {
      article: { id: 105, title: 'UNTRUSTED_ZD_MARKER', body: '<p>Cross-host</p>', draft: false },
    });

    // Federal Register
    router.status('https://www.federalregister.gov/api/v1/documents/2024-99999.json', 404, '{"error":"not found"}', {
      'content-type': 'application/json',
    });
    router.status(
      'https://www.federalregister.gov/documents/2024/01/02/2024-99999/missing',
      404,
      '<html><body><h1>Not Found</h1></body></html>',
      { 'content-type': 'text/html' },
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00002.json', {});
    router.html(
      'https://www.federalregister.gov/documents/2024/01/02/2024-00002/empty-json',
      '<!doctype html><html><head><title>FR HTML Fallback</title></head><body><main><h1>FR HTML Fallback</h1><p>Rule text.</p></main></body></html>',
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00003.json', {
      document_number: '2024-00003',
      title: 'Minimal Notice',
      agencies: [],
      cfr_references: [],
      docket_ids: [],
      effective_on: null,
      pdf_url: 'javascript:alert(1)',
    });
    router.text(
      'https://www.federalregister.gov/api/v1/documents/2024-00004.json',
      exactBytesJson({ ...FEDERAL_REGISTER.doc2024_00001, document_number: '2024-00004' }, 'abstract', MAX_WASM_INPUT_BYTES + 1),
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://www.federalregister.gov/documents/2024/01/02/2024-00004/over-4mb',
      '<!doctype html><html><head><title>Oversized FR Fallback</title></head><body><main><h1>Oversized FR Fallback</h1><p>Safe fallback.</p></main></body></html>',
    );

    // CPSC & SaferProducts
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && u.searchParams.get('RecallNumber') === '99999',
      [],
    );
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && !u.searchParams.get('RecallNumber'),
      [{ RecallID: 1, RecallNumber: '00001', Title: 'UNBOUNDED_DUMP_MARKER' }],
    );
    router.status(
      (u) =>
        u.hostname === 'www.saferproducts.gov' &&
        u.pathname === '/RestWebServices/Recall' &&
        (u.searchParams.get('RecallNumber') === '24777' || u.searchParams.get('RecallNumber') === '24-777'),
      500,
      'Internal Server Error',
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2024/No-Recall-Number-Page',
      '<!doctype html><html><head><title>Safety Notice</title></head><body><main><h1>Safety Notice</h1><p>General consumer advisory without recall ID.</p></main></body></html>',
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2024/Cpsc-Lookup-500',
      CPSC_RECALLS.cpscHtmlRecall.replaceAll('24-123', '24-777'),
    );

    // US CFR GovInfo
    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol9/html/CFR-2023-title16-vol9.htm',
      exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, '16 CFR Vol 9 Huge'),
    );
    router.json(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol9',
      { ...GOVINFO.wssearchContentDetail, packageId: 'CFR-2023-title16-vol9', title: 'Title 16 Volume 9 Summary' },
    );

    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol8/html/CFR-2023-title16-vol8.htm',
      exactBytesHtml(MAX_WASM_INPUT_BYTES, '16 CFR Part 1512', '<p>Bicycle safety standard exact 4 MiB body.</p>'),
    );

    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title49-404/html/CFR-2023-title49-404.htm', 404, 'Not Found');
    router.status(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title49-404',
      404,
      'Not Found',
    );

    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol7/html/CFR-2023-title16-vol7.htm', 404, 'Not Found');
    router.text(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol7',
      '{"title":',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://www.govinfo.gov/app/details/CFR-2023-title16-vol7',
      '<!doctype html><html><head><title>Details Shell</title></head><body><main><h1>Details Shell</h1><p>GovInfo fallback shell.</p></main></body></html>',
    );

    router.status(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol6/html/CFR-2023-title16-vol6-sec1.htm',
      404,
      'Not Found',
    );
    router.json(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol6',
      {
        ...GOVINFO.wssearchContentDetail,
        packageId: 'CFR-2023-title16-vol6',
        granuleId: 'CFR-2023-title16-vol6-sec1',
        title: 'Granule Section 1',
      },
    );

    // EUR-Lex
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'EUR-Lex Over 4MiB'),
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      '<!doctype html><html><head><title>EU Regulation Overview</title></head><body><main><h1>EU Regulation Overview</h1><p>Fallback summary.</p></main></body></html>',
    );
    router.status(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/FR/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32016R0679',
      500,
      'Internal Server Error',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/FR/TXT/' && u.searchParams.get('uri') === 'CELEX:32016R0679',
      '<!doctype html><html><head><title>GDPR Portal Fallback</title></head><body><main><h1>GDPR Portal Fallback</h1><p>French regulation fallback.</p></main></body></html>',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:EMPTY',
      '<html><body></body></html>',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/' && u.searchParams.get('uri') === 'CELEX:EMPTY',
      '<!doctype html><html><head><title>Empty HTML Fallback</title></head><body><main><h1>Empty HTML Fallback</h1><p>EUR-Lex portal fallback.</p></main></body></html>',
    );

    // XenForo 2
    router.html(
      'https://forums.electricbikereview.com/threads/empty-thread.100/',
      `<!doctype html><html><head><title>Empty Thread</title></head><body>
        <div class="p-title"><h1 class="p-title-value">Empty Thread</h1></div>
        <article class="message message--post" data-author="bob" id="post-1">
          <div class="message-content"><div class="bbWrapper">   </div><aside class="message-signature">Signed: Bob</aside></div>
        </article>
      </body></html>`,
    );
    router.html(
      'https://forums.electricbikereview.com/threads/nested-quotes.101/',
      `<!doctype html><html><head><title>Nested Quotes</title></head><body>
        <div class="p-body-sidebar"><div>SIDEBAR_PROMO</div></div>
        <div class="p-body-main">
          <div class="p-title"><h1 class="p-title-value">Nested Quotes Thread</h1></div>
          <article class="message message--post" data-author="alice" id="post-1">
            <div class="message-userDetails"><h4 class="message-name">alice</h4></div>
            <header class="message-attribution"><time class="u-dt" datetime="2026-10-01T10:00:00Z">Oct 1, 2026</time><a href="#post-1">#1</a></header>
            <div class="message-content"><div class="bbWrapper">Initial motor torque measurement is 85 Nm.</div></div>
          </article>
          <article class="message message--post" data-author="charlie" id="post-2">
            <div class="message-userDetails"><h4 class="message-name">charlie</h4></div>
            <header class="message-attribution"><time class="u-dt" datetime="2026-10-01T11:00:00Z">Oct 1, 2026</time><a href="#post-2">#2</a></header>
            <div class="message-content"><div class="bbWrapper">
              <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">
                <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">
                  <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">Deep level 3 quote</div></blockquote>
                  Level 2 quote
                </div></blockquote>
                Initial motor torque measurement is 85 Nm.
              </div></blockquote>
              Confirmed with calibrated wrench.
            </div></div>
          </article>
        </div>
      </body></html>`,
    );
    router.html(
      'https://forums.electricbikereview.com/threads/huge-thread.102/',
      `<!doctype html><html><head><title>Huge Thread</title></head><body><main>${over4Mib(
        '<article class="message message--post" data-author="spam"><div class="bbWrapper">Post payload row</div></article>',
      )}</main></body></html>`,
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
    r.setRobots('eur-lex.europa.eu', 'User-agent: *\nCrawl-delay: 1.2\nDisallow: /legal-content/*/TXT/DOC/\nAllow: /\n');
    r.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:1',
      EURLEX.enBatteryRegulationHtml,
    );
    r.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:2',
      EURLEX.enBatteryRegulationHtml,
    );
    await withFreshHub({ router: r, nodeWaits: true }, async (h) => {
      const res = await postHubJson(h, '/fetch/batch', {
        urls: [
          'https://eur-lex.europa.eu/legal-content/EN/TXT/HTML/?uri=CELEX:1',
          'https://eur-lex.europa.eu/legal-content/EN/TXT/HTML/?uri=CELEX:2',
        ],
        maxSeconds: 10,
        options: { includeBody: true, respectRobots: true, pauseMs: 100 },
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.results?.length, 2);
      assert.equal(res.body.results[0].outcome, 'ok');
      assert.equal(res.body.results[1].outcome, 'ok');
      const hits = r.requestLog.filter((e) => e.host === 'eur-lex.europa.eu' && e.pathname === '/legal-content/EN/TXT/HTML/');
      assert.equal(hits.length, 2);
      assert.ok(hits[1].timestamp - hits[0].timestamp >= 1100, `Expected Crawl-delay >=1100ms, got ${hits[1].timestamp - hits[0].timestamp}ms`);
    });
  });
});
describe('robots rules of API requests (2)', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Workday & iCIMS
    router.status(
      (u) => u.hostname === 'glean-t2.wd5.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      422,
      JSON.stringify({ errorCode: 'S123', errorCaseId: 'case-1', httpStatus: 422, message: 'Invalid tenant or site' }),
      { 'content-type': 'application/json' },
    );
    router.html('https://glean-t2.wd5.myworkdayjobs.com/en-US/Glean', '<main>Error</main>');

    router.status(
      (u) => u.hostname === 'temporal-t2.wd1.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      500,
      JSON.stringify({ errorCode: 'S500', errorCaseId: 'case-2', httpStatus: 500, message: 'Internal server error' }),
      { 'content-type': 'application/json' },
    );
    router.html('https://temporal-t2.wd1.myworkdayjobs.com/en-US/Temporal', '<main>Error</main>');

    router.status(
      (u) => u.hostname === 'waf-wd-t2.wd1.myworkdayjobs.com' && u.pathname.includes('/wday/cxs/'),
      422,
      '<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Just a moment...</h1><p>Enable JavaScript and cookies to continue</p></body></html>',
      { 'content-type': 'text/html', 'cf-mitigated': 'challenge' },
    );
    router.status(
      'https://waf-wd-t2.wd1.myworkdayjobs.com/en-US/Careers',
      422,
      '<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Just a moment...</h1></body></html>',
      { 'content-type': 'text/html', 'cf-mitigated': 'challenge' },
    );

    // /v1/jobs Phase 1 Greenhouse succeeds without Workday wd1/wd5 probes
    router.json(
      (u) => u.hostname === 'boards-api.greenhouse.io' && u.pathname === '/v1/boards/glean-t2-dom/jobs',
      {
        jobs: [
          {
            id: 7001,
            title: 'Staff Search Engineer',
            absolute_url: 'https://boards.greenhouse.io/glean-t2-dom/jobs/7001',
            location: { name: 'Palo Alto, CA' },
            updated_at: '2026-10-20T12:00:00Z',
            content: '<p>Build enterprise search infrastructure.</p>',
          },
        ],
      },
    );
    router.status(
      (u) => (u.hostname === 'glean-t2-dom.wd1.myworkdayjobs.com' || u.hostname === 'glean-t2-dom.wd5.myworkdayjobs.com'),
      422,
      JSON.stringify({ errorCode: 'S123', errorCaseId: 'case-3', httpStatus: 422 }),
      { 'content-type': 'application/json' },
    );

    router.html(
      'https://careers-t2.icims.com/jobs/search?ss=1&in_iframe=1',
      '<!doctype html><html><head><title>Careers Search</title></head><body><div class="iCIMS_MainWrapper"><p>No jobs match your search criteria.</p></div></body></html>',
    );

    // Paylocity fallback (UKG & Dover robots tests use withFreshHub)
    router.status('https://recruiting.paylocity.com/recruiting/api/feed/jobs/guid-empty', 404, 'Not Found');
    router.html(
      'https://recruiting.paylocity.com/recruiting/jobs/All/guid-empty/Acme',
      '<!doctype html><html><head><title>Acme Careers</title></head><body><main><h1>Acme Careers</h1><p>Fallback job page.</p><script>window.pageData = {bad;</script></main></body></html>',
    );

    // NHTSA vPIC & FCC ID (api.nhtsa.gov 403 & fccid.io robots use withFreshHub)
    router.json('https://vpic.nhtsa.dot.gov/api/vehicles/decodevinvalues/INVALIDVIN000?format=json', {
      Count: 1,
      Results: [{ VIN: 'INVALIDVIN000', ErrorCode: '6', ErrorText: 'Incomplete VIN' }],
    });
    router.status('https://fccid.io/ABC-123/missing-device', 404, '<html><body><h1>404 Not Found</h1></body></html>', {
      'content-type': 'text/html',
    });
    router.html(
      'https://fccid.io/ABC-123/empty-table',
      '<!doctype html><html><head><title>FCC ID ABC-123</title></head><body><main><h1>FCC ID ABC-123</h1><table><tbody></tbody></table></main></body></html>',
    );

    // Wikidata & OpenLibrary (openlibrary robots tests use withFreshHub)
    router.text(
      'https://openlibrary.org/isbn/9780140328722.json',
      'redirect',
    );
    router.redirect('https://openlibrary.org/isbn/9780140328722.json', 'https://evil-books.example.com/OL1.json', 302);
    router.json('https://evil-books.example.com/OL1.json', { title: 'EVIL_OL', isbn_13: ['9780140328722'] });
    router.html(
      'https://openlibrary.org/isbn/9780140328722',
      '<!doctype html><html><head><title>Book HTML Fallback</title></head><body><main><h1>Book HTML Fallback</h1></main></body></html>',
    );
    router.html(
      'https://www.wikidata.org/wiki/Q30',
      '<!doctype html><html><head><title>United States (Q30)</title></head><body><main><h1>United States (Q30)</h1><p>HTML fallback.</p></main></body></html>',
    );
    router.status('https://www.wikidata.org/wiki/Special:EntityData/Q999999999.json', 404, 'Not Found');
    router.status('https://www.wikidata.org/wiki/Q999999999', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a disallowed API URL is never requested', async () => {
    const r = createOutboundRouter();
    r.setRobots('jobs.dover.com', UKG_PAYLOCITY_DOVER.doverRobotsTxt);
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
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // NFPA (robots tests use withFreshHub)
    router.html(
      'https://www.nfpa.org/codes-and-standards/nfpa-855-bad-json',
      '<!doctype html><html><head><title>NFPA 855</title></head><body><script id="__NEXT_DATA__" type="application/json">{malformed</script><main><h1>NFPA 855 Fallback</h1><p>Energy storage standard.</p></main></body></html>',
    );
    router.html(
      'https://www.nfpa.org/codes-and-standards/nfpa-855-empty-ph',
      `<!doctype html><html><head><title>NFPA Main DOM</title></head><body>
        <main><h1>NFPA Main DOM</h1><p>DOM fallback content when placeholders empty.</p></main>
        <script id="__NEXT_DATA__" type="application/json">${JSON.stringify({ props: { pageProps: { layoutData: { sitecore: { route: { placeholders: { 'storefront-main': [] } } } } } } })}</script>
      </body></html>`,
    );
    router.html(
      'https://link.nfpa.org/publications/855',
      '<!doctype html><html><head><title>NFPA LiNK</title></head><body><div id="root">Subscribe to NFPA LiNK to view codes.</div><script src="/app.js"></script></body></html>',
    );

    // Giant & Liv (robots tests use withFreshHub)
    router.html(
      'https://www.giant-bicycles.com/us/trance-x-29',
      '<!doctype html><html><head><title>Trance X 29</title></head><body><main><h1>Trance X 29</h1><section id="specifications"><ul></ul></section><p>Trail bike overview.</p></main></body></html>',
    );
    router.html(
      'https://www.giant-bicycles.com/us/huge-spec',
      `<!doctype html><html><head><title>Huge Giant</title></head><body><main>${over4Mib('<p>spec row</p>')}</main></body></html>`,
    );

    // bumm.de (robots test uses withFreshHub)
    router.html(
      'https://bumm.de/en/products/detail/iq-x-bad-ld',
      '<!doctype html><html><head><title>IQ-X</title><script type="application/ld+json">{bad</script></head><body><main><h1>IQ-X</h1><table class="attributes-table"><tr><th>Lux</th><td>100 Lux</td></tr></table></main></body></html>',
    );
    router.status('https://bumm.de/en/products/detail/iq-x-404', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });
    router.html(
      'https://bumm.de/en/products/detail/iq-x-huge',
      `<!doctype html><html><head><title>Huge Bumm</title></head><body><main>${over4Mib('<p>beam row</p>')}</main></body></html>`,
    );

    // Bicycle Retailer (robots test uses withFreshHub)
    router.xml('https://www.bicycleretailer.com/rss.xml', '<rss><channel><item><title>Broken');
    router.html(
      'https://www.bicycleretailer.com/industry-news/empty-body',
      '<!doctype html><html><head><title>News Title</title></head><body><aside class="region-sidebar-second"><div>SIDEBAR_AD</div></aside><main><article class="node-article"><h1>News Title</h1><div class="field-name-body"></div></article></main></body></html>',
    );
    router.status('https://www.bicycleretailer.com/industry-news/404-article', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });
    router.html(
      'https://www.bicycleretailer.com/industry-news/huge',
      `<!doctype html><html><head><title>Huge BRAIN</title></head><body><main>${over4Mib('<p>news paragraph</p>')}</main></body></html>`,
    );

    // D1 High-ROI
    router.html(
      'https://productinfo.shimano.com/en/product/DU-EP801-BAD',
      '<!doctype html><html><head><title>DU-EP801</title></head><body><script>self.__next_f=self.__next_f||[];self.__next_f.push([1,"{broken"])</script><main><h1>DU-EP801</h1><p>Drive unit overview.</p></main></body></html>',
    );
    router.status('https://si.shimano.com/en/pdfs/dm/123', 403, 'Forbidden');
    router.status('https://bike.shimano.com/en-EU/home.html', 403, 'Forbidden');
    router.html(
      'https://www.sram.com/en/sram/models/rd-gx-e-b1',
      '<!doctype html><html><head><title>GX Eagle</title><script type="application/ld+json">{bad</script></head><body><main class="product-detail"><h1>GX Eagle Derailleur</h1><table><tr><th>Weight</th><td>290g</td></tr></table></main></body></html>',
    );
    router.status('https://www.tq-ebike.com/en/help-support/hpr50-404', 404, '<html><body>Not Found</body></html>', {
      'content-type': 'text/html',
    });

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a YouTube bot check is not bypassed', async () => {
    const r = createOutboundRouter();
    r.setRobots('www.youtube.com', YOUTUBE.robotsTxt);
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
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // Zendesk article with PII
    const zdPiiArticle = {
      article: {
        ...ZENDESK.articleJson.article,
        body: '<h2>Firmware Pairing</h2><p>Ensure firmware <strong>v4.2</strong> is paired. Contact ops@acme-t3.example.com for fleet keys.</p>',
      },
    };
    router.json('https://acme-t3.zendesk.com/api/v2/help_center/en-us/articles/4408886858138.json', zdPiiArticle);

    // XenForo 2 with inline PII
    const xfWithPii = XENFORO.threadHtml('Bosch CX Gen4 BMS Cutoff Voltage').replace(
      'blue Loctite 243.',
      'blue Loctite 243. Email tech@rider-t3.example.org for BMS calibration sheets.',
    );
    router.html('https://forums.electricbikereview.com/threads/bms-cutoff-voltage.99123/', xfWithPii);

    // Maven Central + OSV/GHSA
    router.json(
      (u) => u.hostname === 'search.maven.org' && u.pathname === '/solrsearch/select' && u.search.includes('guava'),
      MAVEN_CENTRAL.guavaSolrJson,
    );

    // NuGet (with maintainer email PII) + Homebrew deprecated formula
    const nugetPii = structuredClone(NUGET.newtonsoftIndexJson);
    nugetPii.items[0].items[0].catalogEntry.authors = 'Author One (maint@nuget-t3.example.com)';
    router.json('https://api.nuget.org/v3/registration5-gz-semver2/newtonsoft.json/index.json', nugetPii);
    router.json(
      (u) =>
        u.hostname === 'formulae.brew.sh' &&
        (u.pathname === '/api/formula/python%403.8.json' || u.pathname === '/api/formula/python@3.8.json'),
      HOMEBREW.deprecatedFormulaJson,
    );

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a crawl stores allowed pages and never fetches a disallowed one', async () => {
    const localRouter = createOutboundRouter();
    localRouter.setRobots('eur-lex.europa.eu', 'User-agent: *\nDisallow: /legal-content/*/TXT/DOC/\nAllow: /\n');
    const enWithLinks = EURLEX.enBatteryRegulationHtml.replace(
      '</main>',
      '<p><a href="https://eur-lex.europa.eu/legal-content/EN/TXT/DOC/?uri=CELEX:32023R1542">Word DOC</a> | <a href="https://eur-lex.europa.eu/legal-content/EN/TXT/HTML/?uri=CELEX:32006L0042">Machinery Directive</a></p></main>',
    );
    localRouter.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      enWithLinks,
    );
    localRouter.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32006L0042',
      EURLEX.deMachineryHtml,
    );
    localRouter.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/DOC/',
      '<html><body>DOC DISALLOWED</body></html>',
    );

    await withFreshHub({ router: localRouter }, async (localHub) => {
      const start = await localHub.crawl({
        url: 'https://eur-lex.europa.eu/legal-content/EN/TXT/HTML/?uri=CELEX:32023R1542',
        collectionId: 'eurlex-t3',
        sync: true,
        limit: 4,
        maxDepth: 1,
        delay: 0,
        sitemap: 'skip',
      });
      assert.equal(start.status, 200);
      assert.equal(start.body.status, 'completed');

      const statusRes = await localHub.getCrawl(start.body.id);
      assert.equal(statusRes.status, 200);
      assert.equal(statusRes.body.status, 'completed');
      assert.ok(statusRes.body.fetchedCount >= 1);
      assert.ok(statusRes.body.data.some((d) => d.url.includes('CELEX:32023R1542')));
      const searchRes = await localHub.fetch('/v1/collections/eurlex-t3/search', {
        method: 'POST',
        headers: { authorization: `Bearer ${localHub.callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ query: 'light means of transport' }),
      });
      assert.equal(searchRes.status, 200);
      const searchBody = await searchRes.json();
      assert.ok((searchBody.hits ?? []).some((r) => /2023\/1542|light means of transport/i.test(JSON.stringify(r))));
      assert.equal(localRouter.countRequests('eur-lex.europa.eu', '/legal-content/EN/TXT/DOC/'), 0);
    });
  });
});
describe('crawls (2)', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // bumm.de with relative JSON-LD Product.url
    const bummRelativeUrl = BUMM.productHtml('en').replace(
      '"sku": "164RTSNDI-01",',
      '"url": "/en/product-detail/iq-x.html",\n    "sku": "164RTSNDI-01",',
    );
    router.html('https://bumm.de/en/product-detail/iq-x.html', bummRelativeUrl);

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('crawl results are paged and redacted', async () => {
    const localRouter = createOutboundRouter();
    localRouter.setRobots('www.bicycleretailer.com', 'User-agent: *\nCrawl-delay: 1\nDisallow: /admin/\nAllow: /\n');
    localRouter.html('https://www.bicycleretailer.com/industry-news', BICYCLE_RETAILER.listingHtml);
    const articleWithEmail = BICYCLE_RETAILER.articleHtml.replace(
      'retail bicycle dealers.</p>',
      'retail bicycle dealers. Contact marc@bicycleretailer-t3.example.com.</p>',
    );
    localRouter.html('https://www.bicycleretailer.com/industry-news/2026/11/01/ebike-battery-rules', articleWithEmail);
    localRouter.html(
      'https://www.bicycleretailer.com/industry-news/2026/10/28/shimano-q3-results',
      BICYCLE_RETAILER.articleHtml.replace('CPSC Finalizes E-Bike Battery Safety Guidance', 'Shimano Reports Q3 Results'),
    );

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

      const scrapeRes = await localHub.scrape({
        url: 'https://www.bicycleretailer.com/industry-news/2026/11/01/ebike-battery-rules',
        redactPii: true,
        discoverLlmsTxt: false,
      });
      assert.equal(scrapeRes.status, 200);
      assert.equal(scrapeRes.body.extractorId, 'bicycleretailer');
      assert.equal(scrapeRes.body.markdown.includes('marc@bicycleretailer-t3.example.com'), false);
    });
  });
});

describe('mixed batches', () => {

  // Scenario 7: Multi-URL /v1/extract & /v1/crawl Mixed-Origin Batch with Politeness Enforcement
  test('an extract and a crawl over several sites obey each site\'s rules', async () => {
    const router = createOutboundRouter();

    router.json('https://acme.zendesk.com/api/v2/help_center/en-us/articles/4408886858138.json', ZENDESK.articleJson);
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00001.json', FEDERAL_REGISTER.doc2024_00001);
    router.json('https://registry.terraform.io/v1/providers/hashicorp/aws', { ...TERRAFORM.providerJson, name: 'aws', version: '5.40.0' });
    router.json('https://mixed-feed.example.com/alerts.json', [
      { id: 'a1', severity: 'high', title: 'Firmware Safety Alert' },
      { id: 'a2', severity: 'low', title: 'Routine Firmware Notice' },
    ]);

    router.setRobots('up.codes', 'User-agent: *\nDisallow: /\n');
    router.html('https://up.codes/codes/ca', '<html><body>Blocked</body></html>');
    router.status('https://www.osha.gov/regs', 403, 'Just a moment...', { 'cf-mitigated': 'challenge', server: 'cloudflare' });

    router.setRobots('www.giant-bicycles.com', GIANT_LIV.robotsTxt);
    const giantSeed = GIANT_LIV.bikeHtml('Giant', 'Defy Advanced 1').replace(
      '</main>',
      '<a href="https://www.giant-bicycles.com/us/shop/checkout">Shop</a><a href="https://www.giant-bicycles.com/us/manuals">Manuals</a></main>',
    );
    router.html('https://www.giant-bicycles.com/us/defy-advanced-1', giantSeed);
    router.html('https://www.giant-bicycles.com/us/manuals', GIANT_LIV.manualsHtml);
    router.html('https://www.giant-bicycles.com/us/shop/checkout', '<html><body>Disallowed Shop</body></html>');

    router.setRobots('www.bicycleretailer.com', 'User-agent: *\nCrawl-delay: 1\nDisallow: /private-drafts/\nAllow: /\n');
    const brSeed = BICYCLE_RETAILER.listingHtml.replace(
      '</main>',
      '<a href="https://www.bicycleretailer.com/private-drafts/embargoed">Draft</a></main>',
    );
    router.html('https://www.bicycleretailer.com/industry-news', brSeed);
    router.html('https://www.bicycleretailer.com/industry-news/2026/11/01/ebike-battery-rules', BICYCLE_RETAILER.articleHtml);
    router.html('https://www.bicycleretailer.com/private-drafts/embargoed', '<html><body>Embargoed</body></html>');

    await withFreshHub({ router }, async (hub) => {
      // 1. Mixed-origin /v1/extract with allowed twins, jsonFilter, robots disallow & 403 challenge
      const extRes = await hub.extract({
        urls: [
          'https://acme.zendesk.com/hc/en-us/articles/4408886858138-getting-started',
          'https://www.federalregister.gov/documents/2024/01/02/2024-00001/safety-standard-for-lithium-ion-ebike-batteries',
          'https://registry.terraform.io/providers/hashicorp/aws',
          'https://mixed-feed.example.com/alerts.json',
          'https://up.codes/codes/ca',
          'https://www.osha.gov/regs',
        ],
        query: 'safety firmware',
        jsonFilter: 'severity=high',
      });
      assert.equal(extRes.status, 200);
      assert.equal(extRes.body.results.length, 4);
      assert.equal(extRes.body.failedResults.length, 2);
      const alertsResult = extRes.body.results.find((r) => r.url.includes('alerts.json'));
      assert.ok(alertsResult, 'Expected alerts.json in results[]');
      assert.match(JSON.stringify(alertsResult), /Firmware Safety Alert/);
      assert.equal(JSON.stringify(alertsResult).includes('Routine Firmware Notice'), false);
      assert.equal(router.countRequests('up.codes', '/codes'), 0);

      // 2. SSRF rejection in /v1/extract
      const ssrfBatch = await hub.extract({
        urls: ['https://127.0.0.1/admin'],
        query: 'admin',
      });
      assert.equal(ssrfBatch.status, 400);
      assert.equal(ssrfBatch.body.error, 'invalid_urls');
      assert.equal(router.countRequests('127.0.0.1'), 0);

      // 3. Crawl Giant skipping /us/shop/*
      const giantCrawl = await hub.crawl({
        url: 'https://www.giant-bicycles.com/us/defy-advanced-1',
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
