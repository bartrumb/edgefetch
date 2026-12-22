// What a hub keeps about its jobs when another Worker instance has a say in them too, or when one is cut short.
import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import { type AgentRunRecord, cancelAgentRun, isAgentRunStopped, loadAgentRun, persistAgentRun } from '../src/agent-store';
import { cancelBatchScrape, getBatchScrapeStatus, startOrExecuteBatchScrape } from '../src/batch-scrape';
import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job';
import { ensureTable } from '../src/d1-schema';
import { reconcileUpgradedFounderOwners } from '../src/github-auth';
import { loadCapturedFixture, nodeReadingCaptured } from './helpers/captured-fixtures';
import { createSqliteD1Tracker } from './helpers/d1-sqlite';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';

const agentRun = (id: string, status: AgentRunRecord['status']): AgentRunRecord => {
  const now = Date.now();
  return {
    id, threadId: id, status, prompt: 'hi', urls: [], strictConstrainToURLs: false, effort: 'low', maxSteps: 1, maxPages: 1,
    stepsUsed: 0, pagesRead: 0, zeroDataRetention: false, llmUsed: false, routedAdapters: [], sources: [],
    createdAt: now, updatedAt: now, expiresAt: now + 60_000, trace: [],
  };
};

/** Writes a run the way another Worker instance would: this one has never held it. */
async function writeElsewhere(db: NodeSqliteD1Database, run: AgentRunRecord): Promise<void> {
  await db
    .prepare('INSERT OR REPLACE INTO agent_runs (id, thread_id, status, record_json, created_at, updated_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)')
    .bind(run.id, run.threadId, run.status, JSON.stringify(run), run.createdAt, run.updatedAt, run.expiresAt)
    .run();
}

test('an agent run of another Worker instance is seen to end, and its end stays', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  const META = db as unknown as D1Database;
  try {
    const status = async (id: string) => (await loadAgentRun(id, META))?.status;
    await persistAgentRun(agentRun('first', 'completed'), META);

    await writeElsewhere(db, agentRun('polled', 'processing'));
    assert.equal(await status('polled'), 'processing');
    await writeElsewhere(db, agentRun('polled', 'completed'));
    assert.equal(await status('polled'), 'completed');

    // Another instance cancels a run that goes on here.
    const mine = agentRun('mine', 'processing');
    await persistAgentRun(mine, META);
    assert.equal(isAgentRunStopped(mine), false);
    await writeElsewhere(db, agentRun('mine', 'cancelled'));
    assert.equal(await status('mine'), 'cancelled');
    await persistAgentRun(mine, META);
    assert.equal(isAgentRunStopped(mine), true);
    assert.equal(await status('mine'), 'cancelled');

    // This instance cancels a run that goes on elsewhere.
    await writeElsewhere(db, agentRun('theirs', 'processing'));
    assert.equal((await cancelAgentRun('theirs', META)).ok, true);
    assert.equal(await status('theirs'), 'cancelled');
    const stored = await db.prepare("SELECT status FROM agent_runs WHERE id = 'theirs'").first<{ status: string }>();
    assert.equal(stored?.status, 'cancelled');
  } finally {
    db.close();
  }
});

test('cancelling a batch that has ended keeps its result', async () => {
  const askExampleNode = nodeReadingCaptured('example-com-index-html');
  const out = await startOrExecuteBatchScrape({
    payload: { urls: ['https://example.com/a'], sync: true },
    executeScrape: async (scrapePayload) => {
      const res = await askExampleNode({ path: '/v1/scrape', payload: scrapePayload, userId: 'owner', source: 'batch' });
      return { status: res.status, body: res.body };
    },
  });
  assert.ok(out.ok);
  assert.equal(cancelBatchScrape(out.job.id), true);
  assert.equal(getBatchScrapeStatus(out.job.id)?.status, 'completed');
});

test('a crawl that runs out of time before it read a page has failed', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  const capturedDocs = loadCapturedFixture('docs-uv-index-html');
  try {
    await db.exec(meta0001Sql);
    const META = db as unknown as D1Database;
    const crawl = async (data: Array<Record<string, unknown>>) => {
      const job = await createCrawlJob({ payload: { url: capturedDocs.url, limit: 5 }, metaDb: META });
      assert.ok(job.ok);
      const timedOutPartialCrawlStepProtocolNode = async () => ({
        status: 200,
        body: { ok: true, done: false, state: { left: 1 }, data, total: 5 },
      });
      const { crawlId, rootUrl, options } = job;
      const outcome = await executeCrawlJob({
        crawlId,
        rootUrl,
        options,
        env: { META },
        askNode: timedOutPartialCrawlStepProtocolNode as never,
        maxRuntimeMs: 0,
      });
      const stored = await getCrawlJobStatus({ crawlId, metaDb: META });
      assert.ok(stored.ok);
      return [outcome.status, stored.crawl.status];
    };
    assert.deepEqual(await crawl([]), ['failed', 'failed']);
    assert.deepEqual(await crawl([{ url: capturedDocs.url, status: 200, markdown: capturedDocs.body.slice(0, 200) }]), ['completed', 'completed']);
  } finally {
    db.close();
  }
});

test('a table that could not be changed is tried again', async () => {
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec('CREATE TABLE things (id TEXT PRIMARY KEY)');
  const { db, executedSql } = createSqliteD1Tracker(sqlite);
  const isDown = { now: true };
  const flaky = {
    prepare: (sql: string) => {
      const statement = db.prepare(sql);
      return { all: statement.all, run: async () => (isDown.now && sql.startsWith('ALTER') ? Promise.reject(new Error('D1 is down')) : statement.run()) };
    },
  };
  const columns = [{ column: 'size', alterSql: 'ALTER TABLE things ADD COLUMN size INTEGER' }];
  assert.deepEqual(await ensureTable(flaky, 'things', { columns }), ['size']);
  isDown.now = false;
  assert.deepEqual(await ensureTable(flaky, 'things', { columns }), ['size']);
  const before = executedSql.length;
  assert.deepEqual(await ensureTable(flaky, 'things', { columns }), []);
  assert.equal(executedSql.length, before);
  sqlite.exec("INSERT INTO things (id, size) VALUES ('a', 1)");
});

test('founder reconciliation retries users table migration after a transient D1 failure', async () => {
  const db = new NodeSqliteD1Database(':memory:');
  try {
    await db.exec(`CREATE TABLE users (
      user_id TEXT PRIMARY KEY,
      github_id TEXT,
      role TEXT NOT NULL,
      session_epoch INTEGER NOT NULL DEFAULT 1
    )`);
    await db.prepare("INSERT INTO users (user_id, github_id, role, session_epoch) VALUES ('gh_200', '200', 'owner', 1)").run();
    let failAlter = true;
    const flaky = {
      prepare(sql: string) {
        const stmt = db.prepare(sql);
        const wrap = (bound: typeof stmt) => ({
          bind: (...args: unknown[]) => wrap(bound.bind(...args) as typeof stmt),
          all: <T>() => bound.all<T>(),
          first: <T>() => bound.first<T>(),
          run: () => (failAlter && sql.startsWith('ALTER TABLE users') ? Promise.reject(new Error('D1 is down')) : bound.run()),
        });
        return wrap(stmt);
      },
    } as unknown as D1Database;

    await reconcileUpgradedFounderOwners({ env: { GITHUB_OWNER_ID: '100' }, metaDb: flaky });
    failAlter = false;
    await reconcileUpgradedFounderOwners({ env: { GITHUB_OWNER_ID: '100' }, metaDb: flaky });

    const row = await db.prepare("SELECT role FROM users WHERE user_id = 'gh_200'").first<{ role: string }>();
    assert.equal(row?.role, 'member');
  } finally {
    db.close();
  }
});
