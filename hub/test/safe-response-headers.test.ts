import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { filterSafeResponseHeaders, SAFE_RESPONSE_HEADER_ALLOWLIST } from '../src/framework-detect';

// Go owns the list of origin headers a node reports. The Worker filters fetch results with its own copy, so a header
// added in Go alone is silently dropped from what `fetch_url` returns.
test('the Worker passes through exactly the headers Go nodes report', () => {
  const goList = readFileSync(resolve('../internal/extract/framework_detect.go'), 'utf8').match(
    /var SafeResponseHeaderAllowlist = \[\]string\{([^}]*)\}/,
  )?.[1];
  const currencyHeader = readFileSync(resolve('../internal/extract/response_currency.go'), 'utf8').match(
    /const CartCurrencyHeader = "([^"]+)"/,
  )?.[1];
  assert.ok(goList && currencyHeader, 'Go header list not found; update the patterns above');
  const goHeaders = [...goList.matchAll(/"([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual([...SAFE_RESPONSE_HEADER_ALLOWLIST].sort(), [...goHeaders, currencyHeader].sort());
});

test('fetch results keep the market currency and language but never cookies', () => {
  assert.deepEqual(
    filterSafeResponseHeaders({
      'x-edgefetch-cart-currency': 'CAD',
      'content-language': 'en-CA',
      'set-cookie': 'cart_currency=CAD; path=/',
    }),
    { 'x-edgefetch-cart-currency': 'CAD', 'content-language': 'en-CA' },
  );
});
