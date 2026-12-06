import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

const WAVE2B_COMMUNITY_IDS = [
  'vanilla-forums',
  'classic-forum-pack',
  'modern-community-pack',
];

test('Wave 2B M2B-2 Communities: All 3 adapter IDs registered in manifests and telemetry allowlists, and Rule 7 allowlists untouched', () => {
  const registered = new Map(getDeclarativeSiteAdapters().map((a) => [a.id, a]));
  for (const id of WAVE2B_COMMUNITY_IDS) {
    const adapter = registered.get(id);
    assert.ok(adapter, `Missing Wave 2B M2B-2 manifest: ${id}`);
    assert.equal(adapter.universalEngine, true, `Expected universalEngine: true on ${id}`);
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

  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  assert.ok(compileSrc.includes("VALID_CATALOG_PLATFORMS = new Set(['shopify', 'woocommerce'])"));
});

test('Wave 2B M2B-2 #52 vanilla-forums: twin upgrade, bare /discussions non-hijack, 25-record cap, HTML fallback & negative rejection', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('vanilla-forums'), 'utf8'));
  const twin = resolveSiteExtractorTwin(fx.inputUrl);
  assert.ok(twin);
  assert.equal(twin.id, 'vanilla-forums');
  assert.equal(twin.fetchUrl, fx.expectedFetchUrl);

  // Must NOT match bare /discussions as a universal pre-fetch twin (avoid hijacking Bettermode /discussions)
  assert.equal(resolveSiteExtractorTwin('https://community.flutterflow.io/discussions'), null);

  const res = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawReq) => {
      const req = JSON.parse(rawReq);
      assert.equal(req.requests[0].url, fx.expectedFetchUrl);
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'vf', url: fx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: fx.mockPayload }],
        }),
      };
    },
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'vanilla-forums');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(String(res.body.markdown).includes(needle), `vanilla-forums missing ${needle}`);
  }

  // List JSON 25-record cap
  const listBody = JSON.stringify(
    Array.from({ length: 30 }, (_, i) => ({
      discussionID: 1000 + i,
      name: `Thread ${i + 1}`,
      dateInserted: '2026-11-21T12:00:00Z',
      countComments: i,
      insertUser: { name: `User${i + 1}` },
      url: `https://forum.onshape.com/discussion/${1000 + i}/thread-${i + 1}`,
    })),
  );
  const listRes = await executeScrapeCall({
    payload: { url: 'https://forum.onshape.com/api/v2/discussions', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'vfl', url: 'https://forum.onshape.com/api/v2/discussions', outcome: 'ok', status: 200, contentType: 'application/json', body: listBody }],
      }),
    }),
  });
  assert.equal(listRes.status, 200);
  assert.equal((listRes.body.records as unknown[]).length, 25);
  assert.equal(listRes.body.total, 30);
  assert.equal(listRes.body.truncated, true);
  assert.equal(listRes.body.nextCursor, '25');

  // HTML fallback
  const htmlFallback = postExtractHtml(
    '<!doctype html><html><head><title>Codes</title></head><body><div class="PageTitle"><h1>Codes</h1></div><div id="Discussion_32195" class="ItemDiscussion"><span class="Author"><a class="Username">Alex</a></span><time datetime="2026-11-21T17:12:28+00:00"></time><div class="Message userContent"><p>HTML fallback discussion.</p></div></div></body></html>',
    'https://forum.onshape.com/discussion/32195/codes',
    '',
  );
  assert.equal(htmlFallback?.extractorId, 'vanilla-forums');
  assert.ok(htmlFallback?.markdown.includes('HTML fallback discussion.'));

  // Negative checks
  assert.equal(isTrustedTwinRedirectUrl('vanilla-forums', fx.expectedFetchUrl, { finalUrl: 'https://forum.onshape.com/error' }), false);
  assert.equal(isTwinRedirectedToErrorPage(fx.expectedFetchUrl, { finalUrl: 'https://forum.onshape.com/not-found' }), true);
});

test('Wave 2B M2B-2 #53 classic-forum-pack: Invision, vBulletin, phpBB extraction, soft-404 rejection & XenForo non-preemption', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('classic-forum-pack'), 'utf8'));
  const res = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'cf', url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
      }),
    }),
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'classic-forum-pack');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(String(res.body.markdown).includes(needle), `classic-forum-pack missing ${needle}`);
  }

  // vBulletin HTTP 200 soft-404 MUST return null
  const vbSoft404 = postExtractHtml(
    '<!doctype html><html><head><title>Doom9\'s Forum</title></head><body><table class="tborder"><tr><td class="tcat">vBulletin Message</td></tr><tr><td>No Thread specified.</td></tr></table></body></html>',
    'https://forum.doom9.org/showthread.php?t=999999999',
    '',
  );
  assert.equal(vbSoft404, null);

  // phpBB positive extraction
  const phpRes = postExtractHtml(
    '<!doctype html><html><head><title>UDP</title></head><body><h2 class="topic-title"><a href="./viewtopic.php?t=343634">UDP Multicast</a></h2><div id="p2083941" class="post has-profile"><dl class="postprofile"><dt><a class="username">TCTBEATZ</a></dt></dl><div class="postbody"><p class="author"><a class="postedTime">Sat Nov 21, 2026 1:21 pm</a></p><div id="post_content2083941"><div class="content"><p>Packet capture details.</p></div></div></div></div></body></html>',
    'https://forum.image-line.com/viewtopic.php?t=343634',
    '',
  );
  assert.equal(phpRes?.extractorId, 'classic-forum-pack');
  assert.equal(phpRes?.author, 'TCTBEATZ');

  // XenForo non-preemption
  const xfRes = postExtractHtml(
    '<!doctype html><html><head><title>XF</title></head><body><h1 class="p-title-value">XF Thread</h1><article class="message message--post"><div class="bbWrapper"><p>XF body</p></div></article></body></html>',
    'https://forums.electricbikereview.com/threads/test.123/',
    '',
  );
  assert.equal(xfRes?.extractorId, 'xenforo-thread');
});

test('Wave 2B M2B-2 #54 modern-community-pack: Higher Logic .messagetitle, Bettermode zero-JWT DOM, Circle offline & soft-404 rejection', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('modern-community-pack'), 'utf8'));
  const res = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'mc', url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
      }),
    }),
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'modern-community-pack');
  assert.ok(String((res.body.metadata as Record<string, unknown>)?.title).includes('Black screen after upgrading'));
  assert.equal(String((res.body.metadata as Record<string, unknown>)?.title), 'Black screen after upgrading openSUSE Leap 16.0 to 16.1 - disabling VMware graphics driver restores desktop');

  // Higher Logic HTTP 200 soft-404 MUST return null
  const hlSoft404 = postExtractHtml(
    '<!doctype html><html><head><title>Forum | Information</title></head><body><h1 id="PageTitleH1">Information</h1><div>Error Code: 1234abcd-5678-90ef</div></body></html>',
    'https://community.broadcom.com/vmware-cloud-foundation/discussion/nonexistent-999',
    '',
  );
  assert.equal(hlSoft404, null);

  // Higher Logic soft-404 inside #DiscussionContentContainer > li > .messageContentColumn MUST return null
  const hlSoft404Container = postExtractHtml(
    '<!doctype html><html><head><title>Community</title></head><body><h1 id="PageTitleH1">Board</h1><ul id="DiscussionContentContainer"><li><div class="messageContentColumn">The discussion you requested could not be found. Error Code: 1234-abcd</div></li></ul></body></html>',
    'https://community.broadcom.com/discussion/missing-2',
    '',
  );
  assert.equal(hlSoft404Container, null);

  // Bettermode SSR DOM only: NEVER parse/emit __BM_DATA__ JWT
  const bmRes = postExtractHtml(
    '<!doctype html><html><head><title>Story Viewer</title><script>window.BM=window.Tribe;window[\'__BM_DATA__\']={"accessToken":"eyJ.SECRET_BM_JWT.sig"};</script></head><body><main><h1>How to Build Story Viewer</h1><div class="post-member-bar"><a href="/member/jesse">Jesse Glenelg</a></div><time dateTime="11/27/2026 9:46 AM">18 hours ago</time><article class="prose"><p>Use PageView controller.</p></article></main></body></html>',
    'https://community.flutterflow.io/discussions/post/how-to-build-story-viewer',
    '',
  );
  assert.equal(bmRes?.extractorId, 'modern-community-pack');
  assert.equal(bmRes?.author, 'Jesse Glenelg');
  assert.equal(bmRes?.markdown.includes('SECRET_BM_JWT'), false);

  // Circle offline fixture
  const circleRes = postExtractHtml(
    '<!doctype html><html><head><title>Q4 Roadmap</title><script>window.CIRCLE_APP_VERSION="2.4.0";window.CDN_HOST="https://assets-v2.circle.so";</script></head><body><article class="post-card"><h1 class="post-show__title">Q4 Roadmap</h1><span class="post-author__name">Elena</span><time datetime="2026-11-15T14:00:00Z"></time><div class="post__body"><p>Shipping offline mode.</p></div></article></body></html>',
    'https://community.example.com/c/announcements/q4-roadmap-thread',
    '',
  );
  assert.equal(circleRes?.extractorId, 'modern-community-pack');
  assert.ok(circleRes?.markdown.includes('Shipping offline mode.'));
});
