import assert from 'node:assert/strict';
import test from 'node:test';
import { executeJobsCall, resetJobsCacheForTests, resolveAtsPreFetchSpec } from '../src/jobs';

const htmlFragToMd = (html: string): string => html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim();

// Synthetic fixture: examplecorp.com/careers links to its Greenhouse board (slug examplecorpinc), while an Ashby board with the
// same slug also answers. `company:` must land on the board the careers page links to, exactly like `domains:`.
const ghBoardUrl = 'https://job-boards.greenhouse.io/examplecorpinc';
const ghPayload = JSON.stringify({
  meta: { total: 1 },
  jobs: [
    {
      id: 11,
      title: 'Platform Engineer, Kubernetes',
      absolute_url: 'https://boards.greenhouse.io/examplecorpinc/jobs/11',
      location: { name: 'Remote' },
      updated_at: new Date().toISOString(),
      content: '&lt;p&gt;Run clusters.&lt;/p&gt;',
    },
  ],
});

function makeScrape(opts: { careersLinksGreenhouse: boolean; probed: string[] }) {
  const ghSpec = resolveAtsPreFetchSpec('https://boards.greenhouse.io/examplecorpinc')!;
  return async (args: Record<string, unknown>) => {
    const u = String(args.url ?? '');
    opts.probed.push(u);
    if (u === 'https://examplecorp.com/careers' && opts.careersLinksGreenhouse) {
      return {
        status: 200,
        body: {
          ok: true,
          finalUrl: u,
          rawHtml: '<html><body><a href="https://boards.greenhouse.io/examplecorpinc">Open roles</a></body></html>',
          links: ['https://boards.greenhouse.io/examplecorpinc'],
        },
      };
    }
    if (u === ghBoardUrl || u === 'https://boards.greenhouse.io/examplecorpinc') {
      const fmt = ghSpec.format(ghPayload, u, htmlFragToMd)!;
      return { status: 200, body: { ok: true, extractorId: ghSpec.id, ...fmt } };
    }
    if (u === 'https://jobs.ashbyhq.com/examplecorp') {
      return {
        status: 200,
        body: {
          ok: true,
          jobs: [
            {
              title: 'Platform Engineer, Kubernetes (other tenant)',
              company: 'Examplecorp',
              url: 'https://jobs.ashbyhq.com/examplecorp/ash-1',
              applyUrl: 'https://jobs.ashbyhq.com/examplecorp/ash-1',
              workplaceType: 'remote',
              locations: ['Remote'],
              pay: null,
              source: 'ashby',
            },
          ],
        },
      };
    }
    return { status: 404, body: { ok: false, status: 404 } };
  };
}

function boardHosts(body: Record<string, unknown>): string[] {
  return ((body.jobs as Array<{ url: string }>) ?? []).map((j) => new URL(j.url).hostname).sort();
}

test('jobs J3: company resolves through careers-page discovery to the same board as domains', async () => {
  resetJobsCacheForTests();
  const viaDomains = await executeJobsCall({
    payload: { domains: ['examplecorp.com'], query: 'Kubernetes' },
    env: {},
    executeSearch: async () => ({ status: 200, body: { results: [] } }),
    executeScrape: makeScrape({ careersLinksGreenhouse: true, probed: [] }),
  });
  resetJobsCacheForTests();
  const probed: string[] = [];
  const viaCompany = await executeJobsCall({
    payload: { company: 'Examplecorp', query: 'Kubernetes' },
    env: {},
    executeSearch: async () => ({ status: 200, body: { results: [] } }),
    executeScrape: makeScrape({ careersLinksGreenhouse: true, probed }),
  });
  assert.equal(viaDomains.status, 200);
  assert.equal(viaCompany.status, 200);
  assert.deepEqual(boardHosts(viaDomains.body), ['boards.greenhouse.io']);
  assert.deepEqual(
    boardHosts(viaCompany.body),
    boardHosts(viaDomains.body),
    `company: must resolve to the careers-page board; probed ${probed.join(', ')}`,
  );
  assert.equal(viaDomains.body.boardSource, 'discovered');
  assert.equal(viaCompany.body.boardSource, 'discovered');
  assert.ok(probed.includes('https://examplecorp.com/careers'), `careers page not probed: ${probed.join(', ')}`);
});

test('jobs J3: company without a careers-page board falls back to slug guesses with boardSource guess', async () => {
  resetJobsCacheForTests();
  const out = await executeJobsCall({
    payload: { company: 'Examplecorp', query: 'Kubernetes' },
    env: {},
    executeSearch: async () => ({ status: 200, body: { results: [] } }),
    executeScrape: makeScrape({ careersLinksGreenhouse: false, probed: [] }),
  });
  assert.equal(out.status, 200);
  assert.ok((out.body.count as number) > 0, 'slug guesses should still find a board');
  assert.equal(out.body.boardSource, 'guess');
});
