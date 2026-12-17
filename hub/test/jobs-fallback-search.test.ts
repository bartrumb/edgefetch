import assert from 'node:assert/strict';
import test from 'node:test';
import { executeJobsCall, resetJobsCacheForTests } from '../src/jobs';

// Domain discovery runs its own `site:` ATS search; the J4 fallback is the only query ending in " careers".
// Synthetic company and URLs only.
const isFallbackQuery = (q: string): boolean => q.endsWith(' careers');
const unreadableBoard = async () => ({ status: 404, body: { ok: false, status: 404 } });

test('jobs J4: fallbackSearch is off by default (no fallback search call, no unverifiedLeads)', async () => {
  resetJobsCacheForTests();
  const queries: string[] = [];
  const out = await executeJobsCall({
    payload: { domains: ['examplecorp.com'], query: 'Platform Engineer' },
    env: {},
    executeSearch: async (args) => {
      queries.push(String(args.query));
      return { status: 200, body: { results: [{ title: 'x', url: 'https://example.com/x' }] } };
    },
    executeScrape: unreadableBoard,
  });
  assert.equal(out.status, 200);
  assert.equal(out.body.coverage, 'none');
  assert.deepEqual(queries.filter(isFallbackQuery), [], 'no fallback search unless fallbackSearch:true');
  assert.equal('unverifiedLeads' in out.body, false);
  assert.equal('warnings' in out.body, false);
});

test('jobs J4: fallbackSearch:true returns search hits as unverifiedLeads, never as jobs', async () => {
  resetJobsCacheForTests();
  const queries: string[] = [];
  const out = await executeJobsCall({
    payload: { domains: ['examplecorp.com'], query: 'Platform Engineer', fallbackSearch: true },
    env: {},
    executeSearch: async (args) => {
      queries.push(String(args.query));
      return {
        status: 200,
        body: {
          ok: true,
          results: [
            { title: 'Careers at Examplecorp', url: 'https://careers.examplecorp.com/jobs', snippet: 'Open roles' },
            { title: 'Insecure', url: 'http://careers.examplecorp.com/old' },
          ],
        },
      };
    },
    executeScrape: unreadableBoard,
  });
  assert.equal(out.status, 200);
  assert.equal(out.body.coverage, 'none');
  assert.deepEqual(queries.filter(isFallbackQuery), ['examplecorp.com Platform Engineer careers']);
  const leads = out.body.unverifiedLeads as Array<Record<string, unknown>>;
  assert.equal(leads.length, 1);
  assert.equal(leads[0]!.url, 'https://careers.examplecorp.com/jobs');
  assert.equal(leads[0]!.verified, false);
  assert.equal(leads[0]!.source, 'web_search');
  assert.equal(out.body.count, 0);
  assert.deepEqual(out.body.jobs, []);
  assert.equal('warnings' in out.body, false);
});

test('jobs J4: an unavailable search backend is a warning, not a failure', async () => {
  for (const executeSearch of [
    async () => ({ status: 503, body: { ok: false, error: 'search_backend_unavailable' } }),
    async () => {
      throw new Error('provider down');
    },
    async () => ({ status: 200, body: { results: [], providerErrors: [{ provider: 'test', error: 'timeout' }] } }),
  ]) {
    resetJobsCacheForTests();
    const out = await executeJobsCall({
      payload: { domains: ['examplecorp.com'], query: 'Platform Engineer', fallbackSearch: true },
      env: {},
      executeSearch,
      executeScrape: unreadableBoard,
    });
    assert.equal(out.status, 200);
    assert.equal(out.body.ok, true);
    assert.deepEqual(out.body.warnings, ['search_backend_unavailable']);
    assert.deepEqual(out.body.unverifiedLeads, []);
  }
});
