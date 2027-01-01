import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

import { redactFixtureSecrets, scanTextForSecrets } from '../scripts/fixture-secret-redactor.mjs';

test('fixture-secret-redactor: redacts all 6 secret families to identical-length deterministic placeholders and is idempotent', () => {
  // Construct synthetic sample tokens at runtime so static secret scanners never flag test source.
  const googleKey = 'AIza' + 'SyD1e2F3g4H5i6J7k8L9m0N1o2P3q4R5s6T';
  const skKey = 'sk-' + 'proj-a1B2c3D4e5F6g7H8i9J0k1L2m3N4';
  const ghpToken = 'ghp_' + 'a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8';
  const ghoToken = 'gho_' + 'z9Y8x7W6v5U4t3S2r1Q0p9O8n7M6l5K4j3I2';
  const awsKey = 'AKIA' + 'IOSFODNN7EXAMPLE';
  const slackToken = 'xoxb-' + '123456789012-abcdef123456';
  const jwtToken =
    ['eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9', 'eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IlRlc3QifQ', 'SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c'].join('.');

  const rawPayload = JSON.stringify({
    mapsScript: `https://maps.googleapis.com/maps/api/js?key=${googleKey}&callback=init`,
    openaiHeader: `Bearer ${skKey}`,
    ghTokens: [ghpToken, ghoToken],
    awsAccess: awsKey,
    slackBot: slackToken,
    sessionJwt: jwtToken,
  });

  const preScan = scanTextForSecrets(rawPayload);
  assert.equal(preScan.length, 7);

  const res = redactFixtureSecrets(rawPayload);
  assert.equal(res.totalRedacted, 7);
  assert.equal(res.counts.google_api_key, 1);
  assert.equal(res.counts.sk_token, 1);
  assert.equal(res.counts.github_token, 2);
  assert.equal(res.counts.aws_access_key, 1);
  assert.equal(res.counts.slack_token, 1);
  assert.equal(res.counts.jwt, 1);
  assert.equal(res.redacted.length, rawPayload.length, 'redacted payload must preserve exact character length');

  assert.equal(res.redacted.includes(googleKey), false);
  assert.equal(res.redacted.includes('AIzaREDACTED' + '0'.repeat(googleKey.length - 12)), true);
  assert.equal(res.redacted.includes(skKey), false);
  assert.equal(res.redacted.includes(ghpToken), false);
  assert.equal(res.redacted.includes(ghoToken), false);
  assert.equal(res.redacted.includes(awsKey), false);
  assert.equal(res.redacted.includes(slackToken), false);
  assert.equal(res.redacted.includes(jwtToken), false);

  // Idempotent: re-scanning and re-redacting finds 0 unredacted tokens and leaves text unchanged.
  assert.equal(scanTextForSecrets(res.redacted).length, 0);
  const secondPass = redactFixtureSecrets(res.redacted);
  assert.equal(secondPass.totalRedacted, 0);
  assert.equal(secondPass.redacted, res.redacted);
});

test('fixture-secret-redactor CLI --check passes on repo and fails on unredacted fixture files', (t) => {
  const hubRoot = process.env.EDGEFETCH_HUB_ROOT || resolve('.');
  const scriptPath = join(hubRoot, 'scripts', 'fixture-secret-redactor.mjs');

  const repoCheck = spawnSync(process.execPath, [scriptPath, '--check'], { encoding: 'utf8' });
  assert.equal(repoCheck.status, 0, `Expected repo fixture check to pass: ${repoCheck.stderr}`);
  assert.match(repoCheck.stdout, /Verified 0 unredacted secret patterns/);

  const tempRoot = join(tmpdir(), `ef-secret-gate-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`);
  t.after(() => rmSync(tempRoot, { recursive: true, force: true }));
  const fxDir = join(tempRoot, 'internal', 'extract', 'adapters', 'commerce-social', 'demo', 'fixtures');
  mkdirSync(fxDir, { recursive: true });
  const planted = 'AIza' + 'SyZ9y8X7w6V5u4T3s2R1q0P9o8N7m6L5k4J';
  writeFileSync(join(fxDir, 'html.json'), JSON.stringify({ mockPayload: `<script src="?key=${planted}"></script>` }), 'utf8');

  const failCheck = spawnSync(process.execPath, [scriptPath, '--check', `--root=${tempRoot}`], { encoding: 'utf8' });
  assert.equal(failCheck.status, 1);
  assert.match(failCheck.stderr, /Unredacted Secret Pattern in Fixture.*google_api_key/);
  assert.equal(failCheck.stderr.includes(planted), false, 'error output must never echo raw secret');
});

test('fixture-secret-redactor: catches and redacts a base64-encoded Google API key in testdata HTML', (t) => {
  // Built at runtime: base64("AIza" + 35 chars), the shape of Squarespace's `gmRenderKey`.
  const encoded = Buffer.from('AIza' + 'SyQ1w2E3r4T5y6U7i8O9p0A1s2D3f4G5h6J').toString('base64');
  assert.equal(encoded.length, 52);
  const html = `<script>Static.SQUARESPACE_CONTEXT = {"gmRenderKey":"${encoded}","other":1};</script>`;

  const hits = scanTextForSecrets(html);
  assert.equal(hits.length, 1);
  assert.equal(hits[0].kind, 'google_api_key_base64');

  const res = redactFixtureSecrets(html);
  assert.equal(res.counts.google_api_key_base64, 1);
  assert.equal(res.redacted.length, html.length);
  assert.equal(res.redacted.includes(encoded), false);
  const placeholder = Buffer.from('AIzaREDACTED'.padEnd(39, '0')).toString('base64');
  assert.equal(res.redacted.includes(`"gmRenderKey":"${placeholder}"`), true);
  assert.equal(Buffer.from(placeholder, 'base64').toString(), 'AIzaREDACTED'.padEnd(39, '0'));
  assert.equal(scanTextForSecrets(res.redacted).length, 0, 'the placeholder must not be flagged again');

  // The --check gate covers internal/**/testdata/*.html.
  const hubRoot = process.env.EDGEFETCH_HUB_ROOT || resolve('.');
  const scriptPath = join(hubRoot, 'scripts', 'fixture-secret-redactor.mjs');
  const tempRoot = join(tmpdir(), `ef-secret-b64-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`);
  t.after(() => rmSync(tempRoot, { recursive: true, force: true }));
  const tdDir = join(tempRoot, 'internal', 'catalog', 'testdata');
  mkdirSync(tdDir, { recursive: true });
  writeFileSync(join(tdDir, 'page.html'), html, 'utf8');
  const failCheck = spawnSync(process.execPath, [scriptPath, '--check', `--root=${tempRoot}`], { encoding: 'utf8' });
  assert.equal(failCheck.status, 1);
  assert.match(failCheck.stderr, /google_api_key_base64/);
  assert.equal(failCheck.stderr.includes(encoded), false, 'error output must never echo the encoded key');
});

test('fixture-secret-redactor: redacts hyphenated New Relic license keys and Sentry public DSNs deterministically', () => {
  const nrKey = ['NRJS', '13df6e2fc0ee7a20d35'].join('-');
  const sentryKey = ['00001111', '22223333', '44445555', '66667777'].join('');
  const sentryDsn = `https://${sentryKey}@o4501234.ingest.us.sentry.io/4509876`;
  const payload = JSON.stringify({
    nreum: `{"licenseKey":"${nrKey}","applicationID":"556873673"}`,
    dsn: sentryDsn,
  });

  const hits = scanTextForSecrets(payload);
  assert.equal(hits.length, 2);
  assert.deepEqual(
    hits.map((h) => h.kind),
    ['newrelic_browser_license_key', 'sentry_public_dsn'],
  );

  const res = redactFixtureSecrets(payload);
  assert.equal(res.counts.newrelic_browser_license_key, 1);
  assert.equal(res.counts.sentry_public_dsn, 1);
  assert.equal(res.redacted.length, payload.length);
  assert.equal(res.redacted.includes(nrKey), false);
  assert.equal(res.redacted.includes(sentryKey), false);
  assert.equal(res.redacted.includes('@o4501234.ingest.us.sentry.io/4509876'), true);
  assert.equal(scanTextForSecrets(res.redacted).length, 0);
  assert.equal(redactFixtureSecrets(res.redacted).totalRedacted, 0);
});

test('fixture-secret-redactor: catches and redacts Datadog RUM public client tokens', () => {
  const ddToken = 'pub' + 'a1b2c3d4'.repeat(4);
  const payload = JSON.stringify({ clientToken: ddToken });
  const hits = scanTextForSecrets(payload);
  assert.equal(hits.length, 1);
  assert.equal(hits[0].kind, 'datadog_rum_client_token');
  const res = redactFixtureSecrets(payload);
  assert.equal(res.counts.datadog_rum_client_token, 1);
  assert.equal(res.redacted.length, payload.length);
  assert.equal(res.redacted.includes(ddToken), false);
  assert.equal(scanTextForSecrets(res.redacted).length, 0);
});

test('fixture-secret-redactor: matches a token class under any name or position it is stored at', () => {
  // Synthetic values, built at runtime so static secret scanners never flag test source.
  const hex32 = '0123456789abcdef'.repeat(2);
  const hex40 = 'a1b2c3d4e5'.repeat(4);
  const alnum = 'Ab1'.repeat(12);
  const googleKey = 'AIza' + 'SyD1e2F3g4H5i6J7k8L9m0N1o2P3q4R5s6T';
  const cases: Array<[string, string, string, string]> = [
    ['storefront token under its usual name', `"storefrontAccessToken":"${hex32}"`, hex32, 'shopify_storefront_token'],
    ['storefront token under accessToken', `{"accessToken":"${hex32}","betas":[]}`, hex32, 'named_credential_value'],
    ['storefront token under an escaped name', `{\\"accessToken\\":\\"${hex32}\\"}`, hex32, 'named_credential_value'],
    ['search key in a header', `"X-Algolia-API-Key":"${hex32}"`, hex32, 'algolia_api_key_header'],
    ['search key in a query string', `https://x-dsn.algolia.net/1/indexes/i?x-algolia-application-id=APP&x-algolia-api-key=${hex32}`, hex32, 'credential_query_value'],
    ['search key under searchKey', `{"indexName":"docs","searchKey":"${hex32}"}`, hex32, 'named_credential_value'],
    ['key under an upper-case name', `{"LOCATION_CONTROL_API_KEY":"ge-${hex32.slice(0, 16)}"}`, `ge-${hex32.slice(0, 16)}`, 'named_credential_value'],
    ['key in a single-quoted assignment', `window.cfg = { apiKey: '${alnum}' };`, alnum, 'named_credential_value'],
    ['key under a name with an environment suffix', `{"apiKeyProduction":"${hex40}"}`, hex40, 'named_credential_value'],
    ['key in JSON kept inside a JSON string, twice over', `{\\\"apiKey\\\":\\\"${hex40}\\\"}`, hex40, 'named_credential_value'],
    ['short alphanumeric apiKey in a query string', `https://cdn.example.com/pixel?apiKey=${alnum.slice(0, 20)}`, alnum.slice(0, 20), 'credential_query_value'],
    ['access_token in an HTML-escaped query string', `/rest/search?org=o&amp;access_token=xx${hex32}&amp;q=1`, `xx${hex32}`, 'credential_query_value'],
    ['hex value under ?key=', `https://h.example.com/p?key=${hex32}`, hex32, 'hex_key_query_value'],
    ['longer hex value under &key=', `https://h.example.com/p?a=1&key=${hex40}\\u0026b=2`, hex40, 'hex_key_query_value'],
    ['hyphen sk key', `Bearer sk-${alnum}`, `sk-${alnum}`, 'sk_token'],
    ['underscore live key', `sk_live_${alnum}`, alnum, 'prefixed_live_or_test_key'],
    ['underscore test key with another first letter', `"pk_test_${alnum}"`, alnum, 'prefixed_live_or_test_key'],
    ['Google key after a quote', `"${googleKey}"`, googleKey, 'google_api_key'],
    ['Google key after an underscore', `key_${googleKey}`, googleKey, 'google_api_key'],
    ['Google key after an equals sign', `?k=${googleKey}&v=3`, googleKey, 'google_api_key'],
    ['map token', `pk.eyJ${'a'.repeat(40)}.${'b'.repeat(22)}`, 'a'.repeat(40), 'map_access_token'],
  ];
  for (const [name, text, secret, kind] of cases) {
    const hits = scanTextForSecrets(text);
    assert.equal(hits.length, 1, `${name}: one value, reported once`);
    assert.equal(hits[0].kind, kind, name);
    assert.equal(hits[0].preview.includes(secret.slice(0, 8)), false, `${name}: preview must not show the value`);
    const res = redactFixtureSecrets(text);
    assert.equal(res.totalRedacted, 1, name);
    assert.equal(res.redacted.length, text.length, `${name}: same length`);
    assert.equal(res.redacted.includes(secret), false, `${name}: value removed`);
    assert.equal(scanTextForSecrets(res.redacted).length, 0, `${name}: nothing left to report`);
    assert.equal(redactFixtureSecrets(res.redacted).redacted, res.redacted, `${name}: redacting twice changes nothing`);
  }
  // The name of the value stays readable, so a fixture still shows which field was replaced.
  assert.equal(redactFixtureSecrets(`{"searchKey":"${hex32}"}`).redacted, `{"searchKey":"REDACTED${'0'.repeat(24)}"}`);
  assert.equal(redactFixtureSecrets(`/p?key=${hex32}&x=1`).redacted, `/p?key=REDACTED${'0'.repeat(24)}&x=1`);
});

test('fixture-secret-redactor: leaves values that only share a name or a shape with a credential', () => {
  const hex32 = '0123456789abcdef'.repeat(2);
  const untouched = [
    `{"id":"${hex32}","etag":"${hex32}"}`,
    `https://h.example.com/p?id=${hex32}&hash=${hex32}`,
    'https://h.example.com/p?key=summer-sale-2026-landing-page',
    'https://h.example.com/p?token=abc123',
    '{"apiKey":"YOUR_API_KEY_GOES_HERE_1234"}',
    '{"apiKey":"your-api-key-goes-here"}',
    '{"accessToken":"REDACTED000000000000000000000000"}',
    '{"apiKey":"short1"}',
    '{"apiKeyHelpText":"Paste the 32 character key from your dashboard"}',
    '{"searchKeyword":"running shoes size 10 and a half"}',
    `data:image/png;base64,${'Q'.repeat(20)}AIza${'B'.repeat(35)}`,
    'task_live_demo sk_live_short',
  ];
  for (const text of untouched) {
    assert.equal(scanTextForSecrets(text).length, 0, text.slice(0, 60));
    assert.equal(redactFixtureSecrets(text).redacted, text);
  }
});
