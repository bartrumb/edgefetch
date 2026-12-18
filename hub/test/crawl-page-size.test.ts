import assert from 'node:assert/strict';
import test from 'node:test';

import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job';
import { nodeReading } from './helpers/ask-node';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';

test('a stored crawl keeps the notice that only the start of a large page was read', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  await db.exec(meta0001Sql);
  const META = db as unknown as D1Database;
  const page = (size: number) => `<html><body><main><h1>List</h1>${'<p>A row of text.</p>'.repeat(size / 21)}</main></body></html>`;
  const crawl = async (size: number) => {
    const job = await createCrawlJob({ payload: { url: `https://docs.example.com/${size}`, limit: 1, sitemap: 'skip' }, userId: 'gh_1', metaDb: META });
    assert.ok(job.ok);
    await executeCrawlJob({
      crawlId: job.crawlId,
      rootUrl: job.rootUrl,
      options: job.options,
      userId: 'gh_1',
      env: { META },
      askNode: nodeReading(async () => ({ bodyText: JSON.stringify({ results: [{ status: 200, contentType: 'text/html', body: page(size) }] }) })),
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
