import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
export const REPO_ROOT = path.resolve(__dirname, '..', '..');
export const CAPTURED_FIXTURES_DIR = path.join(REPO_ROOT, 'hub', 'test', 'fixtures', 'captured');

const fixtureCache = new Map();

/**
 * Loads a dated, secret-redacted capture from `hub/test/fixtures/captured/<name>.json`
 * and validates that its origin URL, ISO capture timestamp, status, headers, and body are present.
 */
export function loadCapturedFixture(name) {
  const key = name.endsWith('.json') ? name : `${name}.json`;
  const cached = fixtureCache.get(key);
  if (cached) return cached;

  const fullPath = path.join(CAPTURED_FIXTURES_DIR, key);
  const parsed = JSON.parse(readFileSync(fullPath, 'utf8'));

  assert.equal(typeof parsed.url, 'string', `${key}: missing url`);
  assert.ok(parsed.url.startsWith('https://'), `${key}: url must be public https://, got ${parsed.url}`);
  assert.equal(typeof parsed.capturedAt, 'string', `${key}: missing capturedAt`);
  assert.ok(!Number.isNaN(Date.parse(parsed.capturedAt)), `${key}: invalid ISO capturedAt=${parsed.capturedAt}`);
  assert.ok(Number.isInteger(parsed.status) && parsed.status >= 100 && parsed.status < 600, `${key}: invalid status=${parsed.status}`);
  assert.ok(parsed.headers && typeof parsed.headers === 'object', `${key}: missing headers object`);
  assert.ok(
    typeof parsed.headers['content-type'] === 'string' && parsed.headers['content-type'].length > 0,
    `${key}: missing content-type header`,
  );
  assert.equal(typeof parsed.body, 'string', `${key}: missing body string`);
  assert.ok(parsed.body.length > 0, `${key}: body must be non-empty`);

  const frozen = Object.freeze({
    ...parsed,
    headers: Object.freeze({ ...parsed.headers }),
  });
  fixtureCache.set(key, frozen);
  return frozen;
}

/**
 * Writes a loaded captured fixture to a Node `http.ServerResponse`, preserving its
 * recorded status and safe content headers.
 */
export function serveCapturedFixture(res, fixture, extraHeaders = {}) {
  const headers = {
    'content-type': fixture.headers['content-type'],
    ...(fixture.headers.etag ? { etag: fixture.headers.etag } : {}),
    ...(fixture.headers['cache-control'] ? { 'cache-control': fixture.headers['cache-control'] } : {}),
    ...(fixture.headers['last-modified'] ? { 'last-modified': fixture.headers['last-modified'] } : {}),
    ...extraHeaders,
  };
  res.writeHead(fixture.status, headers);
  res.end(fixture.body);
}
