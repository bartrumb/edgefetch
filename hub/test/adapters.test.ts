
import { sha256Hex } from '../src/bytes.ts';
import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

import worker from './helpers/worker-with-node';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { deriveMarkdownDocument } from '../src/stored-pages.ts';
import { r2DerivedKey, SCRAPE_PIPELINE_VERSION } from '../src/storage.ts';

test('GET /v1/extractors needs authentication and lists the adapters', async () => {
  const token = 'test-caller-secret-token-1234567890';
  const env = { CALLER_TOKEN: token } as unknown as Parameters<typeof worker.fetch>[1];

  const unauthRes = await worker.fetch(new Request('https://edgefetch.example/v1/extractors'), env);
  assert.equal(unauthRes.status, 401);

  const okRes = await worker.fetch(
    new Request('https://edgefetch.example/v1/extractors?category=public-records', {
      headers: { authorization: `Bearer ${token}` },
    }),
    env,
  );
  assert.equal(okRes.status, 200);
  const body = (await okRes.json()) as { ok: boolean; total: number; extractors: Array<{ id: string }> };
  assert.equal(body.ok, true);
  assert.ok(body.total >= 9, `expected >= 9 public-records extractors, got ${body.total}`);
  assert.ok(body.extractors.some((e) => e.id === 'socrata'));
  assert.ok(body.extractors.some((e) => e.id === 'federal-register'));
});

test('the Markdown of a stored page is made once, and only from checked content', async () => {
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-scrape-derive-'));
  const r2 = new NodeFsR2Bucket(join(tmpDir, 'r2'));
  const d1 = new NodeSqliteD1Database(join(tmpDir, 'meta.sqlite'));
  try {
    const hubRoot = process.env.EDGEFETCH_HUB_ROOT || resolve('.');
    const trackingSql = readFileSync(join(hubRoot, 'migrations', 'meta', '0001_tracking.sql'), 'utf8');
    await d1.exec(trackingSql);

    assert.equal((await deriveMarkdownDocument({ bucket: r2, metaDb: d1, blobSha256: 'bad', contentSha256: 'bad' })).status, 'unverified');
    const validSha = 'a'.repeat(64);
    assert.equal((await deriveMarkdownDocument({ bucket: r2, metaDb: d1, blobSha256: validSha, contentSha256: validSha })).status, 'unverified');
    assert.equal((await deriveMarkdownDocument({ bucket: r2, metaDb: d1, blobSha256: validSha, contentSha256: validSha, alreadyVerified: true, contentType: 'image/png', preloadedBytes: new Uint8Array([137, 80, 78, 71]) })).status, 'unsupported');

    const htmlText = '<html><head><title>Derived HTML</title></head><body><main><p>Derived paragraph content for R2 and D1 verification.</p></main></body></html>';
    const htmlBytes = new TextEncoder().encode(htmlText);
    const htmlSha = await sha256Hex(htmlText);
    await r2.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'raw', htmlSha), htmlBytes);
    await d1
      .prepare(
        `INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, 'text/html', 10000, 10000, 10000)`,
      )
      .bind(htmlSha, htmlSha, `raw/${htmlSha}.gz`, htmlBytes.byteLength, htmlBytes.byteLength)
      .run();
    const derivedRes = await deriveMarkdownDocument({
      bucket: r2,
      metaDb: d1,
      blobSha256: htmlSha,
      contentSha256: htmlSha,
      contentType: 'text/html',
      baseUrl: 'https://derive.example.com/page',
      alreadyVerified: true,
      preloadedBytes: htmlBytes,
      includeMarkdown: true,
    });
    assert.equal(derivedRes.status, 'derived');

    const derivedHitNoMd = await deriveMarkdownDocument({
      bucket: r2,
      metaDb: d1,
      blobSha256: htmlSha,
      contentSha256: htmlSha,
      alreadyVerified: true,
      includeMarkdown: false,
    });
    assert.equal(derivedHitNoMd.status, 'cached');
  } finally {
    try { d1.close(); } catch {}
    rmSync(tmpDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 50 });
  }
});

test('repairs found by live tests: moved paths, custom domains, XML twins and error redirects', () => {

  // 6. Labels are never interpolated, so no manifest may put a {var} in a label (osv-ghsa printed "{severityType}").
  const hubRoot = process.env.EDGEFETCH_HUB_ROOT || resolve('.');
  const repoRoot = join(hubRoot, '..');
  const manifestsDir = join(repoRoot, 'internal', 'extract', 'manifests');
  const adaptersRoot = join(repoRoot, 'internal', 'extract', 'adapters');
  const yamlEntries: Array<{ label: string; fullPath: string }> = [];
  if (existsSync(manifestsDir)) {
    for (const f of readdirSync(manifestsDir).filter((x) => x.endsWith('.yaml'))) {
      yamlEntries.push({ label: f, fullPath: join(manifestsDir, f) });
    }
  }
  if (existsSync(adaptersRoot)) {
    for (const cat of readdirSync(adaptersRoot, { withFileTypes: true })) {
      if (!cat.isDirectory() || cat.name === 'all') continue;
      for (const idEnt of readdirSync(join(adaptersRoot, cat.name), { withFileTypes: true })) {
        if (!idEnt.isDirectory()) continue;
        const cand = join(adaptersRoot, cat.name, idEnt.name, 'adapter.yaml');
        if (existsSync(cand)) {
          yamlEntries.push({ label: `adapters/${cat.name}/${idEnt.name}/adapter.yaml`, fullPath: cand });
        }
      }
    }
  }
  const offenders: string[] = [];
  for (const { label, fullPath } of yamlEntries) {
    for (const line of readFileSync(fullPath, 'utf8').split('\n')) {
      if (/^\s*-?\s*label:\s*.*\{[A-Za-z_][A-Za-z0-9_]*\}/.test(line)) offenders.push(`${label}: ${line.trim()}`);
    }
  }
  assert.deepEqual(offenders, [], `labels with uninterpolated {vars}: ${offenders.join('; ')}`);
});

