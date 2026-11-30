import assert from 'node:assert/strict';
import { test } from 'node:test';

import { buildRelayRequest, isRelayRoute, MAX_RELAY_REQUEST_BYTES, relayReplyToResponse } from '../src/relay/relay.ts';

test('relay Worker only relays the API surface', () => {
  for (const p of ['/v1/scrape', '/v1/collections/x/search', '/mcp', '/mcp/', '/openapi.json']) assert.equal(isRelayRoute(p), true, p);
  for (const p of ['/', '/admin', '/admin/api/secrets', '/agent/ws', '/agent/relay-reply', '/oauth/token', '/v2/scrape', '/healthz'])
    assert.equal(isRelayRoute(p), false, p);
});

test('relay envelope forwards only allowlisted headers and base64 bodies within the limit', async () => {
  const req = new Request('https://relay.example/v1/scrape?x=1&y=2', {
    method: 'POST',
    headers: {
      authorization: 'Bearer caller-secret',
      'x-api-key': 'caller-secret',
      cookie: 'a=b',
      'content-type': 'application/json',
      'mcp-session-id': 'sess-1',
    },
    body: '{"url":"https://example.com"}',
  });
  const env = await buildRelayRequest(req);
  assert.ok(env);
  assert.equal(env.method, 'POST');
  assert.equal(env.path, '/v1/scrape');
  assert.equal(env.rawQuery, 'x=1&y=2');
  assert.deepEqual(env.headers, { 'content-type': 'application/json', 'mcp-session-id': 'sess-1' });
  assert.equal(atob(env.bodyB64 ?? ''), '{"url":"https://example.com"}');

  const big = new Request('https://relay.example/v1/scrape', { method: 'POST', body: new Uint8Array(MAX_RELAY_REQUEST_BYTES + 1) });
  assert.equal(await buildRelayRequest(big), null);
});

test('relay reply becomes the caller response with a bounded status and clean headers', async () => {
  const ok = relayReplyToResponse({ status: 200, headers: { 'content-type': 'application/json', 'x-bad': 'a\r\nInjected: 1' }, bodyB64: btoa('{"ok":true}') });
  assert.equal(ok.status, 200);
  assert.equal(ok.headers.get('content-type'), 'application/json');
  assert.equal(ok.headers.get('x-bad'), null);
  assert.equal(ok.headers.get('x-edgefetch-relay'), '1');
  assert.equal(await ok.text(), '{"ok":true}');
  assert.equal(relayReplyToResponse({ status: 42 }).status, 502);
  assert.equal(relayReplyToResponse({ status: 204 }).status, 204);
});
