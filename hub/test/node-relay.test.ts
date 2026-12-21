import assert from 'node:assert/strict';
import { test } from 'node:test';

import { MAX_RELAY_REQUEST_BYTES, relayEnvelope, relayReplyToResponse } from '../src/node-relay.ts';

test('relay envelope carries the request as base64 within the limit', () => {
  const env = relayEnvelope('/v1/scrape', { url: 'https://example.com/ü' });
  assert.ok(env);
  assert.deepEqual([env.method, env.path, env.headers], ['POST', '/v1/scrape', { accept: 'application/json', 'content-type': 'application/json' }]);
  assert.equal(Buffer.from(env.bodyB64 ?? '', 'base64').toString(), '{"url":"https://example.com/ü"}');
  assert.equal(relayEnvelope('/v1/scrape', 'x'.repeat(MAX_RELAY_REQUEST_BYTES)), null);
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
