import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

import { COMPANY_WALL_BUDGET_MS, executeCompanyCall, searchPlacesWithApiKey } from '../src/company';
import { executeJobsCall, resetJobsCacheForTests } from '../src/jobs';
import { executeSalariesCall, recordSalaryObservations } from '../src/salaries';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';

const wdStr = (value: string) => ({ mainsnak: { snaktype: 'value', datavalue: { type: 'string', value } }, rank: 'normal' });
const wdEntity = (id: string, label: string, description: string, claims: Record<string, unknown[]>) => ({
  id,
  type: 'item',
  labels: { en: { language: 'en', value: label } },
  descriptions: { en: { language: 'en', value: description } },
  claims,
});
const decoy = wdEntity('Q900001', 'Acme Widgets', 'fictional band', { P856: [wdStr('https://acmewidgets.net/')] });
const real = wdEntity('Q900002', 'Acme Widgets', 'American widget manufacturing company', {
  P856: [wdStr('https://www.acmewidgets.com/')],
  P5531: [wdStr('0000123456')],
});

test('VERT-1: company profile merges homepage JSON-LD, domain-corroborated Wikidata, SEC, hiring, and Google Maps', async () => {
  const fetched: string[] = [];
  const fetchFn = (async (input: RequestInfo | URL) => {
    const u = String(input);
    fetched.push(u);
    if (u.includes('wbsearchentities')) {
      return Response.json({
        search: [
          { id: 'Q900001', label: 'Acme Widgets', description: 'fictional band' },
          { id: 'Q900002', label: 'Acme Widgets', description: 'American widget manufacturing company' },
        ],
      });
    }
    if (u.includes('wbgetentities') && /props=labels(?:&|$)/.test(decodeURIComponent(u))) return Response.json({ entities: {} });
    if (u.includes('wbgetentities') || u.includes('Special:EntityData')) {
      return Response.json({ entities: { Q900001: decoy, Q900002: real } });
    }
    if (u.includes('data.sec.gov/submissions/CIK0000123456.json')) {
      return Response.json({
        cik: '123456',
        name: 'ACME WIDGETS INC',
        sic: '3569',
        sicDescription: 'General Industrial Machinery',
        tickers: ['ACMW'],
        exchanges: ['Nasdaq'],
        addresses: { business: { city: 'SPRINGFIELD', stateOrCountry: 'IL' } },
      });
    }
    if (u.includes('companyfacts')) return Response.json({ cik: 123456, facts: {} });
    return new Response('not found', { status: 404 });
  }) as unknown as typeof fetch;
  const homepageHtml =
    '<html><head><title>Acme Widgets</title><script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'Organization',
      name: 'Acme Widgets',
      url: 'https://www.acmewidgets.com/',
      description: 'We build widgets.',
      sameAs: ['https://www.linkedin.com/company/acme-widgets/', 'javascript:alert(1)'],
    }) +
    '</script></head><body><h1>Acme</h1></body></html>';
  const mapsQueries: string[] = [];

  const res = await executeCompanyCall({
    payload: { name: 'Acme Widgets', domain: 'acmewidgets.com' },
    deps: {
      scrapePage: async (pageUrl) =>
        pageUrl.endsWith('/about')
          ? { status: 404, body: { ok: false } }
          : { status: 200, body: { ok: true, finalUrl: pageUrl, title: 'Acme Widgets', rawHtml: homepageHtml, metadata: { description: 'We build widgets.' } } },
      fetchFn,
      runJobs: async () => ({
        status: 200,
        body: {
          ok: true,
          count: 2,
          jobs: [
            { title: 'Widget Engineer', url: 'https://boards.greenhouse.io/acmewidgets/jobs/1', source: 'greenhouse', locations: ['Remote'] },
            { title: 'Sales Lead', url: 'https://boards.greenhouse.io/acmewidgets/jobs/2', source: 'greenhouse', locations: ['Springfield, IL'] },
          ],
        },
      }),
      callMapsPlaces: async (query) => {
        mapsQueries.push(query);
        return JSON.stringify({
          places: [
            { displayName: { text: 'Acme Widgets HQ' }, formattedAddress: '1 Widget Way, Springfield, IL', websiteUri: 'https://www.acmewidgets.com/', googleMapsUri: 'https://maps.google.com/?cid=1', rating: 4.4, userRatingCount: 120 },
            { displayName: { text: 'Acme Widgets (other)' }, formattedAddress: 'Elsewhere', websiteUri: 'https://acmewidgets.net/' },
          ],
        });
      },
    },
  });
  assert.equal(res.status, 200, JSON.stringify(res.body).slice(0, 500));
  const p = res.body as Record<string, any>;
  assert.equal(p.wikidataId, 'Q900002', 'domain-corroborated entity wins over the same-name decoy');
  assert.equal(p.cik, '0000123456');
  assert.equal(p.ticker, 'ACMW');
  assert.ok(String(p.legalName ?? '').toUpperCase().includes('ACME WIDGETS'));
  assert.equal(p.hiring?.openRoles, 2);
  assert.equal(p.place?.name, 'Acme Widgets HQ', 'Maps place matched by website domain, not the decoy');
  assert.equal(p.googleMaps, 'used');
  assert.ok(mapsQueries[0]?.toLowerCase().includes('acme widgets'));
  assert.ok(p.fieldSources && typeof p.fieldSources === 'object' && Object.keys(p.fieldSources).length > 3);
  assert.ok(!JSON.stringify(p).includes('javascript:'), 'unsafe sameAs links are dropped');
  assert.equal(typeof p.markdown, 'string');

  // No Maps MCP connected -> reported as not_connected, profile still built.
  const noMaps = await executeCompanyCall({
    payload: { domain: 'acmewidgets.com', includeHiring: false },
    deps: { scrapePage: async () => ({ status: 404, body: { ok: false } }), fetchFn },
  });
  assert.equal(noMaps.status, 200);
  assert.equal((noMaps.body as Record<string, unknown>).googleMaps, 'not_connected');

  // Input validation.
  const bad = await executeCompanyCall({ payload: {}, deps: { scrapePage: async () => ({ status: 404, body: {} }), fetchFn } });
  assert.equal(bad.status, 400);
});

test('VERT-2: jobs searches record employer-posted pay; salaries aggregates them and tops up when data is thin', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-salaries-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  try {
    const pay = (min: number, max: number) => ({ min, max, currency: 'USD', period: 'year', basis: 'base', raw: `$${min}-$${max}` });
    const jobs = [
      { title: 'Senior Software Engineer', company: 'alpha', url: 'https://boards.greenhouse.io/alpha/jobs/1', source: 'greenhouse', locations: ['Remote - US'], workplaceType: 'remote', pay: pay(180_000, 220_000) },
      { title: 'Sr. Software Engineer, Backend', company: 'beta', url: 'https://jobs.lever.co/beta/2', source: 'lever', locations: ['New York, NY'], workplaceType: 'hybrid', pay: pay(170_000, 210_000) },
      { title: 'Senior Software Engineer', company: 'gamma', url: 'https://jobs.ashbyhq.com/gamma/3', source: 'ashby', locations: ['San Francisco, CA'], workplaceType: 'onsite', pay: pay(190_000, 240_000) },
      { title: 'Office Manager', company: 'gamma', url: 'https://jobs.ashbyhq.com/gamma/4', source: 'ashby', locations: ['Austin, TX'], workplaceType: 'onsite', pay: pay(60_000, 70_000) },
      { title: 'Senior Software Engineer', company: 'delta', url: 'https://boards.greenhouse.io/delta/jobs/5', source: 'greenhouse', locations: ['Remote'], workplaceType: 'remote' },
    ];
    const recorded = await recordSalaryObservations(metaDb as unknown as D1Database, jobs as never, Date.UTC(2026, 10, 20));
    assert.equal(recorded, 4, 'postings without pay are not recorded');

    let topUps = 0;
    const res = await executeSalariesCall({
      payload: { title: 'Senior Software Engineer' },
      env: { META: metaDb as unknown as D1Database },
      runJobsSearch: async () => {
        topUps++;
      },
      now: Date.UTC(2026, 10, 27),
    });
    assert.equal(res.status, 200, JSON.stringify(res.body).slice(0, 400));
    const body = res.body as Record<string, any>;
    assert.equal(body.matched, 3, 'three senior SWE ranges; the office manager is a different family');
    assert.equal(body.currency, 'USD');
    assert.ok(body.midpoint.median >= 195_000 && body.midpoint.median <= 215_000, `median ${body.midpoint.median}`);
    assert.equal(topUps, 1, 'fewer than 5 observations triggers one live top-up search');
    assert.equal(body.refreshed, true);

    const missing = await executeSalariesCall({ payload: {}, env: { META: metaDb as unknown as D1Database } });
    assert.equal(missing.status, 400);
  } finally {
    metaDb.close();
    rmSync(workDir, { recursive: true, force: true });
  }
});

test('VERT-3: executeJobsCall records pay observations for salaries', async () => {
  resetJobsCacheForTests();
  const workDir = mkdtempSync(join(tmpdir(), 'ef-salaries-jobs-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  try {
    const board = 'https://boards.greenhouse.io/payco';
    await executeJobsCall({
      payload: { query: 'Platform Engineer', company: 'payco', includeBuiltIn: false, limit: 5 },
      env: { META: metaDb } as never,
      executeSearch: async () => ({ status: 200, body: { ok: true, results: [] } }),
      executeScrape: async (args) =>
        String(args.url).startsWith(board)
          ? {
              status: 200,
              body: {
                ok: true,
                extractorId: 'greenhouse-board',
                total: 1,
                jobs: [
                  {
                    title: 'Platform Engineer',
                    company: 'payco',
                    url: `${board}/jobs/9`,
                    source: 'greenhouse',
                    locations: ['Remote'],
                    pay: { min: 150_000, max: 190_000, currency: 'USD', period: 'year', basis: 'base', raw: '$150k-$190k' },
                  },
                ],
              },
            }
          : { status: 404, body: { ok: false } },
    });
    const rows = (await metaDb.prepare('SELECT url, title_family FROM jobs_salary_observations').all<Record<string, string>>()).results;
    assert.equal(rows.length, 1);
    assert.equal(rows[0]!.url, `${board}/jobs/9`);
  } finally {
    metaDb.close();
    rmSync(workDir, { recursive: true, force: true });
  }
});

test('VERT-4: GOOGLE_MAPS_API_KEY calls Places API (New) Text Search and the place lands in the company profile', async () => {
  const seen: Array<{ url: string; headers: Headers; body: Record<string, unknown> }> = [];
  const fetchFn = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const u = String(input);
    seen.push({ url: u, headers: new Headers(init?.headers), body: JSON.parse(String(init?.body ?? '{}')) });
    if (u === 'https://places.googleapis.com/v1/places:searchText') {
      return Response.json({
        places: [
          { displayName: { text: 'Acme Widgets HQ' }, formattedAddress: '1 Widget Way, Springfield, IL', websiteUri: 'https://www.acmewidgets.com/', googleMapsUri: 'https://maps.google.com/?cid=7', rating: 4.6, userRatingCount: 88 },
        ],
      });
    }
    return new Response('not found', { status: 404 });
  }) as unknown as typeof fetch;

  const text = await searchPlacesWithApiKey({ apiKey: 'maps-test-key', query: 'Acme Widgets headquarters', fetchFn });
  assert.ok(text && text.includes('Acme Widgets HQ'));
  const call = seen[0]!;
  assert.equal(call.url, 'https://places.googleapis.com/v1/places:searchText');
  assert.equal(call.headers.get('x-goog-api-key'), 'maps-test-key');
  assert.match(String(call.headers.get('x-goog-fieldmask')), /places\.formattedAddress/);
  assert.equal(call.body.textQuery, 'Acme Widgets headquarters');
  assert.equal(call.body.pageSize, 5);

  const res = await executeCompanyCall({
    payload: { name: 'Acme Widgets', domain: 'acmewidgets.com', includeHiring: false },
    deps: {
      scrapePage: async () => ({ status: 404, body: { ok: false } }),
      fetchFn,
      callMapsPlaces: (q) => searchPlacesWithApiKey({ apiKey: 'maps-test-key', query: q, fetchFn }),
    },
  });
  assert.equal(res.status, 200);
  const p = res.body as Record<string, any>;
  assert.equal(p.googleMaps, 'used');
  assert.equal(p.place?.name, 'Acme Widgets HQ');

  // Failures (bad key / quota) degrade to no place, never an error.
  const failing = (async () => new Response('denied', { status: 403 })) as unknown as typeof fetch;
  assert.equal(await searchPlacesWithApiKey({ apiKey: 'bad', query: 'x', fetchFn: failing }), null);
});

/** Fake public-API fetch for the Acme fixture: Wikidata search + entities + SEC submissions/companyfacts. */
function acmeCompanyFetch(seen: Array<{ url: string; headers: Headers }>): typeof fetch {
  return (async (input: RequestInfo | URL, init?: RequestInit) => {
    const u = String(input);
    seen.push({ url: u, headers: new Headers(init?.headers) });
    if (u.includes('wbsearchentities')) {
      return Response.json({ search: [{ id: 'Q900002', label: 'Acme Widgets', description: 'American widget manufacturing company' }] });
    }
    if (u.includes('wbgetentities') && /props=labels(?:&|$)/.test(decodeURIComponent(u))) return Response.json({ entities: {} });
    if (u.includes('wbgetentities') || u.includes('Special:EntityData')) return Response.json({ entities: { Q900002: real } });
    if (u.includes('data.sec.gov/submissions/')) return Response.json({ cik: '123456', name: 'ACME WIDGETS INC', tickers: ['ACMW'] });
    if (u.includes('companyfacts')) return Response.json({ cik: 123456, facts: {} });
    return new Response('not found', { status: 404 });
  }) as unknown as typeof fetch;
}

test('VERT-5: a slow homepage scrape cannot starve Phase 2 (Wikidata, SEC) and the call stays inside the wall budget', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1_700_000_000_000 });
  const seen: Array<{ url: string; headers: Headers }> = [];
  const startedAt = Date.now();
  const slowScrape = () =>
    new Promise<{ status: number; body: Record<string, unknown> }>((resolveScrape) =>
      setTimeout(() => resolveScrape({ status: 200, body: { ok: true, rawHtml: '<html></html>' } }), 40_000),
    );
  let settled = false;
  const pending = executeCompanyCall({
    payload: { name: 'Acme Widgets', domain: 'acmewidgets.com', includeHiring: false, includePlaces: false },
    deps: { scrapePage: slowScrape, fetchFn: acmeCompanyFetch(seen) },
  }).finally(() => {
    settled = true;
  });
  for (let i = 0; i < 400 && !settled; i++) {
    await new Promise((r) => setImmediate(r));
    if (!settled) t.mock.timers.tick(250);
  }
  assert.ok(settled, 'company call settled');
  const res = await pending;
  const elapsed = Date.now() - startedAt;
  assert.equal(res.status, 200);
  assert.ok(elapsed <= COMPANY_WALL_BUDGET_MS, `returned within the wall budget (elapsed ${elapsed} ms)`);
  assert.ok(seen.some((s) => s.url.includes('wbgetentities') || s.url.includes('Special:EntityData')), 'Phase 2 Wikidata entity fetch ran');
  assert.ok(seen.some((s) => s.url.includes('data.sec.gov/submissions/')), 'Phase 3 SEC submissions fetch ran');
  assert.equal((res.body as Record<string, unknown>).wikidataId, 'Q900002');
});

test('VERT-6: SEC_CONTACT is carried in the User-Agent of SEC EDGAR requests', async () => {
  const seen: Array<{ url: string; headers: Headers }> = [];
  const res = await executeCompanyCall({
    payload: { name: 'Acme Widgets', domain: 'acmewidgets.com', includeHiring: false, includePlaces: false },
    deps: { scrapePage: async () => ({ status: 404, body: { ok: false } }), fetchFn: acmeCompanyFetch(seen), secContact: 'ops@example.org' },
  });
  assert.equal(res.status, 200);
  const sec = seen.filter((s) => s.url.includes('sec.gov'));
  assert.ok(sec.length > 0, 'SEC was queried');
  for (const s of sec) assert.ok(String(s.headers.get('user-agent')).includes('ops@example.org'), `SEC UA carries the contact: ${s.headers.get('user-agent')}`);

  // Unset: unchanged default UA (no invented contact).
  const seenDefault: Array<{ url: string; headers: Headers }> = [];
  await executeCompanyCall({
    payload: { name: 'Acme Widgets', domain: 'acmewidgets.com', includeHiring: false, includePlaces: false },
    deps: { scrapePage: async () => ({ status: 404, body: { ok: false } }), fetchFn: acmeCompanyFetch(seenDefault) },
  });
  const secDefault = seenDefault.find((s) => s.url.includes('sec.gov'));
  assert.ok(secDefault && !String(secDefault.headers.get('user-agent')).includes('@'));
});

test('VERT-7: hiring.openRoles counts every posting on the board, not the capped jobs page', async () => {
  const jobs = Array.from({ length: 50 }, (_, i) => ({
    title: `Role ${i}`,
    url: `https://boards.greenhouse.io/acmewidgets/jobs/${i}`,
    source: 'greenhouse',
    locations: ['Remote'],
  }));
  const run = (body: Record<string, unknown>) =>
    executeCompanyCall({
      payload: { name: 'Acme Widgets', domain: 'acmewidgets.com', includePlaces: false },
      deps: {
        scrapePage: async () => ({ status: 404, body: { ok: false } }),
        fetchFn: acmeCompanyFetch([]),
        runJobs: async ({ limit }) => {
          assert.equal(limit, 50);
          return { status: 200, body: { ok: true, count: 50, jobs, ...body } };
        },
      },
    });
  const withBoards = await run({
    postingsEvaluated: 546,
    discoveredBoards: [
      { platform: 'greenhouse', slug: 'acmewidgets', boardUrl: 'https://boards.greenhouse.io/acmewidgets', discoveredFrom: 'careers', total: 546, returned: 50 },
    ],
  });
  assert.equal((withBoards.body as Record<string, any>).hiring?.openRoles, 546, 'sum of discoveredBoards[].total');
  const noBoards = await run({ postingsEvaluated: 546 });
  assert.equal((noBoards.body as Record<string, any>).hiring?.openRoles, 546, 'falls back to postingsEvaluated');
});
