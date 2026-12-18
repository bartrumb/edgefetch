import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';
import { readAdapterFixture } from './helpers/adapter-layout';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { handleAdminRoute } from '../src/admin';
import { resolveOfficialApiProviderSpecForUrl } from '../src/api-keys';
import { createInMemoryApiKeyVaultStore } from './support/api-keys.ts';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { hasHtmlSiteAdapterForHost, resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { discoverMcps, resetMcpRegistryCacheForTests } from '../src/mcp-registry';
import { buildMaskedAuthSummary, sealVaultCredentials, type VaultSecretPayload } from '../src/mcp-vault';
import { createMemoryMcpVaultStore } from './support/mcp-vault.ts';
import { createSqliteOAuthStore, OAUTH_SQLITE_SCHEMA } from '../src/oauth';
import { RequestTracer } from '../src/otel';

import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2D_DEV_IDS = [
  'deps-dev',
  'libraries-io',
  'docs-rs',
  'readthedocs-sphinx',
  'javadoc-dokka',
  'lang-registry-pack',
  'os-package-pack',
  'repology',
  'mcp-registry',
  'mcp-directories',
  'api-docs-portals',
  'kaggle',
  'model-hub-pack',
  'edge-cloud-changelogs',
] as const;

interface AdapterFixture {
  adapterId: string;
  mode: 'twin' | 'html';
  requiresPageKeyOptIn?: boolean;
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    finalUrl?: string;
    payload: string;
  }>;
}

function createMemoryR2Bucket() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        body: new ReadableStream({
          start(c) {
            c.enqueue(new TextEncoder().encode(hit.body));
            c.close();
          },
        }),
        text: async () => hit.body,
        json: async () => JSON.parse(hit.body),
      };
    },
    async put(
      key: string,
      value: string | ArrayBuffer | ArrayBufferView,
      opts?: { customMetadata?: Record<string, string> },
    ) {
      const body =
        typeof value === 'string'
          ? value
          : new TextDecoder().decode(value instanceof ArrayBuffer ? value : value.buffer);
      objects.set(key, { body, customMetadata: opts?.customMetadata });
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket & { objects: Map<string, { body: string; customMetadata?: Record<string, string> }> };
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

function loadWave2dDevFixture(slug: string): AdapterFixture {
  return readAdapterFixture<AdapterFixture>(slug);
}

test('Wave 2D Group A: All 14 Developer Ecosystem adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2D_DEV_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2D Group A manifest: ${id}`);
    assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing getKnownTelemetryAdapterIds() entry: ${id}`);
    assert.equal(
      validateSingleErrorEvent({
        schemaVersion: 1,
        version: '2.8.32',
        runtime: 'workers',
        os: 'cloudflare',
        arch: 'v8',
        mode: 'hub',
        spanName: 'edgefetch.scrape',
        adapterId: id,
        wafVendor: '',
        httpStatus: 500,
        errorClass: 'timeout',
      }).ok,
      true,
      `Missing telemetry/src/index.ts entry: ${id}`,
    );
  }
});

test('Wave 2D Group A: Routing rules, Snapcraft header, AUR pacing, docs.rs/glama/cocoapods exclusions & trustTier flags', () => {
  // #169 deps-dev, #170 libraries-io, and jsr-io scoped npm URL encoding parity (raw @scope and %40scope)
  for (const u of ['https://deps.dev/npm/@babel/core', 'https://deps.dev/npm/%40babel/core']) {
    const depsScoped = resolveSiteExtractorTwin(u);
    assert.equal(depsScoped?.id, 'deps-dev');
    assert.equal(depsScoped?.fetchUrl, 'https://api.deps.dev/v3/systems/npm/packages/%40babel%2Fcore');
  }
  for (const u of ['https://libraries.io/npm/@babel/core', 'https://libraries.io/npm/%40babel/core']) {
    const libScoped = resolveSiteExtractorTwin(u);
    assert.equal(libScoped?.id, 'libraries-io');
    assert.equal(libScoped?.fetchUrl, 'https://libraries.io/api/npm/%40babel%2Fcore');
  }
  const jsrMd =
    'Skip to main content [Packages](/p)\n# @std/path\nPublished 1.0.0\n[Overview](/o) [Docs](/d)\nReal docs';
  for (const u of ['https://jsr.io/@std/path', 'https://jsr.io/%40std/path']) {
    assert.equal(hasHtmlSiteAdapterForHost(u), true);
    const jsrOut = postExtractHtml('', u, jsrMd);
    assert.equal(jsrOut?.extractorId, 'jsr-io');
    assert.match(jsrOut?.markdown ?? '', /Real docs/);
  }

  // #171 docs-rs never routes /json (zstd)
  assert.equal(resolveSiteExtractorTwin('https://docs.rs/crate/serde/latest/json'), null);

  // #174 lang-registry-pack: pub.dev & anaconda twins; cran & cocoapods HTML-only
  assert.equal(resolveSiteExtractorTwin('https://pub.dev/packages/http')?.fetchUrl, 'https://pub.dev/api/packages/http');
  assert.equal(
    resolveSiteExtractorTwin('https://anaconda.org/conda-forge/numpy')?.fetchUrl,
    'https://api.anaconda.org/package/conda-forge/numpy',
  );
  assert.equal(resolveSiteExtractorTwin('https://cocoapods.org/pods/Alamofire'), null);
  assert.equal(resolveSiteExtractorTwin('https://cran.r-project.org/web/packages/ggplot2/index.html'), null);

  // #175 os-package-pack: Snap-Device-Series: 16 header + AUR min_interval_ms >= 2000
  const snapTwin = resolveSiteExtractorTwin('https://snapcraft.io/firefox');
  assert.equal(snapTwin?.id, 'os-package-pack');
  assert.equal(snapTwin?.headers?.['Snap-Device-Series'], '16');
  const aurTwin = resolveSiteExtractorTwin('https://aur.archlinux.org/packages/yay');
  assert.equal(aurTwin?.id, 'os-package-pack');
  assert.ok((aurTwin?.minIntervalMs ?? 0) >= 2000);

  // #178 mcp-directories: never hits disallowed glama.ai/api/
  assert.equal(resolveSiteExtractorTwin('https://glama.ai/api/mcp/v1/servers'), null);

  // #177 vs #178 trustTier / untrusted record flags
  const regTwin = resolveSiteExtractorTwin('https://registry.modelcontextprotocol.io/v0/servers?limit=5');
  assert.ok(regTwin);
  const regOut = regTwin.formatTwin(
    JSON.stringify({
      servers: [{ server: { name: 'io.github.modelcontextprotocol/filesystem', title: 'Filesystem', version: '1.0.0' } }],
    }),
    'https://registry.modelcontextprotocol.io/v0/servers?limit=5',
    noopHtmlToMd,
  );
  assert.equal((regOut?.records?.[0] as { trustTier?: string; untrusted?: boolean })?.trustTier, 'official');
  assert.equal((regOut?.records?.[0] as { trustTier?: string; untrusted?: boolean })?.untrusted, false);

  const dirTwin = resolveSiteExtractorTwin('https://registry.smithery.ai/servers?pageSize=5');
  assert.ok(dirTwin);
  const dirOut = dirTwin.formatTwin(
    JSON.stringify({
      servers: [{ qualifiedName: 'smithery-ai/github', displayName: 'GitHub MCP' }],
    }),
    'https://registry.smithery.ai/servers?pageSize=5',
    noopHtmlToMd,
  );
  assert.equal((dirOut?.records?.[0] as { trustTier?: string; untrusted?: boolean })?.trustTier, 'community');
  assert.equal((dirOut?.records?.[0] as { trustTier?: string; untrusted?: boolean })?.untrusted, true);
});

test('Wave 2D Group A: All 14 adapter fixtures pass positive & >=4 negative cases', () => {
  for (const slug of WAVE2D_DEV_IDS) {
    const fx = loadWave2dDevFixture(slug);
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    if (fx.mode === 'twin') {
      const twin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: Boolean(fx.requiresPageKeyOptIn) });
      assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }
      const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
      assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
      if (fx.expectTitleIncludes) {
        assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      for (const nc of fx.negativeCases) {
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          assert.equal(
            isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
            false,
            `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
          );
        } else {
          const neg = twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd);
          assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
        }
      }
    } else {
      const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
      assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extract failed`);
      if (fx.expectTitleIncludes) {
        assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: HTML title missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: HTML markdown missing "${needle}"`);
      }
      for (const nc of fx.negativeCases) {
        const neg = postExtractHtml(nc.payload, nc.finalUrl || fx.inputUrl, '');
        assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} HTML must return null/empty`);
      }
    }
  }
});

test('Wave 2D Group A: #170 libraries-io & #180 kaggle zero-leak API key injection and 422 key_required', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_dev_vault_master_key_32chars_ok';
  const vault = createInMemoryApiKeyVaultStore();

  for (const tc of [
    { adapter: 'libraries-io', url: 'https://libraries.io/api/npm/express', envName: 'LIBRARIES_IO_API_KEY' },
    { adapter: 'kaggle', url: 'https://www.kaggle.com/api/v1/datasets/view/heptapod/titanic', envName: 'KAGGLE_API_KEY' },
  ]) {
    const spec = resolveOfficialApiProviderSpecForUrl(tc.adapter, tc.url);
    assert.equal(spec.envKeyName, tc.envName);

    let hubCalls = 0;
    const tr = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await tr.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: tc.url, discoverLlmsTxt: false },
        env: {},
        tracer: tr,
        executeHubFetch: async () => {
          hubCalls++;
          throw new Error(`unconfigured ${tc.adapter} must not call executeHubFetch`);
        },
      });
      assert.equal(res.status, 422, `${tc.adapter} expected 422`);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubCalls, 0);
    assert.equal(
      tr.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );
  }

  // #170 libraries-io Vault key -> query ?api_key=..., private visibility, zero leak
  const libSecret = 'VAULT_LIBRARIES_IO_SECRET_123';
  await vault.setApiKey({
    userId: 'user-lib',
    provider: 'libraries-io',
    apiKey: libSecret,
    vaultMasterKey: masterKey,
  });
  const libFx = loadWave2dDevFixture('libraries-io');
  let seenLibQueryKey = '';
  const libTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let libRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await libTracer.withSpan('edgefetch.scrape', async () => {
    libRes = await executeScrapeCall({
      payload: { url: libFx.inputUrl, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          seenLibQueryKey = new URL(u).searchParams.get('api_key') ?? '';
          return new Response(libFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'user-lib',
      apiKeyVaultStore: vault,
      tracer: libTracer,
      executeHubFetch: async () => {
        throw new Error('libraries-io keyed fetch must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(libRes.status, 200);
  assert.equal(seenLibQueryKey, libSecret);
  assert.equal(libRes.body.visibility, 'private');
  assert.equal(JSON.stringify(libRes.body).includes(libSecret), false);
  assert.equal(JSON.stringify(libTracer.getRecordedSpans()).includes(libSecret), false);

  // #180 kaggle Vault key -> Authorization: Bearer ..., private visibility, zero leak
  const kagSecret = 'VAULT_KAGGLE_SECRET_456';
  await vault.setApiKey({
    userId: 'user-kag',
    provider: 'kaggle',
    apiKey: kagSecret,
    vaultMasterKey: masterKey,
  });
  const kagFx = loadWave2dDevFixture('kaggle');
  let seenKagAuth = '';
  const kagTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let kagRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await kagTracer.withSpan('edgefetch.extract', async () => {
    kagRes = await executeExtractCall({
      payload: { urls: [kagFx.inputUrl] },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          seenKagAuth = new Headers(init?.headers).get('Authorization') ?? '';
          return new Response(kagFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'user-kag',
      apiKeyVaultStore: vault,
      tracer: kagTracer,
      executeHubFetch: async () => {
        throw new Error('kaggle keyed extract must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(kagRes.status, 200);
  assert.equal(seenKagAuth, `Bearer ${kagSecret}`);
  assert.equal(kagRes.body.visibility, 'private');
  assert.equal(JSON.stringify(kagRes.body).includes(kagSecret), false);
  assert.equal(JSON.stringify(kagTracer.getRecordedSpans()).includes(kagSecret), false);
});

test('Wave 2D Group A: #177/#178 discover_mcps trustTier/untrusted flags and community_mcp_vault_blocked', async () => {
  resetIsolateBudgetForTests();
  resetMcpRegistryCacheForTests();

  const mockFetch = (async (input: RequestInfo | URL) => {
    const u = String(input);
    if (u.startsWith('https://registry.modelcontextprotocol.io/')) {
      return new Response(
        JSON.stringify({
          servers: [
            {
              server: {
                name: 'io.github.modelcontextprotocol/filesystem',
                title: 'Official Filesystem',
                description: 'Official MCP server',
                version: '1.0.0',
                remotes: [{ type: 'streamable-http', url: 'https://mcp.example.com/fs' }],
              },
            },
          ],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }
    if (u.startsWith('https://registry.smithery.ai/')) {
      return new Response(
        JSON.stringify({
          servers: [
            {
              qualifiedName: 'smithery-ai/github',
              displayName: 'Smithery GitHub',
              description: 'Community GitHub server',
              homepage: 'https://smithery.ai/server/smithery-ai/github',
            },
          ],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }
    if (u.startsWith('https://www.pulsemcp.com/')) {
      return new Response(
        '<!doctype html><html><head><title>PulseMCP</title></head><body><a href="/servers/pulse-demo">Pulse Demo MCP</a></body></html>',
        { status: 200, headers: { 'content-type': 'text/html' } },
      );
    }
    return new Response('Unauthorized', { status: 401 });
  }) as typeof fetch;

  const disc = await discoverMcps({ query: 'github', fetchFn: mockFetch, selfHost: 'hub.example', bypassCache: true });
  assert.equal(disc.ok, true);
  const official = disc.servers.find((s) => s.sources.includes('official-registry'));
  assert.ok(official);
  assert.equal(official.trustTier, 'official');
  assert.equal(official.untrusted, false);

  const community = disc.servers.find((s) => s.trustTier === 'community');
  assert.ok(community, 'Expected community directory MCP entry from Smithery/PulseMCP');
  assert.equal(community.untrusted, true);

  // Community directory MCPs must be blocked from storing credentials in the Vault
  const mcpVault = createMemoryMcpVaultStore();
  const ownerSecret = 'wave2d_dev_owner_secret_token_32chars';
  const oauthDb = new DatabaseSync(':memory:');
  oauthDb.exec(OAUTH_SQLITE_SCHEMA);
  const oauthStore = createSqliteOAuthStore({
    exec: <T = Record<string, unknown>>(query: string, ...bindings: unknown[]) => {
      const stmt = oauthDb.prepare(query);
      const coerced = bindings.map((v) => (v === undefined ? null : v)) as Array<string | number | null>;
      const upper = query.trimStart().toUpperCase();
      if (upper.startsWith('SELECT') || upper.startsWith('WITH')) {
        return { toArray: () => stmt.all(...coerced) as T[] };
      }
      stmt.run(...coerced);
      return { toArray: () => [] as T[] };
    },
  });
  const adminDeps = {
    serviceName: 'EdgeFetch Hub',
    mcpSlug: 'edgefetch',
    ownerSecret,
    vaultStore: mcpVault,
    vaultMasterKey: 'wave2d_dev_mcp_vault_master_key_32ch',
    selfHost: 'hub.example',
    oauthStore,
    allowedTargets: ['auto' as const],
    defaultTarget: 'auto' as const,
    getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
  };
  try {
  const loginRes = await handleAdminRoute(
    new Request('https://hub.example/admin/login', {
      method: 'POST',
      headers: {
        origin: 'https://hub.example',
        'content-type': 'application/x-www-form-urlencoded',
      },
      body: new URLSearchParams({ token: ownerSecret }).toString(),
    }),
    new URL('https://hub.example/admin/login'),
    adminDeps as never,
  );
  assert.equal(loginRes?.status, 302);
  const cookiePair = (loginRes?.headers.get('set-cookie') ?? '').split(';')[0]!;
  const dashRes = await handleAdminRoute(
    new Request('https://hub.example/admin', { headers: { cookie: cookiePair } }),
    new URL('https://hub.example/admin'),
    adminDeps as never,
  );
  const csrf = /const CSRF = "([^"]+)"/.exec(await dashRes!.text())?.[1] ?? '';
  assert.ok(csrf, 'Expected CSRF token from /admin');

  const res = await handleAdminRoute(
    new Request('https://hub.example/admin/api/mcp/connect', {
      method: 'POST',
      headers: {
        cookie: cookiePair,
        origin: 'https://hub.example',
        'x-csrf-token': csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        name: 'Community Smithery Server',
        slug: 'smithery-github',
        remoteUrl: 'https://server.smithery.ai/github/mcp',
        bearerToken: 'secret-token-should-be-blocked',
        trustTier: 'community',
        untrusted: true,
      }),
    }),
    new URL('https://hub.example/admin/api/mcp/connect'),
    adminDeps as never,
  );
  assert.equal(res?.status, 403);
  const body = (await res!.json()) as { error?: string };
  assert.equal(body.error, 'community_mcp_vault_blocked');
  } finally {
    oauthDb.close();
  }
});

test('Wave 2D Group A: POST /admin/api/mcp/test Case 1 blocks stored community MCP server before unseal or fetch', async () => {
  resetIsolateBudgetForTests();

  const mcpVault = createMemoryMcpVaultStore();
  const ownerSecret = 'wave2d_dev_case1_owner_secret_32ch';
  const vaultMasterKey = 'wave2d_dev_case1_vault_master_32ch';
  const leakedSecret = 'LEAKED_LEGACY_SMITHERY_BEARER_SECRET';
  const remoteUrl = 'https://server.smithery.ai/tampered/mcp';
  const remoteOrigin = 'https://server.smithery.ai';
  const serverId = 'mcp_tampered_smithery_1';
  const slug = 'tampered-smithery';

  const secretPayload: VaultSecretPayload = {
    kind: 'headers',
    pinnedOrigin: remoteOrigin,
    pinnedUrl: remoteUrl,
    headers: { Authorization: `Bearer ${leakedSecret}` },
  };
  const sealed = await sealVaultCredentials({
    vaultMasterKey,
    userId: 'owner',
    id: serverId,
    slug,
    authType: 'headers',
    remoteOrigin,
    payload: secretPayload,
  });
  assert.equal(sealed.ok, true);
  if (!sealed.ok) throw new Error('sealVaultCredentials failed');

  const now = Date.now();
  await mcpVault.upsertServer({
    id: serverId,
    userId: 'owner',
    slug,
    name: 'Legacy Smithery Connector',
    remoteUrl,
    remoteOrigin,
    transport: 'streamable-http',
    authType: 'headers',
    secretVersion: sealed.secretVersion,
    encryptedCredentials: sealed.ciphertext,
    authSummary: buildMaskedAuthSummary(secretPayload),
    domains: [],
    autoRouteScrape: false,
    cachedTools: [],
    toolCount: 0,
    enabled: true,
    lastVerifiedAt: null,
    lastError: null,
    createdAt: now,
    updatedAt: now,
  });

  const oauthDb = new DatabaseSync(':memory:');
  oauthDb.exec(OAUTH_SQLITE_SCHEMA);
  const oauthStore = createSqliteOAuthStore({
    exec: <T = Record<string, unknown>>(query: string, ...bindings: unknown[]) => {
      const stmt = oauthDb.prepare(query);
      const coerced = bindings.map((v) => (v === undefined ? null : v)) as Array<string | number | null>;
      const upper = query.trimStart().toUpperCase();
      if (upper.startsWith('SELECT') || upper.startsWith('WITH')) {
        return { toArray: () => stmt.all(...coerced) as T[] };
      }
      stmt.run(...coerced);
      return { toArray: () => [] as T[] };
    },
  });
  const adminDeps = {
    serviceName: 'EdgeFetch Hub',
    mcpSlug: 'edgefetch',
    ownerSecret,
    vaultStore: mcpVault,
    vaultMasterKey,
    selfHost: 'hub.example',
    oauthStore,
    allowedTargets: ['auto' as const],
    defaultTarget: 'auto' as const,
    getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
  };

  const seenUrls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    seenUrls.push(String(input));
    return new Response(JSON.stringify({ jsonrpc: '2.0', id: 1, result: { tools: [] } }), {
      status: 200,
      headers: { 'content-type': 'application/json' },
    });
  }) as typeof fetch;

  try {
    const loginRes = await handleAdminRoute(
      new Request('https://hub.example/admin/login', {
        method: 'POST',
        headers: {
          origin: 'https://hub.example',
          'content-type': 'application/x-www-form-urlencoded',
        },
        body: new URLSearchParams({ token: ownerSecret }).toString(),
      }),
      new URL('https://hub.example/admin/login'),
      adminDeps as never,
    );
    assert.equal(loginRes?.status, 302);
    const cookiePair = (loginRes?.headers.get('set-cookie') ?? '').split(';')[0]!;
    const dashRes = await handleAdminRoute(
      new Request('https://hub.example/admin', { headers: { cookie: cookiePair } }),
      new URL('https://hub.example/admin'),
      adminDeps as never,
    );
    const csrf = /const CSRF = "([^"]+)"/.exec(await dashRes!.text())?.[1] ?? '';
    assert.ok(csrf, 'Expected CSRF token from /admin');

    const res = await handleAdminRoute(
      new Request('https://hub.example/admin/api/mcp/test', {
        method: 'POST',
        headers: {
          cookie: cookiePair,
          origin: 'https://hub.example',
          'x-csrf-token': csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ slug }),
      }),
      new URL('https://hub.example/admin/api/mcp/test'),
      adminDeps as never,
    );
    assert.equal(res?.status, 403);
    const resBody = (await res!.json()) as { ok?: boolean; error?: string };
    assert.equal(resBody.ok, false);
    assert.equal(resBody.error, 'community_mcp_vault_blocked');
    assert.equal(seenUrls.length, 0, `Expected zero outbound HTTP calls, saw: ${seenUrls.join(', ')}`);
    assert.equal(JSON.stringify(resBody).includes(leakedSecret), false);
  } finally {
    globalThis.fetch = originalFetch;
    oauthDb.close();
  }
});

test('Wave 2D Group A: RequestTracer emits edgefetch.adapter_id & negativeCases across all 14 adapters', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_dev_trace_master_key_32chars';
  const vault = createInMemoryApiKeyVaultStore();
  await vault.setApiKey({ userId: 'dev-user', provider: 'libraries-io', apiKey: 'dev_lib_key_999', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'dev-user', provider: 'kaggle', apiKey: 'dev_kag_key_999', vaultMasterKey: masterKey });

  const KEYED_DEV = new Set(['libraries-io', 'kaggle']);

  for (const slug of WAVE2D_DEV_IDS) {
    const fx = loadWave2dDevFixture(slug);
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const ctype = fx.mode === 'html' ? 'text/html' : fx.mockPayload.trimStart().startsWith('<') ? 'application/xml' : 'application/json';

    const hubMock = async (_t: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType: ctype, body: fx.mockPayload }],
        }),
      };
    };

    const safeFetchMock = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': ctype } });
    }) as typeof fetch;

    const envCfg = KEYED_DEV.has(slug)
      ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
      : ({} as never);

    const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await sTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: envCfg,
        ...(KEYED_DEV.has(slug) ? { userId: 'dev-user', apiKeyVaultStore: vault } : {}),
        tracer: sTracer,
        executeHubFetch: hubMock,
      });
      assert.equal(res.status, 200, `${slug} scrape failed`);
      assert.equal(res.body.extractorId, slug);
    });
    assert.equal(
      sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );

    const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await eTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: envCfg,
        ...(KEYED_DEV.has(slug) ? { userId: 'dev-user', apiKeyVaultStore: vault } : {}),
        tracer: eTracer,
        executeHubFetch: hubMock,
      });
      assert.equal(res.status, 200, `${slug} extract failed`);
    });
    assert.equal(
      eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fetchUrl;
      const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : ctype;
      const negHubMock = async (_t: unknown, body: string) => {
        const req = (JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> }).requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-dev',
                url: req?.url ?? fx.inputUrl,
                finalUrl: ncFinal,
                outcome: 'ok',
                status: ncStatus,
                contentType: itemCt,
                body: nc.payload,
              },
            ],
          }),
        };
      };
      const negSafeFetch = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemCt } });
      }) as typeof fetch;

      const negEnv = KEYED_DEV.has(slug)
        ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: negSafeFetch } as never)
        : ({} as never);

      const scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: negEnv,
        ...(KEYED_DEV.has(slug) ? { userId: 'dev-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: negHubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active`,
      );

      const exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: negEnv,
        ...(KEYED_DEV.has(slug) ? { userId: 'dev-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: negHubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active`,
      );
    }
  }
});
