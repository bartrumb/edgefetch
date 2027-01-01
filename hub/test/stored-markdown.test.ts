// Stored Markdown (`read_artifact`): what the hub serves from its own storage is clean on every page, and private
// documents stay with their user. How Markdown is cleaned is tested in Go (`internal/extract`).
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { type TestContext } from 'node:test';

import { readArtifactPage } from '../src/artifact-read.ts';
import { r2DerivedKey, SCRAPE_PIPELINE_VERSION, storeMarkdown } from '../src/storage.ts';
import { NodeFsR2Bucket } from './stubs/cf-storage-mocks.ts';

type ReadParams = Parameters<typeof readArtifactPage>[0];

function store(t: TestContext) {
  const dir = mkdtempSync(join(tmpdir(), 'ef-stored-md-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bucket = new NodeFsR2Bucket(dir) as unknown as R2Bucket;
  const read = (sha: string, more: Partial<ReadParams> = {}) =>
    readArtifactPage({ bucket, blobSha256: `md:${sha}`, format: 'markdown', ...more });
  const page = async (sha: string, more: Partial<ReadParams> = {}) => {
    const res = await read(sha, more);
    assert.ok(res.ok, JSON.stringify(res));
    return res.page;
  };
  const put = (sha: string, text: string, version = SCRAPE_PIPELINE_VERSION) => bucket.put(r2DerivedKey(version, 'markdown', sha), text);
  return { bucket, read, page, put };
}

const sha256 = (data: string | Uint8Array) => createHash('sha256').update(data).digest('hex');

test('every page of a stored document is safe, wherever it starts', async (t) => {
  const { page, put } = store(t);
  const sha = sha256('every-offset');
  await put(
    sha,
    [
      '# Security Advisory',
      '',
      'Inline `<img src=x onerror=alert(1)>` and [link](https://example.com).',
      '',
      '```html',
      '<script>alert("fenced")</script>',
      '```',
      '',
      '10. Item with a fence:',
      '',
      '    ~~~html',
      '    <svg onload=alert("list")>',
      '    [bad](vbscript:msgbox(1))',
      '    ~~~',
      '',
      'After <script>alert(1)</script> and [x](javascript:alert(1)).',
    ].join('\r\n'),
  );
  const whole = await page(sha, { limit: 10_000 });
  assert.equal(whole.content.includes('\r'), false);
  const cutOff = await page(sha, { offset: 1, limit: 29 });
  assert.match(cutOff.content, /Inline `&lt;`$/);
  for (let offset = 0; offset <= whole.totalChars; offset++) {
    const part = await page(sha, { offset, limit: 29 });
    assert.equal(part.totalChars, whole.totalChars);
    assert.equal(part.offset, offset);
    // Outside real fences and balanced single-line inline code spans, "<" is always escaped.
    // A page that starts in the fence reopens it; a page that cuts an inline code span escapes "<" before closing it.
    const prose = part.content
      .replace(/^```[^\n]*\n[^]*?(?:\n```|$)/gm, '')
      .replace(/(`+)([^\n`]|(?!\1)`)*?\1/g, '');
    assert.equal(/<(?!https?:)/.test(prose), false, `offset ${offset}: ${JSON.stringify(part.content)}`);
    assert.equal(/\]\((?:javascript|vbscript):/i.test(prose), false, `offset ${offset}: ${JSON.stringify(part.content)}`);
  }

  let hops = 0;
  for (let next: number | null = 0; next !== null; hops++) {
    const part = await page(sha, { offset: next, limit: 31 });
    assert.equal(part.nextOffset === null, !part.hasMore);
    assert.ok(part.nextOffset === null || part.nextOffset > next, `stuck at ${next}`);
    next = part.nextOffset;
  }
  assert.equal(hops, Math.ceil(whole.totalChars / 31));
});

test('Markdown of an older pipeline version is never served', async (t) => {
  const { read, put } = store(t);
  const stale = sha256('stale');
  await put(stale, 'stale `<img src=x onerror=1>`', SCRAPE_PIPELINE_VERSION - 1);
  assert.equal((await read(stale)).ok, false);
});

test('a document that changed in the middle is cleaned again', async (t) => {
  const { page, put } = store(t);
  const sha = sha256('middle');
  const doc = (middle: string) => `${'Same start. '.repeat(40)}${middle}${' Same end.'.repeat(40)}`;
  await put(sha, doc('ALPHA <i>1'));
  assert.match((await page(sha)).content, /ALPHA &lt;i>1/);
  await put(sha, doc('BRAVO <b>2'));
  assert.match((await page(sha)).content, /BRAVO &lt;b>2/);
});

test('private documents are cached per user and never reach the public cache', async (t) => {
  const { bucket, read } = store(t);
  const keep = async (userId: string, markdown: string) => {
    const id = await storeMarkdown({ bucket, userId, privateOnly: true, markdown });
    const own = await read(id.slice(3), { userId, visibility: 'private' });
    assert.ok(own.ok && own.page.content === markdown, 'its user reads it, which caches it');
    return id.slice(3);
  };
  const victim = await keep('gh_victim', '# Private notes of the victim');
  for (let i = 0; i < 100; i++) await keep('gh_other', `# Flood ${i}`);
  assert.equal((await read(victim)).ok, false, 'no public read');
  assert.equal((await read(victim, { userId: 'gh_other', visibility: 'private' })).ok, false, 'no read by another user');
  // A private read that names no user finds nothing.
  assert.equal((await read(victim, { visibility: 'private' })).ok, false);
  assert.equal((await read(victim, { userId: '', visibility: 'private' })).ok, false);
});
