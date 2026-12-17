import { fakeNodeFetch, resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import test from 'node:test';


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
      const r = await fakeNodeFetch(body, 'EdgeFetch/1.0', 'hub.test.local', { fetchFn, useSharedRobotsCache: false });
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

// Live check of v2.8.55: the page text added below a short adapter card made the page look long, so the card lost the
// license that only the JSON-LD names.
test('a short adapter card keeps the JSON-LD license when the page text follows it', async () => {
  resetOverflowRobotsCacheForTests();
  const prose = Array.from({ length: 30 }, (_, i) => `<p>Row ${i} describes one camping site with its class and facilities.</p>`).join('');
  const html =
    '<!doctype html><html><head><title>Camping sites | Zenodo</title>' +
    '<meta name="citation_title" content="Camping sites"><meta name="citation_author" content="Example Agency">' +
    '<meta name="citation_doi" content="10.5281/zenodo.1234567"><meta name="description" content="Camping sites, one per row.">' +
    '<script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'Dataset',
      name: 'Camping sites',
      url: 'https://zenodo.org/records/1234567',
      creator: [{ '@type': 'Organization', name: 'Example Agency' }],
      license: 'https://creativecommons.org/licenses/by/4.0/legalcode',
      description: 'Camping sites, one per row.',
    }) +
    `</script></head><body><main><h1>Camping sites</h1>${prose}</main></body></html>`;
  const fetchFn: typeof fetch = async (input) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    return new Response(html, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } });
  };
  const res = await executeScrapeCall({
    payload: { url: 'https://zenodo.org/records/1234567', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: async (_t: string, body: string) => {
      const r = await fakeNodeFetch(body, 'EdgeFetch/1.0', 'hub.test.local', { fetchFn, useSharedRobotsCache: false });
      return { status: r.status, via: 'hub:overflow', bodyText: await r.text() };
    },
    selfHost: 'hub.test.local',
  });
  const md = String(res.body.markdown ?? '');
  assert.equal(res.body.extractorId, 'research-repo-pack', md);
  assert.match(md, /\n## Page Text\n/);
  assert.equal(md.match(/\*\*License\*\*: https:\/\/creativecommons\.org/g)?.length ?? 0, 1, md);
});
