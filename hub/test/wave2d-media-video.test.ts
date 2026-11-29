import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { createInMemoryApiKeyVaultStore, resolveOfficialApiProviderSpecForUrl } from '../src/api-keys';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { RequestTracer } from '../src/otel';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2D_MEDIA_VIDEO_IDS = [
  'brightspot',
  'gannett-usatoday-network',
  'wordpress-vip-newspack',
  'nyt-api',
  'npr-pbs',
  'ap-news',
  'medium',
  'newsletter-archives',
  'newswire-pack',
  'podcasts-apple-lookup',
  'vimeo',
  'wistia',
  'brightcove',
  'jwplayer',
  'twitch-kick',
  'rumble-odysee',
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

test('Wave 2D Group B: All 16 US News & Video adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(DECLARATIVE_SITE_ADAPTERS.map((a) => a.id));
  for (const id of WAVE2D_MEDIA_VIDEO_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2D Group B manifest: ${id}`);
    assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing KNOWN_TELEMETRY_ADAPTER_IDS entry: ${id}`);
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

test('Wave 2D Group B: Routing isolation, WordPress/WooCommerce separation, newsletter /feed scoping & Odysee/Wistia rules', () => {
  // #149 wordpress-vip-newspack vs WooCommerce & generic WordPress
  const wpTwin = resolveSiteExtractorTwin('https://calmatters.org/wp-json/wp/v2/posts/516249');
  assert.equal(wpTwin?.id, 'wordpress-vip-newspack');
  const wcTwin = resolveSiteExtractorTwin('https://shop.example.com/wp-json/wc/store/v1/products/42');
  assert.equal(wcTwin?.id, 'woocommerce-product');
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Generic Blog</title><meta name="generator" content="WordPress 6.6"></head><body><article><h1>Hello</h1><p>Generic personal WordPress blog post.</p></article></body></html>',
      'https://personalblog.example.com/hello',
      '',
    ),
    null,
  );

  // #154 newsletter-archives must NOT hijack generic /feed/ on arbitrary domains
  assert.equal(resolveSiteExtractorTwin('https://shop.example.com/feed/')?.id === 'newsletter-archives', false);
  assert.equal(resolveSiteExtractorTwin('https://milkroad.beehiiv.com/feed')?.id, 'newsletter-archives');
  assert.equal(resolveSiteExtractorTwin('https://demo.example.com/ghost/api/content/posts/?key=abc')?.id, 'newsletter-archives');
  assert.equal(resolveSiteExtractorTwin('https://buttondown.com/hillelwayne/rss')?.id, 'newsletter-archives');
  assert.equal(resolveSiteExtractorTwin('https://ghost.org/changelog/rss/')?.id, 'newsletter-archives');

  // #156 podcasts-apple-lookup: itunes.apple.com twin vs podcasts.apple.com HTML
  assert.equal(resolveSiteExtractorTwin('https://itunes.apple.com/lookup?id=1200361736&entity=podcast')?.id, 'podcasts-apple-lookup');
  assert.equal(resolveSiteExtractorTwin('https://podcasts.apple.com/us/podcast/the-daily/id1200361736'), null);
  const appleHtml = postExtractHtml(
    '<!doctype html><html><head><title>The Daily</title><script id="schema:show" type="application/ld+json">{"@type":"PodcastSeries","name":"The Daily","author":{"name":"The New York Times"},"description":"Twenty minutes a day."}</script><script id="serialized-server-data" type="application/json">[{"data":{"feedUrl":"https://feeds.simplecast.com/54nAGcIl"}}]</script></head><body><h1>The Daily</h1></body></html>',
    'https://podcasts.apple.com/us/podcast/the-daily/id1200361736',
    '',
  );
  assert.equal(appleHtml?.extractorId, 'podcasts-apple-lookup');
  assert.ok(appleHtml?.markdown.includes('https://feeds.simplecast.com/54nAGcIl'));

  // #158 wistia: /embed/iframe -> /embed/medias/{id}.json, never /oembed
  const wistiaTwin = resolveSiteExtractorTwin('https://fast.wistia.com/embed/iframe/29b0fbf547');
  assert.equal(wistiaTwin?.id, 'wistia');
  assert.equal(wistiaTwin?.fetchUrl, 'https://fast.wistia.com/embed/medias/29b0fbf547.json');
  assert.equal(resolveSiteExtractorTwin('https://fast.wistia.com/oembed?url=https%3A%2F%2Ffast.wistia.com%2Fmedias%2F29b0fbf547'), null);

  // #162 rumble-odysee: 2-segment video claim -> same-origin /$/oembed, 1-segment channel -> null, rumble /api/ -> null
  const odyseeTwin = resolveSiteExtractorTwin('https://odysee.com/@Odysee:8/channel-roundup-may-2026:e');
  assert.equal(odyseeTwin?.id, 'rumble-odysee');
  assert.equal(
    odyseeTwin?.fetchUrl,
    'https://odysee.com/$/oembed?url=https%3A%2F%2Fodysee.com%2F%40Odysee%3A8%2Fchannel-roundup-may-2026%3Ae&format=json',
  );
  assert.equal(resolveSiteExtractorTwin('https://odysee.com/@Odysee:8'), null);
  assert.equal(resolveSiteExtractorTwin('https://rumble.com/api/Media/oembed.json'), null);
});

test('Wave 2D Group B: All 16 adapter fixtures pass positive & >=4 negative cases', () => {
  for (const slug of WAVE2D_MEDIA_VIDEO_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as AdapterFixture;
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

test('Wave 2D Group B: #153 medium anti-XSSI linear strip + HTML error rejection in scrape & extract', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'medium.json'), 'utf8')) as AdapterFixture;
  const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let sRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await sTracer.withSpan('edgefetch.scrape', async () => {
    sRes = await executeScrapeCall({
      payload: { url: fx.inputUrl, discoverLlmsTxt: false },
      env: {},
      tracer: sTracer,
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'med-s', url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
        }),
      }),
    });
  });
  assert.equal(sRes.status, 200);
  assert.equal(sRes.body.extractorId, 'medium');
  assert.ok(String(sRes.body.markdown).includes('Medium Staff'));
  assert.equal(
    sTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'medium',
  );

  // HTML error payload returned for ?format=json must NOT be active
  const htmlErrRes = await executeScrapeCall({
    payload: { url: 'https://medium.com/p/000000000000?format=json', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'med-html-err',
            url: 'https://medium.com/p/000000000000?format=json',
            outcome: 'ok',
            status: 404,
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>404</title></head><body><h1>Page not found</h1></body></html>',
          },
        ],
      }),
    }),
  });
  assert.notEqual(htmlErrRes.body.contentState, 'active');

  const eTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let eRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await eTracer.withSpan('edgefetch.extract', async () => {
    eRes = await executeExtractCall({
      payload: { urls: [fx.inputUrl] },
      env: {},
      tracer: eTracer,
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
          }),
        };
      },
    });
  });
  assert.equal(eRes.status, 200);
  assert.equal(
    eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'medium',
  );
});

test('Wave 2D Group B: #159 brightcove allowPageKeyTwins OFF->HTML fallback / ON->Playback API', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'brightcove.json'), 'utf8')) as AdapterFixture;
  const playerUrl = 'https://players.brightcove.net/1752604059001/default_default/index.html?videoId=4093643993001';

  // Explicit opt-out (allowPageKeyTwins=false): edge.api.brightcove.com twin is disabled, players.brightcove.net falls back cleanly to brightcove_html
  assert.equal(resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: false }), null);
  const defaultTwin = resolveSiteExtractorTwin(fx.inputUrl);
  assert.equal(defaultTwin?.id, 'brightcove');
  assert.equal(defaultTwin?.requiresPageKeyOptIn, true);
  const offRes = await executeScrapeCall({
    payload: { url: playerUrl, allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'bc-html',
            url: playerUrl,
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>Tiger Clip</title><meta property="og:title" content="Tiger Clip"><meta property="og:description" content="Player HTML fallback description."></head><body><video-js data-account="1752604059001" data-video-id="4093643993001"></video-js></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(offRes.status, 200);
  assert.equal(offRes.body.extractorId, 'brightcove');
  assert.ok(String(offRes.body.markdown).includes('4093643993001'));

  // Opted-in ON: Playback API resolves and extracts with RequestTracer edgefetch.adapter_id
  const onTwin = resolveSiteExtractorTwin(fx.inputUrl, { allowPageKeyTwins: true });
  assert.equal(onTwin?.id, 'brightcove');
  assert.equal(onTwin?.requiresPageKeyOptIn, true);

  const onTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let onRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await onTracer.withSpan('edgefetch.scrape', async () => {
    onRes = await executeScrapeCall({
      payload: { url: fx.inputUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      tracer: onTracer,
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'bc-api', url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
        }),
      }),
    });
  });
  assert.equal(onRes.status, 200);
  assert.equal(onRes.body.extractorId, 'brightcove');
  assert.ok(String(onRes.body.markdown).includes('Tiger Conservation Clip'));
  assert.equal(
    onTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'brightcove',
  );
});

test('Wave 2D Group B: #150 nyt-api & #161 twitch-kick zero-leak key + Client-Id + key_required/HTML fallback', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_media_video_vault_master_key_32chars';
  const vault = createInMemoryApiKeyVaultStore();

  // 1. Unconfigured keyed routes -> 422 key_required with zero executeHubFetch calls
  for (const tc of [
    { adapter: 'nyt-api', url: 'https://api.nytimes.com/svc/topstories/v2/home.json' },
    { adapter: 'twitch-kick', url: 'https://api.twitch.tv/helix/users?login=twitch' },
    { adapter: 'twitch-kick', url: 'https://api.kick.com/public/v1/channels' },
  ]) {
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

  // Verify api.kick.com provider spec routes to KICK_API_TOKEN
  const kickSpec = resolveOfficialApiProviderSpecForUrl('twitch-kick', 'https://api.kick.com/public/v1/channels');
  assert.equal(kickSpec.envKeyName, 'KICK_API_TOKEN');

  // 2. #150 nyt-api Vault key -> api-key query param, private visibility, zero secret leakage
  const nytSecret = 'VAULT_NYT_SECRET_XYZ_987';
  await vault.setApiKey({
    userId: 'user-nyt',
    provider: 'nyt-api',
    apiKey: nytSecret,
    vaultMasterKey: masterKey,
  });
  const nytFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'nyt-api.json'), 'utf8')) as AdapterFixture;
  let seenNytQueryKey = '';
  const nytTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let nytRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await nytTracer.withSpan('edgefetch.scrape', async () => {
    nytRes = await executeScrapeCall({
      payload: { url: nytFx.inputUrl, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          seenNytQueryKey = new URL(u).searchParams.get('api-key') ?? '';
          return new Response(nytFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'user-nyt',
      apiKeyVaultStore: vault,
      tracer: nytTracer,
      executeHubFetch: async () => {
        throw new Error('nyt-api keyed fetch must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(nytRes.status, 200);
  assert.equal(seenNytQueryKey, nytSecret);
  assert.equal(nytRes.body.visibility, 'private');
  assert.equal(JSON.stringify(nytRes.body).includes(nytSecret), false);
  assert.equal(JSON.stringify(nytTracer.getRecordedSpans()).includes(nytSecret), false);

  // 3. #161 twitch-kick Helix -> injects BOTH Authorization Bearer + Client-Id, zero leak of either secret
  const twitchToken = 'CALLER_TWITCH_OAUTH_SECRET_555';
  const twitchClientId = 'CALLER_TWITCH_CLIENT_ID_444';
  let seenAuthHeader = '';
  let seenClientIdHeader = '';
  const twTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let twRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await twTracer.withSpan('edgefetch.extract', async () => {
    twRes = await executeExtractCall({
      payload: {
        urls: ['https://api.twitch.tv/helix/users?login=twitch'],
        apiKeys: {
          'twitch-kick': twitchToken,
          'twitch-client-id': twitchClientId,
        },
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          seenAuthHeader = hdrs.get('Authorization') ?? '';
          seenClientIdHeader = hdrs.get('Client-Id') ?? '';
          return new Response(
            JSON.stringify({ data: [{ id: '12826', login: 'twitch', display_name: 'Twitch', description: 'Official channel' }] }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-twitch',
      tracer: twTracer,
      executeHubFetch: async () => {
        throw new Error('twitch-kick keyed extract must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(twRes.status, 200);
  assert.equal(seenAuthHeader, `Bearer ${twitchToken}`);
  assert.equal(seenClientIdHeader, twitchClientId);
  assert.equal(twRes.body.visibility, 'private');
  assert.equal(JSON.stringify(twRes.body).includes(twitchToken), false);
  assert.equal(JSON.stringify(twRes.body).includes(twitchClientId), false);
  assert.equal(JSON.stringify(twTracer.getRecordedSpans()).includes(twitchToken), false);
  assert.equal(JSON.stringify(twTracer.getRecordedSpans()).includes(twitchClientId), false);
  assert.equal(
    twTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'twitch-kick',
  );
});

test('Wave 2D Group B: RequestTracer emits edgefetch.adapter_id in executeScrapeCall & executeExtractCall across all remaining adapters', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const remainingSlugs = [
    'brightspot',
    'gannett-usatoday-network',
    'wordpress-vip-newspack',
    'npr-pbs',
    'ap-news',
    'newsletter-archives',
    'newswire-pack',
    'podcasts-apple-lookup',
    'vimeo',
    'wistia',
    'jwplayer',
    'rumble-odysee',
  ] as const;

  for (const slug of remainingSlugs) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as AdapterFixture;
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const ctype = fx.mode === 'html' ? 'text/html' : fx.mockPayload.trimStart().startsWith('<') ? 'application/rss+xml' : 'application/json';

    const sTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await sTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false },
        env: {},
        tracer: sTracer,
        executeHubFetch: async () => ({
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: `${slug}-s`, url: fetchUrl, outcome: 'ok', status: 200, contentType: ctype, body: fx.mockPayload }],
          }),
        }),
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
        payload: { urls: [fx.inputUrl] },
        env: {},
        tracer: eTracer,
        executeHubFetch: async (_t, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType: ctype, body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200, `${slug} extract failed`);
    });
    assert.equal(
      eTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );
  }
});

test('Wave 2D Group B: End-to-end negativeCases across all 16 news & video fixtures in executeScrapeCall & executeExtractCall', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_media_neg_master_key_32chars!';
  const vault = createInMemoryApiKeyVaultStore();
  await vault.setApiKey({ userId: 'mv-neg-user', provider: 'nyt-api', apiKey: 'neg_nyt_key_999', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'mv-neg-user', provider: 'twitch-kick', apiKey: 'neg_twitch_key_999', vaultMasterKey: masterKey });

  const KEYED_MV = new Set(['nyt-api', 'twitch-kick']);

  for (const slug of WAVE2D_MEDIA_VIDEO_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as AdapterFixture;
    const defaultCt =
      fx.mode === 'html'
        ? 'text/html'
        : fx.mockPayload.trimStart().startsWith('<')
          ? 'application/rss+xml'
          : 'application/json';

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const itemCt = nc.payload.trimStart().startsWith('<') ? 'text/html' : defaultCt;

      const hubMock = async (_target: unknown, body: string) => {
        const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
        const req = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-mv',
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

      const safeFetchMock = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemCt } });
      }) as typeof fetch;

      const envCfg = KEYED_MV.has(slug)
        ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
        : ({} as never);

      const scRes = await executeScrapeCall({
        payload: {
          url: fx.inputUrl,
          allowPageKeyTwins: Boolean(fx.requiresPageKeyOptIn),
          discoverLlmsTxt: false,
          noCache: true,
        },
        env: envCfg,
        ...(KEYED_MV.has(slug) ? { userId: 'mv-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active (status=${scRes.status})`,
      );

      const exRes = await executeExtractCall({
        payload: {
          urls: [fx.inputUrl],
          allowPageKeyTwins: Boolean(fx.requiresPageKeyOptIn),
          noCache: true,
        },
        env: envCfg,
        ...(KEYED_MV.has(slug) ? { userId: 'mv-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active (status=${exRes.status})`,
      );
    }
  }
});
