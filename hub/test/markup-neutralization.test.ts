// HTML and Markdown from a page must not be able to run script wherever its text is returned or indexed.

import { nodeReading } from './helpers/ask-node';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { executeIngestPipeline, writeJobManifestToR2 } from '../src/ingest';
import { createCrawlJob, executeCrawlJob } from '../src/crawl-job';
import { deriveMarkdownDocument } from '../src/stored-pages';
import { D1FtsSearchIndex } from '../src/search-index';
import { r2ArtifactKey, r2PrivateDerivedKey, SCRAPE_PIPELINE_VERSION } from '../src/storage';

import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import search0001Sql from '../migrations/search/0001_fts.sql';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';

const XSS = '<script>alert("title")</script><img src=x onerror=alert(1)>';

/** A posting, a help article and a feed, whose titles and texts carry markup and an address. */
const hostilePages: Record<string, { contentType: string; body: string }> = {
  'https://api.lever.co/v0/postings/acme/01234567-89ab-cdef-0123-456789abcdef': {
    contentType: 'application/json',
    body: JSON.stringify({
      text: `${XSS} bob@secret.example LEVERTITLE`,
      hostedUrl: 'https://jobs.lever.co/acme/01234567-89ab-cdef-0123-456789abcdef',
      description: '<p>LEVERBODY contact body@secret.example <img src=x onerror=alert(1)></p>',
    }),
  },
  'https://acme.zendesk.com/api/v2/help_center/en-us/articles/4242.json?include=sections,categories': {
    contentType: 'application/json',
    body: JSON.stringify({
      article: {
        id: 4242,
        title: `${XSS} alice@secret.example HELPTITLE`,
        html_url: 'https://acme.zendesk.com/hc/en-us/articles/4242-pumps',
        updated_at: '2026-10-01T00:00:00Z',
        body: '<p>HELPBODY reach body@secret.example <script>alert(2)</script></p>',
      },
    }),
  },
  'https://feed.example.com/feed.xml': {
    contentType: 'application/rss+xml',
    body: `<?xml version="1.0"?><rss version="2.0"><channel><title><![CDATA[${XSS} carol@secret.example FEEDTITLE]]></title>
<link>https://feed.example.com/</link><description>News</description><item><title>One</title><link>https://feed.example.com/1</link>
<description><![CDATA[FEEDBODY contact body@secret.example <img src=x onerror=alert(1)>]]></description></item></channel></rss>`,
  },
};

const oneSite = (pages: typeof hostilePages) =>
  async (_target: string, rawBody: string) => ({
    bodyText: JSON.stringify({
      results: (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests.map((r) => ({ status: 404, body: '', ...(pages[r.url] ? { status: 200, ...pages[r.url] } : {}) })),
    }),
  });

test('extracted pages are indexed without markup, and without personal data when asked', async (t) => {
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  t.after(() => searchDb.close());
  const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);
  const askNode = nodeReading(oneSite(hostilePages), { env: { SEARCH: searchDb } });
  for (const redactPii of [true, false]) {
    const collectionId = redactPii ? 'redacted' : 'as-written';
    const res = await askNode({
      path: '/v1/extract',
      payload: {
        urls: ['https://jobs.lever.co/acme/01234567-89ab-cdef-0123-456789abcdef', 'https://acme.zendesk.com/hc/en-us/articles/4242-pumps', 'https://feed.example.com/feed.xml'],
        collectionId, redactPii, noCache: true,
      },
      userId: 'gh_7',
    });
    assert.equal(res?.status, 200, JSON.stringify(res?.body));
    for (const [word, titleWord] of [['LEVERBODY', 'LEVERTITLE'], ['HELPBODY', 'HELPTITLE'], ['FEEDBODY', 'FEEDTITLE']] as const) {
      const hits = await idx.searchCollection({ collectionId: `private:gh_7:${collectionId}`, query: word });
      assert.equal(hits.length, 1, `${collectionId}: ${word}`);
      const { title, text } = hits[0]!;
      assert.ok(title.includes(titleWord), title);
      assert.doesNotMatch(title, /<[a-z!/]/i);
      assert.doesNotMatch(text, /<script|<img/i);
      assert.equal(`${title} ${text}`.includes('secret.example'), !redactPii, `${title} ${text}`);
      if (redactPii) assert.ok(title.includes('[REDACTED_EMAIL]'), title);
    }
  }
});

test('the raw content of an extracted page is as clean as its passages', async () => {
  const askNode = nodeReading(oneSite({
    'https://docs.example.com/guide': {
      contentType: 'text/html; charset=utf-8',
      body: '<!doctype html><html><head><title>[foo<](https://x.com)script>alert(1)</script> Guide</title></head><body><main><h1>Deployment Guide</h1><p>PUMPWORD reach alice@secret.example <script>alert(1)</script><img src=x onerror=alert(1)></p></main></body></html>',
    },
    'https://docs.example.com/blank.md': { contentType: 'text/markdown; charset=utf-8', body: '<script>alert(1)</script><img src=x onerror=alert(1)>' },
  }));
  const extract = async (url: string, query?: string) => {
    const res = await askNode({ path: '/v1/extract', payload: { urls: [url], query, includeRawContent: true, redactPii: true, noCache: true }, userId: 'gh_7' });
    return (res!.body.results as Array<{ rawContent?: string; title?: string; noRelevantMatch?: boolean; chunks?: unknown[] }>)[0] ?? {};
  };
  const found = await extract('https://docs.example.com/guide', 'PUMPWORD');
  const notFound = await extract('https://docs.example.com/guide', 'zeppelin');
  assert.ok(found.chunks?.length);
  assert.equal(notFound.noRelevantMatch, true);
  for (const r of [found, notFound]) {
    assert.ok(r.rawContent?.includes('PUMPWORD'), JSON.stringify(r));
    assert.doesNotMatch(`${r.title} ${r.rawContent} ${JSON.stringify(r.chunks)}`, /<script|<img|alice@/i);
  }
  const blank = await extract('https://docs.example.com/blank.md');
  assert.deepEqual([blank.chunks ?? [], blank.rawContent ?? ''], [[], '']);
});

test('pages indexed by a browser tab, a crawl or an import are neutralized', async (t) => {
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
  const localWebhookProtocolReceiver = createServer((req, res) => {
    const chunks: Buffer[] = [];
    req.on('data', (chunk: Buffer) => chunks.push(chunk));
    req.on('end', () => {
      const raw = Buffer.concat(chunks).toString('utf8');
      if (raw) webhookPayloads.push(JSON.parse(raw));
      res.writeHead(200, { 'content-type': 'text/plain' });
      res.end('ok');
    });
  });
  await new Promise<void>((resolve) => localWebhookProtocolReceiver.listen(0, '127.0.0.1', resolve));
  t.after(() => localWebhookProtocolReceiver.close());
  const webhookPort = (localWebhookProtocolReceiver.address() as { port: number }).port;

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
    const hostileXssCrawlNodeReplies = async (_t: unknown, rawBody: string) => {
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
    };
    await executeCrawlJob({
      crawlId: crawlCreated.crawlId,
      rootUrl: crawlCreated.rootUrl,
      options: crawlCreated.options,
      userId: 'gh_alice',
      env: { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database },
      webhookFetchFn: async (_input, init) =>
        fetch(`http://127.0.0.1:${webhookPort}/crawl-events`, {
          method: init?.method ?? 'POST',
          headers: init?.headers,
          body: init?.body,
        }),
      askNode: nodeReading(hostileXssCrawlNodeReplies),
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
  const hostileXssNonHtmlPayloads = [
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
  for (const fx of hostileXssNonHtmlPayloads) {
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
    hostileXssNonHtmlPayloads.map(async (fx, idxNum) => {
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
  assert.ok(ingestChunks.results.length >= hostileXssNonHtmlPayloads.length);
  assert.equal(new Set(ingestChunks.results.map((r) => r.url)).size, hostileXssNonHtmlPayloads.length);
  for (const row of ingestChunks.results) {
    assertNoXss(row.title, `ingest chunks.title (${row.url})`);
    assertNoXss(row.text, `ingest chunks.text (${row.url})`);
    if (row.url.endsWith('pure-xss-title.md')) {
      assert.equal(row.title, '', 'pure-XSS title in ingest.ts must fallback to empty string');
    }
  }
});
