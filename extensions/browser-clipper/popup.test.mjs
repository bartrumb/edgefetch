import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

const popupPath = resolve(dirname(fileURLToPath(import.meta.url)), 'popup.js');
const popupSource = readFileSync(popupPath, 'utf8');

function createPopupHarness({ executeScriptResult, fetchImpl } = {}) {
  const listeners = new Map();
  const makeEl = (id, initial = {}) => ({
    id,
    value: '',
    hidden: false,
    textContent: '',
    ...initial,
    addEventListener(event, fn) {
      listeners.set(`${id}:${event}`, fn);
    },
  });

  const elements = {
    hubUrl: makeEl('hubUrl', { value: 'https://hub.example.com/sub///' }),
    callerToken: makeEl('callerToken', { value: 'tok_secret' }),
    collectionId: makeEl('collectionId', { value: 'my-clips' }),
    clipBtn: makeEl('clipBtn'),
    saveBtn: makeEl('saveBtn'),
    statusBox: makeEl('statusBox', { hidden: true }),
  };

  let capturedFunc = null;
  const fetchCalls = [];
  const storage = {};

  const sandbox = {
    URL,
    AbortSignal,
    document: {
      getElementById: (id) => elements[id],
    },
    chrome: {
      storage: {
        local: {
          get: async () => ({ ...storage }),
          set: async (cfg) => Object.assign(storage, cfg),
        },
      },
      permissions: {
        request: async () => true,
      },
      tabs: {
        query: async () => [{ id: 7, url: 'https://example.com/article' }],
      },
      scripting: {
        executeScript: async (opts) => {
          capturedFunc = opts.func;
          return executeScriptResult ?? [{ result: { url: 'https://example.com/article', title: 'T', html: '<p>Hi</p>' } }];
        },
      },
    },
    fetch: async (url, init) => {
      fetchCalls.push({ url, init });
      if (fetchImpl) return fetchImpl(url, init);
      return {
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ ok: true, title: 'T', collectionId: 'my-clips', indexedChunks: 1, markdown: 'Hi' }),
      };
    },
  };

  vm.runInNewContext(popupSource, sandbox, { filename: 'popup.js' });
  return { sandbox, elements, listeners, fetchCalls, getCapturedFunc: () => capturedFunc };
}

test('validateHubUrl rejects query, fragment, and credentials and normalizes pathname', () => {
  const { sandbox } = createPopupHarness();
  const validateHubUrl = sandbox.validateHubUrl;

  assert.equal(validateHubUrl('https://hub.example.com/'), 'https://hub.example.com');
  assert.equal(validateHubUrl('https://hub.example.com/prefix///'), 'https://hub.example.com/prefix');
  assert.equal(validateHubUrl('http://127.0.0.1:8787///'), 'http://127.0.0.1:8787');

  assert.throws(() => validateHubUrl('https://hub.example.com/?a=1'), /query string or fragment/i);
  assert.throws(() => validateHubUrl('https://hub.example.com/?'), /query string or fragment/i);
  assert.throws(() => validateHubUrl('https://hub.example.com/#frag'), /query string or fragment/i);
  assert.throws(() => validateHubUrl('https://hub.example.com/#'), /query string or fragment/i);
  assert.throws(() => validateHubUrl('https://user:pass@hub.example.com'), /credentials/i);
  assert.throws(() => validateHubUrl('http://remote.example.com'), /https:\/\//i);
});

test('clip flow sends redirect:error and credentials:omit and guards empty executeScript results', async () => {
  const harness = createPopupHarness();
  // Wait for initial loadSettings() microtask to finish, then override field values.
  await new Promise((r) => setImmediate(r));
  harness.elements.hubUrl.value = 'https://hub.example.com/base///';
  harness.elements.callerToken.value = 'tok_123';
  harness.elements.collectionId.value = 'clips';

  await harness.listeners.get('clipBtn:click')();

  assert.equal(harness.fetchCalls.length, 1);
  assert.equal(harness.fetchCalls[0].url, 'https://hub.example.com/base/v1/ingest-tab');
  assert.equal(harness.fetchCalls[0].init.redirect, 'error');
  assert.equal(harness.fetchCalls[0].init.credentials, 'omit');

  // The injected capture function safely handles null documentElement.
  const injected = harness.getCapturedFunc();
  assert.equal(typeof injected, 'function');
  const nullDomResult = vm.runInNewContext(`(${injected.toString()})()`, {
    window: { location: { href: 'https://example.com/' } },
    document: { title: 'Empty', documentElement: null },
  });
  assert.deepEqual({ ...nullDomResult }, { url: 'https://example.com/', title: 'Empty', html: '' });

  // Empty executeScript array must not throw destructuring TypeError.
  const emptyHarness = createPopupHarness({ executeScriptResult: [] });
  await new Promise((r) => setImmediate(r));
  emptyHarness.elements.hubUrl.value = 'https://hub.example.com';
  await emptyHarness.listeners.get('clipBtn:click')();
  assert.equal(emptyHarness.fetchCalls.length, 0);
  assert.match(emptyHarness.elements.statusBox.textContent, /no page content captured/i);
});
