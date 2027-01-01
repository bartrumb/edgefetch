/**
 * Image search: RRF fusion, the pictures that nodes fetch for the hits and the hub stores under the SHA-256 of their
 * bytes (robots.txt, formats, private storage, cleanup, serving), and Firecrawl v2 search compatibility
 * (`sources: ["images"]` and mixed sources).
 */
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';
import { gzipSync } from 'node:zlib';
import './stubs/cf-storage-mocks';

import type { ArtifactDispatchPolicy } from '../src/agent-hub';
import { readArtifactPage, servePhoto } from '../src/artifact-read';
import { handleAgentArtifactUpload } from '../src/artifact-upload';
import { sha256Hex } from '../src/bytes';
import { handleCompatRoutes } from '../src/compat';
import { cacheSearchPhotos, type PhotoDispatchFn, pruneExpiredCachedPhotos } from '../src/photo-cache';
import { r2PhotoKey } from '../src/storage';
import { connectTestNode } from './helpers/test-node.mjs';
import { executeSearchCall, resetSearchProviderPacingForTests } from '../src/web-search';
import { callCoreWasm } from '../src/wasm-bridge';
import { LocalAgentHubCoordinator, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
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

/**
 * A bucket that checks a written object against its declared SHA-256, as R2 does, and answers ranges and conditions.
 * Like the R2 of workerd's simulator, it does not say which range it returned when the range came as headers.
 */
function createCountingR2Bucket() {
  type Stored = { bytes: Uint8Array; customMetadata: Record<string, string>; httpMetadata: { contentType?: string }; httpEtag: string };
  const objects = new Map<string, Stored>();
  const putKeys: string[] = [];
  const about = (hit: Stored) => ({ size: hit.bytes.byteLength, customMetadata: hit.customMetadata, httpMetadata: hit.httpMetadata, httpEtag: hit.httpEtag });
  const bucket = {
    async head(key: string) {
      const hit = objects.get(key);
      return hit ? about(hit) : null;
    },
    async get(key: string, options: { range?: Headers | { offset?: number; length?: number; suffix?: number }; onlyIf?: Headers } = {}) {
      const hit = objects.get(key);
      if (!hit) return null;
      if (options.onlyIf?.get('if-none-match') === hit.httpEtag) return about(hit);
      if (options.onlyIf?.has('if-match') && options.onlyIf.get('if-match') !== hit.httpEtag) return about(hit);
      const size = hit.bytes.byteLength;
      const asHeader = options.range instanceof Headers ? /^bytes=(\d+)-(\d+)$/.exec(options.range.get('range') ?? '') : null;
      const range = asHeader ? { offset: Number(asHeader[1]), length: Number(asHeader[2]) - Number(asHeader[1]) + 1 } : options.range instanceof Headers ? undefined : options.range;
      const start = range?.suffix !== undefined ? Math.max(0, size - range.suffix) : (range?.offset ?? 0);
      if (range && start >= size) throw new Error('get: The requested range is not satisfiable (10039)');
      const bytes = hit.bytes.subarray(start, range?.suffix !== undefined ? size : start + (range?.length ?? size - start));
      return {
        ...about(hit),
        ...(range && !(options.range instanceof Headers) ? { range } : {}),
        body: new Blob([bytes as BlobPart]).stream(),
        arrayBuffer: async () => bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength),
        text: async () => new TextDecoder().decode(bytes),
        json: async () => JSON.parse(new TextDecoder().decode(bytes)),
      };
    },
    async put(
      key: string,
      value: Uint8Array | string | ReadableStream<Uint8Array>,
      opts: { sha256?: string; customMetadata?: Record<string, string>; httpMetadata?: { contentType?: string } } = {},
    ) {
      const bytes =
        typeof value === 'string' ? new TextEncoder().encode(value) : value instanceof ReadableStream ? new Uint8Array(await new Response(value).arrayBuffer()) : new Uint8Array(value);
      const sha256 = createHash('sha256').update(bytes).digest('hex');
      if (opts.sha256 && opts.sha256 !== sha256) throw new Error('put: The SHA-256 checksum you specified did not match what we received.');
      putKeys.push(key);
      objects.set(key, { bytes, customMetadata: opts.customMetadata ?? {}, httpMetadata: opts.httpMetadata ?? {}, httpEtag: `"${sha256.slice(0, 32)}"` });
      return {};
    },
    async delete(keys: string | string[]) {
      for (const key of [keys].flat()) objects.delete(key);
    },
  } as unknown as R2Bucket;

  return {
    bucket,
    objects,
    putKeys,
    get putCount() {
      return putKeys.length;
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

/**
 * A node for the pictures: the real Go node fetches them from `site` (robots.txt, redirects, pace and size limits are
 * its own), and what it fetched is then uploaded as a node with artifact uploads does it (`newR2ArtifactSink` in
 * internal/agent: gzip, `PUT /agent/artifacts/<hash of the gzip>`), to the hub's real upload route.
 */
function connectPhotoNode(site: typeof fetch, bucket: R2Bucket) {
  const node = { fetchSite: site, search: async () => ({ status: 503, results: [], failedProviders: 0 }), userAgent: undefined, waits: false };
  const ask = connectTestNode(node);
  const calls: Array<{ requests: Array<Record<string, unknown>>; options: Record<string, unknown> }> = [];
  const policies: ArtifactDispatchPolicy[] = [];
  const dispatchFetch: PhotoDispatchFn = async (rawBody, _trace, policy) => {
    void node; // the connection lives as long as this object
    const call = JSON.parse(rawBody);
    calls.push(call);
    policies.push(policy);
    const reply = JSON.parse(await ask({ call })) as { results: Array<Record<string, unknown>> };
    for (const result of reply.results) {
      if (typeof result.body !== 'string' || result.body === '') continue;
      const content = result.bodyEncoding === 'base64' ? Buffer.from(result.body, 'base64') : Buffer.from(result.body, 'utf8');
      delete result.body;
      delete result.bodyEncoding;
      const gz = gzipSync(content);
      const blobSha256 = createHash('sha256').update(gz).digest('hex');
      const contentSha256 = createHash('sha256').update(content).digest('hex');
      const res = await handleAgentArtifactUpload({
        request: new Request(`https://hub.example.com/agent/artifacts/${blobSha256}`, {
          method: 'PUT',
          headers: {
            'content-length': String(gz.byteLength), 'x-content-sha256': contentSha256, 'x-content-bytes': String(content.byteLength),
            'x-artifact-retention': policy.retention, 'x-job-id': 'j', 'x-job-nonce': 'n', 'x-request-id': String(result.id),
          },
          body: new Uint8Array(gz),
        }),
        blobSha256, siteId: 'test-node', bucket,
        // What the coordinator answers for a job with this policy (`AgentHubEngine.authorizeArtifactUpload`).
        authorizeJobUpload: async () => ({ ok: true, ...(policy.photo ? { photo: policy.photo } : {}) }),
      });
      if (res.ok) {
        result.artifact = { blobSha256, contentSha256, contentBytes: content.byteLength, storedBytes: gz.byteLength, encoding: 'gzip', retention: policy.retention };
      } else {
        result.bodyOmitted = true;
        result.artifactError = `HTTP ${res.status}: ${await res.text()}`;
      }
    }
    return { ok: true, siteId: 'test-node', bodyText: JSON.stringify(reply) };
  };
  return { dispatchFetch, calls, policies };
}

const urlOf = (input: RequestInfo | URL): string => (typeof input === 'string' ? input : input instanceof URL ? input.href : input.url);

/** The search provider, and nothing else: a request for anything but the provider fails the test. */
function serperWith(images: Array<Record<string, unknown>>): typeof fetch {
  return async (input) => {
    const url = urlOf(input);
    assert.ok(url.includes('serper.dev'), `the hub itself requested ${url}`);
    return Response.json({ images });
  };
}

test('a node fetches a picture once; it is stored as it came, revalidated with its ETag, and replaced when it changes', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const photoUrl = 'https://cdn.example/assets/logo.png';
  const png1 = makePng(1, 1, 0x22);
  const png2 = makePng(2, 2, 0x99);
  const sha1 = await sha256Hex(png1);
  const sha2 = await sha256Hex(png2);

  let currentBytes = png1;
  let currentEtag = '"v1"';
  const seen: string[] = [];
  const site: typeof fetch = async (input, init) => {
    const url = urlOf(input);
    seen.push(url);
    if (url === 'https://cdn.example/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    if (url !== photoUrl) return new Response('not found', { status: 404 });
    if (new Headers(init?.headers).get('if-none-match') === currentEtag) return new Response(null, { status: 304, headers: { etag: currentEtag } });
    return binaryResponse(currentBytes, 'image/png', { etag: currentEtag });
  };
  const node = connectPhotoNode(site, r2.bucket);
  const search = (payload: Record<string, unknown> = {}) =>
    executeSearchCall({
      payload: { query: 'logo', searchType: 'images', providers: ['serper'], ...payload },
      env: { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: metaDb },
      providerFetchFn: serperWith([{ title: 'Logo', link: 'https://cdn.example/', imageUrl: photoUrl, source: 'cdn.example' }]),
      dispatchFetch: node.dispatchFetch,
    }).then((out) => (out.body.images as Array<Record<string, unknown>>)[0]!);
  const photoFetches = () => seen.filter((url) => url === photoUrl).length;

  // 1. The first search: the node fetches the picture and uploads it.
  const h1 = await search();
  assert.equal(h1.photoSkipped, undefined);
  assert.deepEqual(
    { cached: h1.photoCached, updated: h1.photoR2Updated, sha: h1.photoSha256, id: h1.artifactId, url: h1.artifactUrl, mime: h1.imageMimeType, bytes: h1.imageBytes, w: h1.imageWidth, h: h1.imageHeight },
    { cached: false, updated: true, sha: sha1, id: sha1, url: `/v1/artifacts/${sha1}?format=image`, mime: 'image/png', bytes: png1.byteLength, w: 1, h: 1 },
  );
  assert.deepEqual(r2.putKeys, [r2PhotoKey(sha1)]);
  assert.deepEqual(r2.objects.get(r2PhotoKey(sha1))?.bytes, png1, 'the stored object is the picture itself, not a gzip of it');
  assert.equal(photoFetches(), 1);
  // What the node was asked: one binary request that obeys robots.txt and the host's pace.
  const { requests, options } = node.calls[0]!;
  assert.deepEqual(requests, [{ id: 'photo-1', url: photoUrl, kind: 'binary', accept: 'image/avif,image/webp,image/png,image/jpeg,image/gif,*/*;q=0.5' }]);
  assert.deepEqual({ robots: options.respectRobots, pauseMs: options.pauseMs, maxBytes: options.maxBytes, retries: options.retries }, { robots: true, pauseMs: 1000, maxBytes: 8 << 20, retries: 0 });
  assert.deepEqual(node.policies[0], { mode: 'r2', retention: 'stored', maxContentBytes: 8 << 20, photo: {} });

  // 2. Within a day: no node, no request, no write.
  const h2 = await search();
  assert.deepEqual({ cached: h2.photoCached, updated: h2.photoR2Updated, id: h2.artifactId }, { cached: true, updated: false, id: sha1 });
  assert.equal(node.calls.length, 1);

  // 3. `noCache` asks again, with the ETag: the site answers 304 and nothing is uploaded.
  const h3 = await search({ noCache: true });
  assert.equal(node.calls[1]!.requests[0]!.ifNoneMatch, '"v1"');
  assert.deepEqual({ cached: h3.photoCached, updated: h3.photoR2Updated, sha: h3.photoSha256 }, { cached: true, updated: false, sha: sha1 });
  assert.equal(r2.putCount, 1);

  // 4. The picture changed: the new one is stored, and the old one goes, as no result names it any more.
  currentBytes = png2;
  currentEtag = '"v2"';
  const h4 = await search({ noCache: true });
  assert.deepEqual({ cached: h4.photoCached, updated: h4.photoR2Updated, sha: h4.photoSha256, w: h4.imageWidth }, { cached: false, updated: true, sha: sha2, w: 2 });
  assert.deepEqual([...r2.objects.keys()], [r2PhotoKey(sha2)]);

  // The hub serves it from the bucket: whole, in part, and not at all to a caller who has it.
  const get = (headers: Record<string, string> = {}) =>
    servePhoto({ request: new Request(`https://hub.example.com${String(h4.artifactUrl)}`, { headers }), sha256: sha2, bucket: r2.bucket });
  const whole = await get();
  assert.deepEqual([whole.status, whole.headers.get('content-type'), whole.headers.get('content-length'), whole.headers.get('x-content-type-options')], [200, 'image/png', String(png2.byteLength), 'nosniff']);
  assert.deepEqual(new Uint8Array(await whole.arrayBuffer()), png2);
  const part = await get({ range: 'bytes=1-3' });
  assert.deepEqual([part.status, part.headers.get('content-range')], [206, `bytes 1-3/${png2.byteLength}`]);
  // Every part says that it is one, so that no caller keeps it as the picture.
  const size = png2.byteLength;
  for (const [range, status, contentRange, length] of [
    ['bytes=-4', 206, `bytes ${size - 4}-${size - 1}/${size}`, 4],
    [`bytes=${size - 2}-`, 206, `bytes ${size - 2}-${size - 1}/${size}`, 2],
    [`bytes=2-${size + 50}`, 206, `bytes 2-${size - 1}/${size}`, size - 2],
    ['bytes=0-', 200, null, size],
    [`bytes=${size + 5}-`, 200, null, size],
    ['bytes=0-1,3-4', 200, null, size],
    ['lines=1-2', 200, null, size],
  ] as const) {
    const res = await get({ range });
    const body = new Uint8Array(await res.arrayBuffer());
    assert.deepEqual([res.status, res.headers.get('content-range'), res.headers.get('content-length'), body.byteLength], [status, contentRange, String(length), length], range);
  }
  assert.equal((await get({ 'if-match': '"another"' })).status, 412);
  assert.equal((await get({ 'if-match': '"another"', 'if-none-match': whole.headers.get('etag')! })).status, 412);
  assert.deepEqual(new Uint8Array(await part.arrayBuffer()), png2.subarray(1, 4));
  assert.equal((await get({ 'if-none-match': whole.headers.get('etag')! })).status, 304);
  assert.equal((await servePhoto({ request: new Request('https://hub.example.com/'), sha256: sha1, bucket: r2.bucket })).status, 404);

  // `read_artifact` still returns it as an image block.
  const page = await readArtifactPage({ bucket: r2.bucket, blobSha256: sha2, allowImageBlock: true });
  assert.equal(page.ok && page.page.format, 'image');
  assert.equal(page.ok && page.page._mcpImageMimeType, 'image/png');
});

test('formats, one object for the same bytes at two addresses, robots.txt, and bytes that are no picture', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const jpeg = makeJpeg(16, 12);
  // A JPEG whose size comes after 100 KiB of metadata, as cameras write them.
  const longJpeg = concatBytes(
    new Uint8Array([0xff, 0xd8]),
    ...Array.from({ length: 2 }, () => concatBytes(new Uint8Array([0xff, 0xe1, 0xc3, 0x52]), new Uint8Array(0xc350))),
    makeJpeg(768, 512).subarray(2),
  );
  const pictures: Record<string, [Uint8Array, string]> = {
    '/dup-a.jpg': [jpeg, 'image/jpeg'],
    '/dup-b.jpg': [jpeg, 'image/jpeg'],
    '/anim.gif': [makeGif(10, 8), 'image/gif'],
    '/pic.webp': [makeWebp(20, 14), 'image/webp'],
    '/pic.avif': [makeAvif(), 'image/avif'],
    '/camera.jpg': [longJpeg, 'image/jpeg'],
    '/blocked/secret.png': [jpeg, 'image/png'],
    '/fake-svg.png': [new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>'), 'image/png'],
    '/fake-html.png': [new TextEncoder().encode('<!doctype html><html><body>not a png</body></html>'), 'image/png'],
    '/page.png': [makePng(2, 2, 0x44), 'text/html; charset=utf-8'],
    '/gone.png': [makePng(3, 3, 0x55), 'image/png'],
  };
  const seen: string[] = [];
  const site: typeof fetch = async (input) => {
    const { pathname } = new URL(urlOf(input));
    seen.push(pathname);
    if (pathname === '/robots.txt') return new Response('User-agent: *\nDisallow: /blocked/\n', { status: 200 });
    const picture = pictures[pathname];
    if (pathname === '/gone.png') return new Response(new Uint8Array(picture![0]), { status: 404, headers: { 'content-type': picture![1] } });
    return picture ? binaryResponse(picture[0], picture[1]) : new Response('not found', { status: 404 });
  };
  const node = connectPhotoNode(site, r2.bucket);
  const out = await executeSearchCall({
    payload: { query: 'formats', searchType: 'images', maxResults: 11, providers: ['serper'] },
    env: { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: metaDb },
    providerFetchFn: serperWith(Object.keys(pictures).map((path, n) => ({ title: path, link: `https://p${n}.example/`, imageUrl: `https://img.example${path}`, source: 'img.example' }))),
    dispatchFetch: node.dispatchFetch,
  });
  const byPath = new Map((out.body.images as Array<Record<string, unknown>>).map((h) => [new URL(String(h.imageUrl)).pathname, h]));
  const got = Object.fromEntries(Object.keys(pictures).map((path) => [path, byPath.get(path)?.photoSkipped ?? byPath.get(path)?.imageMimeType]));
  assert.deepEqual(got, {
    '/dup-a.jpg': 'image/jpeg', '/dup-b.jpg': 'image/jpeg', '/anim.gif': 'image/gif', '/pic.webp': 'image/webp', '/pic.avif': 'image/avif',
    '/camera.jpg': 'image/jpeg', '/blocked/secret.png': 'robots_disallowed', '/fake-svg.png': 'not_image', '/fake-html.png': 'not_image', '/page.png': 'not_image',
    '/gone.png': 'http_error',
  });
  assert.deepEqual([byPath.get('/camera.jpg')!.imageWidth, byPath.get('/camera.jpg')!.imageHeight], [768, 512]);
  assert.equal(seen.includes('/blocked/secret.png'), false, 'robots.txt disallows it, so the node must not request it');
  // The same bytes at two addresses are one object; what is no picture leaves none.
  assert.equal(byPath.get('/dup-a.jpg')!.artifactId, byPath.get('/dup-b.jpg')!.artifactId);
  assert.deepEqual([byPath.get('/dup-a.jpg')!.photoCached, byPath.get('/dup-b.jpg')!.photoCached], [false, true]);
  assert.equal(r2.objects.size, 5);
  // The picture of an error page was uploaded before the result was judged, and is removed again.
  const errorPageKey = r2PhotoKey(createHash('sha256').update(pictures['/gone.png']![0]).digest('hex'));
  assert.deepEqual([r2.putKeys.includes(errorPageKey), r2.objects.has(errorPageKey)], [true, false]);
  const written = r2.putKeys.filter((key) => key === r2PhotoKey(String(byPath.get('/dup-a.jpg')!.artifactId)));
  assert.equal(written.length, 1, 'the second address with the same bytes writes nothing');
  assert.ok([...r2.objects.keys()].every((key) => key.startsWith('photos/sha256/')));

  const avif = await readArtifactPage({ bucket: r2.bucket, blobSha256: String(byPath.get('/pic.avif')!.artifactId), allowImageBlock: true });
  assert.equal(avif.ok && avif.page._mcpImageMimeType, 'image/avif');
});

test('a private search keeps its pictures under the user, and only that user reads them', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const png = makePng(1, 1, 0x77);
  const sha = await sha256Hex(png);
  const imgUrl = 'https://priv.example/member-photo.png';
  const site: typeof fetch = async (input) =>
    urlOf(input) === imgUrl ? binaryResponse(png, 'image/png') : new Response('User-agent: *\nAllow: /\n', { status: urlOf(input).endsWith('/robots.txt') ? 200 : 404 });
  const node = connectPhotoNode(site, r2.bucket);
  const res = await executeSearchCall({
    payload: { query: 'member photo', searchType: 'images', visibility: 'private', providers: ['serper'] },
    userId: 'gh_101',
    env: { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: metaDb },
    providerFetchFn: serperWith([{ title: 'Private Photo', link: 'https://priv.example/', imageUrl: imgUrl, source: 'priv.example' }]),
    dispatchFetch: node.dispatchFetch,
  });
  assert.equal((res.body.images as Array<Record<string, unknown>>)[0]?.artifactId, sha);
  assert.deepEqual(node.policies[0]!.photo, { userId: 'gh_101' });
  assert.deepEqual(r2.putKeys, [`photos/private/gh_101/sha256/${sha.slice(0, 2)}/${sha}`]);

  const read = (userId: string) => readArtifactPage({ bucket: r2.bucket, blobSha256: sha, userId });
  assert.equal((await read('gh_101')).ok, true);
  const other = await read('gh_202');
  assert.equal(!other.ok && other.status, 404);
  const serve = (userId: string) => servePhoto({ request: new Request('https://hub.example.com/'), sha256: sha, bucket: r2.bucket, userId });
  assert.deepEqual([(await serve('gh_101')).status, (await serve('gh_202')).status], [200, 404]);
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

test('a caller without crawl:fetch gets no pictures fetched', async () => {
  resetSearchProviderPacingForTests();
  const r2 = createCountingR2Bucket();
  const node = connectPhotoNode(async () => assert.fail('the node requested a picture'), r2.bucket);
  const out = await executeSearchCall({
    payload: { query: 'logo', searchType: 'images', providers: ['serper'] },
    env: { SERPER_API_KEY: 's'.repeat(16), ARTIFACTS: r2.bucket, META: createMetaD1() },
    callerScopes: ['crawl:read'],
    providerFetchFn: serperWith([{ title: 'Logo', link: 'https://cdn.example/', imageUrl: 'https://cdn.example/logo.png', source: 'cdn.example' }]),
    dispatchFetch: node.dispatchFetch,
  });
  assert.equal(out.status, 200);
  assert.equal(node.calls.length, 0);
  assert.equal(r2.putCount, 0);
  assert.equal((out.body.results as Array<Record<string, unknown>>)[0]!.artifactId, undefined);
});

test('without a node the hub fetches nothing itself, and every hit says why it has no picture', async () => {
  const r2 = createCountingR2Bucket();
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (input) => assert.fail(`the hub itself requested ${urlOf(input)}`);
  try {
    const results: Array<Record<string, unknown>> = [
      { imageUrl: 'https://hub.example.net/self.png' },
      { imageUrl: 'https://cdn.hub.example.net/sub.png' },
      { imageUrl: 'http://plain.example/a.png' },
      { imageUrl: 'https://port.example:8443/a.png' },
      { title: 'a hit without a picture' },
      ...Array.from({ length: 10 }, (_, n) => ({ imageUrl: `https://cdn.example/${n}.png` })),
    ];
    const env = { ARTIFACTS: r2.bucket, META: createMetaD1() };
    // No way to reach a node at all.
    await cacheSearchPhotos({ results, env, isPrivate: false, selfHost: 'hub.example.net' });
    const reasons = () => results.map((hit) => hit.photoSkipped);
    const want = ['invalid_url', 'invalid_url', 'invalid_url', 'invalid_url', undefined, ...Array.from({ length: 8 }, () => 'no_node'), 'over_limit', 'over_limit'];
    assert.deepEqual(reasons(), want);
    // A hub with no node connected.
    let asked = 0;
    await cacheSearchPhotos({
      results, env, isPrivate: false, selfHost: 'hub.example.net',
      dispatchFetch: async () => (asked++, { ok: false, status: 503, error: 'no_agents' }),
    });
    assert.deepEqual(reasons(), want);
    assert.equal(asked, 8, 'the hit without a picture does not count towards the 12');
    assert.equal(r2.putCount, 0);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test('an upload for a photo call is stored only when its bytes are a picture with the declared hash and size', async () => {
  const png = makePng(3, 3, 0x10);
  const sha = await sha256Hex(png);
  const upload = async (bytes: Uint8Array, claim: { sha256?: string; bytes?: number } = {}, body: Uint8Array = gzipSync(bytes)) => {
    const r2 = createCountingR2Bucket();
    let confirmed = 0;
    const blobSha256 = createHash('sha256').update(body).digest('hex');
    const res = await handleAgentArtifactUpload({
      request: new Request(`https://hub.example.com/agent/artifacts/${blobSha256}`, {
        method: 'PUT',
        headers: {
          'content-length': String(body.byteLength), 'x-content-sha256': claim.sha256 ?? (await sha256Hex(bytes)), 'x-content-bytes': String(claim.bytes ?? bytes.byteLength),
          'x-artifact-retention': 'stored', 'x-job-id': 'j', 'x-job-nonce': 'n', 'x-request-id': 'photo-1',
        },
        body: new Uint8Array(body),
      }),
      blobSha256, siteId: 's', bucket: r2.bucket,
      authorizeJobUpload: async (p) => (p.confirmOnly && confirmed++, { ok: true, photo: {} }),
    });
    return { status: res.status, error: ((await res.json()) as { error?: string }).error, objects: [...r2.objects.keys()], confirmed };
  };
  assert.deepEqual(await upload(png), { status: 200, error: undefined, objects: [r2PhotoKey(sha)], confirmed: 1 });
  const refused = (status: number, error: string) => ({ status, error, objects: [], confirmed: 0 });
  assert.deepEqual(await upload(new TextEncoder().encode('<!doctype html><title>no picture</title>')), refused(422, 'not_image'));
  assert.deepEqual(await upload(png, { sha256: 'a'.repeat(64) }), refused(400, 'content_sha256_mismatch'));
  assert.deepEqual(await upload(png, { bytes: png.byteLength - 1 }), refused(400, 'content_bytes_mismatch'));
  assert.deepEqual(await upload(png, { bytes: png.byteLength + 1 }), refused(400, 'content_bytes_mismatch'));
  assert.deepEqual(await upload(png, { bytes: (8 << 20) + 1 }), refused(413, 'content_bytes_exceeds_limit'));
  assert.deepEqual(await upload(png, {}, png), refused(400, 'corrupt_gzip'));
});

test('the cleanup removes a picture with the last row that names it', async () => {
  const r2 = createCountingR2Bucket();
  const metaDb = createMetaD1();
  const png = makePng(1, 1, 0x55);
  const sha = await sha256Hex(png);
  const site: typeof fetch = async (input) =>
    urlOf(input).endsWith('/robots.txt') ? new Response('', { status: 404 }) : binaryResponse(png, 'image/png');
  const node = connectPhotoNode(site, r2.bucket);
  const results: Array<Record<string, unknown>> = [{ imageUrl: 'https://a.example/one.png' }, { imageUrl: 'https://b.example/same.png' }];
  await cacheSearchPhotos({ results, env: { ARTIFACTS: r2.bucket, META: metaDb }, isPrivate: false, dispatchFetch: node.dispatchFetch });
  assert.deepEqual(results.map((hit) => hit.photoSha256), [sha, sha]);
  assert.deepEqual([...r2.objects.keys()], [r2PhotoKey(sha)]);

  const day = 24 * 3_600_000;
  const setChecked = (host: string, at: number) =>
    metaDb.prepare('UPDATE cached_photos SET checked_at = ? WHERE image_url LIKE ?').bind(at, `https://${host}/%`).run();
  // One of the two rows expires: the picture stays for the other.
  await setChecked('a.example', Date.now() - 31 * day);
  assert.equal(await pruneExpiredCachedPhotos(metaDb, r2.bucket), 1);
  assert.equal(r2.objects.size, 1);
  // The last one expires: the picture goes with it.
  await setChecked('b.example', Date.now() - 31 * day);
  assert.equal(await pruneExpiredCachedPhotos(metaDb, r2.bucket), 1);
  assert.equal(r2.objects.size, 0);
  assert.equal((await metaDb.prepare('SELECT COUNT(*) AS n FROM cached_photos').first<{ n: number }>())?.n, 0);
  assert.equal(await pruneExpiredCachedPhotos(metaDb, r2.bucket), 0);
});

test('the coordinator knows that a job uploads pictures and for whom, and the node is not told', async () => {
  const coordinator = new LocalAgentHubCoordinator(':memory:', { CALLER_TOKEN: 'photo-job-token-0123456789' });
  const hub = coordinator.hub;
  const node = coordinator.connectNode({ siteId: 'site-p', arch: 'amd64', version: '2.9.35', publicIp: '203.0.113.10', capabilities: 'artifacts-v1' });
  const url = 'https://cdn.example/a.png';
  const { call } = callCoreWasm<{ call: Record<string, unknown> }>('photo_inspect', { mode: 'call', ask: { url, maxSeconds: 5 } });
  const upload = { mode: 'r2' as const, retention: 'stored' as const, maxContentBytes: 8 << 20 };
  const dispatched = hub.dispatchFetch(JSON.stringify(call), {}, 'site-p', { ...upload, photo: { userId: 'gh_101' } });
  await new Promise((r) => setTimeout(r, 15));
  const frame = node.sentMessages.map((m) => JSON.parse(m) as { jobId?: string; jobNonce: string; artifacts?: unknown }).find((m) => m.jobId)!;
  assert.deepEqual(frame.artifacts, upload);

  const png = makePng(1, 1, 0x42);
  const artifact = {
    blobSha256: createHash('sha256').update(gzipSync(png)).digest('hex'),
    contentSha256: await sha256Hex(png),
    contentBytes: png.byteLength,
    storedBytes: gzipSync(png).byteLength,
    encoding: 'gzip',
    retention: 'stored',
  };
  const claim = { jobId: frame.jobId!, jobNonce: frame.jobNonce, requestId: 'photo-1', siteId: 'site-p', ...artifact };
  assert.deepEqual(await hub.authorizeArtifactUpload({ ...claim, retention: 'stored' }), { ok: true, photo: { userId: 'gh_101' } });
  assert.equal((await hub.authorizeArtifactUpload({ ...claim, retention: 'stored', confirmOnly: true, storedBytes: 0, contentBytes: 0 })).ok, true);

  // The node's reply names the upload (its shape is checked against the real upload code in internal/agent).
  const reply = { results: [{ id: 'photo-1', url, finalUrl: url, status: 200, outcome: 'ok', contentType: 'image/png', etag: '"v1"', bodyOmitted: true, artifact }] };
  assert.equal((await hub.completeJob(frame.jobId!, frame.jobNonce, 'site-p', JSON.stringify(reply))).ok, true);
  const out = await dispatched;
  assert.equal(out.ok, true);
  const result = out.ok ? (JSON.parse(out.bodyText) as { results: Array<Record<string, unknown>> }).results[0]! : {};
  assert.deepEqual(callCoreWasm('photo_inspect', { mode: 'reply', result }), {
    state: 'stored', contentSha256: artifact.contentSha256, contentBytes: png.byteLength, contentType: 'image/png', etag: '"v1"',
  });
});
