// HTML and Markdown from a page must not be able to run script wherever its text is returned or indexed.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { executeIngestPipeline, writeJobManifestToR2 } from '../src/ingest';
import { createCrawlJob, executeCrawlJob } from '../src/map-crawl';
import {
  deriveMarkdownDocument,
  executeScrapeCall,
  extractHtmlDocument,
  extractYouTubeWatchMetadataFromHtml,
} from '../src/scrape';
import { D1FtsSearchIndex, executeExtractCall, sanitizeExtractedTitle } from '../src/search-index';
import { r2ArtifactKey, r2PrivateDerivedKey, SCRAPE_PIPELINE_VERSION } from '../src/storage';
import { acquireIsolateByteBudget, MAX_ISOLATE_IN_FLIGHT_BYTES, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import search0001Sql from '../migrations/search/0001_fts.sql';
import { withNodeRobots } from './helpers/fake-node';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';

function okReply(url: string, contentType: string, body: string, finalUrl = url) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [{ id: 'r1', url, finalUrl, status: 200, outcome: 'ok', contentType, body }],
    }),
  };
}

function okExtractReply(url: string, contentType: string, body: string, finalUrl = url) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [{ id: 'ext-1', url, finalUrl, status: 200, outcome: 'ok', contentType, body }],
    }),
  };
}

test('YouTube and Shimano pages cannot return script, and entities are decoded once', async () => {
  const env: EnvBindings = {};
  const okReply = (url: string, contentType: string, body: string) => ({
    status: 200,
    via: 'cloudflare',
    bodyText: JSON.stringify({
      results: [{ id: 'req-1', url, finalUrl: url, status: 200, outcome: 'ok', contentType, body }],
    }),
  });
  const assertNoXss = (label: string, val: string) => {
    const low = val.toLowerCase();
    for (const pat of ['<script', '</script', '<img', '<svg', '<iframe', '<object', '<embed', '<!--', 'javascript:']) {
      assert.ok(!low.includes(pat), `${label} leaked ${pat}: ${val}`);
    }
  };

  // ADAPTER-18 newline title preservation
  assert.equal(
    extractYouTubeWatchMetadataFromHtml(
      '"videoDetails":{"title":"Test\\nVid","author":"Chan","lengthSeconds":"90","shortDescription":"Desc"}',
    )?.title,
    'Test\nVid',
  );

  const ytCases: Array<{ name: string; videoDetails: Record<string, string> }> = [
    {
      name: 'fenced-code-block-in-desc',
      videoDetails: {
        videoId: 'ytFence001',
        title: 'Safe Title',
        author: 'Safe Chan',
        lengthSeconds: '90',
        shortDescription:
          'Intro\n\n```html\n<script>alert("yt-fence-bypass")</script>\n```\n\n~~~html\n<img src=x onerror=alert(1)\n~~~\n\nEnd',
      },
    },
    {
      name: 'nested-split-tags',
      videoDetails: {
        videoId: 'ytSplit002',
        title: 'Safe <scr<script>ipt>alert(1)</scr</script>ipt>Title',
        author: '<im<img src=x>g onerror=alert(1)>Chan',
        lengthSeconds: '90',
        shortDescription: '<sv<svg>g onload=alert(1)>Body',
      },
    },
    {
      name: 'inline-code-span-lt',
      videoDetails: {
        videoId: 'ytCode003',
        title: '`<script>alert(1)</script>` Title',
        author: '`<img src=x onerror=alert(1)>` Chan',
        lengthSeconds: '90',
        shortDescription: '`<svg onload=alert(1)>` Body',
      },
    },
    {
      name: 'entity-encoded-lt-gt',
      videoDetails: {
        videoId: 'ytEnt004',
        title: '&lt;script&gt;alert(1)&lt;/script&gt;Title',
        author: '&#x3C;img src=x onerror=alert(1)&#x3E;Chan',
        lengthSeconds: '90',
        shortDescription: '&#60;svg onload=alert(1)&#62;Body',
      },
    },
    {
      name: 'double-encoded',
      videoDetails: {
        videoId: 'ytDbl005',
        title: '&amp;lt;script&amp;gt;alert(1)&amp;lt;/script&amp;gt;Title',
        author: '&amp;#x3C;img src=x onerror=alert(1)&amp;#x3E;Chan',
        lengthSeconds: '90',
        shortDescription: '&amp;#60;svg onload=alert(1)&amp;#62;Body',
      },
    },
  ];

  for (const tc of ytCases) {
    const watchUrl = `https://www.youtube.com/watch?v=${tc.videoDetails.videoId}`;
    const html = `<!doctype html><html><head><title>Watch</title></head><body><script>var ytInitialPlayerResponse = ${JSON.stringify({ videoDetails: tc.videoDetails })};</script></body></html>`;

    const meta = extractYouTubeWatchMetadataFromHtml(html, watchUrl);
    assert.ok(meta, `${tc.name}: expected YouTube metadata`);
    assertNoXss(`${tc.name}:meta.title`, meta!.title);
    assertNoXss(`${tc.name}:meta.author`, meta!.author ?? '');
    assertNoXss(`${tc.name}:meta.description`, meta!.description ?? '');
    assertNoXss(`${tc.name}:meta.markdown`, meta!.markdown);

    const doc = extractHtmlDocument(html, { baseUrl: watchUrl, onlyMainContent: true });
    assertNoXss(`${tc.name}:doc.markdown`, doc.markdown);
    assertNoXss(`${tc.name}:doc.text`, doc.text);

    const scrape = await executeScrapeCall({
      payload: { url: watchUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
      env,
      executeHubFetch: async () => okReply(watchUrl, 'text/html; charset=utf-8', html),
    });
    assert.equal(scrape.status, 200);
    assertNoXss(`${tc.name}:scrape.markdown`, String(scrape.body.markdown ?? ''));
    assertNoXss(`${tc.name}:scrape.text`, String(scrape.body.text ?? ''));
  }

  // Exact PROBE-3 entity-free split-tag at start of title (unclosed outer <script> strips entire title cleanly)
  {
    const watchUrl = 'https://www.youtube.com/watch?v=ytSplit002b';
    const html = `<!doctype html><html><head><title>Watch</title></head><body><script>var ytInitialPlayerResponse = ${JSON.stringify({
      videoDetails: {
        videoId: 'ytSplit002b',
        title: '<scr<script>ipt>alert(1)</scr</script>ipt>Title',
        author: 'Chan',
        lengthSeconds: '90',
        shortDescription: 'Body',
      },
    })};</script></body></html>`;
    const meta = extractYouTubeWatchMetadataFromHtml(html, watchUrl);
    if (meta) {
      assertNoXss('ytSplit002b:meta.title', meta.title);
      assertNoXss('ytSplit002b:meta.markdown', meta.markdown);
    }
    const doc = extractHtmlDocument(html, { baseUrl: watchUrl, onlyMainContent: true });
    assertNoXss('ytSplit002b:doc.markdown', doc.markdown);
    assertNoXss('ytSplit002b:doc.text', doc.text);
    const scrape = await executeScrapeCall({
      payload: { url: watchUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
      env,
      executeHubFetch: async () => okReply(watchUrl, 'text/html; charset=utf-8', html),
    });
    assert.equal(scrape.status, 200);
    assertNoXss('ytSplit002b:scrape.markdown', String(scrape.body.markdown ?? ''));
    assertNoXss('ytSplit002b:scrape.text', String(scrape.body.text ?? ''));
  }

  // PROBE-5f Shimano RSC TableSpecContents bypass vectors (entity-encoded, double-encoded, unclosed tags)
  const shimanoVectors: Array<{ name: string; cat: string; specName: string; specValue: string }> = [
    {
      name: 'entity-encoded',
      cat: '&lt;script&gt;alert(1)&lt;/script&gt;Drive',
      specName: '&#x3C;img src=x onerror=alert(1)&#x3E;Torque',
      specValue: '&#60;svg onload=alert(1)&#62;85 Nm',
    },
    {
      name: 'double-encoded',
      cat: '&amp;lt;script&amp;gt;alert(1)&amp;lt;/script&amp;gt;Drive',
      specName: '&amp;#x3C;img src=x onerror=alert(1)&amp;#x3E;Torque',
      specValue: '&amp;#60;svg onload=alert(1)&amp;#62;85 Nm',
    },
    {
      name: 'unclosed-tags',
      cat: '<script>alert(1)Drive',
      specName: '<img src=x onerror=alert(1)Torque',
      specValue: '<svg onload=alert(1)85 Nm',
    },
  ];

  for (const sv of shimanoVectors) {
    const shimanoUrl = `https://productinfo.shimano.com/en/product/DU-${sv.name}`;
    const payload = JSON.stringify({
      TableSpecContents: [{ categoryName: sv.cat, specs: [{ specName: sv.specName, specValue: sv.specValue }] }],
    });
    const html = `<!doctype html><html><body><div id="__next"><div>Loading...</div></div><script>self.__next_f.push([1,${JSON.stringify(`5:["$","div",null,{"spec":${JSON.stringify(payload)}}]\n`)}])</script></body></html>`;
    const res = await executeScrapeCall({
      payload: { url: shimanoUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
      env,
      executeHubFetch: async () => okReply(shimanoUrl, 'text/html; charset=utf-8', html),
    });
    assert.equal(res.status, 200);
    assertNoXss(`shimano:${sv.name}:markdown`, String(res.body.markdown ?? ''));
    assertNoXss(`shimano:${sv.name}:text`, String(res.body.text ?? ''));
    const recs = res.body.records as Array<Record<string, unknown>> | undefined;
    assert.ok(Array.isArray(recs) && recs.length === 1, `shimano:${sv.name}: expected 1 record`);
    assertNoXss(`shimano:${sv.name}:record.category`, String(recs![0]!.category ?? ''));
    assertNoXss(`shimano:${sv.name}:record.name`, String(recs![0]!.name ?? ''));
    assertNoXss(`shimano:${sv.name}:record.value`, String(recs![0]!.value ?? ''));
  }
});

test('archived pages, GitHub files and plain document text cannot return script', async () => {
  const env: EnvBindings = {};
  const assertNoTextXss = (label: string, val: string) => {
    const low = val.toLowerCase();
    for (const pat of ['<script', '</script', '<img', '<svg', '<iframe', '<scr', '](vbscript:', '](javascript:']) {
      assert.ok(!low.includes(pat), `${label} leaked ${pat}: ${val}`);
    }
    assert.ok(!/<[ \t]*(?:javascript|vbscript|data|file|blob):/i.test(val), `${label} leaked <scheme: opener: ${val}`);
  };

  const nestedOpen = '<scr'.repeat(10) + '<script>' + 'ipt>'.repeat(10);
  const nestedClose = '</scr'.repeat(10) + '</script>' + 'ipt>'.repeat(10);
  const hostileHtml =
    `<!doctype html><html><head><title>Archived Story</title></head><body><main><article>` +
    `<p>Gen ${nestedOpen}Hello${nestedClose} ` +
    `<script>alert(1)</script> ` +
    `<scr<script>ipt>alert(2)</scr</script>ipt> ` +
    `<scr<wbr>ipt>alert(3)</scr<wbr>ipt> ` +
    `<img src=x onerror=alert(1)> ` +
    `&lt;script&gt;alert(4)&lt;/script&gt; ` +
    `&#0000060;img src=x onerror=alert(1)&#0000062; ` +
    `[md](vbscript:alert(1)) ` +
    `[ent](&#106;avascript:alert(1)) ` +
    `5 < 10</p></article></main></body></html>`;

  // 1. Direct extractHtmlDocument(html).text on non-YouTube HTML
  const directDoc = extractHtmlDocument(hostileHtml, { baseUrl: 'https://generic.example.com/page', onlyMainContent: true });
  assertNoTextXss('directDoc.markdown', directDoc.markdown);
  assertNoTextXss('directDoc.text', directDoc.text);
  assert.ok(directDoc.text.includes('5 < 10'), `directDoc.text must preserve '5 < 10', got: ${directDoc.text}`);

  // 2. executeScrapeCall with waybackFallback: true (503 origin -> 200 archived HTML)
  const targetUrl = 'https://bitrot-xss.example.com/story';
  const wbRes = await executeScrapeCall({
    payload: { url: targetUrl, formats: ['markdown', 'text'], waybackFallback: true, discoverLlmsTxt: false },
    env,
    executeHubFetch: async (_target, rawBody) => {
      const reqUrl = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!.url;
      if (reqUrl.includes('archive.org/wayback/available')) {
        return {
          status: 200,
          via: 'cf',
          bodyText: JSON.stringify({
            results: [
              {
                outcome: 'ok',
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify({
                  archived_snapshots: {
                    closest: {
                      available: true,
                      status: '200',
                      timestamp: '20230601000000',
                      url: `https://web.archive.org/web/20230601000000/${targetUrl}`,
                    },
                  },
                }),
              },
            ],
          }),
        };
      }
      if (reqUrl.startsWith('https://web.archive.org/')) {
        return {
          status: 200,
          via: 'cf',
          bodyText: JSON.stringify({
            results: [{ outcome: 'ok', status: 200, contentType: 'text/html; charset=utf-8', body: hostileHtml }],
          }),
        };
      }
      return {
        status: 200,
        via: 'cf',
        bodyText: JSON.stringify({
          results: [{ outcome: 'error', status: 503, problem: 'HTTP 503 Service Unavailable' }],
        }),
      };
    },
  });
  assert.equal(wbRes.status, 200);
  assert.equal(wbRes.body.contentSource, 'wayback');
  assertNoTextXss('wayback.markdown', String(wbRes.body.markdown ?? ''));
  assertNoTextXss('wayback.text', String(wbRes.body.text ?? ''));
  assert.ok(String(wbRes.body.text ?? '').includes('5 < 10'), `wayback body.text must preserve '5 < 10', got: ${wbRes.body.text}`);

  // 3. GitHub raw blob & commit patch early-return body.text paths
  const ghRawXss = '# Guide\n\n<script>alert(1)</script> &lt;img src=x onerror=alert(1)&gt; [md](vbscript:alert(1)) 5 < 10\n';
  const ghBlobRes = await executeScrapeCall({
    payload: { url: 'https://github.com/org/repo/blob/main/README.md', formats: ['markdown', 'text'], discoverLlmsTxt: false },
    env,
    executeHubFetch: async () => ({
      status: 200,
      via: 'cf',
      bodyText: JSON.stringify({ results: [{ outcome: 'ok', status: 200, contentType: 'text/plain', body: ghRawXss }] }),
    }),
  });
  assert.equal(ghBlobRes.status, 200);
  assertNoTextXss('ghBlob.markdown', String(ghBlobRes.body.markdown ?? ''));
  assertNoTextXss('ghBlob.text', String(ghBlobRes.body.text ?? ''));
  assert.ok(String(ghBlobRes.body.text ?? '').includes('5 < 10'));

  const ghPatchXss =
    'From 0123456789abcdef0123456789abcdef01234567 Mon Sep 17 00:00:00 2001\nFrom: Dev <dev@example.com>\nSubject: [PATCH] test\n\n---\ndiff --git a/a.ts b/a.ts\n--- a/a.ts\n+++ b/a.ts\n@@ -1 +1 @@\n+<script>alert(1)</script> [md](vbscript:alert(1)) 5 < 10\n';
  const ghPatchRes = await executeScrapeCall({
    payload: {
      url: 'https://github.com/org/repo/commit/0123456789abcdef0123456789abcdef01234567',
      formats: ['markdown', 'text'],
      discoverLlmsTxt: false,
    },
    env,
    executeHubFetch: async () => ({
      status: 200,
      via: 'cf',
      bodyText: JSON.stringify({ results: [{ outcome: 'ok', status: 200, contentType: 'text/x-patch', body: ghPatchXss }] }),
    }),
  });
  assert.equal(ghPatchRes.status, 200);
  assert.ok(String(ghPatchRes.body.markdown ?? '').includes('~~~~diff'));
  assertNoTextXss('ghPatch.text', String(ghPatchRes.body.text ?? ''));
  assert.ok(String(ghPatchRes.body.text ?? '').includes('5 < 10'));
});

test('every kind of text reply is neutralized, and "5 < 10" survives', async (t) => {
  resetIsolateBudgetForTests();
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-m4-15-'));
  const bucket = new NodeFsR2Bucket(tmpDir) as unknown as R2Bucket;
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  t.after(() => {
    metaDb.close();
    resetIsolateBudgetForTests();
    rmSync(tmpDir, { recursive: true, force: true });
  });

  const assertSafeText = (label: string, res: { status: number; body: Record<string, unknown> }) => {
    assert.equal(res.status, 200, `${label}: expected status 200, got ${res.status}`);
    const text = String(res.body.text ?? '');
    assert.ok(text.length > 0, `${label}: expected non-empty body.text`);
    const low = text.toLowerCase();
    for (const pat of ['<script', '</script', '<img', '<svg', '<iframe', '<scr', '](vbscript:', '](javascript:']) {
      assert.ok(!low.includes(pat), `${label}: body.text leaked ${pat}: ${text}`);
    }
    assert.ok(!/<[ \t]*(?:javascript|vbscript|data|file|blob):/i.test(text), `${label}: body.text leaked <scheme: opener: ${text}`);
    assert.ok(text.includes('5 < 10'), `${label}: body.text must preserve '5 < 10', got: ${text}`);
  };

  const fencedMd =
    '# Title\n\n&lt;img src=x onerror=alert(1)&gt;\n[md](vbscript:alert(1))\n&lt;   vbscript:alert(1)\n\n```html\n<script>alert("fence")</script>\n<img src=x onerror=alert(1)>\n```\n\n5 < 10\n';
  const preHtml =
    '<!doctype html><html><head><title>Pre</title></head><body><main><article>' +
    '<pre><code>&lt;script&gt;alert("cached")&lt;/script&gt;&lt;img src=x onerror=alert(1)&gt;</code></pre>' +
    '<p>5 &lt; 10</p></article></main></body></html>';

  // 1. richHit (cached HTML vs uncached HTML consistency) + 2. 304 revalidation
  const envWithCache: EnvBindings = { ARTIFACTS: bucket, META: metaDb as unknown as D1Database };
  const t0 = 1_820_000_000_000;
  const richUrl = 'https://m4-15-richhit.example.com/page';

  let richFetches = 0;
  const richUncached = await executeScrapeCall({
    payload: { url: richUrl, formats: ['markdown', 'text'], maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: envWithCache,
    now: t0,
    executeHubFetch: async () => {
      richFetches++;
      return okReply(richUrl, 'text/html; charset=utf-8', preHtml);
    },
  });
  assert.equal(richUncached.body.cached, false);
  assertSafeText('richHit-uncached', richUncached);

  const richCached = await executeScrapeCall({
    payload: { url: richUrl, formats: ['markdown', 'text'], maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: envWithCache,
    now: t0 + 1_000,
    executeHubFetch: async () => {
      richFetches++;
      return okReply(richUrl, 'text/html; charset=utf-8', preHtml);
    },
  });
  assert.equal(richCached.body.cached, true);
  assert.equal(richFetches, 1, 'richHit must serve from cache without re-fetching');
  assertSafeText('richHit-cached', richCached);
  assert.equal(richCached.body.markdown, richUncached.body.markdown, 'cached vs uncached body.markdown must be identical');

  // 2. 304 revalidation (via optRevalCandidate on Wikipedia article with etag)
  const wikiRevalUrl = 'https://en.wikipedia.org/wiki/M4_15_Reval_Test';
  const wikiPreHtml =
    '<!doctype html><html><head><title>M4_15_Reval_Test - Wikipedia</title></head><body><main><div id="mw-content-text"><div class="mw-parser-output">' +
    '<pre><code>&lt;script&gt;alert("304")&lt;/script&gt;&lt;img src=x onerror=alert(1)&gt;</code></pre>' +
    '<p>5 &lt; 10</p></div></div></main></body></html>';
  await executeScrapeCall({
    payload: { url: wikiRevalUrl, formats: ['markdown', 'text'], maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: envWithCache,
    now: t0,
    executeHubFetch: async () => ({
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'r1',
            url: wikiRevalUrl,
            finalUrl: wikiRevalUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            headers: { etag: '"m4-15-wiki-etag"' },
            body: wikiPreHtml,
          },
        ],
      }),
    }),
  });

  const reval304 = await executeScrapeCall({
    payload: { url: wikiRevalUrl, formats: ['markdown', 'text'], maxAgeMs: 0, discoverLlmsTxt: false },
    env: envWithCache,
    now: t0 + 2_000,
    executeHubFetch: async () => ({
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: [{ id: 'r1', url: wikiRevalUrl, finalUrl: wikiRevalUrl, status: 304, outcome: 'ok' }],
      }),
    }),
  });
  assert.equal(reval304.body.revalidated, true, 'reval304 must return revalidated: true');
  assertSafeText('reval-304', reval304);

  const bareEnv: EnvBindings = {};

  // 3. isOriginMarkdown
  const originMdRes = await executeScrapeCall({
    payload: { url: 'https://m4-15-originmd.example.com/doc.md', formats: ['markdown', 'text'], discoverLlmsTxt: false },
    env: bareEnv,
    executeHubFetch: async () => okReply('https://m4-15-originmd.example.com/doc.md', 'text/markdown; charset=utf-8', fencedMd),
  });
  assert.equal(originMdRes.body.metadata && (originMdRes.body.metadata as Record<string, unknown>).contentSource, 'origin-markdown');
  assertSafeText('isOriginMarkdown', originMdRes);

  // 4. isOverOriginMarkdown (>4 MiB origin markdown)
  const overMd = fencedMd + '\n' + 'C'.repeat(4_200_500);
  const overOriginMdRes = await executeScrapeCall({
    payload: { url: 'https://m4-15-overmd.example.com/huge.md', formats: ['markdown', 'text'], discoverLlmsTxt: false },
    env: bareEnv,
    executeHubFetch: async () => okReply('https://m4-15-overmd.example.com/huge.md', 'text/markdown; charset=utf-8', overMd),
  });
  assert.equal(overOriginMdRes.body.contentSource, 'origin-markdown');
  assert.equal(overOriginMdRes.body.sourceTruncated, true);
  assertSafeText('isOverOriginMarkdown', overOriginMdRes);

  // 5. cachedCompanionUrl (first scrape learns companion .md via llms; second scrape uses cachedCompanionUrl)
  const compPageUrl = 'https://m4-15-comp.example.com/guide';
  const compMdUrl = 'https://m4-15-comp.example.com/guide.md';
  await executeScrapeCall({
    payload: { url: compPageUrl, formats: ['markdown'], discoverLlmsTxt: true },
    env: bareEnv,
    executeHubFetch: async () => ({
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'r1',
            url: compPageUrl,
            finalUrl: compPageUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            body: '<html><body><main><p>Guide landing page</p></main></body></html>',
            llms: { found: true, companionMdUrl: compMdUrl, usedCompanionMd: false },
          },
        ],
      }),
    }),
  });
  const compHitRes = await executeScrapeCall({
    payload: { url: compPageUrl, formats: ['markdown', 'text'], discoverLlmsTxt: true },
    env: bareEnv,
    executeHubFetch: async (_target, rawBody) => {
      const reqUrl = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!.url;
      assert.equal(reqUrl, compMdUrl);
      return okReply(compMdUrl, 'text/markdown; charset=utf-8', fencedMd);
    },
  });
  assert.equal((compHitRes.body.llms as Record<string, unknown> | undefined)?.usedCompanionMd, true);
  assertSafeText('cachedCompanionUrl', compHitRes);

  // 6. formatExternalSpaResponse
  const spaUrl = 'https://m4-15-spa.example.com/app';
  const spaEnv: EnvBindings = {
    CRAWL4AI_API_URL: 'https://crawl4ai.internal.example',
    SPA_FALLBACK_FETCH: async (input) => {
      const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (u.endsWith('/robots.txt')) {
        return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
      }
      return new Response(JSON.stringify({ success: true, markdown: fencedMd }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    },
  };
  const spaRes = await executeScrapeCall({
    payload: { url: spaUrl, formats: ['markdown', 'text'], spaFallback: 'crawl4ai', discoverLlmsTxt: false },
    env: spaEnv,
    executeHubFetch: withNodeRobots(async () => ({
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: [{ id: 'r1', url: spaUrl, finalUrl: spaUrl, status: 500, outcome: 'error', problem: 'timeout' }],
      }),
    })),
  });
  assert.equal(spaRes.body.renderedVia, 'crawl4ai');
  assertSafeText('formatExternalSpaResponse', spaRes);

  // 7. atsSpec (Lever JSON API twin)
  const atsUrl = 'https://jobs.lever.co/acme/01234567-89ab-cdef-0123-456789abcdef';
  const atsRes = await executeScrapeCall({
    payload: { url: atsUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
    env: bareEnv,
    executeHubFetch: async () =>
      okReply(
        'https://api.lever.co/v0/postings/acme/01234567-89ab-cdef-0123-456789abcdef',
        'application/json',
        JSON.stringify({
          text: 'Eng',
          hostedUrl: atsUrl,
          applyUrl: `${atsUrl}/apply`,
          description: '<pre><code>&lt;script&gt;alert("ats")&lt;/script&gt;&lt;img src=x onerror=alert(1)&gt;</code></pre><p>5 &lt; 10</p>',
          lists: [{ text: 'Req', content: '<li>[bad](vbscript:alert(1))</li>' }],
        }),
      ),
  });
  assert.equal(atsRes.body.extractorId, 'lever-job');
  assertSafeText('atsSpec', atsRes);

  // 8. registryTwin (Zendesk HC JSON twin)
  const zdUrl = 'https://acme.zendesk.com/hc/en-us/articles/999-test';
  const zdRes = await executeScrapeCall({
    payload: { url: zdUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
    env: bareEnv,
    executeHubFetch: async () =>
      okReply(
        'https://acme.zendesk.com/api/v2/help_center/en-us/articles/999.json',
        'application/json',
        JSON.stringify({
          article: {
            id: 999,
            title: 'Help',
            html_url: zdUrl,
            updated_at: '2026-01-01T00:00:00Z',
            body: '<pre><code>&lt;script&gt;alert(1)&lt;/script&gt;</code></pre><p>&lt;img src=x onerror=alert(1)&gt; [bad](javascript:alert(1)) 5 &lt; 10</p>',
          },
        }),
      ),
  });
  assert.equal(zdRes.body.extractorId, 'zendesk-hc');
  assertSafeText('registryTwin', zdRes);

  // 9. wdStub (Workday widget redirect stub -> CXS JSON)
  const wdUrl = 'https://acme.wd5.myworkdayjobs.com/en-US/Careers/job/SF/Eng_R9';
  const wdRes = await executeScrapeCall({
    payload: { url: wdUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
    env: bareEnv,
    executeHubFetch: async (_target, rawBody) => {
      const reqUrl = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!.url;
      if (reqUrl.includes('/wday/cxs/')) {
        return okReply(
          reqUrl,
          'application/json',
          JSON.stringify({
            jobPostingInfo: {
              title: 'Eng',
              externalUrl: wdUrl,
              jobDescription: '<pre><code>&lt;script&gt;alert(1)&lt;/script&gt;&lt;img src=x onerror=alert(1)&gt;</code></pre><p>5 &lt; 10</p>',
            },
          }),
        );
      }
      return okReply(wdUrl, 'application/json', JSON.stringify({ widget: 'redirect', url: wdUrl, externalSpa: true }));
    },
  });
  assert.equal(wdRes.body.extractorId, 'workday-job');
  assertSafeText('wdStub', wdRes);

  // 10. hydratedFromJobPostingJsonLd
  const jobLdUrl = 'https://m4-15-jobld.example.com/job/1';
  const jobLdHtml =
    '<!doctype html><html><head><title>Job</title>' +
    '<script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'JobPosting',
      title: 'Senior Systems Engineer',
      hiringOrganization: { '@type': 'Organization', name: 'Acme' },
      description:
        '<p>We are hiring a senior systems engineer to design distributed cloud infrastructure and maintain production reliability across global regions.</p>' +
        '<pre><code>&lt;script&gt;alert("jobld")&lt;/script&gt;&lt;img src=x onerror=alert(1)&gt;</code></pre><p>5 &lt; 10</p>',
    }) +
    '</script></head><body><main><p>Loading</p></main></body></html>';
  const jobLdRes = await executeScrapeCall({
    payload: { url: jobLdUrl, formats: ['markdown', 'text'], render: 'off', discoverLlmsTxt: false },
    env: bareEnv,
    executeHubFetch: async () => okReply(jobLdUrl, 'text/html; charset=utf-8', jobLdHtml),
  });
  assert.ok(jobLdRes.body.jobPosting, 'expected jobPosting hydration');
  assertSafeText('hydratedFromJobPostingJsonLd', jobLdRes);

  // 11. ocrMode === 'always' & 12. PDF OCR fallback (error outcome on PDF URL)
  const ocrEnv: EnvBindings = {
    PDF_OCR: {
      fetch: async () =>
        new Response(
          JSON.stringify({
            markdown: '# Manual\n\n```html\n<script>alert("ocr")</script>\n<img src=x onerror=alert(1)>\n```\n\n5 &lt; 10\n',
            ocr: { pagesOcred: 1 },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        ),
    } as unknown as Fetcher,
  };
  const pdfUrl = 'https://m4-15-pdf.example.com/manual.pdf';
  const pdfBytesB64 = Buffer.from('%PDF-1.4\n%fake\n', 'utf8').toString('base64');
  const ocrAlwaysRes = await executeScrapeCall({
    payload: { url: pdfUrl, formats: ['markdown', 'text'], ocr: 'always', discoverLlmsTxt: false },
    env: ocrEnv,
    executeHubFetch: async () => ({
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'pdf-1',
            url: pdfUrl,
            finalUrl: pdfUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'application/pdf',
            bodyEncoding: 'base64',
            body: pdfBytesB64,
          },
        ],
      }),
    }),
  });
  assert.equal(ocrAlwaysRes.body.pdfEngine, 'pymupdf-tesseract-ocr');
  assertSafeText('ocrMode-always', ocrAlwaysRes);

  const ocrFallbackRes = await executeScrapeCall({
    payload: { url: pdfUrl, formats: ['markdown', 'text'], ocr: 'auto', discoverLlmsTxt: false },
    env: ocrEnv,
    executeHubFetch: async (_target, rawBody) => {
      const reqId = (JSON.parse(rawBody) as { requests: Array<{ id: string }> }).requests[0]!.id;
      if (reqId === 'pdf-ocr-1') {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'pdf-ocr-1',
                url: pdfUrl,
                finalUrl: pdfUrl,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyEncoding: 'base64',
                body: pdfBytesB64,
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'cf',
        bodyText: JSON.stringify({
          results: [{ id: 'scrape-1', url: pdfUrl, finalUrl: pdfUrl, status: 500, outcome: 'error', problem: 'pdftotext failed' }],
        }),
      };
    },
  });
  assert.equal(ocrFallbackRes.body.pdfEngine, 'pymupdf-tesseract-ocr');
  assertSafeText('pdf-ocr-fallback', ocrFallbackRes);

  // 13. busyOffloadRes (isolate memory busy triggers agent offload returning markdown)
  const busyUrl = 'https://m4-15-busy.example.com/large';
  const bigHtml = '<!doctype html><html><body><main><p>' + 'A'.repeat(1_200_000) + '</p></main></body></html>';
  const heldLease = await acquireIsolateByteBudget(MAX_ISOLATE_IN_FLIGHT_BYTES - 512_000, 100);
  assert.ok(heldLease, 'must acquire isolate lease to simulate memory pressure');
  try {
    const busyRes = await executeScrapeCall({
      payload: { url: busyUrl, formats: ['markdown', 'text'], discoverLlmsTxt: false },
      env: bareEnv,
      executeHubFetch: async (target) => {
        if (target === 'agent') {
          return {
            status: 200,
            via: 'agent:offload',
            bodyText: JSON.stringify({
              results: [
                {
                  id: 'scrape-1',
                  url: busyUrl,
                  finalUrl: busyUrl,
                  status: 200,
                  outcome: 'ok',
                  extractedOnNode: true,
                  contentType: 'text/html; charset=utf-8',
                  markdown: fencedMd,
                },
              ],
            }),
          };
        }
        return {
          status: 200,
          via: 'cf',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'scrape-1',
                url: busyUrl,
                finalUrl: busyUrl,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                body: bigHtml,
              },
            ],
          }),
        };
      },
    });
    assert.equal(busyRes.body.extractedOnNode, true);
    assertSafeText('busyOffloadRes', busyRes);
  } finally {
    heldLease.release();
  }
});

test('indexed titles are neutralized and have personal data removed', async () => {
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const env = { SEARCH: searchDb as unknown as D1Database };
  const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);

  const leverUrl = 'https://jobs.lever.co/acme/01234567-89ab-cdef-0123-456789abcdef';
  const zdUrl = 'https://acme.zendesk.com/hc/en-us/articles/4242-xss-test';
  const feedUrl = 'https://xss-feed.example.com/feed.xml';
  const xssPrefix = '<script>alert("ats")</script><img src=x onerror=alert(1)>';

  const makeMockFetch = () => async (_target: 'auto' | 'agent' | 'container', rawBody: string) => {
    const reqs = (JSON.parse(rawBody) as { requests: Array<{ id: string; url: string }> }).requests;
    return {
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: reqs.map((req) => {
          if (req.url.includes('api.lever.co')) {
            return {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                text: `${xssPrefix} bob@secret.example LEVER_TITLE_TOK`,
                hostedUrl: leverUrl,
                applyUrl: `${leverUrl}/apply`,
                description: '<p>LEVER_XSS_TOK_17 contact lever-body@secret.example <img src=x onerror=alert(1)></p>',
              }),
            };
          }
          if (req.url.includes('acme.zendesk.com/api/v2/help_center')) {
            return {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                article: {
                  id: 4242,
                  title: `${xssPrefix} alice@secret.example ZD_TITLE_TOK`,
                  html_url: zdUrl,
                  updated_at: '2026-10-01T00:00:00Z',
                  body: '<p>ZENDESK_XSS_TOK_17 reach zd-body@secret.example <script>alert(2)</script></p>',
                },
              }),
            };
          }
          return {
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/rss+xml',
            body: `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title><![CDATA[${xssPrefix} carol@secret.example FEED_TITLE_TOK]]></title>
    <link>${feedUrl}</link>
    <description>Feed summary</description>
    <item>
      <title>Item One</title>
      <link>https://xss-feed.example.com/posts/1</link>
      <description><![CDATA[FEED_XSS_TOK_17 contact feed-body@secret.example <img src=x onerror=alert(1)>]]></description>
    </item>
  </channel>
</rss>`,
          };
        }),
      }),
    };
  };

  // 1. redactPii: true -> FTS5 chunks.title and chunks.text must neutralize XSS AND redact emails
  const redactRes = await executeExtractCall({
    payload: {
      urls: [leverUrl, zdUrl, feedUrl],
      collectionId: 'xss-redact',
      visibility: 'private',
      redactPii: true,
      noCache: true,
    },
    userId: 'gh_alice',
    env,
    executeHubFetch: makeMockFetch(),
  });
  assert.equal(redactRes.status, 200);

  const redactCases = [
    { label: 'lever', token: 'LEVER_XSS_TOK_17', titleTok: 'LEVER_TITLE_TOK', rawEmail: 'bob@secret.example' },
    { label: 'zendesk', token: 'ZENDESK_XSS_TOK_17', titleTok: 'ZD_TITLE_TOK', rawEmail: 'alice@secret.example' },
    { label: 'feed', token: 'FEED_XSS_TOK_17', titleTok: 'FEED_TITLE_TOK', rawEmail: 'carol@secret.example' },
  ];
  for (const c of redactCases) {
    const hits = await idx.searchCollection({
      collectionId: 'private:gh_alice:xss-redact',
      query: c.token,
    });
    assert.equal(hits.length, 1, `${c.label} redactPii:true must index 1 hit`);
    const hit = hits[0]!;
    assert.ok(hit.title.includes(c.titleTok), `${c.label} hit.title should retain safe title token, got: ${hit.title}`);
    assert.ok(!/<script/i.test(hit.title), `${c.label} hit.title leaked <script: ${hit.title}`);
    assert.ok(!/<img/i.test(hit.title), `${c.label} hit.title leaked <img: ${hit.title}`);
    assert.ok(!/<[a-z!/]/i.test(hit.title), `${c.label} hit.title leaked raw HTML tag: ${hit.title}`);
    assert.ok(!hit.title.includes(c.rawEmail), `${c.label} hit.title leaked raw email: ${hit.title}`);
    assert.ok(!hit.title.includes('secret.example'), `${c.label} hit.title leaked email domain: ${hit.title}`);
    assert.ok(hit.title.includes('[REDACTED_EMAIL]'), `${c.label} hit.title missing [REDACTED_EMAIL]: ${hit.title}`);
    assert.ok(!hit.text.includes('secret.example'), `${c.label} hit.text leaked email: ${hit.text}`);
    assert.ok(!/<script/i.test(hit.text) && !/<img/i.test(hit.text), `${c.label} hit.text leaked XSS tag: ${hit.text}`);
  }

  // 2. redactPii: false -> FTS5 chunks.title must still neutralize XSS/HTML tags
  const defaultRes = await executeExtractCall({
    payload: {
      urls: [leverUrl, zdUrl, feedUrl],
      collectionId: 'xss-default',
      visibility: 'private',
      redactPii: false,
      noCache: true,
    },
    userId: 'gh_alice',
    env,
    executeHubFetch: makeMockFetch(),
  });
  assert.equal(defaultRes.status, 200);

  for (const c of redactCases) {
    const hits = await idx.searchCollection({
      collectionId: 'private:gh_alice:xss-default',
      query: c.token,
    });
    assert.equal(hits.length, 1, `${c.label} redactPii:false must index 1 hit`);
    const hit = hits[0]!;
    assert.ok(hit.title.includes(c.titleTok), `${c.label} default hit.title should retain safe title token, got: ${hit.title}`);
    assert.ok(!/<script/i.test(hit.title), `${c.label} default hit.title leaked <script: ${hit.title}`);
    assert.ok(!/<img/i.test(hit.title), `${c.label} default hit.title leaked <img: ${hit.title}`);
    assert.ok(!/<[a-z!/]/i.test(hit.title), `${c.label} default hit.title leaked raw HTML tag: ${hit.title}`);
    assert.ok(!/<script/i.test(hit.text) && !/<img/i.test(hit.text), `${c.label} default hit.text leaked XSS tag: ${hit.text}`);
  }
});

test('cleaning a title or chunk twice changes nothing, and cut pages are indexed', async (t) => {
  resetIsolateBudgetForTests();
  const dir = mkdtempSync(join(tmpdir(), 'ef-m4-cav3-'));
  const bucket = new NodeFsR2Bucket(dir);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);
  t.after(() => {
    searchDb.close();
    rmSync(dir, { recursive: true, force: true });
  });

  // 1. sanitizeExtractedTitle strict idempotency on link-breakout XSS vectors
  const linkVectors = [
    '[foo<](https://x.com)script>alert(1)</script> alice@secret.example',
    "<a href='https://x.com'>foo&lt;</a>script>alert(1) alice@secret.example",
    '5 < 10 Guide [img](https://x.com/a.png) <img src=x onerror=alert(1)>',
  ];
  for (const vec of linkVectors) {
    for (const redact of [true, false]) {
      const once = sanitizeExtractedTitle(vec, 'https://example.com/', redact);
      const twice = sanitizeExtractedTitle(once, 'https://example.com/', redact);
      assert.equal(twice, once, `sanitizeExtractedTitle must be strictly idempotent (redact=${redact}) on: ${vec}`);
      if (once) {
        assert.ok(!/<script/i.test(once), `leaked <script: ${once}`);
        assert.ok(!/<img/i.test(once), `leaked <img: ${once}`);
        if (redact) {
          assert.ok(!once.includes('alice@secret.example'), `leaked raw email: ${once}`);
        }
      }
    }
  }

  // 2. safeIndexMarkdown parity across chunks, rawContent (both query match & zero-match), and FTS5 + pure-XSS empty chunks
  const env = { ARTIFACTS: bucket as unknown as R2Bucket, SEARCH: searchDb as unknown as D1Database };
  const xssUrl = 'https://cav3-parity.example.com/guide';
  const xssHtml =
    '<!doctype html><html><head><title>[foo<](https://x.com)script>alert(1)</script> GUIDE_TITLE</title></head><body><main><h1>Deployment Guide</h1><p>CAV3_PARITY_TOK reach alice@secret.example <script>alert(1)</script><img src=x onerror=alert(1)></p></main></body></html>';

  const extMatch = await executeExtractCall({
    payload: {
      urls: [xssUrl],
      query: 'CAV3_PARITY_TOK',
      includeRawContent: true,
      redactPii: true,
      visibility: 'private',
      collectionId: 'cav3-coll',
      noCache: true,
    },
    userId: 'gh_alice',
    env,
    executeHubFetch: async () => okExtractReply(xssUrl, 'text/html; charset=utf-8', xssHtml),
  });
  assert.equal(extMatch.status, 200);
  const rMatch = (extMatch.body.results as Array<{ rawContent?: string; chunks: Array<{ text: string }>; title?: string }>)[0]!;
  assert.ok(rMatch.chunks.length >= 1);
  assert.ok(rMatch.rawContent && rMatch.rawContent.includes('CAV3_PARITY_TOK'));
  assert.ok(!/<script|<img/i.test(rMatch.rawContent));
  assert.ok(!rMatch.rawContent.includes('alice@secret.example'));
  assert.ok(!/<script|<img/i.test(rMatch.title ?? ''));
  assert.ok(!(rMatch.title ?? '').includes('alice@secret.example'));

  const extNoMatch = await executeExtractCall({
    payload: {
      urls: [xssUrl],
      query: 'NONEXISTENT_QUERY_XYZ',
      includeRawContent: true,
      redactPii: true,
      visibility: 'private',
      noCache: true,
    },
    userId: 'gh_alice',
    env,
    executeHubFetch: async () => okExtractReply(xssUrl, 'text/html; charset=utf-8', xssHtml),
  });
  assert.equal(extNoMatch.status, 200);
  const rNoMatch = (extNoMatch.body.results as Array<{ rawContent?: string; noRelevantMatch?: boolean }>)[0]!;
  assert.equal(rNoMatch.noRelevantMatch, true);
  assert.ok(rNoMatch.rawContent && !/<script|<img/i.test(rNoMatch.rawContent));
  assert.ok(!rNoMatch.rawContent.includes('alice@secret.example'));

  const pureXssUrl = 'https://cav3-pure-xss.example.com/blank';
  const extPureXss = await executeExtractCall({
    payload: { urls: [pureXssUrl], includeRawContent: true, visibility: 'private', noCache: true },
    userId: 'gh_alice',
    env,
    executeHubFetch: async () => okExtractReply(pureXssUrl, 'text/markdown; charset=utf-8', '<script>alert(1)</script><img src=x onerror=alert(1)>'),
  });
  assert.equal(extPureXss.status, 200);
  const rPure = (extPureXss.body.results as Array<{ rawContent?: string; chunks: Array<{ text: string }> }>)[0]!;
  assert.equal(rPure.chunks.length, 0);
  assert.equal(rPure.rawContent, '');

  // 3. truncated: true indexes prefix content into FTS5 while skipping R2 cache write
  const truncUrl = 'https://cav3-trunc.example.com/big';
  const truncRes = await executeExtractCall({
    payload: { urls: [truncUrl], visibility: 'private', collectionId: 'cav3-trunc-coll', maxAgeMs: 60_000 },
    userId: 'gh_alice',
    env,
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'ext-1',
            url: truncUrl,
            finalUrl: truncUrl,
            status: 200,
            outcome: 'ok',
            truncated: true,
            contentType: 'text/html; charset=utf-8',
            body: '<html><head><title>Truncated Doc</title></head><body><main><p>TRUNC_FTS_TOK_20 prefix content.</p></main></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(truncRes.status, 200);
  const truncHits = await idx.searchCollection({ collectionId: 'private:gh_alice:cav3-trunc-coll', query: 'TRUNC_FTS_TOK_20' });
  assert.equal(truncHits.length, 1, 'truncated: true with extracted prefix must still index into FTS5');
  const afterTruncRes = await executeExtractCall({
    payload: { urls: [truncUrl], visibility: 'private', maxAgeMs: 60_000, includeRawContent: true },
    userId: 'gh_alice',
    env,
    executeHubFetch: async () => okExtractReply(truncUrl, 'text/html; charset=utf-8', '<html><body><main><p>FULL_FRESH_20</p></main></body></html>'),
  });
  const afterTruncItem = (afterTruncRes.body.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(afterTruncItem.cached, false, 'truncated: true must not write private R2 cache');
  assert.ok(String(afterTruncItem.rawContent).includes('FULL_FRESH_20'));
});

test('pages indexed by a browser tab, a crawl or an import are neutralized', async (t) => {
  resetIsolateBudgetForTests();
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-m4-cav4-'));
  const tok = 'cav4-owner-secret-0123456789ab';
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const assertNoXss = (val: string | undefined | null, label: string) => {
    const s = val ?? '';
    assert.ok(!/<script/i.test(s), `${label} leaked <script: ${s}`);
    assert.ok(!/<img/i.test(s), `${label} leaked <img: ${s}`);
    assert.ok(!/javascript:/i.test(s), `${label} leaked javascript:: ${s}`);
  };

  // 1. Sibling Caller 1: POST /v1/ingest-tab
  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: tok,
    AGENT_TOKEN: 'cav4-agent-secret-0123456789ab',
  };
  const clipEmptyRes = await hubWorker.fetch(
    new Request('https://hub.example.com/v1/ingest-tab', {
      method: 'POST',
      headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        url: 'https://clip-xss.example.com/pure',
        markdown: '<script>alert(1)</script><img src=x onerror=alert(1)>',
        collectionId: 'clip-xss-coll',
      }),
    }),
    workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(clipEmptyRes.status, 400);
  assert.equal(((await clipEmptyRes.json()) as { error?: string }).error, 'empty_content');

  const clipMdRes = await hubWorker.fetch(
    new Request('https://hub.example.com/v1/ingest-tab', {
      method: 'POST',
      headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        url: 'https://clip-xss.example.com/mixed',
        title: '<script>alert(1)</script> CLIP_TITLE_21 [bad](javascript:alert(1))',
        markdown: '---\ntitle: <img src=x onerror=alert(1)>\n---\n# Heading\n\nCLIP_BODY_TOK_21 &lt;script&gt;alert(2)&lt;/script&gt; 5 < 10 <img src=x onerror=alert(1)>',
        collectionId: 'clip-xss-coll',
      }),
    }),
    workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(clipMdRes.status, 200);
  const clipMdJson = (await clipMdRes.json()) as { title: string; markdown: string; contentSha256: string };
  assertNoXss(clipMdJson.title, 'ingest-tab title');
  assertNoXss(clipMdJson.markdown, 'ingest-tab markdown');
  assert.ok(clipMdJson.title.includes('CLIP_TITLE_21'));
  assert.ok(clipMdJson.markdown.includes('CLIP_BODY_TOK_21'));
  const clipR2Obj = await bucket.get(r2PrivateDerivedKey('owner', SCRAPE_PIPELINE_VERSION, 'markdown', clipMdJson.contentSha256));
  assertNoXss(await clipR2Obj?.text(), 'ingest-tab R2 derived');

  const clipSearchRes = await hubWorker.fetch(
    new Request('https://hub.example.com/v1/collections/clip-xss-coll/search', {
      method: 'POST',
      headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
      body: JSON.stringify({ query: 'CLIP_BODY_TOK_21' }),
    }),
    workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(clipSearchRes.status, 200);
  const clipSearchJson = (await clipSearchRes.json()) as { hits: Array<{ title: string; snippet: string }> };
  assert.equal(clipSearchJson.hits.length, 1);
  assertNoXss(clipSearchJson.hits[0]?.title, 'ingest-tab search hit.title');
  assertNoXss(clipSearchJson.hits[0]?.snippet, 'ingest-tab search hit.snippet');

  const clipRawChunks = await searchDb
    .prepare("SELECT title, text FROM chunks WHERE collection_id = 'clip-xss-coll'")
    .all<{ title: string; text: string }>();
  assert.ok(clipRawChunks.results.length >= 1);
  for (const row of clipRawChunks.results) {
    assertNoXss(row.title, 'ingest-tab chunks.title');
    assertNoXss(row.text, 'ingest-tab chunks.text');
  }

  // 2. Sibling Caller 2: executeCrawlJob
  const webhookPayloads: Array<{ event?: string; data?: { title?: string; markdownPreview?: string } }> = [];
  const crawlCreated = await createCrawlJob({
    payload: {
      url: 'https://crawl-xss.example.com/',
      limit: 2,
      sitemap: 'skip',
      collectionId: 'crawl-xss-coll',
      webhook: { url: 'https://hooks.example.com/crawl-events', events: ['crawl.page'] },
    },
    userId: 'gh_alice',
    metaDb: metaDb as unknown as D1Database,
  });
  assert.equal(crawlCreated.ok, true);
  if (crawlCreated.ok) {
    await executeCrawlJob({
      crawlId: crawlCreated.crawlId,
      rootUrl: crawlCreated.rootUrl,
      options: crawlCreated.options,
      userId: 'gh_alice',
      env: { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database },
      webhookFetchFn: async (_input, init) => {
        if (typeof init?.body === 'string') {
          webhookPayloads.push(JSON.parse(init.body));
        }
        return new Response('ok', { status: 200 });
      },
      executeHubFetch: async (_t, rawBody) => {
        const reqs = (JSON.parse(rawBody) as { requests: Array<{ id: string; url: string }> }).requests;
        return {
          status: 200,
          via: 'agent:crawl',
          bodyText: JSON.stringify({
            results: reqs.map((req) =>
              req.url.endsWith('/md-page')
                ? {
                    id: req.id,
                    url: req.url,
                    finalUrl: req.url,
                    status: 200,
                    outcome: 'ok',
                    contentType: 'text/markdown; charset=utf-8',
                    title: '&lt;script&gt;alert(3)&lt;/script&gt; ITEM_TITLE_21',
                    body: '---\ntitle: <script>alert(1)</script> FM_CRAWL_21\n---\nCRAWL_MD_TOK_21 <img src=x onerror=alert(1)>',
                  }
                : {
                    id: req.id,
                    url: req.url,
                    finalUrl: req.url,
                    status: 200,
                    outcome: 'ok',
                    contentType: 'text/html; charset=utf-8',
                    body: '<html><head><title><script>alert(1)</script> CRAWL_HTML_TITLE_21</title></head><body><main><a href="/md-page">Next</a><p>CRAWL_HTML_TOK_21 <img src=x onerror=alert(1)></p></main></body></html>',
                  },
            ),
          }),
        };
      },
    });
    const crawlChunks = await searchDb
      .prepare("SELECT title, text FROM chunks WHERE collection_id = 'private:gh_alice:crawl-xss-coll'")
      .all<{ title: string; text: string }>();
    assert.ok(crawlChunks.results.length >= 2);
    for (const row of crawlChunks.results) {
      assertNoXss(row.title, 'crawl chunks.title');
      assertNoXss(row.text, 'crawl chunks.text');
    }
    const crawlPages = await metaDb
      .prepare('SELECT title, r2_key FROM private_crawl_pages WHERE crawl_id = ?')
      .bind(crawlCreated.crawlId)
      .all<{ title: string | null; r2_key: string | null }>();
    for (const pg of crawlPages.results) {
      assertNoXss(pg.title, 'private_crawl_pages.title');
      if (pg.r2_key) assertNoXss(await (await bucket.get(pg.r2_key))?.text(), 'crawl R2 markdown');
    }
    const pageEvents = webhookPayloads.filter((p) => p.event === 'crawl.page');
    assert.ok(pageEvents.length >= 1);
    for (const ev of pageEvents) {
      assertNoXss(ev.data?.title, 'webhook data.title');
      assertNoXss(ev.data?.markdownPreview, 'webhook data.markdownPreview');
    }
  }

  // 3. deriveMarkdownDocument non-HTML XSS hardening + executeIngestPipeline (derived & cached paths)
  const nonHtmlFixtures = [
    {
      label: 'vcard',
      url: 'https://derive-xss.example.com/contact.vcf',
      ct: 'text/vcard',
      body: 'BEGIN:VCARD\nVERSION:3.0\nFN:<script>alert(1)</script> VCARD_NAME_21\nNOTE:VCARD_BODY_21 <img src=x onerror=alert(1)>\nEND:VCARD',
      expectTitle: 'VCARD_NAME_21',
      expectBody: 'VCARD_BODY_21',
    },
    {
      label: 'icalendar',
      url: 'https://derive-xss.example.com/event.ics',
      ct: 'text/calendar',
      body: 'BEGIN:VCALENDAR\nVERSION:2.0\nX-WR-CALNAME:<script>alert(1)</script> ICS_CAL_21\nBEGIN:VEVENT\nSUMMARY:<script>alert(1)</script> ICS_SUM_21\nDESCRIPTION:ICS_BODY_21 <img src=x onerror=alert(1)>\nEND:VEVENT\nEND:VCALENDAR',
      expectTitle: 'ICS_CAL_21',
      expectBody: 'ICS_BODY_21',
    },
    {
      label: 'rss',
      url: 'https://derive-xss.example.com/rss.xml',
      ct: 'application/rss+xml',
      body: '<?xml version="1.0"?><rss version="2.0"><channel><title><![CDATA[<script>alert(1)</script> RSS_TITLE_21]]></title><link>https://derive-xss.example.com/</link><description>Feed</description><item><title>Item</title><link>https://derive-xss.example.com/1</link><description><![CDATA[RSS_BODY_21 <img src=x onerror=alert(1)>]]></description></item></channel></rss>',
      expectTitle: 'RSS_TITLE_21',
      expectBody: 'RSS_BODY_21',
    },
    {
      label: 'markdown-fm',
      url: 'https://derive-xss.example.com/note.md',
      ct: 'text/markdown',
      body: '---\ntitle: <script>alert(1)</script> MDFM_TITLE_21\n---\nMDFM_BODY_21 <img src=x onerror=alert(1)>',
      expectTitle: 'MDFM_TITLE_21',
      expectBody: 'MDFM_BODY_21',
    },
    {
      label: 'markdown-pure-xss-title',
      url: 'https://derive-xss.example.com/pure-xss-title.md',
      ct: 'text/markdown',
      body: '---\ntitle: <script>alert(1)</script>\n---\nPURE_TITLE_BODY_21 safe text',
      expectTitle: '',
      expectBody: 'PURE_TITLE_BODY_21',
    },
  ];

  // Direct deriveMarkdownDocument check (fresh 'derived' + subsequent 'cached')
  for (const fx of nonHtmlFixtures) {
    const rawBuf = Buffer.from(fx.body, 'utf-8');
    const cSha = createHash('sha256').update(rawBuf).digest('hex');
    const bSha = createHash('sha256').update(rawBuf).digest('hex');
    const derived = await deriveMarkdownDocument({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: bSha,
      contentSha256: cSha,
      contentType: fx.ct,
      baseUrl: fx.url,
      alreadyVerified: true,
      preloadedBytes: rawBuf,
      includeMarkdown: true,
    });
    assert.equal(derived.status, 'derived', `${fx.label} should derive`);
    if (derived.status === 'derived') {
      assertNoXss(derived.title, `derive ${fx.label} title`);
      assertNoXss(derived.markdown, `derive ${fx.label} markdown`);
      if (fx.expectTitle) {
        assert.ok((derived.title ?? '').includes(fx.expectTitle), `${fx.label} title missing ${fx.expectTitle}: ${derived.title}`);
      } else {
        assert.equal(derived.title, undefined, `${fx.label} pure-XSS title must sanitize to undefined`);
      }
      assert.ok((derived.markdown ?? '').includes(fx.expectBody));
      const r2Obj = await bucket.get(derived.r2Key);
      assertNoXss(await r2Obj?.text(), `derive R2 ${fx.label} body`);
      assertNoXss(r2Obj?.customMetadata?.title, `derive R2 ${fx.label} customMetadata.title`);
      const docRow = await metaDb.prepare('SELECT title FROM documents WHERE id = ?').bind(derived.documentId).first<{ title: string | null }>();
      assertNoXss(docRow?.title, `derive D1 documents.title ${fx.label}`);
    }
  }

  // executeIngestPipeline end-to-end (hits 'cached' on the already-derived shas AND indexes into SEARCH chunks!)
  const ingestResults = await Promise.all(
    nonHtmlFixtures.map(async (fx, idxNum) => {
      const rawBuf = Buffer.from(fx.body, 'utf-8');
      const gz = gzipSync(rawBuf);
      const bSha = createHash('sha256').update(gz).digest('hex');
      const cSha = createHash('sha256').update(rawBuf).digest('hex');
      await bucket.put(r2ArtifactKey('stored', bSha), gz);
      const manifestRes = await writeJobManifestToR2({
        bucket: bucket as unknown as R2Bucket,
        jobId: `job-ingest-cav4-${idxNum}`,
        via: 'container',
        rawReplyText: JSON.stringify({
          results: [
            {
              id: `r-${idxNum}`,
              url: fx.url,
              finalUrl: fx.url,
              status: 200,
              outcome: 'ok',
              contentType: fx.ct,
              body: fx.body,
              bodyEncoding: 'utf-8',
              artifact: {
                blobSha256: bSha,
                contentSha256: cSha,
                contentBytes: rawBuf.byteLength,
                storedBytes: gz.byteLength,
                encoding: 'gzip',
                retention: 'stored',
              },
            },
          ],
        }),
      });
      assert.equal(manifestRes.ok, true);
      if (manifestRes.ok) {
        return await executeIngestPipeline(
          {
            ARTIFACTS: bucket as unknown as R2Bucket,
            META: metaDb as unknown as D1Database,
            SEARCH: searchDb as unknown as D1Database,
          },
          { manifestKey: manifestRes.manifestKey, jobId: `job-ingest-cav4-${idxNum}`, via: 'container', collectionId: 'ingest-xss-coll' },
        );
      }
      return null;
    }),
  );
  assert.ok(ingestResults.every((r) => r && r.indexedCount >= 1));
  const ingestChunks = await searchDb
    .prepare("SELECT url, title, text FROM chunks WHERE collection_id = 'ingest-xss-coll'")
    .all<{ url: string; title: string; text: string }>();
  assert.ok(ingestChunks.results.length >= nonHtmlFixtures.length);
  assert.equal(new Set(ingestChunks.results.map((r) => r.url)).size, nonHtmlFixtures.length);
  for (const row of ingestChunks.results) {
    assertNoXss(row.title, `ingest chunks.title (${row.url})`);
    assertNoXss(row.text, `ingest chunks.text (${row.url})`);
    if (row.url.endsWith('pure-xss-title.md')) {
      assert.equal(row.title, '', 'pure-XSS title in ingest.ts must fallback to empty string');
    }
  }
});
