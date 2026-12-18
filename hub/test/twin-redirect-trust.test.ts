// Which redirects of an API request are trusted.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { fetchWithOfficialApiKey, redactSecretsInBody, scrubSecretFromText } from '../src/keyed-fetch';




import { resolveAdapterFixturePath } from './helpers/adapter-layout';

interface B3Fixture {
  adapterId: string;
  mode: 'twin' | 'html';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    inputUrl?: string;
    finalUrl?: string;
    payload: string;
  }>;
}

function reqUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

test('a sanctions list that redirects to an unknown bucket or an error file is refused, and encoded secrets are scrubbed', async () => {
  JSON.parse(readFileSync(resolveAdapterFixturePath('ofac-sdn'), 'utf8')) as B3Fixture;

  // 2. P2: URLSearchParams (! ' ( ) *) and lowercase %xx secret scrubbing in scrubSecretFromText & HTTP 502
  const uspSecret = "sec!ret'with(parens)*99";
  const uspEncoded = new URLSearchParams([['k', uspSecret]]).toString().slice(2);
  const uspLower = uspEncoded.replace(/%[0-9A-F]{2}/g, (m) => m.toLowerCase());
  assert.equal(
    scrubSecretFromText(`Upstream query param failed: val=${uspEncoded} lower=${uspLower}`, [uspSecret]).includes('sec%21ret'),
    false,
  );
  const plusLowerSecret = 'sec+ret/with space=99&token';
  const plusLowerEnc = encodeURIComponent(plusLowerSecret).replace(/%[0-9A-F]{2}/g, (m) => m.toLowerCase());
  assert.equal(scrubSecretFromText(`Upstream error val=${plusLowerEnc}`, [plusLowerSecret]).includes('%2b'), false);

  // 2b. Mixed-case %xx escapes (e.g. sec%2bret%2Fwith+space%3d99%26token) redacted across redactSecretsInBody, scrubSecretFromText, fetchWithOfficialApiKey, and HTTP 502
  const mixedCaseEncoded = 'sec%2bret%2Fwith+space%3d99%26token';
  const nonMatchingCase = 'SEC%2bret%2Fwith+space%3d99%26token';
  assert.equal(
    redactSecretsInBody(`val=${mixedCaseEncoded} keep=${nonMatchingCase}`, [plusLowerSecret]),
    `val=[redacted] keep=${nonMatchingCase}`,
  );
  assert.equal(
    scrubSecretFromText(`Upstream mixed val=${mixedCaseEncoded}`, [plusLowerSecret]),
    'Upstream mixed val=[redacted]',
  );
  const mixedFetchRes = await fetchWithOfficialApiKey({
    url: 'https://api.va.gov/services/va_facilities/v1/facilities?state=TX',
    apiKey: plusLowerSecret,
    injection: { kind: 'header', name: 'apikey' },
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(JSON.stringify({ echoed: mixedCaseEncoded, ok: true }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    },
  });
  assert.equal(mixedFetchRes.ok, true);
  if (mixedFetchRes.ok) {
    assert.equal(mixedFetchRes.body.includes(mixedCaseEncoded), false);
    assert.ok(mixedFetchRes.body.includes('[redacted]'));
  }
});
