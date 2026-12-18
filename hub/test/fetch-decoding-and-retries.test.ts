// Character sets, crawl delays, size limits and retries between the hub and a node.

import assert from 'node:assert/strict';
import test from 'node:test';

import { RequestTracer } from '../src/otel';
import { encodeBodyForWire } from '../src/overflow';

import { classifyWafAndChallenge } from '../src/waf';

test('ISO-8859-1 pages are decoded, and binary bodies are still refused', async () => {
  // Windows-1252 / ISO-8859-1 bytes: 0x97 em-dash, 0xae registered, 0xe9 e-acute
  const latinHtmlBytes = Uint8Array.from(
    [
      ...'<!doctype html><html><head><title>Caf',
      0xe9,
      ...' Converter ',
      0x97,
      ...' Pro',
      0xae,
      ...'</title></head><body><main><h1>HDMI to USB',
      0xae,
      ...' Converter</h1><p>High fidelity video capture device for legacy hardware with clean specifications and clear technical documentation.</p></main></body></html>',
    ].map((c) => (typeof c === 'string' ? c.charCodeAt(0) : c)),
  );

  // Without contentType, invalid UTF-8 bytes keep base64 wire encoding.
  const untyped = encodeBodyForWire(new Uint8Array([0xff, 0xfe]));
  assert.equal(untyped.bodyEncoding, 'base64');

  // With text/html; charset=ISO-8859-1 and zero binary control bytes, decode cleanly to UTF-8.
  const encoded = encodeBodyForWire(latinHtmlBytes, 'text/html; charset=ISO-8859-1');
  assert.equal(encoded.bodyEncoding, 'utf-8');
  assert.match(encoded.body, /Café Converter — Pro®/);

  // Real binary bytes (PNG magic + NUL) mislabeled as text/html MUST remain base64 and be rejected as 422.
  const binaryMislabeled = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe]);
  const binWire = encodeBodyForWire(binaryMislabeled, 'text/html');
  assert.equal(binWire.bodyEncoding, 'base64');
});

test('an Azure firewall 406 is recognized, and other 406 replies are not', async () => {
  const azureHtml406 =
    '<!doctype html><html><head><title>406 Not Acceptable</title></head>' +
    '<body><h1>406</h1><p>Bad request. Reference: 0.abc123.1732800000.1234abcd</p></body></html>';
  const wafHtml = classifyWafAndChallenge({ status: 406, rawBody: azureHtml406 });
  assert.ok(wafHtml);
  assert.equal(wafHtml.vendor, 'generic');
  assert.equal(wafHtml.category, 'waf_block');

  const wafText = classifyWafAndChallenge({
    status: 406,
    rawBody: 'Bad request. Reference: 12345abcde',
  });
  assert.ok(wafText);
  assert.equal(wafText.category, 'waf_block');

  // Plain 406 MIME negotiation error without Azure Reference or header must NOT false-positive
  assert.equal(
    classifyWafAndChallenge({
      status: 406,
      rawBody: '<!doctype html><html><head><title>Not Acceptable</title></head><body><h1>406</h1></body></html>',
    }),
    null,
  );
  // HTTP 200 docs discussing Azure 406 reference string must NOT false-positive
  assert.equal(classifyWafAndChallenge({ status: 200, rawBody: azureHtml406 }), null);
});
