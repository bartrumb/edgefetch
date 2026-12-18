import assert from 'node:assert/strict';
import test from 'node:test';

import { executeScrapeCall, fetchNostrRelayNip01Events } from '../src/scrape';
import { callCoreWasm, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { postExtractHtml } from './post-fetch-wasm';

function makeOverflowMock(statusCode: number, bodyStr: string, ct: string, finalUrl?: string) {
  return async (_t: unknown, body: string) => {
    const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    const outcome =
      statusCode >= 200 && statusCode < 300
        ? 'ok'
        : statusCode === 404
          ? 'not_found'
          : statusCode === 410
            ? 'gone'
            : statusCode === 403
              ? 'blocked'
              : 'error';
    return {
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: req.id,
            url: req.url,
            ...(finalUrl ? { finalUrl } : {}),
            outcome,
            status: statusCode,
            contentType: ct,
            body: bodyStr,
          },
        ],
      }),
    };
  };
}

class MockNostrWebSocket {
  static instances: MockNostrWebSocket[] = [];
  readonly url: string;
  readonly sentMessages: string[] = [];
  closedWith?: { code?: number; reason?: string };
  readyState = 0;
  private listeners = new Map<string, Array<(ev: unknown) => void>>();

  constructor(url: string) {
    this.url = url;
    MockNostrWebSocket.instances.push(this);
  }

  addEventListener(type: string, fn: (ev: unknown) => void): void {
    const arr = this.listeners.get(type) ?? [];
    arr.push(fn);
    this.listeners.set(type, arr);
  }

  emit(type: string, ev: unknown): void {
    for (const fn of this.listeners.get(type) ?? []) {
      fn(ev);
    }
  }

  send(data: string): void {
    this.sentMessages.push(data);
  }

  close(code?: number, reason?: string): void {
    this.closedWith = { code, reason };
    this.readyState = 3;
    this.emit('close', {});
  }
}

test('Nostr relays are only read, and unsafe relay addresses are refused before connecting', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();
  MockNostrWebSocket.instances = [];

  assert.equal(callCoreWasm<{ enabled: boolean }>('nostr_prepare_nip01', { url: 'https://nos.lol/' }).enabled, false);
  assert.equal(callCoreWasm<{ enabled: boolean }>('nostr_prepare_nip01', { url: 'https://nos.lol/?nip01=1&kinds=1&limit=5' }).enabled, true);
  assert.equal(callCoreWasm<{ enabled: boolean }>('nostr_prepare_nip01', { url: 'https://nos.lol/?kinds=1,30023' }).enabled, true);

  // SSRF / port / credential / private-IP guards fail closed BEFORE opening WS
  let factoryCalled = false;
  for (const badUrl of [
    'http://nos.lol/?nip01=1',
    'https://nos.lol:8443/?nip01=1',
    'https://user:pass@nos.lol/?nip01=1',
    'https://127.0.0.1/?nip01=1',
    'https://169.254.169.254/?nip01=1',
    'https://hub.example.com/?nip01=1',
  ]) {
    const res = await fetchNostrRelayNip01Events({
      url: badUrl,
      selfHost: 'hub.example.com',
      webSocketFactory: () => {
        factoryCalled = true;
        return new MockNostrWebSocket('wss://bad/') as unknown as WebSocket;
      },
    });
    assert.equal(res.ok, false, `Expected Nostr WS SSRF rejection for ${badUrl}`);
  }
  assert.equal(factoryCalled, false, 'WebSocket factory must NEVER be called for unsafe Nostr URLs');

  // robots_disallowed on NIP-11 precheck also blocks WS
  const robotsBlocked = await executeScrapeCall({
    payload: { url: 'https://nos.lol/?nip01=1&kinds=1', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, outcome: 'robots_disallowed', status: 422, problem: 'Disallowed by robots.txt' }],
        }),
      };
    },
    webSocketFactory: () => {
      factoryCalled = true;
      return new MockNostrWebSocket('wss://nos.lol/') as unknown as WebSocket;
    },
  });
  assert.equal(factoryCalled, false, 'WebSocket must NOT open when robots.txt disallows NIP-11 origin');
  assert.notEqual(robotsBlocked.body.contentState, 'active');

  // Mocked bounded read-only WS NIP-01 REQ -> sends ONLY REQ & CLOSE (ZERO EVENT/AUTH/COUNT), collects events & stops on EOSE
  const nip11Json = JSON.stringify({
    name: 'nos.lol',
    description: 'Public Nostr relay',
    supported_nips: [1, 11],
    software: 'https://github.com/hoytech/strfry',
    version: '1.0.0',
  });
  const wsScrape = await executeScrapeCall({
    payload: {
      url: 'https://nos.lol/?nip01=1&kinds=1&limit=99',
      formats: ['markdown', 'records'],
      discoverLlmsTxt: false,
      noCache: true,
    },
    env: {},
    executeHubFetch: makeOverflowMock(200, nip11Json, 'application/nostr+json', 'https://nos.lol/'),
    webSocketFactory: (wssUrl: string) => {
      assert.equal(wssUrl, 'wss://nos.lol/');
      const sock = new MockNostrWebSocket(wssUrl);
      queueMicrotask(() => {
        sock.readyState = 1;
        sock.emit('open', {});
        const reqFrame = JSON.parse(sock.sentMessages[0]!) as [string, string, { kinds: number[]; limit: number }];
        assert.equal(reqFrame[0], 'REQ');
        assert.deepEqual(reqFrame[2].kinds, [1]);
        assert.equal(reqFrame[2].limit, 20, 'limit=99 must clamp to <= 20');
        const subId = reqFrame[1];
        sock.emit('message', {
          data: JSON.stringify([
            'EVENT',
            subId,
            {
              id: 'a'.repeat(64),
              pubkey: 'b'.repeat(64),
              created_at: 1732838400,
              kind: 1,
              tags: [['t', 'nostr']],
              content: 'Live WS note <script>alert(1)</script> clean text.',
              sig: 'c'.repeat(128),
            },
          ]),
        });
        sock.emit('message', { data: JSON.stringify(['EOSE', subId]) });
      });
      return sock as unknown as WebSocket;
    },
  });
  assert.equal(wsScrape.status, 200);
  assert.equal(wsScrape.body.extractorId, 'nostr-relays');
  assert.equal(wsScrape.body.contentState, 'active');
  assert.ok(String(wsScrape.body.markdown).includes('Live WS note'));
  assert.equal(String(wsScrape.body.markdown).includes('<script>'), false);

  const usedSock = MockNostrWebSocket.instances[0]!;
  assert.ok(usedSock);
  const frameVerbs = usedSock.sentMessages.map((m) => (JSON.parse(m) as [string])[0]);
  assert.deepEqual(frameVerbs, ['REQ', 'CLOSE'], 'Nostr WS must send ONLY REQ and CLOSE (zero EVENT/AUTH/COUNT writes)');
  assert.equal(usedSock.closedWith?.code, 1000);

  // njump.me SSR HTML fallback
  const njumpHtml = `<!doctype html><html><head><title>Nostr Note | njump</title><meta property="og:title" content="Nostr Note"><meta property="og:description" content="Decentralized social note"></head><body><main><article itemprop="articleBody"><p>Hello from njump.me gateway!</p></article></main></body></html>`;
  const njumpOut = postExtractHtml(
    njumpHtml,
    'https://njump.me/nevent1qqsyt343xphyh8txwnqyh7jgynl345f35uh5mqnmuedm7uaszclkh7svenvty',
    '',

  );
  assert.equal(njumpOut?.extractorId, 'nostr-relays');
  assert.ok(njumpOut?.markdown.includes('Hello from njump.me gateway!'));
});
