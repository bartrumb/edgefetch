import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const CAPTURED_DIR =
  [
    join(HERE, '..', 'fixtures', 'captured'),
    resolve('test', 'fixtures', 'captured'),
    resolve('hub', 'test', 'fixtures', 'captured'),
  ].find((dir) => existsSync(dir)) ?? join(HERE, '..', 'fixtures', 'captured');
const SAFE_HEADERS = ['content-type', 'cache-control', 'etag', 'last-modified'];

const cache = new Map();

/**
 * Loads a dated real public site capture from `hub/test/fixtures/captured/<name>.json`.
 */
export function loadCapturedFixture(name) {
  const cleanName = String(name || '').replace(/\.json$/i, '');
  if (cache.has(cleanName)) return cache.get(cleanName);

  const filePath = join(CAPTURED_DIR, `${cleanName}.json`);
  const parsed = JSON.parse(readFileSync(filePath, 'utf8'));
  if (
    !parsed ||
    typeof parsed.url !== 'string' ||
    typeof parsed.capturedAt !== 'string' ||
    typeof parsed.status !== 'number' ||
    typeof parsed.body !== 'string'
  ) {
    throw new Error(`Invalid captured fixture schema in ${filePath}`);
  }

  const normalizedHeaders = {};
  if (parsed.headers && typeof parsed.headers === 'object') {
    for (const [k, v] of Object.entries(parsed.headers)) {
      const lower = k.toLowerCase();
      if (SAFE_HEADERS.includes(lower) && typeof v === 'string' && v.trim()) {
        normalizedHeaders[lower] = v;
      }
    }
  }
  if (!normalizedHeaders['content-type']) {
    normalizedHeaders['content-type'] = 'text/html; charset=utf-8';
  }

  const frozen = Object.freeze({
    url: parsed.url,
    capturedAt: parsed.capturedAt,
    status: parsed.status,
    headers: Object.freeze(normalizedHeaders),
    body: parsed.body,
  });
  cache.set(cleanName, frozen);
  return frozen;
}

/**
 * Builds a `Response` (or Miniflare `MfResponse`) backed by a dated captured fixture.
 */
export function capturedFixtureResponse(
  nameOrFixture,
  { status, headers = {}, ResponseCtor = Response } = {},
) {
  const fixture = typeof nameOrFixture === 'string' ? loadCapturedFixture(nameOrFixture) : nameOrFixture;
  return new ResponseCtor(fixture.body, {
    status: status ?? fixture.status,
    headers: {
      ...fixture.headers,
      ...headers,
    },
  });
}
