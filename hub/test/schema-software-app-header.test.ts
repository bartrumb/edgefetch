import assert from 'node:assert/strict';
import test from 'node:test';

import { cloudflareOverflowFetch, resetOverflowRobotsCacheForTests } from '../src/overflow';
import { executeScrapeCall } from '../src/scrape';

// v2.8.44 live-bench finding #6: a thin page whose Markdown already came from the schema-software-app adapter got
// the universal Schema.org header (Category, Operating System) prepended a second time.
test('schema-software-app card is not prefixed with a duplicate universal Schema.org header', async () => {
  resetOverflowRobotsCacheForTests();
  const html =
    '<!doctype html><html><head><title>Northstar Mesh</title><script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'SoftwareApplication',
      name: 'Northstar Mesh',
      url: 'https://northstar-mesh.example/',
      applicationCategory: 'DeveloperApplication',
      operatingSystem: 'Linux, macOS, Windows',
      description: 'A synthetic service mesh used in tests.',
    }) +
    '</script></head><body><h1>Northstar Mesh</h1></body></html>';
  const fetchFn: typeof fetch = async (input) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    return new Response(html, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } });
  };
  const res = await executeScrapeCall({
    payload: { url: 'https://northstar-mesh.example/', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: async (_t: string, body: string) => {
      const r = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', { fetchFn, useSharedRobotsCache: false });
      return { status: r.status, via: 'hub:overflow', bodyText: await r.text() };
    },
    selfHost: 'hub.test.local',
  });
  assert.equal(res.status, 200);
  const md = String(res.body.markdown ?? '');
  assert.equal(res.body.extractorId, 'schema-software-app', md);
  assert.equal(md.match(/\*\*Category\*\*/g)?.length ?? 0, 1, md);
  assert.equal(md.match(/\*\*Operating System\*\*/g)?.length ?? 0, 1, md);
});
