// Scrape options that change the result must not share a cached page.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { loadCapturedFixture } from '../helpers/captured-fixtures.mjs';
import { createOutboundRouter, withFreshHub } from './harness.mjs';

const railsOwnersFixture = loadCapturedFixture('rubygems-rails-owners-api');
const railsOwners = JSON.parse(railsOwnersFixture.body);
const rackOwnersFixture = loadCapturedFixture('rubygems-rack-owners-api');
const osvGhsaFixture = loadCapturedFixture('osv-ghsa-jfh8-api');
const terraformRandomFixture = loadCapturedFixture('terraform-hashicorp-random-api');
const docsUvIndexFixture = loadCapturedFixture('docs-uv-index-html');

describe('cached pages and jsonFilter', () => {
  test('an unfiltered cached page is not served to a jsonFilter request', async () => {
    const router = createOutboundRouter();
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router }, async (hub) => {
      const plain = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(plain.status, 200);
      assert.match(plain.body.markdown, /tenderlove/);

      const filtered = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: 'handle=fxn',
        discoverLlmsTxt: false,
      });
      assert.equal(filtered.status, 200);
      assert.equal(filtered.body.cached, false);
      assert.match(filtered.body.markdown, /fxn/);
      assert.equal(filtered.body.markdown.includes('tenderlove'), false);
    });
  });

  test('the same jsonFilter hits its own cached result', async () => {
    const router = createOutboundRouter();
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router }, async (hub) => {
      const first = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: 'handle=fxn',
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);

      const second = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: 'handle=fxn',
        discoverLlmsTxt: false,
      });
      assert.equal(second.status, 200);
      assert.equal(second.body.cached, true);
      assert.match(second.body.markdown, /fxn/);
      assert.equal(second.body.markdown.includes('tenderlove'), false);
    });
  });

  test('two jsonFilter values never share a cached result', async () => {
    const router = createOutboundRouter();
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router }, async (hub) => {
      const fxn = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: 'handle=fxn',
        discoverLlmsTxt: false,
      });
      assert.equal(fxn.status, 200);
      assert.equal(fxn.body.markdown.includes('tenderlove'), false);

      const tenderlove = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: 'handle=tenderlove',
        discoverLlmsTxt: false,
      });
      assert.equal(tenderlove.status, 200);
      assert.equal(tenderlove.body.cached, false);
      assert.match(tenderlove.body.markdown, /tenderlove/);
      assert.equal(tenderlove.body.markdown.includes('fxn'), false);
    });
  });

  test('a filtered scrape does not change the next unfiltered one', async () => {
    const router = createOutboundRouter();
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router }, async (hub) => {
      const filtered = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: 'handle=fxn',
        discoverLlmsTxt: false,
      });
      assert.equal(filtered.status, 200);
      assert.equal(filtered.body.markdown.includes('tenderlove'), false);

      const plain = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(plain.status, 200);
      assert.match(plain.body.markdown, /fxn/);
      assert.match(plain.body.markdown, /tenderlove/);
    });
  });

  test('a blank jsonFilter counts as no filter', async () => {
    const router = createOutboundRouter();
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router }, async (hub) => {
      const plain = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(plain.status, 200);

      const blankFilter = await hub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 600_000,
        jsonFilter: '   ',
        discoverLlmsTxt: false,
      });
      assert.equal(blankFilter.status, 200);
      assert.equal(blankFilter.body.cached, true);
      assert.match(blankFilter.body.markdown, /tenderlove/);
    });
  });
});

describe('jsonFilter cache keys', () => {
  test('two filters are both fetched', async () => {
    const r = createOutboundRouter();
    r.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'id=207',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'id!=207',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r1.body.cached, false);
      assert.match(r1.body.markdown, /tenderlove/);
      assert.equal(r1.body.markdown.includes('fxn'), false);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.match(r2.body.markdown, /fxn/);
      assert.equal(r2.body.markdown.includes('tenderlove'), false);
      assert.equal(r.countRequests('rubygems.org', '/api/v1/gems/rails/owners.json'), 2);
    });
  });

  test('a filter of spaces shares the unfiltered cache entry', async () => {
    const r = createOutboundRouter();
    r.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: '   ',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r1.body.cached, false);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, true);
      assert.equal(r.countRequests('rubygems.org', '/api/v1/gems/rails/owners.json'), 1);
    });
  });

  test('an unfiltered scrape does not reach a filtered request', async () => {
    const r = createOutboundRouter();
    r.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'id=207',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.equal(r2.body.markdown.includes('fxn'), false);
    });
  });

  test('noCache with a filter fetches again', async () => {
    const r = createOutboundRouter();
    let hit = 0;
    r.route('https://rubygems.org/api/v1/gems/rails/owners.json', (_u, _req, MfRes) => {
      hit++;
      return new MfRes(hit === 1 ? railsOwnersFixture.body : rackOwnersFixture.body, {
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
      });
    });
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'role=owner',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'role=owner',
        maxAgeMs: 60_000,
        noCache: true,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.match(r1.body.markdown, /fxn/);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.match(r2.body.markdown, /chneukirchen/);
      assert.equal(r.countRequests('rubygems.org', '/api/v1/gems/rails/owners.json'), 2);
    });
  });

  test('a redacted, filtered page has its own cache entry', async () => {
    const r = createOutboundRouter();
    r.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router: r }, async (h) => {
      const r1 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=byroot',
        maxAgeMs: 60_000,
        discoverLlmsTxt: false,
      });
      const r2 = await h.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=byroot',
        maxAgeMs: 60_000,
        redactPii: true,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.match(r1.body.markdown, /jean\.boussier@gmail\.com/);
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);
      assert.equal(r2.body.markdown.includes('jean.boussier@gmail.com'), false);
    });
  });
});

describe('options together', () => {
  test('redacted and raw pages are cached apart, and an identical request hits', async () => {
    const localRouter = createOutboundRouter();
    localRouter.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router: localRouter }, async (localHub) => {
      const first = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=byroot',
        redactPii: true,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);
      assert.equal(first.body.markdown.includes('jean.boussier@gmail.com'), false);
      assert.equal(first.body.markdown.includes('john@hawthorn.email'), false);

      const unredacted = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=byroot',
        redactPii: false,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(unredacted.status, 200);
      assert.equal(unredacted.body.cached, false);
      assert.match(unredacted.body.markdown, /jean\.boussier@gmail\.com/);

      const replay = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=byroot',
        redactPii: true,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(replay.status, 200);
      assert.equal(replay.body.cached, true);
      assert.equal(replay.body.markdown.includes('jean.boussier@gmail.com'), false);
      assert.equal(localRouter.countRequests('rubygems.org', '/api/v1/gems/rails/owners.json'), 2);
    });
  });

  test('formats and onlyMainContent are part of the cache key', async () => {
    const localRouter = createOutboundRouter();
    localRouter.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    await withFreshHub({ router: localRouter }, async (localHub) => {
      const r1 = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=fxn',
        formats: ['markdown'],
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1.status, 200);
      assert.equal(r1.body.cached, false);

      const r2 = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=fxn',
        formats: ['markdown', 'links'],
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r2.status, 200);
      assert.equal(r2.body.cached, false);

      const r3 = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=fxn',
        onlyMainContent: false,
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r3.status, 200);
      assert.equal(r3.body.cached, false);

      const r1Replay = await localHub.scrape({
        url: 'https://rubygems.org/api/v1/gems/rails/owners.json',
        jsonFilter: 'handle=fxn',
        formats: ['markdown'],
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(r1Replay.status, 200);
      assert.equal(r1Replay.body.cached, true);
    });
  });

  test('includeTags and excludeTags are part of the cache key', async () => {
    const localRouter = createOutboundRouter();
    localRouter.html('https://docs.astral.sh/uv/', docsUvIndexFixture.body);
    await withFreshHub({ router: localRouter }, async (localHub) => {
      const inc1 = await localHub.scrape({
        url: 'https://docs.astral.sh/uv/',
        includeTags: ['article'],
        jsonFilter: 'handle=fxn',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(inc1.status, 200);
      assert.equal(inc1.body.cached, false);
      assert.match(inc1.body.markdown, /universal lockfile/i);
      assert.equal(inc1.body.markdown.includes('Skip to content'), false);

      const exc1 = await localHub.scrape({
        url: 'https://docs.astral.sh/uv/',
        excludeTags: ['nav'],
        jsonFilter: 'handle=fxn',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(exc1.status, 200);
      assert.equal(exc1.body.cached, false);

      const incReplay = await localHub.scrape({
        url: 'https://docs.astral.sh/uv/',
        includeTags: ['article'],
        jsonFilter: 'handle=fxn',
        maxAgeMs: 600_000,
        discoverLlmsTxt: false,
      });
      assert.equal(incReplay.status, 200);
      assert.equal(incReplay.body.cached, true);
    });
  });
});

describe('options together (2)', () => {
  test('extract skips the unfiltered cache when a filter is set', async () => {
    const router = createOutboundRouter();
    router.json('https://rubygems.org/api/v1/gems/rails/owners.json', railsOwners);
    router.json('https://api.osv.dev/v1/vulns/GHSA-jfh8-c2jp-5v3q', JSON.parse(osvGhsaFixture.body));
    router.json('https://registry.terraform.io/v1/providers/hashicorp/random', JSON.parse(terraformRandomFixture.body));

    await withFreshHub({ router }, async (hub) => {
      const first = await hub.extract({
        urls: [
          'https://rubygems.org/api/v1/gems/rails/owners.json',
          'https://osv.dev/vulnerability/GHSA-jfh8-c2jp-5v3q',
          'https://registry.terraform.io/providers/hashicorp/random',
        ],
        maxAgeMs: 600_000,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.results.length, 3);

      const filtered = await hub.extract({
        urls: [
          'https://rubygems.org/api/v1/gems/rails/owners.json',
          'https://osv.dev/vulnerability/GHSA-jfh8-c2jp-5v3q',
          'https://registry.terraform.io/providers/hashicorp/random',
        ],
        jsonFilter: 'handle=fxn',
        maxAgeMs: 600_000,
      });
      assert.equal(filtered.status, 200);
      const ownersItem = filtered.body.results.find((r) => r.url.includes('owners.json'));
      assert.ok(ownersItem, 'Expected owners.json result');
      assert.equal(ownersItem.cached, false);
      assert.match(JSON.stringify(ownersItem.chunks), /fxn/);
      assert.equal(JSON.stringify(ownersItem.chunks).includes('tenderlove'), false);
    });
  });
});
