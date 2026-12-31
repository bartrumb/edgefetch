/**
 * End-to-end tests for image search RRF fusion, SHA-256 content-hashed R2 photo caching,
 * robots.txt and format checks, private tenant isolation, AVIF artifact reading,
 * and Firecrawl v2 search compatibility (`sources: ["images"]` and mixed sources).
 */
import assert from 'node:assert/strict';
import test from 'node:test';
import './stubs/cf-storage-mocks';

import { readArtifactPage } from '../src/artifact-read';
import { bytesToBase64, sha256Hex } from '../src/bytes';
import { handleCompatRoutes } from '../src/compat';
import { cacheSearchPhotos, pruneExpiredCachedPhotos } from '../src/photo-cache';
import { resetRobotsCacheForTests } from '../src/robots';
import { readVerifiedArtifactFromR2 } from '../src/storage';
import { executeSearchCall, resetSearchProviderPacingForTests } from '../src/web-search';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { createMemoryOAuthStore } from './support/stores.ts';

const TEST_CALLER_TOKEN = 't'.repeat(32);

function crc32(bytes: Uint8Array): number {
  let crc = 0xffffffff;
  for (let i = 0; i < bytes.length; i++) {
    crc ^= bytes[i]!;
    for (let j = 0; j < 8; j++) {
      crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function pngChunk(type: string, data: Uint8Array): Uint8Array {
  const out = new Uint8Array(4 + 4 + data.length + 4);
  const view = new DataView(out.buffer);
  view.setUint32(0, data.length, false);
  for (let i = 0; i < 4; i++) out[4 + i] = type.charCodeAt(i);
  out.set(data, 8);
  const crc = crc32(out.subarray(4, 8 + data.length));
  view.setUint32(8 + data.length, crc, false);
  return out;
}

function concatBytes(...parts: Uint8Array[]): Uint8Array {
  const total = parts.reduce((sum, p) => sum + p.byteLength, 0);
  const out = new Uint8Array(total);
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.byteLength;
  }
  return out;
}

function makePng(width: number, height: number, fillByte: number): Uint8Array {
  const sig = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  const ihdr = new Uint8Array(13);
  const ihdrView = new DataView(ihdr.buffer);
  ihdrView.setUint32(0, width, false);
  ihdrView.setUint32(4, height, false);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // RGB
  // Minimal zlib-wrapped stored block containing scanline filter byte + RGB pixels.
  const rowLen = 1 + width * 3;
  const raw = new Uint8Array(rowLen * height);
  raw.fill(fillByte);
  for (let y = 0; y < height; y++) raw[y * rowLen] = 0;
  const idat = new Uint8Array(2 + 5 + raw.length + 4);
  idat[0] = 0x78;
  idat[1] = 0x01;
  idat[2] = 0x01;
  idat[3] = raw.length & 0xff;
  idat[4] = (raw.length >>> 8) & 0xff;
  idat[5] = ~raw.length & 0xff;
  idat[6] = (~raw.length >>> 8) & 0xff;
  idat.set(raw, 7);
  return concatBytes(sig, pngChunk('IHDR', ihdr), pngChunk('IDAT', idat), pngChunk('IEND', new Uint8Array(0)));
}

function makeJpeg(width: number, height: number): Uint8Array {
  const out = new Uint8Array([
    0xff, 0xd8, // SOI
    0xff, 0xc0, 0x00, 0x0b, 0x08, // SOF0, len=11, 8-bit
    (height >>> 8) & 0xff, height & 0xff,
    (width >>> 8) & 0xff, width & 0xff,
    0x01, 0x01, 0x11, 0x00,
    0xff, 0xd9, // EOI
  ]);
  return out;
}

function makeGif(width: number, height: number): Uint8Array {
  return new Uint8Array([
    0x47, 0x49, 0x46, 0x38, 0x39, 0x61, // GIF89a
    width & 0xff, (width >>> 8) & 0xff,
    height & 0xff, (height >>> 8) & 0xff,
    0x80, 0x00, 0x00,
    0x00, 0x00, 0x00, 0xff, 0xff, 0xff,
    0x2c, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00,
    0x02, 0x02, 0x44, 0x01, 0x00,
    0x3b,
  ]);
}

function makeWebp(width: number, height: number): Uint8Array {
  const w = width - 1;
  const h = height - 1;
  return new Uint8Array([
    0x52, 0x49, 0x46, 0x46, // RIFF
    0x16, 0x00, 0x00, 0x00, // size
    0x57, 0x45, 0x42, 0x50, // WEBP
    0x56, 0x50, 0x38, 0x58, // VP8X
    0x0a, 0x00, 0x00, 0x00, // chunk size 10
    0x00, 0x00, 0x00, 0x00, // flags
    w & 0xff, (w >>> 8) & 0xff, (w >>> 16) & 0xff,
    h & 0xff, (h >>> 8) & 0xff, (h >>> 16) & 0xff,
  ]);
}

function makeAvif(): Uint8Array {
  return new Uint8Array([
    0x00, 0x00, 0x00, 0x18, // box size 24
    0x66, 0x74, 0x79, 0x70, // ftyp
    0x61, 0x76, 0x69, 0x66, // avif
    0x00, 0x00, 0x00, 0x00, // minor version
    0x6d, 0x69, 0x66, 0x31, // mif1
    0x61, 0x76, 0x69, 0x66, // avif
  ]);
}

function createCountingR2Bucket() {
  const objects = new Map<string, { bytes: Uint8Array; customMetadata: Record<string, string> }>();
  const putKeys: string[] = [];
  let putCount = 0;
  let headCount = 0;
  const bucket = {
    async head(key: string) {
      headCount++;
      const hit = objects.get(key);
      return hit ? { size: hit.bytes.byteLength, customMetadata: hit.customMetadata } : null;
    },
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        size: hit.bytes.byteLength,
        body: new Blob([hit.bytes as BlobPart]).stream(),
        customMetadata: hit.customMetadata,
        async arrayBuffer() {
          return hit.bytes.buffer.slice(hit.bytes.byteOffset, hit.bytes.byteOffset + hit.bytes.byteLength);
        },
        async text() {
          return new TextDecoder().decode(hit.bytes);
        },
        async json() {
          return JSON.parse(new TextDecoder().decode(hit.bytes));
        },
      };
    },
    async put(key: string, value: Uint8Array | string, opts?: { customMetadata?: Record<string, string> }) {
      putCount++;
      putKeys.push(key);
      const bytes = typeof value === 'string' ? new TextEncoder().encode(value) : new Uint8Array(value);
      objects.set(key, { bytes, customMetadata: opts?.customMetadata ?? {} });
      return {};
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket;

  return {
    bucket,
    objects,
    putKeys,
    get putCount() {
      return putCount;
    },
    get headCount() {
      return headCount;
    },
  };
}

function createMetaD1(): D1Database {
  return new NodeSqliteD1Database(':memory:') as unknown as D1Database;
}

function binaryResponse(bytes: Uint8Array, contentType: string, extraHeaders: Record<string, string> = {}): Response {
  return new Response(new Uint8Array(bytes), {
    status: 200,
    headers: { 'content-type': contentType, ...extraHeaders },
  });
}

test('image search fuses serper-images, brave-images, and searxng-images with RRF and HTML fallback', async () => {
  resetSearchProviderPacingForTests();
  const sharedUrl = 'https://media.example/shared-diagram.png';
  const braveOnlyUrl = 'https://media.example/brave-only.jpg';
  const searxOnlyUrl = 'https://media.example/searx-html.webp';

  const fetchMock: typeof fetch = async (input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (url.includes('serper.dev')) {
      return Response.json({
        images: [
          {
            title: 'Shared Diagram',
            link: 'https://docs.example/diagram',
            imageUrl: sharedUrl,
            thumbnailUrl: 'https://media.example/shared-thumb.png',
            imageWidth: 800,
            imageHeight: 600,
            source: 'docs.example',
          },
        ],
      });
    }
    if (url.includes('search.brave.com')) {
      return Response.json({
        results: [
          {
            title: 'Shared Diagram (Brave)',
            url: 'https://docs.example/diagram',
            source: 'docs.example',
            properties: { url: sharedUrl, width: 800, height: 600 },
            thumbnail: { src: 'https://media.example/brave-thumb.png' },
          },
          {
            title: 'Brave Only Photo',
            url: 'https://photos.example/brave',
            source: 'photos.example',
            properties: { url: braveOnlyUrl, width: 1024, height: 768 },
            thumbnail: { src: 'https://media.example/brave-only-thumb.jpg' },
          },
        ],
      });
    }
    if (url.includes('searx.example')) {
      const html = `<html><body>
        <article class="result result-images">
          <a href="https://gallery.example/item">
            <img class="image_thumbnail" src="https://media.example/searx-thumb.webp" alt="SearX HTML Photo" />
          </a>
          <a class="result_source" href="${searxOnlyUrl}">SearX HTML Photo</a>
        </article>
      </body></html>`;
      return new Response(html, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } });
    }
    return new Response('not found', { status: 404 });
  };

  const out = await executeSearchCall({
    payload: {
      query: 'architecture diagram',
      searchType: 'images',
      mode: 'rrf',
      maxResults: 10,
      cacheImages: false,
      providers: ['serper', 'brave', 'searxng'],
    },
    env: {
      SERPER_API_KEY: 's'.repeat(16),
      BRAVE_API_KEY: 'b'.repeat(16),
      SEARXNG_URL: 'https://searx.example',
    },
    providerFetchFn: fetchMock,
  });

  assert.equal(out.status, 200);
  assert.equal(out.body.ok, true);
  assert.equal(out.body.searchType, 'images');
  const results = out.body.results as Array<Record<string, unknown>>;
  const images = out.body.images as Array<Record<string, unknown>>;
  assert.ok(Array.isArray(results) && results.length >= 2);
  assert.deepEqual(images, results);

  const sharedHits = results.filter((r) => r.imageUrl === sharedUrl);
  assert.equal(sharedHits.length, 1, 'identical imageUrl must be deduplicated by RRF');
  const top = results[0]!;
  assert.equal(top.imageUrl, sharedUrl, 'hit returned by multiple providers should rank first');
  assert.equal(top.imageWidth, 800);
  assert.equal(top.imageHeight, 600);
  const providers = (top.providers as string[]) ?? [];
  assert.ok(providers.includes('serper-images') || providers.includes('serper'));
  assert.ok(providers.includes('brave-images') || providers.includes('brave'));
});

test('SHA-256 R2 photo cache: initial PUT, TTL hit, unchanged noCache skips PUT, changed bytes updates R2', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const photoUrl = 'https://cdn.example/assets/logo.png';
  const png1 = makePng(1, 1, 0x22);
  const png2 = makePng(2, 2, 0x99);
  const sha1 = await sha256Hex(png1);
  const sha2 = await sha256Hex(png2);
  assert.notEqual(sha1, sha2);

  let currentBytes = png1;
  let currentEtag = '"v1"';
  let imageFetchCount = 0;

  const fetchMock: typeof fetch = async (input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (url.includes('serper.dev')) {
      return Response.json({
        images: [{ title: 'Logo', link: 'https://cdn.example/', imageUrl: photoUrl, source: 'cdn.example' }],
      });
    }
    if (url === 'https://cdn.example/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    if (url === photoUrl) {
      imageFetchCount++;
      return binaryResponse(currentBytes, 'image/png', { etag: currentEtag });
    }
    return new Response('not found', { status: 404 });
  };
  resetRobotsCacheForTests(fetchMock);

  const env = {
    SERPER_API_KEY: 's'.repeat(16),
    ARTIFACTS: r2.bucket,
    META: metaDb,
  };

  // 1. First image search: 1 HTTP fetch, 1 R2 PUT.
  const first = await executeSearchCall({
    payload: { query: 'logo', searchType: 'images', providers: ['serper'] },
    env,
    providerFetchFn: fetchMock,
  });
  assert.equal(first.status, 200);
  const h1 = (first.body.images as Array<Record<string, unknown>>)[0]!;
  assert.equal(imageFetchCount, 1);
  assert.equal(r2.putCount, 1);
  assert.equal(h1.photoCached, false);
  assert.equal(h1.photoR2Updated, true);
  assert.equal(h1.photoSha256, sha1);
  assert.equal(h1.imageMimeType, 'image/png');
  assert.equal(h1.imageBytes, png1.byteLength);
  assert.equal(h1.imageWidth, 1);
  assert.equal(h1.imageHeight, 1);
  assert.equal(h1.artifactUrl, `/v1/artifacts/${h1.artifactId}`);

  const read1 = await readVerifiedArtifactFromR2({ bucket: r2.bucket, blobSha256: String(h1.artifactId) });
  assert.equal(read1.ok, true);
  if (read1.ok) assert.deepEqual(read1.bytes, png1);

  // 2. Second search within TTL: 0 HTTP fetches, 0 new R2 PUTs.
  imageFetchCount = 0;
  const second = await executeSearchCall({
    payload: { query: 'logo', searchType: 'images', providers: ['serper'] },
    env,
    providerFetchFn: fetchMock,
  });
  assert.equal(second.status, 200);
  const h2 = (second.body.images as Array<Record<string, unknown>>)[0]!;
  assert.equal(imageFetchCount, 0);
  assert.equal(r2.putCount, 1);
  assert.equal(h2.photoCached, true);
  assert.equal(h2.photoR2Updated, false);
  assert.equal(h2.artifactId, h1.artifactId);

  // 3. Third search with noCache: true and UNCHANGED bytes: 1 HTTP fetch, ZERO new R2 PUTs.
  imageFetchCount = 0;
  const third = await executeSearchCall({
    payload: { query: 'logo', searchType: 'images', providers: ['serper'], noCache: true },
    env,
    providerFetchFn: fetchMock,
  });
  assert.equal(third.status, 200);
  const h3 = (third.body.images as Array<Record<string, unknown>>)[0]!;
  assert.equal(imageFetchCount, 1);
  assert.equal(r2.putCount, 1, 'unchanged SHA-256 bytes must skip R2 PUT');
  assert.equal(h3.photoCached, true);
  assert.equal(h3.photoR2Updated, false);
  assert.equal(h3.photoSha256, sha1);
  assert.equal(h3.artifactId, h1.artifactId);

  // 4. Fourth search with noCache: true and CHANGED bytes: 1 HTTP fetch, 2nd R2 PUT.
  currentBytes = png2;
  currentEtag = '"v2"';
  imageFetchCount = 0;
  const fourth = await executeSearchCall({
    payload: { query: 'logo', searchType: 'images', providers: ['serper'], noCache: true },
    env,
    providerFetchFn: fetchMock,
  });
  assert.equal(fourth.status, 200);
  const h4 = (fourth.body.images as Array<Record<string, unknown>>)[0]!;
  assert.equal(imageFetchCount, 1);
  assert.equal(r2.putCount, 2, 'changed SHA-256 bytes must write updated artifact to R2');
  assert.equal(h4.photoCached, false);
  assert.equal(h4.photoR2Updated, true);
  assert.equal(h4.photoSha256, sha2);
  assert.notEqual(h4.artifactId, h1.artifactId);
  assert.equal(h4.imageWidth, 2);
  assert.equal(h4.imageHeight, 2);

  const read2 = await readVerifiedArtifactFromR2({ bucket: r2.bucket, blobSha256: String(h4.artifactId) });
  assert.equal(read2.ok, true);
  if (read2.ok) assert.deepEqual(read2.bytes, png2);
});

test('photo cache supports 304 revalidation, cross-URL SHA-256 dedup, robots.txt disallow, and format checks', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const jpeg = makeJpeg(16, 12);
  const gif = makeGif(10, 8);
  const webp = makeWebp(20, 14);
  const avif = makeAvif();
  const fakeSvg = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>');
  const fakeHtml = new TextEncoder().encode('<!doctype html><html><body>not a png</body></html>');

  let blockedFetches = 0;
  let etagSeenOnRevalidate = '';
  let return304 = false;

  const fetchMock: typeof fetch = async (input, init) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (url.includes('serper.dev')) {
      return Response.json({
        images: [
          { title: 'Dup A', link: 'https://a.example/', imageUrl: 'https://img.example/dup-a.jpg', source: 'img.example' },
          { title: 'Dup B', link: 'https://b.example/', imageUrl: 'https://img.example/dup-b.jpg', source: 'img.example' },
          { title: 'GIF', link: 'https://g.example/', imageUrl: 'https://img.example/anim.gif', source: 'img.example' },
          { title: 'WebP', link: 'https://w.example/', imageUrl: 'https://img.example/pic.webp', source: 'img.example' },
          { title: 'AVIF', link: 'https://v.example/', imageUrl: 'https://img.example/pic.avif', source: 'img.example' },
          { title: 'Blocked', link: 'https://r.example/', imageUrl: 'https://img.example/blocked/secret.png', source: 'img.example' },
          { title: 'Fake SVG', link: 'https://s.example/', imageUrl: 'https://img.example/fake-svg.png', source: 'img.example' },
          { title: 'Fake HTML', link: 'https://h.example/', imageUrl: 'https://img.example/fake-html.png', source: 'img.example' },
        ],
      });
    }
    if (url === 'https://img.example/robots.txt') {
      return new Response('User-agent: *\nDisallow: /blocked/\n', { status: 200 });
    }
    if (url === 'https://img.example/blocked/secret.png') {
      blockedFetches++;
      return binaryResponse(jpeg, 'image/png');
    }
    if (url === 'https://img.example/dup-a.jpg') {
      const hdrs = new Headers(init?.headers);
      if (hdrs.get('if-none-match')) etagSeenOnRevalidate = hdrs.get('if-none-match')!;
      if (return304) return new Response(null, { status: 304, headers: { etag: '"dup-v1"' } });
      return binaryResponse(jpeg, 'image/jpeg', { etag: '"dup-v1"' });
    }
    if (url === 'https://img.example/dup-b.jpg') return binaryResponse(jpeg, 'image/jpeg');
    if (url === 'https://img.example/anim.gif') return binaryResponse(gif, 'image/gif');
    if (url === 'https://img.example/pic.webp') return binaryResponse(webp, 'image/webp');
    if (url === 'https://img.example/pic.avif') return binaryResponse(avif, 'image/avif');
    if (url === 'https://img.example/fake-svg.png') return binaryResponse(fakeSvg, 'image/png');
    if (url === 'https://img.example/fake-html.png') return binaryResponse(fakeHtml, 'image/png');
    return new Response('not found', { status: 404 });
  };
  resetRobotsCacheForTests(fetchMock);

  const env = { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: metaDb };
  const first = await executeSearchCall({
    payload: { query: 'formats', searchType: 'images', maxResults: 10, providers: ['serper'] },
    env,
    providerFetchFn: fetchMock,
  });
  assert.equal(first.status, 200);
  const byUrl = new Map((first.body.images as Array<Record<string, unknown>>).map((h) => [String(h.imageUrl), h]));

  // Only 4 unique valid blobs stored (jpeg once across dup-a + dup-b, gif, webp, avif).
  assert.equal(r2.putCount, 4);
  assert.equal(blockedFetches, 0, 'robots.txt Disallow: /blocked/ must prevent photo fetch');
  assert.equal(byUrl.get('https://img.example/dup-a.jpg')?.artifactId, byUrl.get('https://img.example/dup-b.jpg')?.artifactId);
  assert.equal(byUrl.get('https://img.example/anim.gif')?.imageMimeType, 'image/gif');
  assert.equal(byUrl.get('https://img.example/pic.webp')?.imageMimeType, 'image/webp');
  const avifHit = byUrl.get('https://img.example/pic.avif')!;
  assert.equal(avifHit.imageMimeType, 'image/avif');
  assert.equal(byUrl.get('https://img.example/blocked/secret.png')?.artifactId, undefined);
  assert.equal(byUrl.get('https://img.example/fake-svg.png')?.artifactId, undefined);
  assert.equal(byUrl.get('https://img.example/fake-html.png')?.artifactId, undefined);

  // Verify readArtifactPage detects AVIF and returns native MCP image block.
  const avifPage = await readArtifactPage({
    bucket: r2.bucket,
    blobSha256: String(avifHit.artifactId),
    allowImageBlock: true,
  });
  assert.equal(avifPage.ok, true);
  if (avifPage.ok) {
    assert.equal(avifPage.page.format, 'image');
    assert.equal(avifPage.page.mimeType, 'image/avif');
    assert.equal(avifPage.page._mcpImageMimeType, 'image/avif');
  }

  // Trigger conditional 304 revalidation on dup-a.jpg.
  return304 = true;
  const second = await executeSearchCall({
    payload: { query: 'formats', searchType: 'images', maxResults: 10, providers: ['serper'], noCache: true },
    env,
    providerFetchFn: fetchMock,
  });
  assert.equal(second.status, 200);
  assert.equal(etagSeenOnRevalidate, '"dup-v1"');
  assert.equal(r2.putCount, 4, '304 revalidation must not write to R2');
  const revalidated = (second.body.images as Array<Record<string, unknown>>).find(
    (h) => h.imageUrl === 'https://img.example/dup-a.jpg',
  )!;
  assert.equal(revalidated.photoCached, true);
  assert.equal(revalidated.photoR2Updated, false);
});

test('private image search isolates cached_photos and R2 objects under private/<user>/', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const png = makePng(1, 1, 0x77);
  const imgUrl = 'https://priv.example/member-photo.png';

  const fetchMock: typeof fetch = async (input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (url.includes('serper.dev')) {
      return Response.json({
        images: [{ title: 'Private Photo', link: 'https://priv.example/', imageUrl: imgUrl, source: 'priv.example' }],
      });
    }
    if (url === 'https://priv.example/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    if (url === imgUrl) return binaryResponse(png, 'image/png');
    return new Response('not found', { status: 404 });
  };
  resetRobotsCacheForTests(fetchMock);

  const res = await executeSearchCall({
    payload: { query: 'member photo', searchType: 'images', visibility: 'private', providers: ['serper'] },
    userId: 'gh_101',
    env: { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: metaDb },
    providerFetchFn: fetchMock,
  });
  assert.equal(res.status, 200);
  assert.equal(r2.putCount, 1);
  assert.ok(r2.putKeys[0]?.startsWith('private/gh_101/'), `expected private/gh_101/ prefix, got ${r2.putKeys[0]}`);

  const artifactId = String((res.body.images as Array<Record<string, unknown>>)[0]?.artifactId ?? '');
  assert.ok(artifactId.length === 64);

  const ownerRead = await readArtifactPage({ bucket: r2.bucket, blobSha256: artifactId, userId: 'gh_101' });
  assert.equal(ownerRead.ok, true);
  const otherRead = await readArtifactPage({ bucket: r2.bucket, blobSha256: artifactId, userId: 'gh_202' });
  assert.equal(otherRead.ok, false);
  if (!otherRead.ok) assert.equal(otherRead.status, 404);
});

test('Firecrawl /v2/search and /compat/firecrawl/v2/search support images and mixed sources', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const png = makePng(1, 1, 0x33);

  const origFetch = globalThis.fetch;
  globalThis.fetch = (async (input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (url.includes('google.serper.dev/images')) {
      return Response.json({
        images: [
          {
            title: 'Cat Photo',
            link: 'https://cats.example/1',
            imageUrl: 'https://cats.example/1.png',
            imageWidth: 320,
            imageHeight: 240,
            source: 'cats.example',
          },
          {
            title: 'Cat Photo 2',
            link: 'https://cats.example/2',
            imageUrl: 'https://cats.example/2.png',
            imageWidth: 640,
            imageHeight: 480,
            source: 'cats.example',
          },
        ],
      });
    }
    if (url.includes('google.serper.dev/news')) {
      return Response.json({
        news: [{ title: 'Cat News', link: 'https://news.example/cats', snippet: 'Latest feline update.' }],
      });
    }
    if (url.includes('google.serper.dev/search')) {
      return Response.json({
        organic: [{ title: 'Cat Guide', link: 'https://web.example/cats', snippet: 'Complete guide.' }],
      });
    }
    if (url === 'https://cats.example/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    if (url === 'https://cats.example/1.png' || url === 'https://cats.example/2.png') {
      return binaryResponse(png, 'image/png');
    }
    return new Response('not found', { status: 404 });
  }) as typeof fetch;

  try {
    const oauthStore = createMemoryOAuthStore();
    const askNode = async () => ({ status: 200, via: 'hub', body: { ok: true } });

    const imgResp = await handleCompatRoutes({
      request: new Request('https://hub.example/v2/search', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${TEST_CALLER_TOKEN}`,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ query: 'cats', sources: ['images'], limit: 5 }),
      }),
      url: new URL('https://hub.example/v2/search'),
      env: {
        CALLER_TOKEN: TEST_CALLER_TOKEN,
        SERPER_API_KEY: 's'.repeat(16),
        ARTIFACTS: r2.bucket,
        META: metaDb,
      },
      oauthStore,
      askNode,
    });
    assert.ok(imgResp);
    assert.equal(imgResp.status, 200);
    const imgJson = (await imgResp.json()) as { success: boolean; data: { images?: Array<Record<string, unknown>> } };
    assert.equal(imgJson.success, true);
    assert.ok(Array.isArray(imgJson.data.images) && imgJson.data.images.length === 2);
    assert.equal(imgJson.data.images[0]?.position, 1);
    assert.equal(imgJson.data.images[1]?.position, 2);

    const mixedResp = await handleCompatRoutes({
      request: new Request('https://hub.example/compat/firecrawl/v2/search', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${TEST_CALLER_TOKEN}`,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ query: 'cats', sources: ['web', 'images', 'news'], limit: 5 }),
      }),
      url: new URL('https://hub.example/compat/firecrawl/v2/search'),
      env: {
        CALLER_TOKEN: TEST_CALLER_TOKEN,
        SERPER_API_KEY: 's'.repeat(16),
        ARTIFACTS: r2.bucket,
        META: metaDb,
      },
      oauthStore,
      askNode,
    });
    assert.ok(mixedResp);
    assert.equal(mixedResp.status, 200);
    const mixedJson = (await mixedResp.json()) as {
      success: boolean;
      data: {
        web?: Array<Record<string, unknown>>;
        images?: Array<Record<string, unknown>>;
        news?: Array<Record<string, unknown>>;
      };
    };
    assert.equal(mixedJson.success, true);
    assert.ok(Array.isArray(mixedJson.data.web) && mixedJson.data.web.length === 1);
    assert.ok(Array.isArray(mixedJson.data.images) && mixedJson.data.images.length === 2);
    assert.ok(Array.isArray(mixedJson.data.news) && mixedJson.data.news.length === 1);
    assert.equal(mixedJson.data.images[0]?.position, 1);
  } finally {
    globalThis.fetch = origFetch;
  }
});

test('crawl:read-only caller cannot trigger outbound photo fetches', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  let photoFetches = 0;

  const fetchMock: typeof fetch = async (input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (url.includes('serper.dev')) {
      return Response.json({
        images: [{ title: 'Logo', link: 'https://cdn.example/', imageUrl: 'https://cdn.example/logo.png', source: 'cdn.example' }],
      });
    }
    photoFetches++;
    return binaryResponse(makePng(1, 1, 0x11), 'image/png');
  };
  resetRobotsCacheForTests(fetchMock);

  const out = await executeSearchCall({
    payload: { query: 'logo', searchType: 'images', providers: ['serper'] },
    env: { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: metaDb },
    callerScopes: ['crawl:read'],
    providerFetchFn: fetchMock,
  });
  assert.equal(out.status, 200);
  assert.equal(photoFetches, 0);
  assert.equal(r2.putCount, 0);
  const first = (out.body.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(first.artifactId, undefined);
});

test('photo cache rejects selfHost, subdomains, non-HTTPS, non-443, and text/html responses with photoSkipped', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const png = makePng(2, 2, 0x44);
  let outboundCalls = 0;

  const fetchMock: typeof fetch = async (input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    outboundCalls++;
    if (url === 'https://html.example/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    if (url === 'https://html.example/sneaky.png') return binaryResponse(png, 'text/html; charset=utf-8');
    return new Response('not found', { status: 404 });
  };
  resetRobotsCacheForTests(fetchMock);

  const results: Array<Record<string, unknown>> = [
    { imageUrl: 'https://hub.example.net/self.png' },
    { imageUrl: 'https://cdn.hub.example.net/sub.png' },
    { imageUrl: 'http://plain.example/a.png' },
    { imageUrl: 'https://port.example:8443/a.png' },
    { imageUrl: 'https://html.example/sneaky.png' },
  ];
  await cacheSearchPhotos({
    results,
    env: { ARTIFACTS: r2.bucket, META: metaDb },
    isPrivate: false,
    selfHost: 'hub.example.net',
    fetchFn: fetchMock,
  });
  assert.equal(results[0]!.photoSkipped, 'invalid_url');
  assert.equal(results[1]!.photoSkipped, 'invalid_url');
  assert.equal(results[2]!.photoSkipped, 'invalid_url');
  assert.equal(results[3]!.photoSkipped, 'invalid_url');
  assert.equal(results[4]!.photoSkipped, 'not_image');
  assert.equal(outboundCalls, 2, 'only html.example robots.txt and image should be fetched');
  assert.equal(r2.putCount, 0);
});

test('readArtifactPage sniffs miaf+avif and cacheSearchPhotos dispatches via node when no test fetch override exists', async () => {
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const miafAvif = new Uint8Array([
    0x00, 0x00, 0x00, 0x18,
    0x66, 0x74, 0x79, 0x70,
    0x6d, 0x69, 0x61, 0x66,
    0x00, 0x00, 0x00, 0x00,
    0x6d, 0x69, 0x66, 0x31,
    0x61, 0x76, 0x69, 0x66,
  ]);
  const dispatchedBodies: Array<Record<string, unknown>> = [];
  const results: Array<Record<string, unknown>> = [
    { imageUrl: 'https://media.example/miaf.avif' },
  ];
  await cacheSearchPhotos({
    results,
    env: { ARTIFACTS: r2.bucket, META: metaDb },
    isPrivate: false,
    selfHost: 'hub.example.net',
    dispatchFetch: async (rawBody) => {
      dispatchedBodies.push(JSON.parse(rawBody) as Record<string, unknown>);
      return {
        ok: true,
        status: 200,
        bodyText: JSON.stringify({
          results: [
            {
              id: 'photo-1',
              status: 200,
              outcome: 'ok',
              contentType: 'image/avif',
              bodyEncoding: 'base64',
              body: bytesToBase64(miafAvif),
              etag: '"miaf-1"',
            },
          ],
        }),
      };
    },
  });
  assert.equal(dispatchedBodies.length, 1);
  const opts = dispatchedBodies[0]!.options as Record<string, unknown>;
  assert.equal(opts.respectRobots, true);
  assert.equal(opts.pauseMs, 1000);
  assert.equal(opts.includeBody, true);
  assert.equal(results[0]!.imageMimeType, 'image/avif');
  assert.equal(results[0]!.photoCached, false);
  assert.equal(results[0]!.photoR2Updated, true);

  const page = await readArtifactPage({
    bucket: r2.bucket,
    blobSha256: String(results[0]!.artifactId),
    allowImageBlock: true,
  });
  assert.equal(page.ok, true);
  if (page.ok) {
    assert.equal(page.page.format, 'image');
    assert.equal(page.page.mimeType, 'image/avif');
    assert.equal(page.page._mcpImageMimeType, 'image/avif');
  }

  // Verify pruneExpiredCachedPhotos removes rows older than 30 days and keeps fresh ones.
  const oldTs = Date.now() - 31 * 24 * 3_600_000;
  await metaDb
    .prepare(
      `INSERT INTO cached_photos (
        url_key, scope_prefix, image_url, content_sha256, blob_sha256, r2_key, mime_type, format,
        bytes, width, height, etag, last_modified, checked_at, updated_at
      ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
    )
    .bind('public:old', 'public', 'https://old.example/a.avif', 'a'.repeat(64), 'b'.repeat(64), 'k', 'image/avif', 'avif', 24, 0, 0, '', '', oldTs, oldTs)
    .run();
  const pruned = await pruneExpiredCachedPhotos(metaDb);
  assert.equal(pruned, 1);
  const remaining = await metaDb.prepare('SELECT COUNT(*) AS cnt FROM cached_photos').first<{ cnt: number }>();
  assert.equal(remaining?.cnt, 1);
});
