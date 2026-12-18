import { nodeReading } from './helpers/ask-node';
import assert from 'node:assert/strict';
import test from 'node:test';
import { executeCatalogCall } from '../src/catalog';

test('catalog rejects a malformed country', async () => {
  const out = await executeCatalogCall({
    payload: { url: 'https://market.example.com/', country: 'USA' },
    env: {},
    askNode: nodeReading(async () => ({ status: 200, body: { results: [] } })),
  });
  assert.equal(out.status, 400);
  assert.equal((out.body as { error?: string }).error, 'invalid_country');
});
