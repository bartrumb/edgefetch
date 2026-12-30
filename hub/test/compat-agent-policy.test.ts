import assert from 'node:assert/strict';
import test from 'node:test';

import { handleCompatRoutes } from '../src/compat';
import { createMemoryOAuthStore } from './support/stores.ts';

test('compat POST /v2/agent forwards federationPolicyOpts()', async () => {
  let called = 0;
  const req = new Request('https://hub.example.com/v2/agent', {
    method: 'POST',
    headers: {
      authorization: 'Bearer test-owner-token-1234567890',
      'content-type': 'application/json',
    },
    body: JSON.stringify({ prompt: 'Summarize example.com' }),
  });
  const res = await handleCompatRoutes({
    request: req,
    url: new URL(req.url),
    env: { CALLER_TOKEN: 'test-owner-token-1234567890' },
    oauthStore: createMemoryOAuthStore(),
    federationPolicyOpts: () => {
      called++;
      return {};
    },
    askNode: async () => ({ status: 503, via: 'hub', body: { ok: false, error: 'no_agents' } }),
  });
  assert.ok(res);
  assert.equal(called, 1, 'compat /v2/agent must invoke and spread federationPolicyOpts()');
});
