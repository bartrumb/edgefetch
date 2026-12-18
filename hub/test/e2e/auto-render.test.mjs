// When a scrape asks a node to render a page, and what it does with the result.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { createOutboundRouter, MAX_WASM_INPUT_BYTES, withFreshHub } from './harness.mjs';

const over4Mib = (unit) => unit.repeat(Math.ceil((MAX_WASM_INPUT_BYTES + 64 * 1024) / unit.length));

function exactBytesHtml(targetBytes, titleMarker, bodySnippet = '') {
  const prefix = `<!doctype html><html><head><title>${titleMarker}</title></head><body><main><h1>${titleMarker}</h1>${bodySnippet}<p>`;
  const suffix = '</p></main></body></html>';
  const overhead = Buffer.byteLength(prefix, 'utf8') + Buffer.byteLength(suffix, 'utf8');
  if (targetBytes < overhead) {
    throw new Error(`targetBytes ${targetBytes} < overhead ${overhead}`);
  }
  return `${prefix}${'a'.repeat(targetBytes - overhead)}${suffix}`;
}
describe('automatic rendering', () => {
  test('the render request carries the 4 MiB limit', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      let autoRenderMaxInline;
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          if (req0.id === 'auto-render-1') {
            autoRenderMaxInline = helpers.call.options?.maxInlineBodyBytes;
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'text/html',
                  body: `<html><body><main><h1>Rendered SPA</h1><p>${'word '.repeat(80)}</p></main></body></html>`,
                  bodyEncoding: 'utf-8',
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
      const res = await hub.scrape({
        url: 'https://l05-spa.example.com/app',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(autoRenderMaxInline, MAX_WASM_INPUT_BYTES);
    });
  });

  test('so does the render of a Workday redirect page', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      let wdStubMaxInline;
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          if (req0.id === 'wd-stub-render-1') {
            wdStubMaxInline = helpers.call.options?.maxInlineBodyBytes;
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'text/html',
                  body: '<html><body><main><h1>Workday Careers</h1><p>Senior Engineer role open now.</p></main></body></html>',
                  bodyEncoding: 'utf-8',
                },
              ],
            });
            return;
          }
          if (req0.id === 'scrape-1') {
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'application/json',
                  body: '{"widget":"redirect","url":"https://l05acme.wd1.myworkdayjobs.com/en-US/Careers","externalSpa":true}',
                  bodyEncoding: 'utf-8',
                },
              ],
            });
            return;
          }
          await helpers.sendReply({
            results: [{ id: req0.id, url: req0.url, status: 500, outcome: 'error', problem: 'HTTP 500' }],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l05acme.wd1.myworkdayjobs.com/en-US/Careers',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(wdStubMaxInline, MAX_WASM_INPUT_BYTES);
    });
  });

  test('a rendered page within the limit is used', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const isRender = req0.id === 'auto-render-1';
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                body: isRender
                  ? `<html><body><main><h1>Hydrated Content</h1><p>${'detail '.repeat(60)}</p></main></body></html>`
                  : '<html><body><div id="root"></div><script src="/bundle.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l05-render.example.com/page',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.rendered, true);
      assert.equal(res.body.renderedVia, 'browser-auto');
      assert.match(res.body.markdown, /Hydrated Content/);
    });
  });

  test('a rendered page over 4 MiB is capped', async () => {
    const router = createOutboundRouter();
    const bigRendered5Mib = `<html><body><main>${over4Mib('<p>rendered item</p>')}</main></body></html>`;
    await withFreshHub({ router }, async (hub) => {
      await hub.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          if (req0.id === 'auto-render-1') {
            assert.equal(helpers.call.options?.maxInlineBodyBytes, MAX_WASM_INPUT_BYTES);
            const art = await helpers.uploadArtifact(bigRendered5Mib, { requestId: req0.id });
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
                body: '<html><body><div id="root"></div><script src="/bundle.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l05-over.example.com/huge-spa',
        discoverLlmsTxt: false,
      });
      // Since auto-render-1 returned bodyOmitted: true without body, scrape keeps thin SPA fallback without crashing WASM.
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
    });
  });

  test('renderMode off never renders', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const agent = await hub.connectMockAgent({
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
                body: '<html><body><div id="root"></div><script src="/bundle.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await hub.scrape({
        url: 'https://l05-off.example.com/spa',
        renderMode: 'off',
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(agent.frames.filter((f) => f.call.requests?.[0]?.id === 'auto-render-1').length, 0);
    });
  });
});
describe('rendering limits and failures', () => {
  test('a rendered page of exactly 4 MiB is used', async () => {
    const rendered4M = exactBytesHtml(MAX_WASM_INPUT_BYTES, 'Rendered Exact 4MiB', `<p>${'word '.repeat(60)}</p>`);
    await withFreshHub(async (h) => {
      let seenMaxInline;
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          if (req0.id === 'auto-render-1') {
            seenMaxInline = helpers.call.options?.maxInlineBodyBytes;
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'text/html',
                  body: rendered4M,
                  bodyEncoding: 'utf-8',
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
                body: '<html><body><div id="root"></div><script src="/a.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await h.scrape({ url: 'https://l05-t2-1.example.com/spa', discoverLlmsTxt: false });
      assert.equal(seenMaxInline, MAX_WASM_INPUT_BYTES);
      assert.equal(res.status, 200);
      assert.equal(res.body.rendered, true);
      assert.equal(res.body.renderedVia, 'browser-auto');
    });
  });

  test('without a browser node the static page is returned with a warning', async () => {
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        capabilities: 'artifacts-v1',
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
                body: '<html><body><div id="root"></div><script src="/a.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await h.scrape({ url: 'https://l05-t2-2.example.com/spa-503', discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      assert.equal(res.body.rendered, false);
      assert.ok((res.body.warnings ?? []).some((w) => w.includes('browser-v1')));
    });
  });

  test('a render with fewer words than the static page is not used', async () => {
    await withFreshHub(async (h) => {
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const isRender = req0.id === 'auto-render-1';
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                body: isRender
                  ? '<html><body><main><p>Empty</p></main></body></html>'
                  : '<html><body><main><h1>Initial Static Heading</h1><p>Initial words one two three four five six seven eight nine ten eleven twelve.</p></main><script src="/a.js"></script></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await h.scrape({ url: 'https://l05-t2-3.example.com/spa-same', discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.equal(res.body.rendered, false);
      assert.match(res.body.markdown, /Initial Static Heading/);
    });
  });

  test('a Workday render over 4 MiB is capped', async () => {
    const bigWdHtml = exactBytesHtml(MAX_WASM_INPUT_BYTES + 1, 'Huge Workday');
    await withFreshHub(async (h) => {
      let wdStubMaxInline;
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          if (req0.id === 'wd-stub-render-1') {
            wdStubMaxInline = helpers.call.options?.maxInlineBodyBytes;
            const art = await helpers.uploadArtifact(bigWdHtml, { requestId: req0.id });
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
          if (req0.id === 'scrape-1') {
            await helpers.sendReply({
              results: [
                {
                  id: req0.id,
                  url: req0.url,
                  finalUrl: req0.url,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'application/json',
                  body: '{"widget":"redirect","url":"https://l05t2.wd1.myworkdayjobs.com/en-US/Careers","externalSpa":true}',
                  bodyEncoding: 'utf-8',
                },
              ],
            });
            return;
          }
          await helpers.sendReply({
            results: [{ id: req0.id, url: req0.url, status: 500, outcome: 'error', problem: 'HTTP 500' }],
          });
        },
      });
      const res = await h.scrape({
        url: 'https://l05t2.wd1.myworkdayjobs.com/en-US/Careers',
        discoverLlmsTxt: false,
      });
      assert.equal(wdStubMaxInline, MAX_WASM_INPUT_BYTES);
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
    });
  });

  test('a page that is only an external frame is rendered', async () => {
    await withFreshHub(async (h) => {
      let seenMaxInline;
      await h.connectMockAgent({
        onDispatch: async (_msg, helpers) => {
          const req0 = helpers.call.requests?.[0] ?? {};
          const isRender = req0.id === 'auto-render-1';
          if (isRender) seenMaxInline = helpers.call.options?.maxInlineBodyBytes;
          await helpers.sendReply({
            results: [
              {
                id: req0.id,
                url: req0.url,
                finalUrl: req0.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                body: isRender
                  ? `<html><body><main><h1>Hydrated Iframe</h1><p>${'job '.repeat(60)}</p></main></body></html>`
                  : '<html><body><iframe src="https://widget.example.com/board"></iframe></body></html>',
                bodyEncoding: 'utf-8',
              },
            ],
          });
        },
      });
      const res = await h.scrape({ url: 'https://l05-t2-5.example.com/iframe-spa', discoverLlmsTxt: false });
      assert.equal(seenMaxInline, MAX_WASM_INPUT_BYTES);
      assert.equal(res.status, 200);
      assert.equal(res.body.rendered, true);
    });
  });
});
