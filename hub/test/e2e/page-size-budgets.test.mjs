// Large pages on their way from a node to the caller. What the node does with them is in internal/hub/large_page_test.go.

import assert from 'node:assert/strict';
import { test } from 'node:test';

import { createOutboundRouter, withFreshHub } from './harness.mjs';

const MIB = 1024 * 1024;
const largePage = (bytes) => `<!doctype html><html><body><main><h1>Large page</h1>${'<p>A row of text.</p>'.repeat(bytes / 21)}</main></body></html>`;

test('a page that is cut says so', async () => {
  const router = createOutboundRouter();
  router.html('https://docs.example.com/large', largePage(5 * MIB));
  await withFreshHub({ router }, async (hub) => {
    const { status, body } = await hub.scrape({ url: 'https://docs.example.com/large' });
    assert.equal(status, 200);
    assert.match(body.markdown, /Large page/);
    assert.equal(body.sourceTruncated, true);
    assert.equal(body.warnings.length, 1);
  });
});

test('rawBase64 holds every byte of a 9 MiB page, and a larger one is refused', async () => {
  const router = createOutboundRouter();
  const page = largePage(9 * MIB);
  router.html('https://docs.example.com/larger', page);
  router.html('https://docs.example.com/largest', largePage(12 * MIB));
  await withFreshHub({ router }, async (hub) => {
    const { status, body } = await hub.scrape({ url: 'https://docs.example.com/larger', formats: ['rawBase64'] });
    assert.equal(status, 200);
    assert.ok(Buffer.from(body.rawBase64, 'base64').equals(Buffer.from(page)));

    const { body: left } = await hub.scrape({ url: 'https://docs.example.com/largest', formats: ['rawBase64'] });
    assert.equal(left.ok, true);
    assert.equal(left.rawBase64, undefined);
    assert.ok(left.warnings.some((w) => w.includes('too large to return inline')));
  });
});
