// The admin page in a real Chrome, on the production Worker with a connected test node.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { CHROME, openPage } from '../helpers/chrome-page.mjs';
import { createHubInstance, createOutboundRouter } from './harness.mjs';

const MCP_URL = 'https://tools.example.org/mcp';
const LONG_PAGE = 'https://docs.example.org/long';

describe('admin page', { skip: CHROME ? false : 'set EDGEFETCH_CHROME_BIN to a Chrome to run these' }, () => {
  let hub;
  let page;
  let key;

  before(async () => {
    const router = createOutboundRouter();
    const sentence = 'The guide explains how each part of the tool works and when to use it. ';
    router.html(LONG_PAGE, `<html><head><title>Long</title></head><body><main><h1>Long</h1><p>${sentence.repeat(200)}</p></main></body></html>`);
    router.mountMcpProtocolServer(MCP_URL, { tools: [{ name: 'lookup', description: sentence.repeat(20), readOnlyHint: true }] });
    hub = await createHubInstance({ router });
    const { cookie, csrf } = await hub.adminLogin();
    const made = await hub.fetch('/admin/api/caller-keys', {
      method: 'POST',
      headers: { cookie, origin: hub.origin, 'x-csrf-token': csrf, 'content-type': 'application/json' },
      body: JSON.stringify({ name: 'build bot', scopes: ['fetch', 'mcp'] }),
    });
    key = await made.json();
    assert.equal(made.status, 200, JSON.stringify(Object.keys(key)));
    const listed = await hub.mcp('tools/list', {}, { token: key.key });
    assert.equal(listed.status, 200, listed.rawText);
    page = await openPage(`${hub.origin}/admin`, (path, init) => hub.fetch(path, { ...init, headers: { ...init.headers, cookie } }));
    await page.until(`document.querySelector('#caller-keys-tbody code') && document.querySelector('#mcp-clients-tbody strong')`);
  });

  after(async () => {
    await page?.close();
    await hub?.dispose();
  });

  const tooWide = () => page.evaluate('document.documentElement.scrollWidth - document.documentElement.clientWidth');
  const boxScrolls = (id) => page.evaluate(`el('${id}').scrollWidth > el('${id}').clientWidth`);

  test('a long result scrolls in its box and leaves the page as wide as the window', async () => {
    await page.evaluate(`showPane('fleet'); el('f-url').value = '${LONG_PAGE}'; el('f-body').checked = true; el('run-fetch-btn').click()`);
    await page.until(`el('fetch-json').textContent.length > 2000`);
    assert.equal(await tooWide(), 0);
    assert.equal(await boxScrolls('fetch-json'), true);

    await page.evaluate(`showPane('connectors'); el('custom-mcp-btn').click(); el('mc-url').value = '${MCP_URL}'; el('mc-test-btn').click()`);
    await page.until(`el('mc-test-out').textContent.length > 500`);
    assert.equal(await tooWide(), 0);
    assert.equal(await boxScrolls('mc-test-out'), true);
  });

  test('the sharing card follows a connector that is saved and disconnected, without a reload', async () => {
    const sharing = `el('sharing-card').textContent`;
    await page.until(`${sharing}.includes('No connected servers')`);
    await page.evaluate(`showPane('connectors'); el('custom-mcp-btn').click(); el('mc-name').value = 'Lookup Tools';
      el('mc-slug').value = 'lookup-tools'; el('mc-url').value = '${MCP_URL}'; el('mcp-connect-form').requestSubmit()`);
    await page.until(`document.querySelector('[data-mcp-disconnect="lookup-tools"]')`);
    await page.until(`!${sharing}.includes('No connected servers') && /lookup-tools|Lookup Tools/.test(${sharing})`, 5_000);
    await page.evaluate(`document.querySelector('[data-mcp-disconnect="lookup-tools"]').click()`);
    await page.until(`!document.querySelector('[data-mcp-disconnect="lookup-tools"]')`);
    await page.until(`${sharing}.includes('No connected servers')`, 5_000);
  });

  test('a caller key is shown as one, under the name that the activity log gives it', async () => {
    const cells = (body, text) =>
      page.evaluate(`[...document.querySelectorAll('#${body} tr')].map((r) => [...r.cells].map((c) => c.textContent)).find((r) => r[0].includes('${text}'))`);
    const [principal, signedInWith] = await cells('mcp-clients-tbody', 'key:');
    assert.equal(signedInWith, 'Caller key');
    assert.equal(principal, `key:${key.id}`);
    const [name] = await cells('caller-keys-tbody', 'build bot');
    assert.ok(name.includes(principal), `${principal} is not in: ${name}`);
  });
});
