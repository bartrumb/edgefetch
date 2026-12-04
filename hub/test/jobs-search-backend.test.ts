import assert from 'node:assert/strict';
import test from 'node:test';
import { executeJobsCall, resetJobsCacheForTests } from '../src/jobs';

const assertNoEnvNames = (body: unknown): void => {
  const text = JSON.stringify(body);
  assert.ok(!/SERPER|SEARXNG|_API_KEY/i.test(text), `client-facing body must not name env vars: ${text}`);
};

test('jobs J6: no search provider configured gives ok:false search_backend_unavailable, retryable', async () => {
  resetJobsCacheForTests();
  const out = await executeJobsCall({
    payload: { query: 'Platform Engineer', includeBuiltIn: false },
    env: {},
    executeSearch: async () => ({
      status: 503,
      body: {
        ok: false,
        error: 'search_providers_not_configured',
        message: 'Configure SERPER_API_KEY, BRAVE_API_KEY, TAVILY_API_KEY, SEARXNG_URL, or bind SEARCH D1 to enable /v1/search.',
      },
    }),
    executeScrape: async () => ({ status: 404, body: { ok: false, status: 404 } }),
  });
  assert.equal(out.body.ok, false);
  assert.equal(out.body.error, 'search_backend_unavailable');
  assert.equal(out.body.retryable, true);
  assert.ok(out.status >= 500, `expected a 5xx status, got ${out.status}`);
  assertNoEnvNames(out.body);
});

test('jobs J6: every search provider failing is also search_backend_unavailable', async () => {
  resetJobsCacheForTests();
  const out = await executeJobsCall({
    payload: { query: 'Platform Engineer', includeBuiltIn: false },
    env: {},
    executeSearch: async () => ({
      status: 200,
      body: { ok: true, results: [], providerErrors: [{ provider: 'serper', error: 'http_500' }] },
    }),
    executeScrape: async () => ({ status: 404, body: { ok: false, status: 404 } }),
  });
  assert.equal(out.body.ok, false);
  assert.equal(out.body.error, 'search_backend_unavailable');
  assert.equal(out.body.retryable, true);
  assertNoEnvNames(out.body);
});

test('jobs J6: a working search that matches nothing stays ok:true with coverage none', async () => {
  resetJobsCacheForTests();
  const out = await executeJobsCall({
    payload: { query: 'Platform Engineer', includeBuiltIn: false },
    env: {},
    executeSearch: async () => ({ status: 200, body: { ok: true, results: [] } }),
    executeScrape: async () => ({ status: 404, body: { ok: false, status: 404 } }),
  });
  assert.equal(out.status, 200);
  assert.equal(out.body.ok, true);
  assert.equal(out.body.coverage, 'none');
  assertNoEnvNames(out.body);
});
