// What a scrape does after an API answers with an error: which second requests it makes, and how many.

import assert from 'node:assert/strict';
import test from 'node:test';



import { buildCrawlChildSpans } from '../src/otel';

import { callCoreWasm } from '../src/wasm-bridge';

test('fetch spans record an unknown Workday site as not_found and not as an error', () => {
  const replyText = JSON.stringify({
    results: [
      {
        id: 'ats-workday-board',
        url: 'https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/External/jobs',
        status: 422,
        outcome: 'error',
        contentType: 'application/json',
        body: JSON.stringify({ errorCode: 'S17', errorCaseId: 'case-9', httpStatus: 422 }),
      },
      {
        id: 'ats-workday-board-waf',
        url: 'https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/Careers/jobs',
        status: 422,
        outcome: 'error',
        contentType: 'text/html',
        body: '<html><title>Access denied</title></html>',
      },
    ],
  });
  const isExpectedMiss = (it: { status: number; contentType: string; body: string }) =>
    callCoreWasm<{ ok: boolean }>('jobs_probe_policy', {
      kind: 'workday_definitive_miss',
      specId: 'workday-board',
      status: it.status,
      contentType: it.contentType,
      body: it.body,
    }).ok;
  const base = { traceId: 'a'.repeat(32), parentSpanId: 'b'.repeat(16), via: 'container', endTimeMs: Date.now(), replyText };
  const [miss, waf] = buildCrawlChildSpans({ ...base, isExpectedMiss });
  assert.equal(miss!.statusOk, true);
  assert.equal(miss!.attributes?.['crawler.outcome'], 'not_found');
  assert.equal(miss!.attributes?.['edgefetch.expected_miss'], true);
  assert.equal(waf!.statusOk, false, 'a WAF-looking 422 stays an error span');
  assert.equal(waf!.attributes?.['crawler.outcome'], 'error');
  const [plain] = buildCrawlChildSpans(base);
  assert.equal(plain!.statusOk, false, 'without the check (non-Workday sources) a 422 stays an error span');
});
