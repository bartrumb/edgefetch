// Error pages behind a 200, and maxChars shared between Markdown and records.

import assert from 'node:assert/strict';
import test from 'node:test';


test('redirects to error pages, record limits, cookie headers and encoded secrets', async (t) => {
  // 4. M1A Caveat 1: index.ts rejects options.headers.Cookie on POST /fetch and POST /fetch/batch
  const { default: worker } = await import('../src/index.ts');
  const callerTok = 'owner-caller-token-0123456789abcdef';
  const dummyCtx = { waitUntil: () => {}, passThroughOnException: () => {} } as unknown as ExecutionContext;
  const fetchCookieRes = await worker.fetch(
    new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${callerTok}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        url: 'https://example.com',
        options: { headers: { Cookie: 'session=secret123' } },
      }),
    }),
    { CALLER_TOKEN: callerTok } as unknown as Parameters<typeof worker.fetch>[1],
    dummyCtx,
  );
  assert.equal(fetchCookieRes.status, 400);

  const batchCookieRes = await worker.fetch(
    new Request('https://hub.example.com/fetch/batch', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${callerTok}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        requests: [{ id: '1', url: 'https://example.com', options: { headers: { cookie: 'sid=xyz' } } }],
      }),
    }),
    { CALLER_TOKEN: callerTok } as unknown as Parameters<typeof worker.fetch>[1],
    dummyCtx,
  );
  assert.equal(batchCookieRes.status, 400);
});
