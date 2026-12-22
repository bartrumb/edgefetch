import assert from 'node:assert/strict';
import test from 'node:test';

import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import { startOrExecuteBatchScrape } from '../src/batch-scrape';
import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job';
import { callCoreWasm } from '../src/wasm-bridge';
import { nodeReading } from './helpers/ask-node';
import { loadCapturedFixture, nodeReadingCaptured } from './helpers/captured-fixtures';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';

const CAPTURED_DOCS_HTML = loadCapturedFixture('docs-uv-index-html').body;

/** Pads a real captured HTML page to an exact oversize byte target to exercise the 2 MiB truncation boundary. */
function buildOversizeTruncationBoundaryHtml(targetBytes: number): string {
  const padBlock = '<p>Documentation boundary padding block.</p>';
  const deficit = Math.max(0, targetBytes - CAPTURED_DOCS_HTML.length);
  const repeats = Math.ceil(deficit / padBlock.length);
  return CAPTURED_DOCS_HTML.replace(/<\/body>/i, `${padBlock.repeat(repeats)}</body>`);
}

test('a stored crawl keeps the notice that only the start of a large page was read', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  await db.exec(meta0001Sql);
  const META = db as unknown as D1Database;
  const crawl = async (size: number) => {
    const job = await createCrawlJob({ payload: { url: `https://docs.example.com/${size}`, limit: 1, sitemap: 'skip' }, userId: 'gh_1', metaDb: META });
    assert.ok(job.ok);
    const oversizeBoundaryPageReplies = async () => ({
      bodyText: JSON.stringify({ results: [{ status: 200, contentType: 'text/html', body: buildOversizeTruncationBoundaryHtml(size) }] }),
    });
    await executeCrawlJob({
      crawlId: job.crawlId,
      rootUrl: job.rootUrl,
      options: job.options,
      userId: 'gh_1',
      env: { META },
      askNode: nodeReading(oversizeBoundaryPageReplies),
    });
    const status = await getCrawlJobStatus({ crawlId: job.crawlId, metaDb: META, userId: 'gh_1' });
    assert.ok(status.ok);
    return (status.crawl as { data: Array<{ status: number; warnings?: string[] }> }).data;
  };
  const [large] = await crawl(3 << 20);
  assert.equal(large?.status, 200);
  assert.match(large?.warnings?.join(' ') ?? '', /only its first 2 MiB were read/);
  const [small] = await crawl(1 << 20);
  assert.equal(small?.status, 200);
  assert.equal(small?.warnings, undefined);
});

test('invalid crawl and batch requests do not consume member rate quota', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  await db.exec(meta0001Sql);
  const META = db as unknown as D1Database;
  const now = Date.now() + 120_000;

  for (let i = 0; i < 25; i++) {
    const badCrawl = await createCrawlJob({ payload: { url: 'http://127.0.0.1/' }, userId: 'gh_rate_crawl', metaDb: META, now });
    assert.equal(badCrawl.ok, false);
    assert.equal(badCrawl.status, 400);
    const badRobots = await createCrawlJob({
      payload: { url: 'https://docs.example.com/', respectRobots: false },
      userId: 'gh_rate_crawl',
      metaDb: META,
      now,
    });
    assert.equal(badRobots.ok, false);
    assert.equal(badRobots.status, 400);
    assert.equal(badRobots.error, 'robots_required');
  }
  const goodCrawl = await createCrawlJob({ payload: { url: 'https://docs.example.com/', sitemap: 'skip' }, userId: 'gh_rate_crawl', metaDb: META, now });
  assert.equal(goodCrawl.ok, true, `valid crawl after invalid ones failed: ${JSON.stringify(goodCrawl)}`);

  for (let i = 0; i < 25; i++) {
    const badBatch = await startOrExecuteBatchScrape({
      payload: { urls: [] },
      userId: 'gh_rate_batch',
      executeScrape: async () => {
        throw new Error('empty batch must not scrape');
      },
    });
    assert.equal(badBatch.ok, false);
    assert.equal(badBatch.status, 400);
  }
  const askDocsNode = nodeReadingCaptured('docs-uv-index-html');
  const goodBatch = await startOrExecuteBatchScrape({
    payload: { urls: ['https://docs.example.com/a'], sync: true },
    userId: 'gh_rate_batch',
    executeScrape: async (scrapePayload) => {
      const out = await askDocsNode({ path: '/v1/scrape', payload: scrapePayload, userId: 'gh_rate_batch', source: 'batch' });
      return { status: out.status, body: out.body };
    },
  });
  assert.equal(goodBatch.ok, true, `valid batch after invalid ones failed: ${JSON.stringify(goodBatch)}`);
});

test('wasm32 crawl_status and artifact_request clamp offsets past 2^31-1 without crashing or wrapping', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  await db.exec(meta0001Sql);
  const META = db as unknown as D1Database;
  const created = await createCrawlJob({ payload: { url: 'https://docs.example.com/', limit: 1, sitemap: 'skip' }, userId: 'gh_wasm32', metaDb: META });
  assert.ok(created.ok);

  const huge = await getCrawlJobStatus({ crawlId: created.crawlId, metaDb: META, userId: 'gh_wasm32', offset: 3_000_000_000, limit: 3_000_000_000 });
  assert.equal(huge.ok, true);
  assert.equal(huge.crawl.hasMore, false);
  assert.equal(huge.crawl.nextOffset, null);

  const nearMax = await getCrawlJobStatus({ crawlId: created.crawlId, metaDb: META, userId: 'gh_wasm32', offset: 2_147_483_640, limit: 25 });
  assert.equal(nearMax.ok, true);
  assert.equal(nearMax.crawl.hasMore, false);
  assert.equal(nearMax.crawl.nextOffset, null);

  const art = callCoreWasm<{ offset: number; limit: number }>('artifact_request', {
    id: 'a'.repeat(64),
    offset: 3_000_000_000,
    limit: 3_000_000_000,
  });
  assert.ok(art.offset >= 0 && art.offset <= 2_147_483_647, `unexpected offset: ${art.offset}`);
  assert.ok(art.limit > 1 && art.limit <= 1 << 20, `unexpected limit: ${art.limit}`);
});
