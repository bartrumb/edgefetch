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
