// Jobs parity, Cloudflare side.
//
// Runs every case in test/fixtures/jobs-parity/corpus.json through executeJobsCall with the case's pages and searches as
// stubs, on a mocked clock, and checks the answer, and every page and search it asked for, against golden.json. The Go side
// (internal/jobs/call_parity_test.go) replays the same cases through jobs.ExecuteCall against the same golden.json.
//
// Regenerate golden.json with EDGEFETCH_PARITY_UPDATE=1 after an intended change, and review the diff.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test, { mock } from 'node:test';
import { executeJobsCall, resetJobsCacheForTests } from '../src/jobs';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';

interface Answer {
  status?: number;
  body?: Record<string, unknown>;
  throws?: boolean;
  delayMs?: number;
}
interface Case {
  name: string;
  env?: Record<string, boolean>;
  /** Gives the case a board store. */
  boards?: boolean;
  calls: Array<{
    payload: Record<string, unknown>;
    userId?: string;
    authTier?: string;
    wallBudgetMs?: number;
    /** Takes `cursor` from this field of the first answer that has it. */
    cursorFrom?: string;
  }>;
  /** Answers by page URL. A list is used up in order, and its last answer stays. Other pages answer 404. */
  pages?: Record<string, Answer | Answer[]>;
  /** The first entry without a query, or with the same one, answers a search. Other searches find nothing. */
  searches?: Array<Answer & { query?: string }>;
}

const hubDir = process.env.EDGEFETCH_HUB_ROOT ?? process.cwd();
const dir = resolve(hubDir, 'test', 'fixtures', 'jobs-parity');
const corpus = JSON.parse(readFileSync(resolve(dir, 'corpus.json'), 'utf8')) as { now: string; cases: Case[] };
const goldenPath = resolve(dir, 'golden.json');
const updating = process.env.EDGEFETCH_PARITY_UPDATE === '1';
const plain = (v: unknown) => JSON.parse(JSON.stringify(v));
// Pages are asked for side by side, so their order says nothing.
const sorted = (list: unknown[]) => list.map((v) => JSON.stringify(v)).sort().map((s) => JSON.parse(s));

const realSetTimeout = setTimeout;

/** Holds back stub answers and gives them out one at a time: by time, then in the order they were asked for. */
class Replies {
  private waiting: Array<{ due: number; give: () => void }> = [];
  /** Real time to let finished work settle; storage needs some. */
  constructor(private readonly settleMs: number) {}

  after(delayMs: number): Promise<void> {
    return new Promise((give) => this.waiting.push({ due: Date.now() + delayMs, give }));
  }

  async run<T>(work: Promise<T>): Promise<T> {
    let done = false;
    const finish = () => {
      done = true;
    };
    work.then(finish, finish);
    for (;;) {
      await new Promise((settled) => (this.settleMs > 0 ? realSetTimeout(settled, this.settleMs) : setImmediate(settled)));
      if (done) return work;
      const next = this.waiting.reduce((a, b) => (b.due < a.due ? b : a), this.waiting[0]!);
      if (next && next.due <= Date.now()) {
        this.waiting.splice(this.waiting.indexOf(next), 1);
        next.give();
      } else {
        mock.timers.tick(1);
      }
    }
  }
}

async function runCase(c: Case): Promise<unknown[]> {
  const replies = new Replies(c.boards ? 5 : 0);
  const scrapes: unknown[] = [];
  const searches: unknown[] = [];
  const uses = new Map<string, number>();
  const reply = async (a: Answer): Promise<{ status: number; body: Record<string, unknown> }> => {
    await replies.after(a.delayMs ?? 1);
    if (a.throws) throw new Error('stub failure');
    return { status: a.status ?? 200, body: structuredClone(a.body ?? {}) };
  };
  const executeScrape = async (args: Record<string, unknown>) => {
    scrapes.push(plain(args));
    const url = String(args.url);
    const found = c.pages?.[url] ?? { status: 404, body: { ok: false, status: 404 } };
    const list = Array.isArray(found) ? found : [found];
    const n = uses.get(url) ?? 0;
    uses.set(url, n + 1);
    return reply(list[Math.min(n, list.length - 1)]!);
  };
  const executeSearch = async (args: Record<string, unknown>) => {
    searches.push(plain(args));
    return reply(c.searches?.find((s) => s.query === undefined || s.query === args.query) ?? { body: { ok: true, results: [] } });
  };
  const workDir = mkdtempSync(join(tmpdir(), 'ef-jobs-parity-'));
  const env: Record<string, unknown> = { ...c.env };
  if (c.boards) {
    env.META = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve(hubDir, 'migrations/meta/0001_tracking.sql')]);
    env.ARTIFACTS = new NodeFsR2Bucket(join(workDir, 'r2'));
  }
  resetJobsCacheForTests();
  const answers: Array<{ status: number; body: Record<string, unknown>; scrapes: unknown[]; searches: unknown[] }> = [];
  try {
    for (const call of c.calls) {
      const payload = structuredClone(call.payload);
      const from = call.cursorFrom;
      if (from) payload.cursor = answers.find((a) => a.body[from])?.body[from];
      const out = await replies.run(executeJobsCall({
        payload,
        env: env as never,
        executeScrape,
        executeSearch,
        ...(call.userId !== undefined ? { userId: call.userId } : {}),
        ...(call.authTier !== undefined ? { authTier: call.authTier } : {}),
        ...(call.wallBudgetMs !== undefined ? { wallBudgetMs: call.wallBudgetMs } : {}),
      }));
      answers.push({
        status: out.status,
        body: plain(out.body),
        scrapes: sorted(scrapes.splice(0)),
        searches: sorted(searches.splice(0)),
      });
    }
  } finally {
    (env.META as { close?: () => void } | undefined)?.close?.();
    rmSync(workDir, { recursive: true, force: true });
  }
  return answers;
}

test('jobs answers match the recorded ones', async () => {
  const golden: Record<string, unknown> = updating ? {} : JSON.parse(readFileSync(goldenPath, 'utf8'));
  const got: Record<string, unknown> = {};
  // Every case starts at the corpus's time, so posting ages do not depend on the day the test runs.
  mock.timers.enable({ apis: ['setTimeout', 'Date'], now: Date.parse(corpus.now) });
  // The real digest runs on another thread, which would leave the order of page requests to chance.
  mock.method(crypto.subtle, 'digest', async (_name: string, data: Uint8Array) => new Uint8Array(createHash('sha256').update(data).digest()).buffer);
  try {
    for (const c of corpus.cases) {
      assert.ok(!(c.name in got), `two cases are named "${c.name}"`);
      mock.timers.setTime(Date.parse(corpus.now));
      got[c.name] = await runCase(c);
      if (!updating) assert.deepEqual(got[c.name], golden[c.name], c.name);
    }
  } finally {
    mock.timers.reset();
    mock.restoreAll();
    resetJobsCacheForTests();
  }
  if (updating) {
    const lines = Object.entries(got).map(([name, v]) => `${JSON.stringify(name)}: ${JSON.stringify(v)}`);
    writeFileSync(goldenPath, `{\n${lines.join(',\n')}\n}\n`);
  } else {
    assert.deepEqual(Object.keys(golden).sort(), Object.keys(got).sort());
  }
});
