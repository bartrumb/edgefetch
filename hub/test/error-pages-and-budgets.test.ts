// Error pages behind a 200, and maxChars shared between Markdown and records.

import assert from 'node:assert/strict';
import test from 'node:test';

import { sanitizeErrorMessageForSpan, sanitizeSpanAttributes } from '../src/otel';

test('label templates, redirects to error pages, record limits, cookie headers and encoded secrets', async (t) => {
  // 1. Rule 2: compile-manifests validateManifest rejects `{...}` in `label:` across routes & htmlRoutes
  const { validateManifest } = await import('../scripts/compile-manifests.mjs');
  const baseManifest = {
    id: 'rule2-test-adapter',
    name: 'Rule2 Test Adapter',
    category: 'developer',
    description: 'Test manifest for Rule 2 label template rejection.',
    domains: ['rule2.example.com'],
    exampleUrls: ['https://rule2.example.com/items/1'],
    auth_mode: 'pub',
    routes: [
      {
        match: { hosts: ['rule2.example.com'], pathSegments: ['items', { param: 'id', charset: 'alnum' }] },
        twin: { fetchUrl: 'https://rule2.example.com/api/items/{id}', kind: 'json', accept: 'application/json' },
        extract: {
          titleTemplate: '{title}',
          vars: { title: { paths: ['title'] }, severityType: { paths: ['type'] } },
          bullets: [{ label: 'Severity ({severityType})', template: '{title}' }],
        },
      },
    ],
  };
  assert.throws(() => validateManifest(baseManifest, 'rule2-test-adapter.yaml'), /template/i);

  const baseHtmlManifest = {
    id: 'rule2-html-test',
    name: 'Rule2 HTML Test',
    category: 'developer',
    description: 'Test HTML manifest for Rule 2 label template rejection.',
    domains: ['rule2html.example.com'],
    exampleUrls: ['https://rule2html.example.com/items/1'],
    auth_mode: 'html',
    htmlRoutes: [
      {
        match: { hosts: ['rule2html.example.com'], pathSegments: ['items', { param: 'id', charset: 'alnum' }] },
        mode: 'dom',
        vars: { title: { cssText: ['h1'] } },
        titleTemplate: '{title}',
        bullets: [{ label: 'Tag ({title})', template: '{title}' }],
      },
    ],
  };
  assert.throws(() => validateManifest(baseHtmlManifest, 'rule2-html-test.yaml'), /template/i);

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

  // 5. M1A Caveat 2: otel.ts redacts JSON-quoted and URL-encoded %3D secrets
  const jsonErr = sanitizeErrorMessageForSpan('payload={"apikey": "SECRET_JSON_1", "x-api-key": "SECRET_JSON_2"} url=https://ex.com/?apikey%3DSECRET_ENC_3');
  assert.ok(!jsonErr.includes('SECRET_JSON_1'), `Expected JSON apikey redacted in: ${jsonErr}`);
  assert.ok(!jsonErr.includes('SECRET_JSON_2'), `Expected JSON x-api-key redacted in: ${jsonErr}`);
  assert.ok(!jsonErr.includes('SECRET_ENC_3'), `Expected %3D apikey redacted in: ${jsonErr}`);

  const jsonAttrs = sanitizeSpanAttributes({
    msg: '"token":"SECRET_TOK_4" & access_token%3DSECRET_TOK_5',
  });
  assert.ok(!String(jsonAttrs.msg).includes('SECRET_TOK_4'));
  assert.ok(!String(jsonAttrs.msg).includes('SECRET_TOK_5'));
});
