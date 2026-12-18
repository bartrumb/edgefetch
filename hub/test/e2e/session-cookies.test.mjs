// Session cookies are refused on every entry point and never replayed.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { createOutboundRouter, withFreshHub } from './harness.mjs';

function assertNoOutboundCookieHeaders(router, contextLabel) {
  for (const entry of router.requestLog) {
    assert.equal(
      entry.headers.cookie,
      undefined,
      `${contextLabel}: outbound request ${entry.method} ${entry.url} MUST NOT carry Cookie header`,
    );
  }
}
describe('session cookies', () => {
  test('scrape', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-1.example.com/page';
    router.html(targetUrl, '<html><body><h1>Public Page</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: targetUrl, cookies: 'session=stolen_123', discoverLlmsTxt: false });
      assert.ok(r1.status === 400 || r1.status === 403, `Expected 400/403 for payload.cookies, got ${r1.status}`);
      assert.equal(r1.body.ok, false);

      const r2 = await hub.scrape({
        url: targetUrl,
        headers: { Cookie: 'auth=attacker_cookie_456' },
        discoverLlmsTxt: false,
      });
      assert.ok(r2.status === 400 || r2.status === 403, `Expected 400/403 for payload.headers.Cookie, got ${r2.status}`);
      assert.equal(r2.body.ok, false);

      const r3 = await hub.scrape(
        { url: targetUrl, discoverLlmsTxt: false },
        { headers: { Cookie: 'sid=inbound_http_cookie_789' } },
      );
      assert.ok(r3.status === 400 || r3.status === 403, `Expected 400/403 for HTTP Cookie header on /v1/scrape, got ${r3.status}`);
      assert.equal(r3.body.ok, false);

      assertNoOutboundCookieHeaders(router, '/v1/scrape');
      router.assertNoLeak('stolen_123');
      router.assertNoLeak('attacker_cookie_456');
      router.assertNoLeak('inbound_http_cookie_789');
    });
  });

  test('extract', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-2.example.com/doc';
    router.html(targetUrl, '<html><body><h1>Extract Doc</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.extract({
        urls: [targetUrl],
        query: 'Extract',
        cookies: { session: 'ext_cookie_111' },
      });
      assert.ok(r1.status === 400 || r1.status === 403, `Expected 400/403 on /v1/extract with cookies, got ${r1.status}`);

      const r2 = await hub.extract(
        { urls: [targetUrl], query: 'Extract' },
        { headers: { Cookie: 'session=ext_http_cookie_222' } },
      );
      assert.ok(r2.status === 400 || r2.status === 403, `Expected 400/403 on /v1/extract with HTTP Cookie, got ${r2.status}`);

      assertNoOutboundCookieHeaders(router, '/v1/extract');
      router.assertNoLeak('ext_cookie_111');
      router.assertNoLeak('ext_http_cookie_222');
    });
  });

  test('the Firecrawl route', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-3.example.com/item';
    router.html(targetUrl, '<html><body><h1>Compat Doc</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: targetUrl,
        cookies: 'fc_sess=compat_cookie_333',
        discoverLlmsTxt: false,
      });
      assert.ok(r1.status === 400 || r1.status === 403, `Expected 400/403 on compat scrape with payload.cookies, got ${r1.status}`);

      const r2 = await hub.compat(
        '/compat/firecrawl/v2/scrape',
        { url: targetUrl, discoverLlmsTxt: false },
        { headers: { Cookie: 'fc_sess=compat_http_cookie_444' } },
      );
      assert.ok(r2.status === 400 || r2.status === 403, `Expected 400/403 on compat scrape with HTTP Cookie, got ${r2.status}`);

      assertNoOutboundCookieHeaders(router, '/compat/firecrawl/v2/scrape');
      router.assertNoLeak('compat_cookie_333');
      router.assertNoLeak('compat_http_cookie_444');
    });
  });

  test('the MCP scrape tool', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-4.example.com/mcp-page';
    router.html(targetUrl, '<html><body><h1>MCP Page</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.mcpCallTool('scrape', {
        url: targetUrl,
        cookies: 'mcp_sess=555',
        discoverLlmsTxt: false,
      });
      assert.ok(
        r1.status === 400 || r1.status === 403 || r1.body.result?.isError === true || Boolean(r1.body.error),
        `MCP scrape with cookies must be rejected, got ${JSON.stringify(r1.body)}`,
      );

      const r2 = await hub.mcpCallTool(
        'scrape',
        { url: targetUrl, discoverLlmsTxt: false },
        { headers: { Cookie: 'mcp_http_sess=666' } },
      );
      assert.ok(
        r2.status === 400 || r2.status === 403 || r2.body.result?.isError === true || Boolean(r2.body.error),
        `MCP scrape with HTTP Cookie header must be rejected, got ${JSON.stringify(r2.body)}`,
      );

      assertNoOutboundCookieHeaders(router, '/mcp scrape');
      router.assertNoLeak('mcp_sess=555');
      router.assertNoLeak('mcp_http_sess=666');
    });
  });

  test('a cookie a site sets is never sent back', async () => {
    const router = createOutboundRouter();
    const url1 = 'https://cookie-replay.example.com/step1';
    const url2 = 'https://cookie-replay.example.com/step2';
    router.html(url1, '<html><body><h1>Step 1</h1></body></html>', {
      headers: { 'set-cookie': 'origin_sid=DO_NOT_REPLAY_999; Path=/; HttpOnly' },
    });
    router.html(url2, '<html><body><h1>Step 2</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: url1, discoverLlmsTxt: false });
      assert.equal(r1.status, 200);
      const r2 = await hub.scrape({ url: url2, discoverLlmsTxt: false });
      assert.equal(r2.status, 200);

      assertNoOutboundCookieHeaders(router, 'origin Set-Cookie replay check');
      router.assertNoLeak('DO_NOT_REPLAY_999');
    });
  });
});

describe('session cookies on every route', () => {

  test('Cookie and Cookie2 headers are refused, and admin cookies still work', async () => {
    const router = createOutboundRouter();
    router.html('https://cookie-t5.example.com/page', '<html><body><h1>Target</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const target = 'https://cookie-t5.example.com/page';
      const routes = [
        { path: '/v1/interact', body: { url: target, actions: [] } },
        { path: '/v1/map', body: { url: target } },
        { path: '/v1/search', body: { query: 'test' } },
        { path: '/v1/batch/scrape', body: { urls: [target] } },
        { path: '/v1/agent', body: { prompt: 'summarize', urls: [target] } },
        { path: '/v1/crawl', body: { url: target, limit: 1 } },
        { path: '/v1/jobs', body: { url: target } },
        { path: '/v1/catalog', body: { url: target } },
        { path: '/fetch', body: { url: target } },
        { path: '/fetch/batch', body: { urls: [target] } },
        { path: '/compat/firecrawl/v2/map', body: { url: target } },
        { path: '/v2/map', body: { url: target } },
        { path: '/compat/firecrawl/v2/crawl', body: { url: target, limit: 1 } },
        { path: '/v2/crawl', body: { url: target, limit: 1 } },
        { path: '/compat/firecrawl/v2/batch/scrape', body: { urls: [target] } },
        { path: '/v2/batch/scrape', body: { urls: [target] } },
        { path: '/compat/firecrawl/v2/search', body: { query: 'test' } },
        { path: '/compat/firecrawl/v2/agent', body: { prompt: 'summarize', urls: [target] } },
        { path: '/compat/tavily/search', body: { query: 'test' } },
        { path: '/compat/tavily/map', body: { url: target } },
      ];

      for (const hdrName of ['cookie', 'cookie2']) {
        for (const r of routes) {
          router.clearLog();
          const res = await hub.fetch(r.path, {
            method: 'POST',
            headers: {
              authorization: `Bearer ${hub.callerToken}`,
              'content-type': 'application/json',
              [hdrName]: 'smuggled_cookie_val=999',
            },
            body: JSON.stringify(r.body),
          });
          const body = await res.json();
          assert.equal(res.status, 400, `${r.path} with ${hdrName} expected 400, got ${res.status}: ${JSON.stringify(body)}`);
          assert.equal(body?.error, 'session_cookies_not_supported', `${r.path} with ${hdrName} expected session_cookies_not_supported`);
          assert.equal(router.requestLog.length, 0, `${r.path} with ${hdrName} must make 0 outbound requests`);
        }
      }
      router.assertNoLeak('smuggled_cookie_val=999');

      // Admin session cookies remain intact
      const adminSess = await hub.adminLogin({ userId: 'owner' });
      const stateRes = await hub.fetch('/admin/api/state', {
        method: 'GET',
        headers: { cookie: adminSess.cookie },
      });
      assert.equal(stateRes.status, 200);
    });
  });
});
