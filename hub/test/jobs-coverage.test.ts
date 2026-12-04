import assert from 'node:assert/strict';
import test from 'node:test';
import { executeJobsCall, resetJobsCacheForTests, resolveAtsPreFetchSpec } from '../src/jobs';

const htmlFragToMd = (html: string): string => html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim();

test('jobs: a domain whose board cannot be found reports coverage none, never a bare count 0', async () => {
  resetJobsCacheForTests();
  const out = await executeJobsCall({
    payload: { domains: ['examplecorp.com'], query: 'Platform Engineer' },
    env: {},
    executeSearch: async () => ({ status: 200, body: { results: [] } }),
    executeScrape: async () => ({ status: 404, body: { ok: false, status: 404 } }),
  });
  assert.equal(out.status, 200);
  assert.equal(out.body.count, 0);
  assert.equal(out.body.postingsEvaluated, 0);
  assert.equal(out.body.coverage, 'none');
  assert.equal(out.body.complete, false);
  const notes = (out.body.notes as string[] | undefined) ?? [];
  assert.ok(
    notes.some((n) => n.startsWith('Coverage none')),
    `coverage none must be explained in notes: ${JSON.stringify(notes)}`,
  );
});

test('jobs: a fully read board reports coverage full and complete true', async () => {
  resetJobsCacheForTests();
  const ghSpec = resolveAtsPreFetchSpec('https://boards.greenhouse.io/examplecorp')!;
  const payload = JSON.stringify({
    meta: { total: 2 },
    jobs: [
      {
        id: 1,
        title: 'Platform Engineer, Kubernetes',
        absolute_url: 'https://boards.greenhouse.io/examplecorp/jobs/1',
        location: { name: 'Remote' },
        updated_at: new Date().toISOString(),
        content: '&lt;p&gt;Run clusters.&lt;/p&gt;',
      },
      {
        id: 2,
        title: 'Account Executive',
        absolute_url: 'https://boards.greenhouse.io/examplecorp/jobs/2',
        location: { name: 'Remote' },
        updated_at: new Date().toISOString(),
        content: '&lt;p&gt;Sell.&lt;/p&gt;',
      },
    ],
  });
  const out = await executeJobsCall({
    payload: { domains: ['examplecorp.com'], query: 'Kubernetes' },
    env: {},
    executeSearch: async () => ({ status: 200, body: { results: [] } }),
    executeScrape: async (args) => {
      const u = String(args.url ?? '');
      if (u === 'https://examplecorp.com/careers') {
        return {
          status: 200,
          body: {
            ok: true,
            rawHtml: '<html><body><a href="https://boards.greenhouse.io/examplecorp">Open roles</a></body></html>',
            links: ['https://boards.greenhouse.io/examplecorp'],
          },
        };
      }
      if (u === 'https://job-boards.greenhouse.io/examplecorp') {
        const fmt = ghSpec.format(payload, u, htmlFragToMd)!;
        return { status: 200, body: { ok: true, extractorId: ghSpec.id, ...fmt } };
      }
      return { status: 404, body: { ok: false, status: 404 } };
    },
  });
  assert.equal(out.status, 200);
  assert.equal(out.body.postingsEvaluated, 2);
  assert.equal(out.body.count, 1);
  assert.equal(out.body.coverage, 'full');
  assert.equal(out.body.complete, true);
});
