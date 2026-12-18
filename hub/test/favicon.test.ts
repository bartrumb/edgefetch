import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { handleAdminRoute } from '../src/admin.ts';
import { APPLE_TOUCH_ICON_PNG_BASE64, FAVICON_PNG_BASE64 } from '../src/favicon-assets.ts';
import hubWorker from '../src/index.ts';
import { handleMcpRequest } from '../src/mcp.ts';
import { type McpServerDeps } from '../src/mcp-call.ts';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks.ts';
import { createMemoryOAuthStore } from './support/stores.ts';

const PNG_MAGIC = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
const CALLER_TOKEN = 'favicon-caller-token-0123456789abcdef';
const ICON_LINK = '<link rel="icon" type="image/png" href="/favicon.png">';
const APPLE_LINK = '<link rel="apple-touch-icon" href="/apple-touch-icon.png">';

test('raven favicon routes are public PNGs with day-long caching, byte-identical to the Go hub go:embed assets', async () => {
  // The generated TS module must hold exactly the Go hub's embedded bytes (internal/hub/assets is the source of truth).
  const goFavicon = readFileSync(resolve('../internal/hub/assets/favicon-32.png'));
  const goApple = readFileSync(resolve('../internal/hub/assets/apple-touch-icon-180.png'));
  assert.equal(FAVICON_PNG_BASE64, goFavicon.toString('base64'), 'favicon-assets.ts is stale: run node scripts/generate-favicon-assets.mjs');
  assert.equal(APPLE_TOUCH_ICON_PNG_BASE64, goApple.toString('base64'), 'favicon-assets.ts is stale: run node scripts/generate-favicon-assets.mjs');
  assert.ok(goFavicon.length < 4096 && goApple.length < 16384, 'embedded icons must stay small');

  const coord = new LocalAgentHubCoordinator(':memory:');
  const env = { AGENT_HUB: coord.asNamespace() as never, CALLER_TOKEN };
  try {
    for (const [path, expected] of [
      ['/favicon.ico', goFavicon],
      ['/favicon.png', goFavicon],
      ['/apple-touch-icon.png', goApple],
    ] as const) {
      // No Authorization header: icon routes are served before every auth gate.
      const res = await hubWorker.fetch(new Request(`https://hub.example.com${path}`), env);
      assert.equal(res.status, 200, path);
      assert.equal(res.headers.get('content-type'), 'image/png', path);
      assert.equal(res.headers.get('cache-control'), 'public, max-age=86400', path);
      assert.equal(res.headers.get('x-content-type-options'), 'nosniff', path);
      const body = new Uint8Array(await res.arrayBuffer());
      assert.deepEqual([...body.subarray(0, 8)], PNG_MAGIC, `${path} must start with the PNG signature`);
      assert.deepEqual(Buffer.from(body), expected, path);
      assert.equal(res.headers.get('content-length'), String(expected.length), path);

      const head = await hubWorker.fetch(new Request(`https://hub.example.com${path}`, { method: 'HEAD' }), env);
      assert.equal(head.status, 200, `HEAD ${path}`);
      assert.equal(head.headers.get('content-type'), 'image/png');
      assert.equal((await head.arrayBuffer()).byteLength, 0);
    }

    // Only GET/HEAD are icon routes; other methods fall through to the normal (authenticated) routing.
    const post = await hubWorker.fetch(new Request('https://hub.example.com/favicon.ico', { method: 'POST', body: 'x' }), env);
    assert.notEqual(post.status, 200);
    assert.notEqual(post.headers.get('content-type'), 'image/png');
    // Neighbouring paths are not icons.
    const other = await hubWorker.fetch(new Request('https://hub.example.com/favicon.gif'), env);
    assert.notEqual(other.headers.get('content-type'), 'image/png');
  } finally {
    coord.close();
  }
});

test('admin sign-in and Control Center pages link the raven favicon and apple-touch-icon', async () => {
  const deps = {
    serviceName: 'EdgeFetch Hub',
    mcpSlug: 'edgefetch',
    ownerSecret: CALLER_TOKEN,
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto' as const],
    defaultTarget: 'auto' as const,
    getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
    executeFetch: async () => ({ status: 200, via: 'hub', bodyText: '{}' }),
  };
  const adminUrl = new URL('http://127.0.0.1:8787/admin');
  const signIn = await handleAdminRoute(new Request(adminUrl), adminUrl, deps);
  const signInHtml = await signIn!.text();
  assert.match(signInHtml, /— Admin Sign In<\/title>/);
  assert.ok(signInHtml.includes(ICON_LINK) && signInHtml.includes(APPLE_LINK), 'sign-in page must link both icons');
  // The icons are same-origin, so the page CSP's default-src 'self' already allows them (no CSP change needed).
  assert.match(signIn!.headers.get('content-security-policy') ?? '', /default-src 'self'/);

  const loginUrl = new URL('http://127.0.0.1:8787/admin/login');
  const login = await handleAdminRoute(
    new Request(loginUrl, {
      method: 'POST',
      headers: { 'content-type': 'application/x-www-form-urlencoded', origin: 'http://127.0.0.1:8787' },
      body: new URLSearchParams({ token: CALLER_TOKEN }).toString(),
    }),
    loginUrl,
    deps,
  );
  assert.equal(login?.status, 302);
  const cookiePair = (login!.headers.get('set-cookie') ?? '').split(';')[0]!;
  const dash = await handleAdminRoute(new Request(adminUrl, { headers: { cookie: cookiePair } }), adminUrl, deps);
  const dashHtml = await dash!.text();
  assert.match(dashHtml, /— Control Center<\/title>/);
  assert.ok(dashHtml.includes(ICON_LINK) && dashHtml.includes(APPLE_LINK), 'Control Center must link both icons');
});

test('MCP serverInfo advertises the raven icon (absolute same-origin URL) only on revisions that define icons', async () => {
  const deps: McpServerDeps = {
    serverName: 'edgefetch-mcp',
    serverVersion: 'test',
    ownerSecret: CALLER_TOKEN,
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
  };
  const call = async (method: string, params: Record<string, unknown>, headers: Record<string, string> = {}) => {
    const res = await handleMcpRequest(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${CALLER_TOKEN}`, 'content-type': 'application/json', ...headers },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method, params }),
      }),
      new URL('https://hub.example.com/mcp'),
      deps,
    );
    return ((await res.json()) as { result: Record<string, any> }).result;
  };
  const expectedIcons = [{ src: 'https://hub.example.com/favicon.png', mimeType: 'image/png', sizes: ['32x32'] }];

  const modernInit = await call('initialize', { protocolVersion: '2025-11-25', clientInfo: { name: 't', version: '1' } });
  assert.equal(modernInit.protocolVersion, '2025-11-25');
  assert.deepEqual(modernInit.serverInfo, { name: 'edgefetch-mcp', version: 'test', icons: expectedIcons });

  const legacyInit = await call('initialize', { protocolVersion: '2025-03-26', clientInfo: { name: 't', version: '1' } });
  assert.deepEqual(legacyInit.serverInfo, { name: 'edgefetch-mcp', version: 'test' }, '2025-03-26 has no icons field');

  const discover = await call('server/discover', {});
  assert.deepEqual(discover._meta['io.modelcontextprotocol/serverInfo'].icons, expectedIcons);
});
