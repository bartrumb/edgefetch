import './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';

import { executeInteractCall, executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { isChallengeWireItem, isFinalTwinChallenge } from '../src/twin-transport';

// A page that passes its own browser check (SHA-256 proof of work, then POST /__meb_verify), served with HTTP 200.
const CHECK_PAGE = readFileSync(resolve('../internal/classify/testdata/browser_check_meb_verify.html'), 'utf8');
const THIN_SPA =
  '<!doctype html><html><head><title>Inventory</title><script type="module" src="/assets/app.js"></script></head><body><div id="root"></div></body></html>';
const RENDERED = `<!doctype html><html><head><title>Inventory</title></head><body><main><h1>Inventory</h1><p>${'Rendered product list with prices and stock. '.repeat(12)}</p></main></body></html>`;

/** A node that predates the classifier: it reports whatever it fetched as ok, and solves the check when it renders. */
function olderNode(page: string, item: Record<string, unknown> = {}) {
  const asked: Array<{ kind: string; url: string }> = [];
  return {
    asked,
    executeHubFetch: async (_target: string, rawBody: string) => {
      const requests = (JSON.parse(rawBody) as { requests: Array<{ id: string; kind: string; url: string }> }).requests;
      asked.push(...requests.map((r) => ({ kind: r.kind, url: r.url })));
      return {
        status: 200,
        via: 'agent:older-node',
        bodyText: JSON.stringify({
          results: requests.map((r) => ({
            id: r.id,
            url: r.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: r.kind === 'render' ? RENDERED : page,
            rendered: r.kind === 'render',
            ...item,
          })),
        }),
      };
    },
  };
}

test('scrape: a browser-check page an older node returned as ok is a final challenge, never rendered or retried', async () => {
  let external = 0;
  for (const extra of [{}, { spaFallback: true }, { waybackFallback: true }, { renderMode: 'auto' }]) {
    const node = olderNode(CHECK_PAGE);
    const out = await executeScrapeCall({
      payload: { url: 'https://shop.example.com/inventory', ...extra },
      env: {
        CRAWL4AI_API_URL: 'https://crawl4ai.example.net',
        SAFE_PUBLIC_FETCH: async () => {
          external++;
          return new Response(JSON.stringify({ results: [{ markdown: RENDERED }] }));
        },
      } as never,
      executeHubFetch: node.executeHubFetch,
    });
    assert.equal(out.status, 403);
    assert.equal(out.body.ok, false);
    assert.equal(out.body.outcome, 'challenge');
    assert.deepEqual(node.asked.map((a) => a.kind), ['scrape'], JSON.stringify(extra));
  }
  assert.equal(external, 0);
});

test('scrape and extract: a thin client-rendered page that is not a challenge still auto-renders', async () => {
  const node = olderNode(THIN_SPA);
  const out = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/inventory' },
    env: {},
    executeHubFetch: node.executeHubFetch,
  });
  assert.deepEqual(node.asked.map((a) => a.kind), ['scrape', 'render']);
  assert.equal(out.body.renderedVia, 'browser-auto');

  const extNode = olderNode(THIN_SPA);
  await executeExtractCall({
    payload: { urls: ['https://shop.example.com/inventory'] },
    env: {},
    executeHubFetch: extNode.executeHubFetch,
  } as never);
  assert.deepEqual(extNode.asked.map((a) => a.kind), ['scrape', 'render']);
});

test('extract: a browser-check page is reported as a challenge after one fetch', async () => {
  const node = olderNode(CHECK_PAGE);
  const out = await executeExtractCall({
    payload: { urls: ['https://shop.example.com/inventory'] },
    env: {},
    executeHubFetch: node.executeHubFetch,
  } as never);
  assert.deepEqual(node.asked.map((a) => a.kind), ['scrape']);
  const result = (out.body.results as Array<Record<string, unknown>> | undefined)?.[0] ?? (out.body.failed as Array<Record<string, unknown>>)?.[0];
  assert.match(JSON.stringify(result ?? out.body), /proof-of-work/);
});

test('a challenge on an adapter endpoint of the page host is final for the page', async () => {
  // Wikipedia-style same-host twin: the API endpoint is on the page's own host.
  const url = 'https://forum.example.org/t/release-notes/1234';
  const twinUrl = 'https://forum.example.org/t/1234.json';
  assert.equal(isFinalTwinChallenge({ outcome: 'challenge', status: 403 }, twinUrl, url), true);
  assert.equal(isFinalTwinChallenge({ outcome: 'ok', status: 200, body: CHECK_PAGE }, twinUrl, url), true);
  assert.equal(isFinalTwinChallenge({ outcome: 'ok', status: 200, body: '{"ok":true}' }, twinUrl, url), false);
  assert.equal(isFinalTwinChallenge({ outcome: 'challenge', status: 403 }, 'https://api.example.org/1234', url), false);
  assert.equal(isChallengeWireItem({ outcome: 'rate_limited', status: 429, body: 'slow down' }), false);
  assert.equal(isChallengeWireItem({ outcome: 'rate_limited', status: 429, body: CHECK_PAGE }), true);

  for (const item of [{}, { outcome: 'challenge', status: 403, problem: 'challenge' }]) {
    const node = olderNode(CHECK_PAGE, item);
    const workday = 'https://acme.wd5.myworkdayjobs.com/en-US/Careers/job/Dublin/Engineer_R1';
    const out = await executeScrapeCall({ payload: { url: workday }, env: {}, executeHubFetch: node.executeHubFetch });
    assert.equal(out.body.outcome, 'challenge');
    assert.equal(node.asked.length, 1, JSON.stringify(node.asked));

    const extNode = olderNode(CHECK_PAGE, item);
    await executeExtractCall({ payload: { urls: [workday] }, env: {}, executeHubFetch: extNode.executeHubFetch } as never);
    assert.equal(extNode.asked.length, 1, JSON.stringify(extNode.asked));
  }
});

test('interact: the YouTube HTTP fallback does not follow a challenge', async () => {
  const node = olderNode(RENDERED, { outcome: 'challenge', status: 403, problem: 'anti-bot challenge detected' });
  const out = await executeInteractCall({
    payload: { url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ' },
    env: {},
    executeHubFetch: node.executeHubFetch,
  } as never);
  assert.deepEqual(node.asked.map((a) => a.kind), ['render']);
  assert.notEqual(out.status, 200);
});
