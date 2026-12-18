import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

import { executeSalariesCall, storeSalaryObservations } from '../src/salaries';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';

test('salaries sums up the pay that job searches stored', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-salaries-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  try {
    const now = Date.UTC(2026, 10, 27);
    const seen = (n: number, titleFamily: string, companyKey: string, min: number, max: number) => ({
      url: `https://jobs.example.com/${n}`,
      titleRaw: titleFamily,
      titleFamily,
      seniority: 'senior',
      company: companyKey,
      companyKey,
      locationBucket: 'us-remote',
      workplaceType: 'remote',
      source: 'greenhouse',
      min,
      max,
      currency: 'USD',
      period: 'year',
      basis: 'base',
      minAnnual: min,
      maxAnnual: max,
      seenAt: now - 86_400_000,
    });
    const stored = await storeSalaryObservations(metaDb as unknown as D1Database, [
      seen(1, 'software engineer', 'alpha', 180_000, 220_000),
      seen(2, 'software engineer', 'beta', 170_000, 210_000),
      seen(3, 'software engineer', 'gamma', 190_000, 240_000),
      seen(4, 'office manager', 'gamma', 60_000, 70_000),
    ]);
    assert.equal(stored, 4);

    let topUps = 0;
    const res = await executeSalariesCall({
      payload: { title: 'Senior Software Engineer' },
      env: { META: metaDb as unknown as D1Database },
      runJobsSearch: async () => {
        topUps++;
      },
      now,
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
