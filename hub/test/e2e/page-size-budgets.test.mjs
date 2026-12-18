// Pages around the 4 MiB engine limit and the 18 MiB inline limit.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { createHubInstance, createOutboundRouter, MAX_WASM_INPUT_BYTES, withFreshHub } from './harness.mjs';
import { GOVINFO, BUMM } from './site-fixtures.mjs';

const over4Mib = (unit) => unit.repeat(Math.ceil((MAX_WASM_INPUT_BYTES + 64 * 1024) / unit.length));

const INLINE_HYDRATION_BUDGET_BYTES = 18 * 1024 * 1024;

const MAX_ARTIFACT_CONTENT_BYTES = 16 * 1024 * 1024;

function exactBytesHtml(targetBytes, titleMarker, bodySnippet = '') {
  const prefix = `<!doctype html><html><head><title>${titleMarker}</title></head><body><main><h1>${titleMarker}</h1>${bodySnippet}<p>`;
  const suffix = '</p></main></body></html>';
  const overhead = Buffer.byteLength(prefix, 'utf8') + Buffer.byteLength(suffix, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < overhead ${overhead}`);
  }
  return `${prefix}${'a'.repeat(targetBytes - overhead)}${suffix}`;
}
describe('pages over the limit', () => {
  test('a body the node left out sets edgeBudgetExceeded and names the artifact', async () => {
    const router = createOutboundRouter();
    const xml5Mib = `<sitemap>${over4Mib('<url><loc>https://l02.example.com/p</loc></url>')}</sitemap>`;
    await withFreshHub({ router }, async (hub) => {
      let expectedBlobSha = '';
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(xml5Mib, { requestId: req0.id });
          expectedBlobSha = art.blobSha256;
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/xml',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l02.example.com/sitemap.xml',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
      assert.equal(res.body.artifactId, expectedBlobSha);
      assert.equal(res.body.markdown, '');
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('4 MiB WASM input budget')));
    });
  });

  test('the same when the node says it did not extract', async () => {
    const router = createOutboundRouter();
    const html5Mib = `<html><body>${over4Mib('<p>chunk</p>')}</body></html>`;
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(html5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                extractedOnNode: false,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l02-false.example.com/big.html',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
    });
  });

  test('Markdown extracted on the node is used', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                extractedOnNode: true,
                markdown: '# Big Document\n\nExtracted natively on Go node.',
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l02-node.example.com/big.html',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, undefined);
      assert.equal(res.body.extractedOnNode, true);
      assert.match(res.body.markdown, /Extracted natively on Go node/);
    });
  });

  test('a PDF parsed on the node keeps its Markdown', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                pdfEngine: 'poppler-pdftotext',
                bodyOmitted: true,
                markdown: '# PDF Manual\n\nTorque specification 25 Nm.',
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l02-pdf.example.com/manual.pdf',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, undefined);
      assert.match(res.body.markdown, /Torque specification 25 Nm/);
    });
  });

  test('empty Markdown from the node sets edgeBudgetExceeded', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/xml',
                bodyOmitted: true,
                extractedOnNode: true,
                markdown: '',
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l02-empty.example.com/empty.xml',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
    });
  });
  test('rawBase64 reads a 5 MiB page from storage', async () => {
    const router = createOutboundRouter();
    const bigHtml5Mib = `<!doctype html><html><body><p>${'B'.repeat(5 * 1024 * 1024)}</p></body></html>`;
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          assert.ok(req0.formats?.includes('rawBase64'));
          const art = await helpers.uploadArtifact(bigHtml5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l03-html.example.com/5mb.html',
        target: 'agent',
        formats: ['rawBase64'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
      assert.equal(Buffer.from(res.body.rawBase64, 'base64').toString('utf8'), bigHtml5Mib);
    });
  });

  test('rawBase64 without parsers reads a 5 MiB PDF from storage', async () => {
    const router = createOutboundRouter();
    const pdf5Mib = Buffer.concat([
      Buffer.from('%PDF-1.7\n%EOF\n', 'utf8'),
      Buffer.alloc(5 * 1024 * 1024, 0x20),
    ]);
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(pdf5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                kind: 'binary',
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l03-pdf.example.com/5mb.pdf',
        target: 'agent',
        formats: ['rawBase64'],
        parsers: [],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
      const decoded = Buffer.from(res.body.rawBase64, 'base64');
      assert.equal(decoded.byteLength, pdf5Mib.byteLength);
      assert.equal(decoded.subarray(0, 8).toString('utf8'), '%PDF-1.7');
    });
  });

  test('Markdown and rawBase64 of a 5 MiB page: the bytes and a warning', async () => {
    const router = createOutboundRouter();
    const bigHtml5Mib = `<!doctype html><html><body><p>${'C'.repeat(5 * 1024 * 1024)}</p></body></html>`;
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(bigHtml5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l03-mixed.example.com/5mb.html',
        target: 'agent',
        formats: ['markdown', 'rawBase64'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('4 MiB edge budget') && w.includes('rawBase64')));
    });
  });

  test('without rawBase64 a 5 MiB page stays capped at 4 MiB', async () => {
    const router = createOutboundRouter();
    const bigHtml5Mib = `<!doctype html><html><body><p>${'D'.repeat(5 * 1024 * 1024)}</p></body></html>`;
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          assert.equal(helpers.call.options?.maxInlineBodyBytes, MAX_WASM_INPUT_BYTES);
          const art = await helpers.uploadArtifact(bigHtml5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l03-ctrl.example.com/5mb.html',
        target: 'agent',
        formats: ['markdown'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
      assert.equal(res.body.rawBase64, undefined);
    });
  });

  test('a file over 18 MiB is left out and its artifact is named', async () => {
    const router = createOutboundRouter();
    // Use non-UTF-8 bytes (0xff) so encodeBodyForWire base64-encodes (15 MiB -> 20 MiB > 18 MiB wire budget).
    const big15Mib = Buffer.alloc(15 * 1024 * 1024, 0xff);
    await withFreshHub({ router }, async (hub) => {
      let expectedBlobSha = '';
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(big15Mib, { requestId: req0.id });
          expectedBlobSha = art.blobSha256;
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                kind: 'binary',
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l03-15mb.example.com/huge.pdf',
        target: 'agent',
        formats: ['rawBase64'],
        parsers: [],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.rawBase64, undefined);
      assert.equal(res.body.artifactId, expectedBlobSha);
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('artifactId')));
    });
  });
});
describe('pages over the limit (2)', () => {

  test('a body over 4 MiB never enters the engine', async () => {
    const router = createOutboundRouter();
    const bigHtml = `<!doctype html><html><head><title>Huge</title></head><body><main>${over4Mib('<p>large payload row</p>')}</main></body></html>`;
    router.html('https://huge-cf.example.com/big.html', bigHtml);
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({
        url: 'https://huge-cf.example.com/big.html',
        target: 'container',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
      assert.equal(res.body.markdown, '');
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('4 MiB WASM input budget')));
    });
  });
});
describe('pages at the limit', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    router.json('https://custom-help.example.org/api/v2/help_center/en-us/articles/105.json', {
      article: { id: 105, title: 'UNTRUSTED_ZD_MARKER', body: '<p>Cross-host</p>', draft: false },
    });

    // Federal Register
    router.status('https://www.federalregister.gov/api/v1/documents/2024-99999.json', 404, '{"error":"not found"}', {
      'content-type': 'application/json',
    });
    router.status(
      'https://www.federalregister.gov/documents/2024/01/02/2024-99999/missing',
      404,
      '<html><body><h1>Not Found</h1></body></html>',
      { 'content-type': 'text/html' },
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00002.json', {});
    router.html(
      'https://www.federalregister.gov/documents/2024/01/02/2024-00002/empty-json',
      '<!doctype html><html><head><title>FR HTML Fallback</title></head><body><main><h1>FR HTML Fallback</h1><p>Rule text.</p></main></body></html>',
    );
    router.json('https://www.federalregister.gov/api/v1/documents/2024-00003.json', {
      document_number: '2024-00003',
      title: 'Minimal Notice',
      agencies: [],
      cfr_references: [],
      docket_ids: [],
      effective_on: null,
      pdf_url: 'javascript:alert(1)',
    });
    router.html(
      'https://www.federalregister.gov/documents/2024/01/02/2024-00004/over-4mb',
      '<!doctype html><html><head><title>Oversized FR Fallback</title></head><body><main><h1>Oversized FR Fallback</h1><p>Safe fallback.</p></main></body></html>',
    );

    // CPSC & SaferProducts
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && u.searchParams.get('RecallNumber') === '99999',
      [],
    );
    router.json(
      (u) => u.hostname === 'www.saferproducts.gov' && u.pathname === '/RestWebServices/Recall' && !u.searchParams.get('RecallNumber'),
      [{ RecallID: 1, RecallNumber: '00001', Title: 'UNBOUNDED_DUMP_MARKER' }],
    );
    router.status(
      (u) =>
        u.hostname === 'www.saferproducts.gov' &&
        u.pathname === '/RestWebServices/Recall' &&
        (u.searchParams.get('RecallNumber') === '24777' || u.searchParams.get('RecallNumber') === '24-777'),
      500,
      'Internal Server Error',
    );
    router.html(
      'https://www.cpsc.gov/Recalls/2024/No-Recall-Number-Page',
      '<!doctype html><html><head><title>Safety Notice</title></head><body><main><h1>Safety Notice</h1><p>General consumer advisory without recall ID.</p></main></body></html>',
    );

    // US CFR GovInfo
    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol9/html/CFR-2023-title16-vol9.htm',
      exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, '16 CFR Vol 9 Huge'),
    );
    router.json(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol9',
      { ...GOVINFO.wssearchContentDetail, packageId: 'CFR-2023-title16-vol9', title: 'Title 16 Volume 9 Summary' },
    );

    router.html(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol8/html/CFR-2023-title16-vol8.htm',
      exactBytesHtml(MAX_WASM_INPUT_BYTES, '16 CFR Part 1512', '<p>Bicycle safety standard exact 4 MiB body.</p>'),
    );

    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title49-404/html/CFR-2023-title49-404.htm', 404, 'Not Found');
    router.status(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title49-404',
      404,
      'Not Found',
    );

    router.status('https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol7/html/CFR-2023-title16-vol7.htm', 404, 'Not Found');
    router.text(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol7',
      '{"title":',
      { headers: { 'content-type': 'application/json; charset=utf-8' } },
    );
    router.html(
      'https://www.govinfo.gov/app/details/CFR-2023-title16-vol7',
      '<!doctype html><html><head><title>Details Shell</title></head><body><main><h1>Details Shell</h1><p>GovInfo fallback shell.</p></main></body></html>',
    );

    router.status(
      'https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol6/html/CFR-2023-title16-vol6-sec1.htm',
      404,
      'Not Found',
    );
    router.json(
      (u) => u.hostname === 'www.govinfo.gov' && u.pathname === '/wssearch/getContentDetail' && u.searchParams.get('packageId') === 'CFR-2023-title16-vol6',
      {
        ...GOVINFO.wssearchContentDetail,
        packageId: 'CFR-2023-title16-vol6',
        granuleId: 'CFR-2023-title16-vol6-sec1',
        title: 'Granule Section 1',
      },
    );

    // EUR-Lex
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'EUR-Lex Over 4MiB'),
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/' && u.searchParams.get('uri') === 'CELEX:32023R1542',
      '<!doctype html><html><head><title>EU Regulation Overview</title></head><body><main><h1>EU Regulation Overview</h1><p>Fallback summary.</p></main></body></html>',
    );
    router.status(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/FR/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:32016R0679',
      500,
      'Internal Server Error',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/FR/TXT/' && u.searchParams.get('uri') === 'CELEX:32016R0679',
      '<!doctype html><html><head><title>GDPR Portal Fallback</title></head><body><main><h1>GDPR Portal Fallback</h1><p>French regulation fallback.</p></main></body></html>',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/HTML/' && u.searchParams.get('uri') === 'CELEX:EMPTY',
      '<html><body></body></html>',
    );
    router.html(
      (u) => u.hostname === 'eur-lex.europa.eu' && u.pathname === '/legal-content/EN/TXT/' && u.searchParams.get('uri') === 'CELEX:EMPTY',
      '<!doctype html><html><head><title>Empty HTML Fallback</title></head><body><main><h1>Empty HTML Fallback</h1><p>EUR-Lex portal fallback.</p></main></body></html>',
    );

    // XenForo 2
    router.html(
      'https://forums.electricbikereview.com/threads/empty-thread.100/',
      `<!doctype html><html><head><title>Empty Thread</title></head><body>
        <div class="p-title"><h1 class="p-title-value">Empty Thread</h1></div>
        <article class="message message--post" data-author="bob" id="post-1">
          <div class="message-content"><div class="bbWrapper">   </div><aside class="message-signature">Signed: Bob</aside></div>
        </article>
      </body></html>`,
    );
    router.html(
      'https://forums.electricbikereview.com/threads/nested-quotes.101/',
      `<!doctype html><html><head><title>Nested Quotes</title></head><body>
        <div class="p-body-sidebar"><div>SIDEBAR_PROMO</div></div>
        <div class="p-body-main">
          <div class="p-title"><h1 class="p-title-value">Nested Quotes Thread</h1></div>
          <article class="message message--post" data-author="alice" id="post-1">
            <div class="message-userDetails"><h4 class="message-name">alice</h4></div>
            <header class="message-attribution"><time class="u-dt" datetime="2026-10-01T10:00:00Z">Oct 1, 2026</time><a href="#post-1">#1</a></header>
            <div class="message-content"><div class="bbWrapper">Initial motor torque measurement is 85 Nm.</div></div>
          </article>
          <article class="message message--post" data-author="charlie" id="post-2">
            <div class="message-userDetails"><h4 class="message-name">charlie</h4></div>
            <header class="message-attribution"><time class="u-dt" datetime="2026-10-01T11:00:00Z">Oct 1, 2026</time><a href="#post-2">#2</a></header>
            <div class="message-content"><div class="bbWrapper">
              <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">
                <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">
                  <blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-content">Deep level 3 quote</div></blockquote>
                  Level 2 quote
                </div></blockquote>
                Initial motor torque measurement is 85 Nm.
              </div></blockquote>
              Confirmed with calibrated wrench.
            </div></div>
          </article>
        </div>
      </body></html>`,
    );
    router.html(
      'https://forums.electricbikereview.com/threads/huge-thread.102/',
      `<!doctype html><html><head><title>Huge Thread</title></head><body><main>${over4Mib(
        '<article class="message message--post" data-author="spam"><div class="bbWrapper">Post payload row</div></article>',
      )}</main></body></html>`,
    );

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a page a node returns over 4 MiB sets edgeBudgetExceeded', async () => {
    const res = await hub.scrape({
      url: 'https://forums.electricbikereview.com/threads/huge-thread.102/',
      target: 'container',
      discoverLlmsTxt: false,
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.edgeBudgetExceeded, true);
    assert.equal(res.body.markdown, '');
    assert.ok((res.body.warnings ?? []).some((w) => w.includes('4 MiB WASM input budget')));
  });
});
describe('pages at the limit (2)', () => {
  test('exactly 4 MiB is extracted', async () => {
    const exact4MHtml = exactBytesHtml(MAX_WASM_INPUT_BYTES, 'Exact 4MiB');
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                body: exact4MHtml,
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l02-t2-1.example.com/exact-4mb.html',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, undefined);
      assert.match(res.body.markdown, /Exact 4MiB/);
    });
  });

  test('one byte more sets edgeBudgetExceeded', async () => {
    const overHtml = exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'Over 4MiB');
    await withFreshHub(async (h) => {
      let expectedSha;
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(overHtml, { requestId: req0.id });
          expectedSha = art.blobSha256;
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                extractedOnNode: false,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l02-t2-2.example.com/over-4mb.html',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
      assert.equal(res.body.markdown, '');
      assert.equal(res.body.artifactId, expectedSha);
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('4 MiB WASM input budget')));
    });
  });

  test('Markdown from the site is cut, not refused', async () => {
    const r = createOutboundRouter();
    const mdPrefix = '# Huge Origin Markdown\n\n';
    const hugeMd = `${mdPrefix}${'m'.repeat(MAX_WASM_INPUT_BYTES + 1 - Buffer.byteLength(mdPrefix, 'utf8'))}`;
    r.text('https://l02-t2-3.example.com/over-4mb.md', hugeMd, {
      headers: { 'content-type': 'text/markdown; charset=utf-8' },
    });
    await withFreshHub({ router: r }, async (h) => {
      const res = await h.scrape({
        url: 'https://l02-t2-3.example.com/over-4mb.md',
        target: 'container',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, undefined);
      assert.equal(res.body.contentSource, 'origin-markdown');
      assert.equal(res.body.sourceTruncated, true);
      assert.match(res.body.markdown, /Huge Origin Markdown/);
    });
  });

  test('node Markdown that ignored includeTags is refused', async () => {
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                extractedOnNode: true,
                markdown: '# Scoped',
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l02-t2-4.example.com/tag-scoped.html',
        target: 'agent',
        includeTags: ['main'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
      assert.equal(res.body.markdown, '');
    });
  });

  test('node Markdown over its own budget sets edgeBudgetExceeded', async () => {
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                extractedOnNode: true,
                markdownOverBudget: true,
                markdown: '',
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l02-t2-5.example.com/huge-node-md.html',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.edgeBudgetExceeded, true);
      assert.equal(res.body.markdown, '');
    });
  });
  test('rawBase64 reads one byte over 4 MiB', async () => {
    const html4MPlus1 = exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'RawBase64 4MiB+1');
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(html4MPlus1, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l03-t2-1.example.com/4mb-plus-1.html',
        target: 'agent',
        formats: ['rawBase64'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
      assert.equal(Buffer.from(res.body.rawBase64, 'base64').byteLength, MAX_WASM_INPUT_BYTES + 1);
    });
  });

  test('a 16 MiB PDF fits in the inline limit', async () => {
    const header = '%PDF-1.7\n';
    const footer = '\n%%EOF\n';
    const pdf16Mib = Buffer.concat([
      Buffer.from(header, 'ascii'),
      Buffer.alloc(MAX_ARTIFACT_CONTENT_BYTES - header.length - footer.length, 0x20),
      Buffer.from(footer, 'ascii'),
    ]);
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(pdf16Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l03-t2-2.example.com/16mb-pdf.pdf',
        target: 'agent',
        formats: ['rawBase64'],
        parsers: [],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
      assert.equal(Buffer.from(res.body.rawBase64, 'base64').byteLength, MAX_ARTIFACT_CONTENT_BYTES);
    });
  });

  test('14 MiB that grows past 18 MiB as base64 is left out with a warning', async () => {
    const bin14Mib = Buffer.alloc(14 * 1024 * 1024, 0xff);
    await withFreshHub(async (h) => {
      let expectedSha;
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(bin14Mib, { requestId: req0.id });
          expectedSha = art.blobSha256;
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l03-t2-3.example.com/14mb-bin.pdf',
        target: 'agent',
        formats: ['rawBase64'],
        parsers: [],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.rawBase64, undefined);
      assert.equal(res.body.artifactId, expectedSha);
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('artifactId')));
    });
  });

  test('rawBase64 asks the node for up to 18 MiB', async () => {
    const html5Mib = exactBytesHtml(5 * 1024 * 1024, 'RawBase64 5MiB');
    await withFreshHub(async (h) => {
      let seenMaxInline;
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          seenMaxInline = helpers.call.options?.maxInlineBodyBytes;
          const art = await helpers.uploadArtifact(html5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l03-t2-4.example.com/5mb-raw-only.html',
        target: 'agent',
        formats: ['rawBase64'],
        discoverLlmsTxt: false,
      });
      assert.equal(seenMaxInline, INLINE_HYDRATION_BUDGET_BYTES);
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
    });
  });

  test('parsers: [] returns a large PDF without edgeBudgetExceeded', async () => {
    const pdf5Mib = Buffer.concat([
      Buffer.from('%PDF-1.7\n', 'ascii'),
      Buffer.alloc(5 * 1024 * 1024 - 16, 0x20),
      Buffer.from('\n%%EOF\n', 'ascii'),
    ]);
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(pdf5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l03-t2-5.example.com/5mb-parsers-empty.pdf',
        target: 'agent',
        parsers: [],
        formats: ['markdown'],
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(typeof res.body.rawBase64, 'string');
      assert.equal(res.body.edgeBudgetExceeded, undefined);
    });
  });
});
describe('pages at the limit (3)', () => {

  test('4,194,304 bytes pass and 4,194,305 do not', async () => {
    const router = createOutboundRouter();
    router.html('https://exact-4m.example.com/doc.html', exactBytesHtml(MAX_WASM_INPUT_BYTES, 'Boundary Marker'));
    router.html('https://over-4m.example.com/doc.html', exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'Boundary Marker'));
    await withFreshHub({ router }, async (hub) => {
      const okRes = await hScrape(hub, 'https://exact-4m.example.com/doc.html');
      assert.equal(okRes.status, 200);
      assert.equal(okRes.body.edgeBudgetExceeded, undefined);
      assert.match(okRes.body.markdown, /Boundary Marker/);

      const overRes = await hScrape(hub, 'https://over-4m.example.com/doc.html');
      assert.equal(overRes.status, 200);
      assert.equal(overRes.body.edgeBudgetExceeded, true);
      assert.equal(overRes.body.markdown, '');
      assert.ok((overRes.body.warnings ?? []).some((w) => w.includes('4 MiB WASM input budget')));
    });

    async function hScrape(hub, url) {
      return hub.scrape({ url, target: 'container', discoverLlmsTxt: false });
    }
  });
});
describe('budgets with rendering and other formats', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();

    // bumm.de with relative JSON-LD Product.url
    const bummRelativeUrl = BUMM.productHtml('en').replace(
      '"sku": "164RTSNDI-01",',
      '"url": "/en/product-detail/iq-x.html",\n    "sku": "164RTSNDI-01",',
    );
    router.setRobots('bumm.de', BUMM.robotsTxt);
    router.html('https://bumm.de/en/product-detail/iq-x.html', bummRelativeUrl);

    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('a rendered page over 4 MiB does not crash the engine', async () => {
    const localRouter = createOutboundRouter();
    const bigHtml5Mib = `<html><body><main>${over4Mib('<p>rendered element</p>')}</main></body></html>`;
    await withFreshHub({ router: localRouter }, async (localHub) => {
      let autoRenderCap;
      let expectedBlob = '';
      await localHub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          if (req0.id === 'auto-render-1') {
            autoRenderCap = helpers.call.options?.maxInlineBodyBytes;
            const art = await helpers.uploadArtifact(bigHtml5Mib, { requestId: req0.id });
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'text/html',
                  bodyOmitted: true,
                  artifact: art,
                },
              ],
            });
            return;
          }
          if (String(req0.url).includes('primary-big.example.com')) {
            const art = await helpers.uploadArtifact(bigHtml5Mib, { requestId: req0.id });
            expectedBlob = art.blobSha256;
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'text/html',
                  bodyOmitted: true,
                  artifact: art,
                },
              ],
            });
            return;
          }
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                body: '<html><body><div id="root"></div><script src="/app.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });

      const spaRes = await localHub.scrape({
        url: 'https://spa-over.example.com/app',
        discoverLlmsTxt: false,
      });
      assert.equal(spaRes.status, 200);
      assert.equal(spaRes.body.ok, true);
      assert.equal(autoRenderCap, MAX_WASM_INPUT_BYTES);

      const primaryRes = await localHub.scrape({
        url: 'https://primary-big.example.com/huge',
        target: 'agent',
        discoverLlmsTxt: false,
      });
      assert.equal(primaryRes.status, 200);
      assert.equal(primaryRes.body.edgeBudgetExceeded, true);
      assert.equal(primaryRes.body.artifactId, expectedBlob);
    });
  });

  test('one 5 MiB page: no Markdown, full rawBase64', async () => {
    const localRouter = createOutboundRouter();
    const bigHtml5Mib = `<!doctype html><html><body><p>${'M'.repeat(5 * 1024 * 1024)}</p></body></html>`;
    await withFreshHub({ router: localRouter }, async (localHub) => {
      await localHub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const art = await helpers.uploadArtifact(bigHtml5Mib, { requestId: req0.id });
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });

      const mdOnly = await localHub.scrape({
        url: 'https://l02-l03.example.com/5mb-a.html',
        target: 'agent',
        formats: ['markdown'],
        discoverLlmsTxt: false,
      });
      assert.equal(mdOnly.status, 200);
      assert.equal(mdOnly.body.edgeBudgetExceeded, true);
      assert.equal(mdOnly.body.markdown, '');
      assert.equal(mdOnly.body.rawBase64, undefined);

      const withRaw = await localHub.scrape({
        url: 'https://l02-l03.example.com/5mb-b.html',
        target: 'agent',
        formats: ['markdown', 'rawBase64'],
        discoverLlmsTxt: false,
      });
      assert.equal(withRaw.status, 200);
      assert.equal(withRaw.body.edgeBudgetExceeded, undefined);
      assert.equal(Buffer.from(withRaw.body.rawBase64, 'base64').toString('utf8'), bigHtml5Mib);
      assert.ok((withRaw.body.warnings ?? []).some((w) => w.includes('4 MiB edge budget') && w.includes('rawBase64')));
    });
  });

  test('a 5 MiB PDF is returned and a 15 MiB binary is not', async () => {
    const localRouter = createOutboundRouter();
    localRouter.setRobots('bumm.de', BUMM.robotsTxt);
    localRouter.html('https://bumm.de/en/product-detail/iq-x.html', BUMM.productHtml('en'));

    const pdf5Mib = Buffer.concat([Buffer.from('%PDF-1.7\n%EOF\n', 'utf8'), Buffer.alloc(5 * 1024 * 1024, 0x20)]);
    // Use 0xff non-UTF-8 bytes so base64 expansion (20 MiB) exceeds the 18 MiB wire budget.
    const pdf15Mib = Buffer.alloc(15 * 1024 * 1024, 0xff);

    await withFreshHub({ router: localRouter }, async (localHub) => {
      const bummRes = await localHub.scrape({
        url: 'https://bumm.de/en/product-detail/iq-x.html',
        formats: ['markdown', 'links'],
        discoverLlmsTxt: false,
      });
      assert.equal(bummRes.status, 200);
      assert.equal(bummRes.body.extractorId, 'bumm-de');
      const pdfUrl = (bummRes.body.links ?? []).find((l) => l.includes('Anleitung_IQ-X.pdf'));
      assert.ok(pdfUrl, 'Expected Anleitung_IQ-X.pdf in bumm.de links');

      let expectedHugeSha = '';
      await localHub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const isHuge = String(req0.url).includes('huge=1');
          const art = await helpers.uploadArtifact(isHuge ? pdf15Mib : pdf5Mib, { requestId: req0.id });
          if (isHuge) expectedHugeSha = art.blobSha256;
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                kind: 'binary',
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/pdf',
                bodyOmitted: true,
                artifact: art,
              },
            ],
          });
        },
      });

      const okPdf = await localHub.scrape({
        url: pdfUrl,
        target: 'agent',
        formats: ['rawBase64'],
        parsers: [],
        discoverLlmsTxt: false,
      });
      assert.equal(okPdf.status, 200);
      const dec5 = Buffer.from(okPdf.body.rawBase64, 'base64');
      assert.equal(dec5.byteLength, pdf5Mib.byteLength);
      assert.equal(dec5.subarray(0, 8).toString('utf8'), '%PDF-1.7');

      const hugePdf = await localHub.scrape({
        url: `${pdfUrl}?huge=1`,
        target: 'agent',
        formats: ['rawBase64'],
        parsers: [],
        discoverLlmsTxt: false,
      });
      assert.equal(hugePdf.status, 200);
      assert.equal(hugePdf.body.rawBase64, undefined);
      assert.equal(hugePdf.body.artifactId, expectedHugeSha);
      assert.ok((hugePdf.body.warnings ?? []).some((w) => w.includes('artifactId')));
    });
  });
});
