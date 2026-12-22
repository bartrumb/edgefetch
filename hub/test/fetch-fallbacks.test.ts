// What a scrape does after an API answers with an error: which second requests it makes, and how many.

import assert from 'node:assert/strict';
import test from 'node:test';



import { fetchSpans } from '../src/otlp-export';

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
      {
        id: 'ats-workday-board-large-422',
        url: 'https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/Large/jobs',
        status: 422,
        outcome: 'error',
        contentType: 'application/json',
        body: JSON.stringify({ errorCode: 'S17', detail: 'x'.repeat(5_000) }),
      },
      {
        id: 'ats-workday-board-b64-422',
        url: 'https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/Bin/jobs',
        status: 422,
        outcome: 'error',
        contentType: '',
        bodyEncoding: 'base64',
        body: btoa('non-empty-422-payload'),
      },
    ],
  });
  const base = { traceId: 'a'.repeat(32), parentSpanId: 'b'.repeat(16), via: 'container', endTimeMs: Date.now(), replyText };
  const [miss, waf, large422, b64422] = fetchSpans({ ...base, source: 'scrape:ats:workday-board' });
  assert.equal(miss!.statusOk, true);
  assert.equal(miss!.attributes?.['crawler.outcome'], 'not_found');
  assert.equal(miss!.attributes?.['edgefetch.expected_miss'], true);
  assert.equal(waf!.statusOk, false, 'a WAF-looking 422 stays an error span');
  assert.equal(waf!.attributes?.['crawler.outcome'], 'error');
  assert.equal(large422!.statusOk, false, 'an oversized >2 KiB 422 must never be misclassified as an empty-body Workday miss');
  assert.equal(large422!.attributes?.['crawler.outcome'], 'error');
  assert.equal(b64422!.statusOk, false, 'a non-empty base64 422 must never be misclassified as an empty-body Workday miss');
  assert.equal(b64422!.attributes?.['crawler.outcome'], 'error');
  const [plain] = fetchSpans(base);
  assert.equal(plain!.statusOk, false, 'without the check (non-Workday sources) a 422 stays an error span');
});
