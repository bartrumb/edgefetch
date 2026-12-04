import assert from 'node:assert/strict';
import test from 'node:test';
import { executeJobsCall, resetJobsCacheForTests } from '../src/jobs';

// Synthetic Workday board: 17 matching postings with no pay on the listing. Only 6 fit in the
// per-board detail-enrichment limit, so 11 matching postings are past the limit.
const TEAMS = [
  'Alpha', 'Bravo', 'Charlie', 'Delta', 'Echo', 'Foxtrot', 'Golf', 'Hotel', 'India',
  'Juliet', 'Kilo', 'Lima', 'Mike', 'November', 'Oscar', 'Papa', 'Quebec',
];
const BOARD = 'https://synthco.wd5.myworkdayjobs.com/External';
const postings = TEAMS.map((team, idx) => ({
  title: `Staff Platform Engineer, ${team}`,
  company: 'SynthCo',
  url: `${BOARD.replace('/External', '/en-US/External')}/job/Remote-US/Staff-Platform-Engineer-${team}_JR${500 + idx}`,
  applyUrl: `${BOARD.replace('/External', '/en-US/External')}/job/Remote-US/Staff-Platform-Engineer-${team}_JR${500 + idx}`,
  workplaceType: 'remote' as const,
  locations: ['Remote - United States'],
  pay: null,
  postedAt: '2026-11-24T00:00:00Z',
  source: 'workday',
}));

test('jobs R5: strictPay returns matching postings past the enrichment limit as payVerified:false, not 0', async () => {
  resetJobsCacheForTests();
  const detailCalls: string[] = [];
  const out = await executeJobsCall({
    payload: {
      company: 'SynthCo',
      query: 'Staff Platform Engineer',
      minBase: 180_000,
      strictPay: true,
      limit: 20,
      includeBuiltIn: false,
    },
    env: {},
    executeSearch: async () => ({ status: 200, body: { results: [{ url: BOARD }] } }),
    executeScrape: async (args) => {
      const u = String(args.url ?? '');
      if (u.startsWith(BOARD) && !u.includes('/job/')) {
        return {
          status: 200,
          body: {
            ok: true,
            extractorId: 'workday-board',
            total: postings.length,
            returned: postings.length,
            truncated: false,
            jobs: postings.map((p) => ({ ...p })),
          },
        };
      }
      if (u.includes('/job/')) {
        detailCalls.push(u);
        // Enriched postings list pay below the floor, so strictPay correctly excludes them.
        return { status: 200, body: { ok: true, markdown: 'Base salary range: $120,000 - $150,000 USD per year.' } };
      }
      return { status: 404, body: { ok: false } };
    },
  });
  assert.equal(out.status, 200);
  assert.equal(detailCalls.length, 6, 'per-board detail enrichment stays capped at 6');
  const jobs = out.body.jobs as Array<{ url: string; payVerified?: boolean; pay: unknown }>;
  assert.equal(jobs.length, 11, 'the 11 matching postings past the limit are returned, not dropped');
  for (const j of jobs) {
    assert.equal(j.payVerified, false, `${j.url} must be flagged payVerified:false`);
    assert.equal(j.pay, null);
  }
  assert.equal(out.body.payUnverifiedCount, 11);
  const notes = (out.body.notes as string[] | undefined) ?? [];
  assert.ok(
    notes.some((n) => n.includes('11 matching posting(s)') && n.includes('payVerified: false')),
    `notes must say the unverified postings were returned: ${JSON.stringify(notes)}`,
  );
  assert.ok(!notes.some((n) => n.includes('were excluded')), 'no note may claim matching postings were excluded');
});
