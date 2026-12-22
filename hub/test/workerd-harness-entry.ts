import prodWorker, { AgentHubDO as ProdAgentHubDO, CrawlWorkflow, IngestWorkflow } from '../src/index.ts';
import type { AgentHubEngine } from '../src/agent-hub.ts';
import { envWithNode } from './helpers/workerd-node.ts';
import { executeIngestPipeline, isContentVerifiedInMetaD1, pruneExpiredFetchHistory, writeJobManifestToR2 } from '../src/ingest.ts';
import { deliverSignedWebhook, signWebhookPayload } from '../src/webhook.ts';
import { D1FtsSearchIndex } from '../src/search-index.ts';
import { r2ArtifactKey, type OptionalStorageBindings } from '../src/storage.ts';
import { deriveMarkdownDocument } from '../src/stored-pages.ts';
import { executeSearchCall } from '../src/web-search.ts';

export { CrawlWorkflow, IngestWorkflow };

export class AgentHubDO extends ProdAgentHubDO {
  async __testSql(query: string): Promise<unknown[]> {
    return this.ctx.storage.sql.exec(query).toArray();
  }

  async __testAbort(): Promise<void> {
    (this.ctx as unknown as { abort(reason?: string): void }).abort('test_do_reset');
  }

  async __testSeedHosts(count: number): Promise<void> {
    const base = Date.now() + 2_000;
    for (let i = 0; i < count; i++) {
      (this as unknown as { engine: AgentHubEngine }).engine.recordHostPacing(`h${i}.example.com`, base);
      this.ctx.storage.sql.exec(
        'INSERT OR REPLACE INTO host_windows (host, next_allowed_at) VALUES (?, ?)',
        `raw-${i}.example.com`,
        base + i,
      );
    }
  }
}

export default {
  async fetch(request: Request, env: Record<string, unknown>, ctx: ExecutionContext): Promise<Response> {
    const url = new URL(request.url);
    const ns = env.AGENT_HUB as DurableObjectNamespace<AgentHubDO>;
    if (url.pathname === '/__test_sql' && request.method === 'POST') {
      const q = await request.text();
      const stub = ns.get(ns.idFromName('global'));
      return Response.json(await stub.__testSql(q));
    }
    if (url.pathname === '/__test_abort') {
      const stub = ns.get(ns.idFromName('global'));
      await stub.__testAbort().catch(() => undefined);
      return Response.json({ aborted: true });
    }
    if (url.pathname === '/__test_migrate' && request.method === 'POST') {
      const { metaSql, searchSql } = (await request.json()) as { metaSql?: string; searchSql?: string };
      const splitStatements = (sql: string) =>
        sql
          .replace(/\r\n/g, '\n')
          .split(/\n\s*\n/)
          .map((s) => s.trim())
          .filter(Boolean);
      if (metaSql && env.META) {
        const meta = env.META as D1Database;
        for (const s of splitStatements(metaSql)) await meta.prepare(s).run();
      }
      if (searchSql && env.SEARCH) {
        const search = env.SEARCH as D1Database;
        for (const s of splitStatements(searchSql)) await search.prepare(s).run();
      }
      return Response.json({ migrated: true });
    }
    if (url.pathname === '/__test_s4_idempotency' && request.method === 'POST') {
      const storageEnv = env as unknown as OptionalStorageBindings;
      // Hostile query-secret URL + robots-disallowed entry used intentionally to test replay idempotency and secret scrubbing.
      const hostileSecretUrlIngestManifest = JSON.stringify({
        results: [
          {
            id: 'req-1',
            url: 'https://shop.example.com/item?secret=DO_NOT_LEAK_IN_FETCHES',
            kind: 'page',
            status: 200,
            outcome: 'ok',
            problem: 'note on https://shop.example.com/item?secret=DO_NOT_LEAK',
            attempts: 1,
            durationMs: 45,
            timing: { ttfbMs: 12 },
          },
          {
            id: 'req-2',
            url: 'https://shop.example.com/private',
            kind: 'page',
            status: 0,
            outcome: 'skip',
            problem: 'robots.txt disallowed /private',
            attempts: 0,
            durationMs: 2,
          },
        ],
      });
      const written = await writeJobManifestToR2({
        bucket: storageEnv.ARTIFACTS!,
        jobId: 'job_idem_1',
        via: 'agent:site-1',
        siteId: 'site-1',
        rawReplyText: hostileSecretUrlIngestManifest,
      });
      if (!written.ok) return Response.json(written, { status: 500 });

      // Run the exact same job TWICE to prove step retry / workflow replay idempotency!
      const stepNames: string[] = [];
      await executeIngestPipeline(storageEnv, { manifestKey: written.manifestKey, jobId: 'job_idem_1', siteId: 'site-1', via: 'agent:site-1' }, async (n, fn) => {
        stepNames.push(n);
        return await fn();
      });
      await executeIngestPipeline(storageEnv, { manifestKey: written.manifestKey, jobId: 'job_idem_1', siteId: 'site-1', via: 'agent:site-1' });

      const meta = storageEnv.META!;
      const fetchRows = (await meta.prepare("SELECT id, robots_decision, problem FROM fetches WHERE job_id = 'job_idem_1' ORDER BY request_id ASC").all()).results;
      const pageCountForJob =
        (await meta.prepare("SELECT COUNT(*) AS c FROM pages WHERE host = 'shop.example.com'").first<{ c: number }>())?.c ?? 0;

      // Insert a 95-day-old fetch row and verify pruneExpiredFetchHistory removes it while keeping fresh rows!
      await meta
        .prepare(
          `INSERT INTO fetches (id, job_id, request_id, page_id, via, status, outcome, robots_decision, attempts, duration_ms, fetched_at)
           VALUES ('ft_old_95d', 'job_old', 'r0', (SELECT id FROM pages WHERE host = 'shop.example.com' LIMIT 1), 'agent:s1', 200, 'ok', 'allowed', 1, 10, ?)`,
        )
        .bind(Date.now() - 95 * 24 * 60 * 60_000)
        .run();
      const pruned = await pruneExpiredFetchHistory(meta);
      const oldStillExists =
        ((await meta.prepare("SELECT COUNT(*) AS c FROM fetches WHERE id = 'ft_old_95d'").first<{ c: number }>())?.c ?? 0) > 0;

      return Response.json({
        stepNames,
        fetchCount: fetchRows.length,
        pageCountForJob,
        robotsDecisions: fetchRows.map((r) => r.robots_decision),
        leakedSecretInFetches: JSON.stringify(fetchRows).includes('DO_NOT_LEAK'),
        pruned,
        oldStillExists,
      });
    }
    if (url.pathname === '/__test_s5_verification' && request.method === 'POST') {
      const storageEnv = env as unknown as OptionalStorageBindings;
      const bucket = storageEnv.ARTIFACTS!;
      const meta = storageEnv.META!;
      const hex = (b: ArrayBuffer) => [...new Uint8Array(b)].map((x) => x.toString(16).padStart(2, '0')).join('');
      const gzipBytes = async (raw: Uint8Array) =>
        new Uint8Array(await new Response(new Blob([raw]).stream().pipeThrough(new CompressionStream('gzip'))).arrayBuffer());

      // 1) Valid stored artifact
      const goodRaw = new TextEncoder().encode('<html><body>Verified stored article payload!</body></html>');
      const goodGz = await gzipBytes(goodRaw);
      const goodBlobSha = hex(await crypto.subtle.digest('SHA-256', goodGz));
      const goodContentSha = hex(await crypto.subtle.digest('SHA-256', goodRaw));
      await bucket.put(r2ArtifactKey('stored', goodBlobSha), goodGz, { sha256: goodBlobSha });

      // 2) Poisoned contentSha256 claim (valid gzip blob in R2, lied about uncompressed SHA-256)
      const liedRaw = new TextEncoder().encode('<html><body>Tampered agent claim</body></html>');
      const liedGz = await gzipBytes(liedRaw);
      const liedBlobSha = hex(await crypto.subtle.digest('SHA-256', liedGz));
      const fakeContentSha = 'aa'.repeat(32);
      await bucket.put(r2ArtifactKey('stored', liedBlobSha), liedGz, { sha256: liedBlobSha });

      // 3) Gzip decompression bomb (~260 bytes compressed -> 200 KiB uncompressed zeros, tested against 32 KiB cap)
      const bombRaw = new Uint8Array(200 * 1024);
      const bombGz = await gzipBytes(bombRaw);
      const bombBlobSha = hex(await crypto.subtle.digest('SHA-256', bombGz));
      const bombContentSha = hex(await crypto.subtle.digest('SHA-256', bombRaw));
      await bucket.put(r2ArtifactKey('stored', bombBlobSha), bombGz, { sha256: bombBlobSha });

      // 4) Expired / missing R2 object
      const expiredBlobSha = 'ee'.repeat(32);
      const expiredContentSha = 'cc'.repeat(32);

      const manifestReply = JSON.stringify({
        results: [
          {
            id: 'v-good',
            url: 'https://verify.example.com/good',
            status: 200,
            outcome: 'ok',
            artifact: {
              blobSha256: goodBlobSha,
              contentSha256: goodContentSha,
              contentBytes: goodRaw.byteLength,
              storedBytes: goodGz.byteLength,
              encoding: 'gzip',
              retention: 'stored',
            },
          },
          {
            id: 'v-lied',
            url: 'https://verify.example.com/lied',
            status: 200,
            outcome: 'ok',
            artifact: {
              blobSha256: liedBlobSha,
              contentSha256: fakeContentSha,
              contentBytes: liedRaw.byteLength,
              storedBytes: liedGz.byteLength,
              encoding: 'gzip',
              retention: 'stored',
            },
          },
          {
            id: 'v-bomb',
            url: 'https://verify.example.com/bomb',
            status: 200,
            outcome: 'ok',
            artifact: {
              blobSha256: bombBlobSha,
              contentSha256: bombContentSha,
              contentBytes: 1024, // agent lied about size too
              storedBytes: bombGz.byteLength,
              encoding: 'gzip',
              retention: 'stored',
            },
          },
          {
            id: 'v-expired',
            url: 'https://verify.example.com/expired',
            status: 200,
            outcome: 'ok',
            artifact: {
              blobSha256: expiredBlobSha,
              contentSha256: expiredContentSha,
              contentBytes: 512,
              storedBytes: 128,
              encoding: 'gzip',
              retention: 'stored',
            },
          },
        ],
      });

      const written = await writeJobManifestToR2({
        bucket,
        jobId: 'job_s5_verify',
        via: 'agent:site-1',
        siteId: 'site-1',
        rawReplyText: manifestReply,
      });
      if (!written.ok) return Response.json(written, { status: 500 });

      const rejectedReasons: Array<{ blobSha256: string; reason: string }> = [];
      const pipelineOut = await executeIngestPipeline(
        storageEnv,
        { manifestKey: written.manifestKey, jobId: 'job_s5_verify', siteId: 'site-1', via: 'agent:site-1' },
        undefined,
        {
          maxContentBytes: 32_768,
          onArtifactRejected: ({ blobSha256, reason }) => {
            rejectedReasons.push({ blobSha256, reason });
          },
        },
      );

      const goodVerified = await isContentVerifiedInMetaD1(meta, goodContentSha);
      const liedVerified = await isContentVerifiedInMetaD1(meta, fakeContentSha);
      const bombVerified = await isContentVerifiedInMetaD1(meta, bombContentSha);
      const expiredVerified = await isContentVerifiedInMetaD1(meta, expiredContentSha);

      const liedR2Remaining = (await bucket.head(r2ArtifactKey('stored', liedBlobSha))) !== null;
      const bombR2Remaining = (await bucket.head(r2ArtifactKey('stored', bombBlobSha))) !== null;
      const liedRowCount =
        (await meta.prepare('SELECT COUNT(*) AS c FROM artifacts WHERE blob_sha256 = ?').bind(liedBlobSha).first<{ c: number }>())?.c ?? 0;
      const bombRowCount =
        (await meta.prepare('SELECT COUNT(*) AS c FROM artifacts WHERE blob_sha256 = ?').bind(bombBlobSha).first<{ c: number }>())?.c ?? 0;

      // Verify `derive-<contentSha>-v1` recorded `pipeline_version = 1` + derived Markdown in R2 ONLY for the verified artifact!
      const derivedDocRow = await meta
        .prepare('SELECT pipeline_version, r2_key, bytes FROM documents WHERE content_sha256 = ? LIMIT 1')
        .bind(goodContentSha)
        .first<{ pipeline_version: number; r2_key: string; bytes: number }>();
      const derivedR2Text = derivedDocRow ? await (await bucket.get(derivedDocRow.r2_key))?.text() : null;
      const unverifiedDeriveAttempt = await deriveMarkdownDocument({
        bucket,
        metaDb: meta,
        blobSha256: expiredBlobSha,
        contentSha256: expiredContentSha,
      });

      // Verify 9 GB capacity ceiling halts new FTS5 indexing cleanly with `search_capacity_reached`!
      const cappedIdx = new D1FtsSearchIndex(env.SEARCH as D1Database, {
        warnBytes: 512,
        maxBytes: 1024,
        initialSizeBytes: 2048,
      });
      const capStop = await cappedIdx.replacePageChunks({
        collectionId: 'capped',
        documentId: 'd_cap',
        pageId: 'p_cap',
        url: 'https://example.com/cap',
        title: 'Cap',
        markdown: 'Blocked by 9 GB ceiling',
        fetchedAt: Date.now(),
      });

      return Response.json({
        verifiedCount: pipelineOut.verifiedCount,
        rejectedCount: pipelineOut.rejectedCount,
        expiredCount: pipelineOut.expiredCount,
        derivedCount: pipelineOut.derivedCount,
        rejectedReasons: rejectedReasons.map((r) => r.reason).sort(),
        goodVerified,
        liedVerified,
        bombVerified,
        expiredVerified,
        liedR2Remaining,
        bombR2Remaining,
        liedRowCount,
        bombRowCount,
        expiredBlobSha,
        derivedPipelineVersion: derivedDocRow?.pipeline_version ?? 0,
        derivedR2Text,
        unverifiedDeriveStatus: unverifiedDeriveAttempt.status,
        capacityStopStatus: capStop.status,
      });
    }
    if (url.pathname === '/__test_v2_search_and_webhook' && request.method === 'POST') {
      const storageEnv = env as unknown as OptionalStorageBindings;
      let capturedSig = '';
      let capturedTs = 0;
      let capturedBody = '';
      const webhookSignatureCaptureProtocolFetch: typeof fetch = async (_u, init) => {
        const hdrs = new Headers(init?.headers);
        capturedSig = hdrs.get('x-edgefetch-signature') ?? '';
        capturedTs = Number(hdrs.get('x-edgefetch-timestamp') ?? 0);
        capturedBody = String(init?.body ?? '');
        return new Response('ok', { status: 200 });
      };
      const whRes = await deliverSignedWebhook({
        webhook: { url: 'https://hooks.example.com/edgefetch', secret: 'whsec_test_123' },
        event: 'crawl.completed',
        crawlId: 'crw_test_1',
        data: { fetchedCount: 2 },
        selfHost: 'hub.local',
        fetchFn: webhookSignatureCaptureProtocolFetch,
      });
      const expectedSig = `sha256=${await signWebhookPayload('whsec_test_123', `${capturedTs}.${capturedBody}`)}`;
      const ssrfBlocked = await deliverSignedWebhook({
        webhook: { url: 'https://127.0.0.1/hook', secret: 'whsec_test_123' },
        event: 'crawl.completed',
        crawlId: 'crw_test_1',
        data: {},
      });

      // Test RRF fusion across spec-documented Brave + SearXNG wire protocol handlers and private SEARCH D1 FTS5 collection.
      const scriptedSearchProviderProtocolFetch: typeof fetch = async (reqUrl) => {
        const u = String(reqUrl);
        if (u.includes('api.search.brave.com')) {
          return Response.json({
            web: {
              results: [
                { url: 'https://docs.astral.sh/uv/', title: 'Installing uv (Brave)', description: 'Install uv via winget or standalone installer' },
                { url: 'https://spam.example.com/ad', title: 'Excluded Ad', description: 'Excluded domain' },
              ],
            },
          });
        }
        if (u.includes('searx.example.org')) {
          return Response.json({
            results: [
              { url: 'https://docs.astral.sh/uv/', title: 'Installing uv (SearXNG)', content: 'Upgrading uv and uninstallation guide' },
              { url: 'https://docs.astral.sh/uv/concepts/projects/', title: 'uv Projects', content: 'Project structure and lockfile management' },
            ],
          });
        }
        throw new Error(`unexpected search provider protocol request: ${u}`);
      };
      const searchOut = await executeSearchCall({
        payload: {
          query: 'winget uninstallation',
          max_results: 5,
          include_answer: true,
          exclude_domains: ['spam.example.com'],
          collections: ['uv-kb'],
        },
        env: {
          ...storageEnv,
          BRAVE_API_KEY: 'brave_protocol_test_key',
          SEARXNG_URL: 'https://searx.example.org',
        },
        providerFetchFn: scriptedSearchProviderProtocolFetch,
      });

      return Response.json({
        webhookDelivered: whRes.delivered,
        signatureValid: capturedSig === expectedSig && capturedSig.startsWith('sha256='),
        ssrfWebhookBlocked: ssrfBlocked.delivered === false,
        searchStatus: searchOut.status,
        searchResults: searchOut.body.results,
        unhonoredOptions: searchOut.body.unhonoredOptions,
      });
    }
    if (url.pathname === '/__test_storage_verify' && request.method === 'POST') {
      const { metaSql, searchSql } = (await request.json()) as { metaSql: string; searchSql: string };
      const artifacts = env.ARTIFACTS as R2Bucket;
      const meta = env.META as D1Database;
      const search = env.SEARCH as D1Database;

      const splitStatements = (sql: string) =>
        sql
          .replace(/\r\n/g, '\n')
          .split(/\n\s*\n/)
          .map((s) => s.trim())
          .filter(Boolean);
      for (const s of splitStatements(metaSql)) await meta.prepare(s).run();
      for (const s of splitStatements(searchSql)) await search.prepare(s).run();

      const plainBytes = new TextEncoder().encode('<html><body>' + 'edgefetch s1 '.repeat(1000) + '</body></html>');
      const gzBuf = await new Response(new Blob([plainBytes]).stream().pipeThrough(new CompressionStream('gzip'))).arrayBuffer();
      const hex = (b: ArrayBuffer) => [...new Uint8Array(b)].map((x) => x.toString(16).padStart(2, '0')).join('');
      const blobSha = hex(await crypto.subtle.digest('SHA-256', gzBuf));
      const contentSha = hex(await crypto.subtle.digest('SHA-256', plainBytes));
      const key = r2ArtifactKey('stored', blobSha);

      const firstPut = await artifacts.put(key, gzBuf, {
        sha256: blobSha,
        onlyIf: new Headers({ 'if-none-match': '*' }),
        httpMetadata: { contentType: 'application/gzip' },
      });
      const dupPut = await artifacts.put(key, gzBuf, {
        sha256: blobSha,
        onlyIf: new Headers({ 'if-none-match': '*' }),
      });

      let badHashFailed = false;
      try {
        await artifacts.put('raw/bad.gz', gzBuf, { sha256: '00'.repeat(32) });
      } catch {
        badHashFailed = true;
      }

      const obj = await artifacts.get(key);
      const digestStream = new crypto.DigestStream('SHA-256');
      await obj!.body.pipeThrough(new DecompressionStream('gzip')).pipeTo(digestStream);
      const streamedContentSha = hex(await digestStream.digest);

      const now = Date.now();
      await meta.batch([
        meta
          .prepare(
            `INSERT INTO pages (id, url, host, latest_content_sha256, first_seen_at, last_fetched_at, last_changed_at)
             VALUES (?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(id) DO UPDATE SET last_fetched_at = excluded.last_fetched_at`,
          )
          .bind('p1', 'https://example.com/a', 'example.com', contentSha, now, now, now),
        meta
          .prepare(
            `INSERT INTO pages (id, url, host, latest_content_sha256, first_seen_at, last_fetched_at, last_changed_at)
             VALUES (?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(id) DO UPDATE SET last_fetched_at = excluded.last_fetched_at`,
          )
          .bind('p1', 'https://example.com/a', 'example.com', contentSha, now, now, now),
      ]);
      const pageCount = (await meta.prepare('SELECT COUNT(*) AS c FROM pages').first<{ c: number }>())?.c ?? 0;

      await search.batch([
        search
          .prepare(
            `INSERT INTO chunks (collection_id, document_id, page_id, ordinal, url, title, heading, text, fetched_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
          )
          .bind('docs', 'd1', 'p1', 0, 'https://example.com/a', 'Running Crawlers', 'Intro', 'Durable Objects coordinate running agents.', now),
      ]);
      const ftsHits = await search
        .prepare(
          `SELECT c.page_id, bm25(chunks_fts, 5.0, 2.0, 1.0) AS rank
           FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid
           WHERE chunks_fts MATCH ? AND c.collection_id = ? ORDER BY rank LIMIT 5`,
        )
        .bind('"run" OR "agents"', 'docs')
        .all();

      return Response.json({
        firstStored: firstPut !== null,
        dupReturnedNull: dupPut === null,
        badHashFailed,
        streamedHashMatches: streamedContentSha === contentSha,
        pageCount,
        ftsHitCount: ftsHits.results.length,
      });
    }
    // TEST_NODE=1 connects a test node that answers fetches; without it the hub has no node.
    const hubEnv = env.TEST_NODE === '1' ? envWithNode(env) : env;
    return (prodWorker as { fetch(req: Request, e: unknown, c?: unknown): Promise<Response> }).fetch(request, hubEnv, ctx);
  },
};
