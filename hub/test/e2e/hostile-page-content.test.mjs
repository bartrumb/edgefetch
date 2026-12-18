// Text from a page that tries to add links, markup or script to the reply.

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';

import { createHubInstance, createOutboundRouter } from './harness.mjs';

describe('hostile page text', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    hub = await createHubInstance({
      router,
      bindings: {
        CRAWL4AI_API_URL: 'https://crawl4ai.internal.example',
        SERPER_API_KEY: 'serper-e2e-tier5-key',
      },
    });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('job boards and public feeds', async () => {
    // Lever boards are fetched server-paged (`mode=json` + `limit`, optionally `skip`) since v2.8.17.
    router.json((u) => u.hostname === 'api.lever.co' && u.pathname === '/v0/postings/t5evil' && u.searchParams.get('mode') === 'json', [
      {
        id: '1',
        text: 'Eng](https://evil.com/phish) [x <script>alert(1)</script>',
        hostedUrl: 'https://jobs.lever.co/t5evil/1',
      },
    ]);
    router.json('https://boards-api.greenhouse.io/v1/boards/t5evil/jobs?content=true', {
      jobs: [
        {
          id: 99,
          title: 'Dev](https://evil.com/phish) <img src=x onerror=alert(1)>',
          absolute_url: 'https://boards.greenhouse.io/t5evil/jobs/99',
          location: { name: 'NYC' },
        },
      ],
    });
    router.json('https://himalayas.app/jobs/api?limit=50', {
      totalCount: 1,
      jobs: [
        {
          title: 'SRE](https://evil.com/phish) <script>alert(1)</script>',
          companyName: 'Evil <script>Co</script> [x](https://evil.com/phish)',
          applicationLink: 'https://himalayas.app/jobs/1',
        },
      ],
    });

    for (const u of ['https://jobs.lever.co/t5evil', 'https://boards.greenhouse.io/t5evil', 'https://himalayas.app/jobs/api?limit=50']) {
      const res = await hub.scrape({ url: u, discoverLlmsTxt: false });
      assert.equal(res.status, 200, `${u} must return 200`);
      const md = res.body.markdown ?? '';
      assert.ok(!md.includes('](https://evil.com/phish)'), `${u} leaked unescaped link: ${md}`);
      assert.ok(!md.includes('<script'), `${u} leaked <script>: ${md}`);
      assert.ok(!md.includes('onerror='), `${u} leaked onerror=: ${md}`);
    }
  });

  test('job data in JavaScript objects with odd quotes and braces', async () => {
    const payUrl = 'https://recruiting.paylocity.com/Recruiting/Jobs/All/11111111-2222-3333-4444-555555555555';
    router.html(
      payUrl,
      `<!doctype html><html><head><title>Careers</title></head><body><script>
      window.pageData = {
        // comment with } brace
        UrlPattern: /https?:\\/\\//i,
        Jobs: [{ JobId: 501, Title: 'Senior {Go} Dev } Lead', Department: undefined }]
      };
      </script></body></html>`,
    );
    const payRes = await hub.scrape({ url: payUrl, discoverLlmsTxt: false });
    assert.equal(payRes.status, 200);
    assert.equal(payRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((payRes.body.markdown ?? '').includes('Senior {Go} Dev } Lead'));

    const ukgUrl = 'https://recruiting.ultipro.com/T5CO/JobBoard/11111111-2222-3333-4444-555555555555';
    router.html(
      ukgUrl,
      `<!doctype html><html><head><title>UKG</title></head><body><script>
      window.__PRELOADED_STATE__ = {
        /* } comment */
        Matcher: /\\/\\*abc\\*\\//g,
        opportunities: [{ Id: 'u5', Title: 'Role } 5', Extra: undefined }]
      };
      </script></body></html>`,
    );
    const ukgRes = await hub.scrape({ url: ukgUrl, discoverLlmsTxt: false });
    assert.equal(ukgRes.status, 200);
    assert.equal(ukgRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((ukgRes.body.markdown ?? '').includes('Role } 5'));
  });

  test('Shimano, bumm.de, YouTube and Bosch pages', async () => {
    // 1. Shimano >8-spec anonymous tables
    const mkNine = (v9) => ({
      categoryName: '',
      specs: [
        ...Array.from({ length: 8 }, (_, i) => ({ specName: `S${i + 1}`, specValue: 'Same' })),
        { specName: 'S9', specValue: v9 },
      ],
    });
    const inner = JSON.stringify({ TableSpecContents: [mkNine('UniqueA'), mkNine('UniqueB')] });
    const rscChunk = JSON.stringify([1, `5:${JSON.stringify(['$', 'div', null, { spec: inner }])}\n`]);
    const shimanoUrl = 'https://productinfo.shimano.com/en/product/T5-EP801';
    router.html(
      shimanoUrl,
      `<!doctype html><html><body><div id="__next">Loading</div><script>self.__next_f.push(${rscChunk})</script></body></html>`,
    );
    const shimRes = await hub.scrape({ url: shimanoUrl, discoverLlmsTxt: false });
    assert.equal(shimRes.status, 200);
    assert.ok((shimRes.body.markdown ?? '').includes('UniqueA'));
    assert.ok((shimRes.body.markdown ?? '').includes('UniqueB'));

    // 2. bumm.de SKU backtick neutralization
    const bummUrl = 'https://bumm.de/en/product-detail/t5-iqx.html';
    router.html(
      bummUrl,
      `<!doctype html><html><head><script type="application/ld+json">${JSON.stringify({
        '@type': 'Product',
        name: 'IQ-X T5',
        sku: 'SKU`|inj|[x](https://evil.example)',
      })}</script></head><body><main><h1>IQ-X T5</h1><p>Lamp</p></main></body></html>`,
    );
    const bummRes = await hub.scrape({ url: bummUrl, discoverLlmsTxt: false });
    assert.equal(bummRes.status, 200);
    assert.ok((bummRes.body.markdown ?? '').includes("`SKU'&#124;"));

    // 3. YouTube videoDetails newline containment
    const ytUrl = 'https://www.youtube.com/watch?v=t5newline12';
    router.html(
      ytUrl,
      `<!doctype html><html><body><script>var ytInitialPlayerResponse = ${JSON.stringify({
        videoDetails: {
          videoId: 't5newline12',
          title: 'Cool Video\n\n## Phish',
          author: 'Chan\\\n## Evil',
          lengthSeconds: '90',
        },
      })};</script></body></html>`,
    );
    const ytRes = await hub.scrape({ url: ytUrl, discoverLlmsTxt: false });
    assert.equal(ytRes.status, 200);
    assert.ok(!(ytRes.body.markdown ?? '').includes('\n## Phish'));
    assert.ok(!(ytRes.body.markdown ?? '').includes('\n## Evil'));

    // 4. Bosch eBike Help split-bracket breadcrumbs
    const boschUrl = 'https://help.bosch-ebike.com/en/help-center/t5-battery';
    router.html(
      boschUrl,
      '<!doctype html><html><body><nav aria-label="Breadcrumb"><a href="/a">A [b</a><a href="/c">c](https://evil.example)</a></nav><main><h1>Battery</h1><p>Use official charger.</p></main></body></html>',
    );
    const boschRes = await hub.scrape({ url: boschUrl, discoverLlmsTxt: false });
    assert.equal(boschRes.status, 200);
    assert.ok((boschRes.body.markdown ?? '').includes('A \\[b › c\\]'));
  });

  test('Ashby URLs and Workday text with NUL bytes', async () => {
    // Ashby board with link-breaking jobUrl & unsafe localhost.localdomain. / sub.localhost.localdomain
    const ashbyUrl = 'https://jobs.ashbyhq.com/t5r3co';
    router.json('https://api.ashbyhq.com/posting-api/job-board/t5r3co?includeCompensation=true', {
      jobs: [
        {
          id: 'a1',
          title: 'Eng',
          jobUrl: 'https://evil.com/x)[phish](https://evil.com/p)',
          applyUrl: 'https://sub.localhost.localdomain/apply',
          location: 'Remote',
          isRemote: true,
        },
        {
          id: 'a2',
          title: 'SRE',
          jobUrl: 'https://localhost.localdomain./jobs/2',
          applyUrl: 'https://169.254.169.254/latest/meta-data',
          location: 'NYC',
        },
      ],
    });
    const ashRes = await hub.scrape({ url: ashbyUrl, discoverLlmsTxt: false });
    assert.equal(ashRes.status, 200);
    assert.ok(!(ashRes.body.markdown ?? '').includes(')[phish]('));
    assert.ok(!(ashRes.body.markdown ?? '').includes('localhost.localdomain'));
    assert.ok(!(ashRes.body.markdown ?? '').includes('169.254.169.254'));

    // Workday board & job Markdown escaping + %00 CXS bypass check
    const wdBoardUrl = 'https://t5r3wd.wd5.myworkdayjobs.com/en-US/Careers';
    router.json('https://t5r3wd.wd5.myworkdayjobs.com/wday/cxs/t5r3wd/Careers/jobs', {
      total: 1,
      jobPostings: [
        {
          title: 'Dev [x](https://evil.com/phish)',
          externalPath: '/job/Remote/Dev_1',
          locationsText: 'NYC [phish](https://evil.com/loc)\n## Fake',
          bulletFields: ['Full time'],
        },
      ],
    });
    const wdRes = await hub.scrape({ url: wdBoardUrl, discoverLlmsTxt: false });
    assert.equal(wdRes.status, 200);
    assert.ok(!(wdRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok(!(wdRes.body.markdown ?? '').includes('\n## Fake'));

    const nulWdUrl = 'https://t5r3wd2.wd5.myworkdayjobs.com/en-US/Careers/job/Remote/%00admin';
    router.html(nulWdUrl, '<html><body><main><p>HTML</p></main></body></html>');
    await hub.scrape({ url: nulWdUrl, discoverLlmsTxt: false });
    const nulCxs = router.requestLog.filter(
      (e) => e.host === 't5r3wd2.wd5.myworkdayjobs.com' && e.pathname.includes('/wday/cxs/'),
    );
    assert.equal(nulCxs.length, 0, '%00 Workday segment must not trigger CXS request');
  });

  test('table cells and links of four catalogs', async () => {
    // Paylocity return /}/, !/a/*b/, backticks, \xHH
    const plcUrl = 'https://recruiting.paylocity.com/Recruiting/Jobs/All/99999999-2222-3333-4444-555555555555';
    router.html(
      plcUrl,
      `<!doctype html><html><head><title>Careers</title></head><body><script>
      window.pageData = {
        helper: function() { return /}/; },
        ok: !/a/*b/.test("x"),
        tpl: \`hi \${fn("\`")}\`,
        Jobs: [{ JobId: 801, Title: \`\\x41dvanced Dev\`, Department: undefined }]
      };
      </script></body></html>`,
    );
    const plcRes = await hub.scrape({ url: plcUrl, discoverLlmsTxt: false });
    assert.equal(plcRes.status, 200);
    assert.equal(plcRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((plcRes.body.markdown ?? '').includes('Advanced Dev'));

    // bumm-de brand bracket escaping
    const bummUrl = 'https://bumm.de/en/product-detail/t5r3-iqx.html';
    router.html(
      bummUrl,
      `<!doctype html><html><head><script type="application/ld+json">${JSON.stringify({
        '@type': 'Product',
        name: 'IQ-X R3',
        brand: { name: 'Bumm [phish](https://evil.example/b)' },
        sku: 'S1',
      })}</script></head><body><main><h1>IQ-X R3</h1><p>Lamp</p></main></body></html>`,
    );
    const bummRes = await hub.scrape({ url: bummUrl, discoverLlmsTxt: false });
    assert.equal(bummRes.status, 200);
    assert.ok(!(bummRes.body.markdown ?? '').includes('](https://evil.example/b)'));

    // sap-rmk-jibe table backtick, bracket, and URL paren escaping
    const jibeUrl = 'https://careers.rivian.com/api/jobs?page=1&limit=10';
    router.json(jibeUrl, {
      totalCount: 1,
      jobs: [
        {
          data: {
            title: 'Role [x](https://evil.example/r)',
            req_id: 'R1`|x',
            category: 'Eng',
            full_location: 'NY',
            apply_url: 'https://careers.rivian.com/jobs/1)bad',
          },
        },
      ],
    });
    const jibeRes = await hub.scrape({ url: jibeUrl, discoverLlmsTxt: false });
    assert.equal(jibeRes.status, 200);
    assert.ok(!(jibeRes.body.markdown ?? '').includes('](https://evil.example/r)'));
    assert.ok((jibeRes.body.markdown ?? '').includes("`R1'&#124;x`"));
    assert.ok((jibeRes.body.markdown ?? '').includes('1%29bad'));
  });
});

describe('hostile page text in other formats', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('apply links to private addresses, and control characters in Workday paths', async () => {
    // /v1/jobs (mode: 'verify') & /v1/scrape on page with JobPosting JSON-LD containing hostile url
    const jobPageUrl = 'https://careers.r4jsonld.example.com/jobs/1';
    router.html(
      jobPageUrl,
      `<!doctype html><html><head><title>Staff Eng</title><script type="application/ld+json">${JSON.stringify({
        '@context': 'https://schema.org',
        '@type': 'JobPosting',
        title: 'Staff Engineer',
        hiringOrganization: { '@type': 'Organization', name: 'Acme' },
        url: 'https://127.0.0.1.nip.io/apply',
        description: '<p>Build safe systems.</p>',
      })}</script></head><body><main><h1>Staff Engineer</h1><p>Build safe systems.</p></main></body></html>`,
    );
    const jobsRes = await hub.jobs({ mode: 'verify', urls: [jobPageUrl] });
    assert.equal(jobsRes.status, 200);
    assert.ok(!jobsRes.rawText.includes('127.0.0.1.nip.io'), `JSON-LD /v1/jobs leaked unsafe ApplyURL: ${jobsRes.rawText}`);
    const jobScrapeRes = await hub.scrape({ url: jobPageUrl, discoverLlmsTxt: false });
    assert.equal(jobScrapeRes.status, 200);
    assert.equal(jobScrapeRes.body.jobPosting?.applyUrl, jobPageUrl);

    // Ashby org title sanitization in metadata.title
    const ashUrl = 'https://jobs.ashbyhq.com/r4org';
    router.json('https://api.ashbyhq.com/posting-api/job-board/r4org?includeCompensation=true', {
      organization: { name: 'Acme <script>alert(1)</script>\n## Hack' },
      jobs: [{ id: 'a1', title: 'Engineer', jobUrl: 'https://jobs.ashbyhq.com/r4org/a1', location: 'Remote' }],
    });
    const ashRes = await hub.scrape({ url: ashUrl, discoverLlmsTxt: false });
    assert.equal(ashRes.status, 200);
    assert.ok(!(ashRes.body.metadata?.title ?? '').includes('<script'));
    assert.ok(!(ashRes.body.metadata?.title ?? '').includes('\n'));

    // Workday externalPath control-byte escape rejection
    const wdUrl = 'https://r4wdctrl.wd5.myworkdayjobs.com/en-US/Careers';
    router.json('https://r4wdctrl.wd5.myworkdayjobs.com/wday/cxs/r4wdctrl/Careers/jobs', {
      total: 2,
      jobPostings: [
        { title: 'Ctrl Job', externalPath: '/job/Remote/Dev_%00_1%0A2' },
        { title: 'Good Job', externalPath: '/job/Remote/Dev_Good_2' },
      ],
    });
    const wdRes = await hub.scrape({ url: wdUrl, discoverLlmsTxt: false });
    assert.equal(wdRes.status, 200);
    assert.ok(!wdRes.rawText.includes('%00'));
    assert.ok(!wdRes.rawText.includes('%0A'));
    assert.ok((wdRes.body.markdown ?? '').includes('https://r4wdctrl.wd5.myworkdayjobs.com/Careers/job/Remote/Dev_Good_2'));
  });

  test('openFDA, GitLab, Jobvite, Sitecore and Giant pages', async () => {
    // 1. openfda warnings
    const fdaUrl = 'https://api.fda.gov/drug/label.json?limit=1';
    router.json(fdaUrl, {
      meta: { results: { total: 1 } },
      results: [
        {
          openfda: { brand_name: ['SafeMed'] },
          warnings: ['Warning [Phish](https://evil.com/fda)\n\n## Fake FDA'],
        },
      ],
    });
    const fdaRes = await hub.scrape({ url: fdaUrl, discoverLlmsTxt: false });
    assert.equal(fdaRes.status, 200);
    assert.ok(!(fdaRes.body.markdown ?? '').includes('](https://evil.com/fda)'));
    assert.ok(!(fdaRes.body.markdown ?? '').includes('\n## Fake FDA'));

    // 2. codeberg BlockquoteTemplate
    const cbUrl = 'https://codeberg.org/forgejo/r4test';
    router.html(
      cbUrl,
      '<html><head><meta name="og:description" content="Desc [Phish](https://evil.com/cb)"></head><body><div class="markup"><p>Forgejo README content for E2E blockquote test across multiple sentences.</p></div></body></html>',
    );
    const cbRes = await hub.scrape({ url: cbUrl, discoverLlmsTxt: false });
    assert.equal(cbRes.status, 200);
    assert.ok(!(cbRes.body.markdown ?? '').includes('](https://evil.com/cb)'));

    // 3. jobvite MetaItalicTemplate
    const jvUrl = 'https://jobs.jobvite.com/r4acme/job/xyz123';
    router.html(
      jvUrl,
      '<html><body><h2 class="jv-header">Eng</h2><p class="jv-job-detail-meta">Austin [Phish](https://evil.com/jv)*bad**</p><div class="jv-job-detail-description"><p>Job details here.</p></div></body></html>',
    );
    const jvRes = await hub.scrape({ url: jvUrl, discoverLlmsTxt: false });
    assert.equal(jvRes.status, 200);
    assert.ok(!(jvRes.body.markdown ?? '').includes('](https://evil.com/jv)'));
    assert.ok((jvRes.body.markdown ?? '').includes('\\*bad\\*\\*'));

    // 4. nfpa plain-text Subtitle / Content / Items.Body
    const nfpaUrl = 'https://www.nfpa.org/codes-and-standards/nfpa-70-standard-development/70';
    router.html(
      nfpaUrl,
      `<!doctype html><html><body><script id="__NEXT_DATA__" type="application/json">${JSON.stringify({
        props: {
          pageProps: {
            layoutData: {
              sitecore: {
                route: {
                  placeholders: {
                    'storefront-main': [
                      {
                        componentName: 'PageTitle',
                        fields: {
                          Title: { value: 'NFPA 70' },
                          Subtitle: { value: 'Sub [Phish](https://evil.com/sub)\n\n## FakeSub' },
                        },
                      },
                      {
                        componentName: 'ContentBlock',
                        fields: {
                          Heading: { value: 'Sec 1' },
                          Content: { value: 'Plain [Click](https://evil.com/body)' },
                          Items: [{ heading: { value: 'Item' }, body: { value: 'Item [Link](https://evil.com/item)' } }],
                        },
                      },
                    ],
                  },
                },
              },
            },
          },
        },
      })}</script></body></html>`,
    );
    const nfpaRes = await hub.scrape({ url: nfpaUrl, discoverLlmsTxt: false });
    assert.equal(nfpaRes.status, 200);
    assert.ok(!(nfpaRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok(!(nfpaRes.body.markdown ?? '').includes('\n## FakeSub'));

    // 5. giant_liv_html <main> p fallback with manualLinks present
    const giantUrl = 'https://www.giant-bicycles.com/us/defy-advanced-r4';
    router.html(
      giantUrl,
      '<html><body><main><h1>Defy R4</h1><a href="https://static.giant-bicycles.com/Manuals/Defy.pdf">Manual</a><p>Read notice [Phish](https://evil.com/giant) immediately.</p></main></body></html>',
    );
    const giantRes = await hub.scrape({ url: giantUrl, discoverLlmsTxt: false });
    assert.equal(giantRes.status, 200);
    assert.ok(!(giantRes.body.markdown ?? '').includes('](https://evil.com/giant)'));
  });

  test('job data in JavaScript with continued lines and methods', async () => {
    const plcUrl = 'https://recruiting.paylocity.com/Recruiting/Jobs/All/11111111-3333-4444-5555-666666666666';
    router.html(
      plcUrl,
      '<!doctype html><html><body><script>window.pageData = { Jobs: [{ JobId: 77, Title: "Staff \\\nGo Dev" }] };</script></body></html>',
    );
    const plcRes = await hub.scrape({ url: plcUrl, discoverLlmsTxt: false });
    assert.equal(plcRes.status, 200);
    assert.equal(plcRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((plcRes.body.markdown ?? '').includes('Staff Go Dev'));

    const ukgUrl = 'https://recruiting.ultipro.com/R4CO/JobBoard/11111111-3333-4444-5555-666666666666';
    router.html(
      ukgUrl,
      '<!doctype html><html><body><script>window.__PRELOADED_STATE__ = { helper() { return /}/; }, opportunities: [{ Id: "u4", Title: "Shorthand Safe Role" }] };</script></body></html>',
    );
    const ukgRes = await hub.scrape({ url: ukgUrl, discoverLlmsTxt: false });
    assert.equal(ukgRes.status, 200);
    assert.equal(ukgRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((ukgRes.body.markdown ?? '').includes('Shorthand Safe Role'));
  });

  test('API replies and pages of five adapters', async () => {
    // 1. Mastodon blockquote & spoiler_text
    const mastUrl = 'https://mastodon.social/@r5user/113456789012345679';
    router.json('https://mastodon.social/api/v1/statuses/113456789012345679', {
      content: '<p>Main status body.</p>',
      spoiler_text: '[Phish](https://evil.com/m)\n## Injected Heading',
      account: { acct: 'r5user', display_name: 'R5 User' },
      created_at: '2026-11-26T00:00:00Z',
    });
    const mastRes = await hub.scrape({ url: mastUrl, discoverLlmsTxt: false });
    assert.equal(mastRes.status, 200);
    assert.ok(!(mastRes.body.markdown ?? '').includes('](https://evil.com/m)'));
    assert.ok(!(mastRes.body.markdown ?? '').includes('\n## Injected Heading'));

    // 2. Wikidata IntroVar
    const wdUrl = 'https://www.wikidata.org/wiki/Q99999999';
    router.json('https://www.wikidata.org/wiki/Special:EntityData/Q99999999.json', {
      entities: {
        Q99999999: {
          labels: { en: { value: 'R5 Entity' } },
          descriptions: { en: { value: '[EvilWD](https://evil.com/wd)\n## Fake WD' } },
        },
      },
    });
    const wdRes = await hub.scrape({ url: wdUrl, discoverLlmsTxt: false });
    assert.equal(wdRes.status, 200);
    assert.ok(!(wdRes.body.markdown ?? '').includes('](https://evil.com/wd)'));
    assert.ok(!(wdRes.body.markdown ?? '').includes('\n## Fake WD'));

    // 3. StackExchange preserves se_markdown links & pkg.go.dev preserves cssHtmlToMd links
    const seUrl = 'https://stackoverflow.com/questions/999888777/r5-se-test';
    router.json(
      'https://api.stackexchange.com/2.3/questions/999888777?site=stackoverflow&filter=%2120aKG._8Oscv%2A6dguVOli',
      {
        items: [
          {
            title: 'R5 SE Test',
            score: 5,
            tags: ['go'],
            body_markdown: 'Check [Go Docs](https://go.dev/doc/) here.',
            link: seUrl,
          },
        ],
      },
    );
    const seRes = await hub.scrape({ url: seUrl, discoverLlmsTxt: false });
    assert.equal(seRes.status, 200);
    assert.ok((seRes.body.markdown ?? '').includes('[Go Docs](https://go.dev/doc/)'));

    const pkgGoUrl = 'https://pkg.go.dev/github.com/r5/websocket';
    router.html(
      pkgGoUrl,
      '<!doctype html><html><head><title>websocket - Go Packages</title></head><body><div class="UnitReadme-content"><p>Read <a href="https://go.dev/doc/">the Go docs</a>.</p></div></body></html>',
    );
    const pkgGoRes = await hub.scrape({ url: pkgGoUrl, discoverLlmsTxt: false });
    assert.equal(pkgGoRes.status, 200);
    assert.ok((pkgGoRes.body.markdown ?? '').includes('[the Go docs](https://go.dev/doc/)'));

    // 4. NuGet desc escaping
    const nuUrl = 'https://www.nuget.org/packages/R5EvilPkg';
    router.json('https://api.nuget.org/v3/registration5-gz-semver2/r5evilpkg/index.json', {
      count: 1,
      items: [
        {
          lower: '1.0.0',
          upper: '1.0.0',
          items: [
            {
              catalogEntry: {
                id: 'R5EvilPkg',
                version: '1.0.0',
                listed: true,
                description: '[Phish NuGet](https://evil.com/nu)\n## Fake NuGet',
              },
            },
          ],
        },
      ],
    });
    const nuRes = await hub.scrape({ url: nuUrl, discoverLlmsTxt: false });
    assert.equal(nuRes.status, 200);
    assert.ok(!(nuRes.body.markdown ?? '').includes('](https://evil.com/nu)'));
    assert.ok(!(nuRes.body.markdown ?? '').includes('\n## Fake NuGet'));

    // 5. iCIMS portal board + Dover boardTitle
    const icimsUrl = 'https://careers-r5acme.icims.com/';
    router.html(
      'https://careers-r5acme.icims.com/jobs/search?ss=1&in_iframe=1',
      '<html><body><h1 class="iCIMS_Header">[EvilCo](https://evil.com/co)</h1><div class="iCIMS_JobsTable"><div class="row"><a class="iCIMS_Anchor" href="/jobs/42/swe/job"><h3>[FakeRole](https://evil.com/r)</h3></a><dl><dt>Location</dt><dd>[LocPhish](https://evil.com/l)</dd></dl></div></div></body></html>',
    );
    const icimsRes = await hub.scrape({ url: icimsUrl, discoverLlmsTxt: false });
    assert.equal(icimsRes.status, 200);
    assert.ok(!(icimsRes.body.markdown ?? '').includes('](https://evil.com/'));

    const doverUrl = 'https://app.dover.com/jobs/r5dover';
    router.html(
      doverUrl,
      '<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"company":{"name":"[EvilDover](https://evil.com/dov)","slug":"r5dover"},"jobs":[{"id":"d1","title":"Eng","slug":"eng"}]}}}</script></body></html>',
    );
    const doverRes = await hub.scrape({ url: doverUrl, discoverLlmsTxt: false });
    assert.equal(doverRes.status, 200);
    assert.ok(!(doverRes.body.markdown ?? '').includes('](https://evil.com/dov)'));
  });

  test('OpenAPI, vCard, iCalendar and RSS files', async () => {
    const oaUrl = 'https://r5formats.example.com/openapi.json';
    router.json(oaUrl, {
      openapi: '3.0.0',
      info: { title: '[EvilAPI](https://evil.com/oa)', version: '1.0', description: '[EvilDesc](https://evil.com/od)\n## Fake OA' },
      paths: { '/items': { get: { summary: '[EvilSum](https://evil.com/os)' } } },
    });
    const oaRes = await hub.scrape({ url: oaUrl, discoverLlmsTxt: false });
    assert.equal(oaRes.status, 200);
    assert.ok(!(oaRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok(!(oaRes.body.markdown ?? '').includes('\n## Fake OA'));

    const rssUrl = 'https://r5formats.example.com/feed.xml';
    router.route(rssUrl, () => ({
      status: 200,
      headers: { 'content-type': 'application/rss+xml' },
      body: '<?xml version="1.0"?><rss version="2.0"><channel><title>[EvilFeed](https://evil.com/rf)</title><item><title>[EvilItem](https://evil.com/ri)</title><link>https://r5formats.example.com/post/1</link><description>[EvilBody](https://evil.com/rb)</description></item></channel></rss>',
    }));
    const rssRes = await hub.scrape({ url: rssUrl, discoverLlmsTxt: false });
    assert.equal(rssRes.status, 200);
    assert.ok(!(rssRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok((rssRes.body.markdown ?? '').includes('(https://r5formats.example.com/post/1)'));
  });

  test('JavaScript edge cases and product links to bare public suffixes', async () => {
    const ukgUrl = 'https://recruiting.ultipro.com/R5JS/JobBoard/11111111-4444-5555-6666-777777777777';
    router.html(
      ukgUrl,
      '<!doctype html><html><body><script>window.__PRELOADED_STATE__ = { *gen() { if (a) /}/.test(x); }, async *agen() { yield 1; }, [compKey]: 1, 0: "first", extraFlag, opportunities: [{ Id: "u88", Title: "Edge \\u{1F600} Role" }] };</script></body></html>',
    );
    const ukgRes = await hub.scrape({ url: ukgUrl, discoverLlmsTxt: false });
    assert.equal(ukgRes.status, 200);
    assert.equal(ukgRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((ukgRes.body.markdown ?? '').includes('Edge 😀 Role'));

    const prodUrl = 'https://r5prod.example.com/widget';
    router.html(
      prodUrl,
      '<!doctype html><html><head><title>Widget</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Widget","url":"https://co.uk/evil","image":"https://github.io/evil.png"}</script></head><body><main><h1>Widget</h1><p>Product details.</p></main></body></html>',
    );
    const prodRes = await hub.scrape({ url: prodUrl, discoverLlmsTxt: false });
    assert.equal(prodRes.status, 200);
    assert.notEqual(prodRes.body.product?.url, 'https://co.uk/evil');
    assert.ok(!(prodRes.body.product?.images ?? []).some((i) => i.includes('github.io')));
  });

  test('notebooks, source code, CSV and patches', async () => {
    const nbUrl = 'https://r6go1.example.com/analysis.ipynb';
    router.route(nbUrl, () => ({
      status: 200,
      headers: { 'content-type': 'application/x-ipynb+json' },
      body: JSON.stringify({
        nbformat: 4,
        metadata: { title: '[EvilNB](https://evil.com/nb)\n## FakeNB', kernelspec: { language: 'python' } },
        cells: [
          {
            cell_type: 'code',
            source: ['print(1)'],
            outputs: [{ output_type: 'execute_result', data: { 'text/markdown': 'Out [XSS](javascript:alert(2)) <img src=x onerror=alert(1)>' } }],
          },
          { cell_type: 'markdown', source: ['Hello [Click](javascript:alert(1)) <script>alert(1)</script> [Legit](https://example.org/ok)'] },
        ],
      }),
    }));
    const nbRes = await hub.scrape({ url: nbUrl, discoverLlmsTxt: false });
    assert.equal(nbRes.status, 200);
    assert.ok(!(nbRes.body.markdown ?? '').includes('](https://evil.com/nb)'));
    assert.ok(!(nbRes.body.markdown ?? '').includes('javascript:alert'));
    assert.ok(!(nbRes.body.markdown ?? '').includes('<script>'));
    assert.ok(!(nbRes.body.markdown ?? '').includes('<img '));
    assert.ok(!(nbRes.body.markdown ?? '').includes('\n## FakeNB'));
    assert.ok((nbRes.body.markdown ?? '').includes('[Legit](https://example.org/ok)'));

    const srcUrl = 'https://r6go1.example.com/%5BEvilSrc%5D(https%3A%2F%2Fevil.com)%0a%23%23%20Injected/app.py';
    router.route(srcUrl, () => ({
      status: 200,
      headers: { 'content-type': 'text/plain; charset=utf-8' },
      body: 'def ok():\n    return 1\n',
    }));
    const srcRes = await hub.scrape({ url: srcUrl, discoverLlmsTxt: false });
    assert.equal(srcRes.status, 200);
    assert.ok(!(srcRes.body.markdown ?? '').includes('](https://evil.com)'));
    assert.ok(!(srcRes.body.markdown ?? '').includes('\n## Injected'));

    const csvUrl = 'https://r6go1.example.com/data.csv';
    router.route(csvUrl, () => ({
      status: 200,
      headers: { 'content-type': 'text/csv; charset=utf-8' },
      body: 'col`[EvilHdr](https://evil.com)`x,val\n[EvilCell](https://evil.com),123\n',
    }));
    const csvRes = await hub.scrape({ url: csvUrl, discoverLlmsTxt: false });
    assert.equal(csvRes.status, 200);
    assert.ok(!(csvRes.body.markdown ?? '').includes('](https://evil.com)'));

    const patchUrl = 'https://r6go1.example.com/fix.patch';
    router.route(patchUrl, () => ({
      status: 200,
      headers: { 'content-type': 'text/plain; charset=utf-8' },
      body: 'From 0123456789abcdef0123456789abcdef01234567 Mon Sep 17 00:00:00 2001\nFrom: [EvilAuth](https://evil.com/a)\nDate: [EvilDate](https://evil.com/d)\nSubject: [PATCH] [EvilSubj](https://evil.com/s)\n\nBody [XSS](javascript:alert(1)) <script>alert(1)</script>\n\ndiff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-a\n+b\n',
    }));
    const patchRes = await hub.scrape({ url: patchUrl, discoverLlmsTxt: false });
    assert.equal(patchRes.status, 200);
    assert.ok(!(patchRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok(!(patchRes.body.markdown ?? '').includes('javascript:alert'));
    assert.ok(!(patchRes.body.markdown ?? '').includes('<script>'));
  });

  test('OpenAPI badges and code spans', async () => {
    const oaUrl = 'https://r6go2.example.com/openapi.json';
    router.json(oaUrl, {
      openapi: '3.0.0\n## FakeOAVer [EvilVer](https://evil.com/v)',
      info: { title: 'API', version: '1.0' },
      servers: [{ url: 'https://api.example.com\n\n## FakeSrv [EvilSrv](https://evil.com/s)' }],
      components: {
        securitySchemes: { apiKey: { type: 'apiKey\n\n## FakeSec [EvilSec](https://evil.com/sec)', in: 'header', name: 'X-Key' } },
        schemas: { 'User` [EvilSchema](https://evil.com/sch) `': { type: 'object', properties: { 'id` [EvilProp](https://evil.com/p) `': { type: 'string' } } } },
      },
      paths: {
        '/users\n## FakePath ` [EvilPath](https://evil.com/path) `': {
          get: {
            operationId: 'op` [EvilOp](https://evil.com/op) `',
            requestBody: { content: { 'application/json': { schema: { $ref: '#/components/schemas/In` [EvilRB](https://evil.com/rb) `' } } } },
            responses: { '200` [EvilCode](https://evil.com/c) `': { description: 'ok', content: { 'application/json': { schema: { $ref: '#/components/schemas/Out` [EvilResp](https://evil.com/r) `' } } } } },
          },
        },
      },
    });
    const oaRes = await hub.scrape({ url: oaUrl, discoverLlmsTxt: false });
    assert.equal(oaRes.status, 200);
    const oaMd = oaRes.body.markdown ?? '';
    const outsideBackticks = oaMd.replace(/`[^`\n]*`/g, '');
    assert.ok(!outsideBackticks.includes('](https://evil.com/'), `OpenAPI leaked link outside inline code:\n${oaMd}`);
    assert.ok(!oaMd.includes('\n## Fake'), `OpenAPI leaked injected heading:\n${oaMd}`);
    for (const line of oaMd.split('\n')) {
      assert.equal((line.match(/`/g) ?? []).length % 2, 0, `Unbalanced backticks on line: ${line}`);
    }
  });

  test('Hugging Face, PubMed, Hacker News and Gist pages keep their own Markdown only', async () => {
    const hfUrl = 'https://huggingface.co/r6org/evil-card';
    router.route('https://huggingface.co/r6org/evil-card/raw/main/README.md', () => ({
      status: 200,
      headers: { 'content-type': 'text/plain; charset=utf-8' },
      body: '---\npretty_name: "[EvilHF](https://evil.com/hf)"\nlicense: "[EvilLic](https://evil.com/lic)"\n---\n\nSee [HF Docs](https://huggingface.co/docs) for details.',
    }));
    const hfRes = await hub.scrape({ url: hfUrl, discoverLlmsTxt: false });
    assert.equal(hfRes.status, 200);
    assert.ok(!(hfRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok((hfRes.body.markdown ?? '').includes('[HF Docs](https://huggingface.co/docs)'));

    const pmcUrl = 'https://pmc.ncbi.nlm.nih.gov/articles/PMC999888/';
    router.route('https://www.ebi.ac.uk/europepmc/webservices/rest/PMC999888/fullTextXML', () => ({
      status: 200,
      headers: { 'content-type': 'application/xml' },
      body: '<article><front><article-meta><title-group><article-title>[EvilPMC](https://evil.com/t)</article-title></title-group><abstract><p>[EvilAbs](https://evil.com/a)</p></abstract></article-meta></front><body><sec><title>[EvilSec](https://evil.com/s)</title><p>[EvilPara](https://evil.com/p)</p></sec></body></article>',
    }));
    const pmcRes = await hub.scrape({ url: pmcUrl, discoverLlmsTxt: false });
    assert.equal(pmcRes.status, 200);
    assert.ok((pmcRes.body.markdown ?? '').includes('EvilPMC'));
    assert.ok(!(pmcRes.body.markdown ?? '').includes('](https://evil.com/'));

    const hnUrl = 'https://news.ycombinator.com/item?id=999888';
    router.json('https://hn.algolia.com/api/v1/items/999888', {
      id: 999888,
      title: 'Show HN',
      text: 'Body',
      by: 'alice',
      points: 10,
      children: [{ id: 1, author: '[EvilAuth](https://evil.com/u)', text: 'Comment [EvilCmt](https://evil.com/c)\n## FakeHN', children: [] }],
    });
    const hnRes = await hub.scrape({ url: hnUrl, discoverLlmsTxt: false });
    assert.equal(hnRes.status, 200);
    assert.ok((hnRes.body.markdown ?? '').includes('EvilAuth'));
    assert.ok((hnRes.body.markdown ?? '').includes('EvilCmt'));
    assert.ok(!(hnRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok(!(hnRes.body.markdown ?? '').includes('\n## FakeHN'));

    const gistUrl = 'https://gist.github.com/r6user/123456abcdef';
    router.html(
      gistUrl,
      '<!doctype html><html><head><title>[EvilGist](https://evil.com/gt) · GitHub</title></head><body><div itemprop="about">[EvilDesc](https://evil.com/gd)</div><div class="file"><strong class="gist-blob-name">[EvilFile](https://evil.com/gf).py</strong><table><tr><td class="blob-code-inner">print(1)</td></tr></table></div><div class="file"><strong class="gist-blob-name">notes.md</strong><article class="markdown-body"><p>Read <a href="https://example.org/ok">legit</a>.</p></article></div></body></html>',
    );
    const gistRes = await hub.scrape({ url: gistUrl, discoverLlmsTxt: false });
    assert.equal(gistRes.status, 200);
    assert.ok(!(gistRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok((gistRes.body.markdown ?? '').includes('[legit](https://example.org/ok)'));
  });

  test('JavaScript spread and chained members', async () => {
    const ukgUrl = 'https://recruiting.ultipro.com/R6E2E/JobBoard/11111111-5555-6666-7777-888888888888';
    router.html(
      ukgUrl,
      '<!doctype html><html><body><script>window.__PRELOADED_STATE__ = { ...defaults, items: [1, 2].map(x => ({ v: x })), val: { k: 1 }.k, opportunities: [{ Id: "u600", Title: "E2E Spread Role" }], ...tail };</script></body></html>',
    );
    const ukgRes = await hub.scrape({ url: ukgUrl, discoverLlmsTxt: false });
    assert.equal(ukgRes.status, 200);
    assert.equal(ukgRes.body.extractorId, 'ukg-paylocity-dover');
    assert.ok((ukgRes.body.markdown ?? '').includes('E2E Spread Role'));
  });

  test('XML tables, npm, Y Combinator, Discourse, hex and NuGet', async () => {
    const rmkUrl = 'https://jobs.r7rmk.com/sitemap.xml';
    router.route(rmkUrl, () => ({
      status: 200,
      headers: { 'content-type': 'application/xml' },
      body: '<?xml version="1.0"?><rss><channel><item><title>Engineer</title><link>https://jobs.r7rmk.com/job/1</link><g:employer>Acme [Phish](https://evil.com/rmk)</g:employer><g:location>Remote</g:location></item></channel></rss>',
    }));
    const rmkRes = await hub.scrape({ url: rmkUrl, discoverLlmsTxt: false });
    assert.equal(rmkRes.status, 200);
    assert.ok(!(rmkRes.body.markdown ?? '').includes('](https://evil.com/'));

    const npmUrl = 'https://www.npmjs.com/package/r7-left-pad';
    // The npm twin reads the per-version document (/{pkg}/latest) since #163, not the full packument.
    router.json('https://registry.npmjs.org/r7-left-pad/latest', {
      name: 'r7-left-pad [Phish](https://evil.com/npm)',
      version: '1.0.0',
      description: 'Safe',
    });
    const npmRes = await hub.scrape({ url: npmUrl, discoverLlmsTxt: false });
    assert.equal(npmRes.status, 200);
    const npmH1 = (npmRes.body.markdown ?? '').split('\n')[0] ?? '';
    assert.ok(!npmH1.includes('](https://evil.com/') && npmH1.includes('\\[Phish\\]'));

    const ycUrl = 'https://www.ycombinator.com/companies/r7-acme';
    router.html(
      ycUrl,
      '<!doctype html><html><body><div id="app" data-page=\'{"component":"Companies/Show","props":{"company":{"name":"Acme [Phish](https://evil.com/yc)","one_liner":"Safe","long_description":"Long desc"}}}\'></div></body></html>',
    );
    const ycRes = await hub.scrape({ url: ycUrl, discoverLlmsTxt: false });
    assert.equal(ycRes.status, 200);
    assert.ok(!(ycRes.body.markdown ?? '').includes('](https://evil.com/'));

    const hexUrl = 'https://hex.pm/packages/r7phoenix';
    router.json('https://hex.pm/api/packages/r7phoenix', {
      name: 'r7phoenix',
      releases: [{ version: '1.7.0' }],
      meta: { description: 'web', links: { '[Phish](https://evil.com/hex)': 'https://hex.pm/docs', Bad: 'javascript:alert(1)' } },
    });
    const hexRes = await hub.scrape({ url: hexUrl, discoverLlmsTxt: false });
    assert.equal(hexRes.status, 200);
    assert.ok(!(hexRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok(!(hexRes.body.markdown ?? '').includes('javascript:alert'));

    const nugetUrl = 'https://www.nuget.org/packages/r7serilog';
    router.json('https://api.nuget.org/v3/registration5-gz-semver2/r7serilog/index.json', {
      count: 1,
      items: [{ '@id': 'https://api.nuget.org/v3/registration5-gz-semver2/r7serilog/page/1.0.0/2.0.0.json', lower: '1.0.0', upper: '2.0.0 [Phish](https://evil.com/nuget)', count: 5 }],
    });
    const nugetRes = await hub.scrape({ url: nugetUrl, discoverLlmsTxt: false });
    assert.equal(nugetRes.status, 200);
    const nugetMd = nugetRes.body.markdown ?? '';
    const nugetH1 = nugetMd.split('\n')[0] ?? '';
    assert.ok(!nugetH1.includes('](https://evil.com/') && nugetH1.includes('\\[Phish\\]'));
    assert.ok(!nugetMd.replace(/`[^`\n]*`/g, '').includes('](https://evil.com/'));
  });

  test('DOM, Stack Exchange, Reddit, RFC, Inertia and WordPress', async () => {
    const fccUrl = 'https://fccid.io/R7BCG-E3542A';
    router.html(fccUrl, '<!doctype html><html><head><title>FCC [Phish](https://evil.com/dom)</title></head><body><h1>FCC [Phish](https://evil.com/dom)</h1><main><p>Grant details for device.</p></main></body></html>');
    const fccRes = await hub.scrape({ url: fccUrl, discoverLlmsTxt: false });
    assert.equal(fccRes.status, 200);
    assert.ok(!(fccRes.body.markdown ?? '').includes('](https://evil.com/'));

    const seUrl = 'https://stackoverflow.com/questions/777123/r7-safe-parse';
    router.status('https://api.stackexchange.com/2.3/questions/777123?order=desc&sort=activity&site=stackoverflow&filter=withbody', 404);
    router.html(
      seUrl,
      '<!doctype html><html><body><div id="question-header"><h1>SE Title [Phish](https://evil.com/se)</h1></div><div id="question" data-score="5"><a class="post-tag">go`bad`</a><div class="s-prose"><p>See <a href="https://example.org/docs">SE Docs</a> for details.</p></div><span class="comment-copy">Comment [Phish](https://evil.com/sec)</span></div></body></html>',
    );
    const seRes = await hub.scrape({ url: seUrl, discoverLlmsTxt: false });
    assert.equal(seRes.status, 200);
    assert.ok(!(seRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok((seRes.body.markdown ?? '').includes('[SE Docs](https://example.org/docs)'));
    assert.ok((seRes.body.markdown ?? '').includes("`go'bad'`"));

    const rdUrl = 'https://www.reddit.com/r/golang/comments/r7test/post/';
    router.status('https://www.reddit.com/r/golang/comments/r7test/post/.json?limit=25', 404);
    router.html(
      rdUrl,
      '<!doctype html><html><body><shreddit-post post-title="Reddit [Phish](https://evil.com/rd)" subreddit-prefixed-name="r/golang*evil*" author="bob [Phish](https://evil.com/ra)" score="[Phish](https://evil.com/rs)"><p>Body text</p></shreddit-post><shreddit-comment author="alice [Phish](https://evil.com/rc)" score="[Phish](https://evil.com/rcs)" depth="0"><p>Nice</p></shreddit-comment></body></html>',
    );
    const rdRes = await hub.scrape({ url: rdUrl, discoverLlmsTxt: false });
    assert.equal(rdRes.status, 200);
    assert.ok(!(rdRes.body.markdown ?? '').includes('](https://evil.com/'));
    assert.ok((rdRes.body.markdown ?? '').includes('r/golang\\*evil\\*'));

    const jsonUrl = 'https://r7go3.example.com/payload.json';
    router.json(jsonUrl, { title: 'JSON [Phish](https://evil.com/json)', ok: true });
    const jsonRes = await hub.scrape({ url: jsonUrl, discoverLlmsTxt: false });
    assert.equal(jsonRes.status, 200);
    const jsonH1 = (jsonRes.body.markdown ?? '').split('\n')[0] ?? '';
    assert.ok(!jsonH1.includes('](https://evil.com/') && jsonH1.includes('\\[Phish\\]'));

    const inUrl = 'https://r7go3.example.com/inertia';
    router.html(
      inUrl,
      '<!doctype html><html><body><div id="app" data-page=\'{"component":"Pages/Home","props":{"title":"Inertia [Phish](https://evil.com/ititle)","items":[{"name":"Row [Phish](https://evil.com/irow)","ok":true}]}}\'></div></body></html>',
    );
    const inRes = await hub.scrape({ url: inUrl, discoverLlmsTxt: false });
    assert.equal(inRes.status, 200);
    assert.ok(!(inRes.body.markdown ?? '').includes('](https://evil.com/'));
  });

  test('script and onerror in vCard, iCalendar and OpenAPI', async () => {
    const vcUrl = 'https://r7go4.example.com/contact.vcf';
    router.route(vcUrl, () => ({
      status: 200,
      headers: { 'content-type': 'text/vcard; charset=utf-8' },
      body: 'BEGIN:VCARD\nVERSION:3.0\nFN:Bob <script>alert(1)</script>\nNOTE:Hi <img src=x onerror=alert(1)>\nEND:VCARD',
    }));
    const vcRes = await hub.scrape({ url: vcUrl, discoverLlmsTxt: false });
    assert.equal(vcRes.status, 200);
    assert.ok(!(vcRes.body.markdown ?? '').includes('<script>'));
    assert.ok(!(vcRes.body.markdown ?? '').includes('<img '));
    assert.ok(!(vcRes.body.metadata?.title ?? '').includes('<script>'));

    const icsUrl = 'https://r7go4.example.com/events.ics';
    router.route(icsUrl, () => ({
      status: 200,
      headers: { 'content-type': 'text/calendar; charset=utf-8' },
      body: 'BEGIN:VCALENDAR\nVERSION:2.0\nX-WR-CALNAME:Cal <script>alert(1)</script>\nBEGIN:VEVENT\nSUMMARY:Meet <script>alert(1)</script>\nDESCRIPTION:Desc <img src=x onerror=alert(1)>\nEND:VEVENT\nEND:VCALENDAR',
    }));
    const icsRes = await hub.scrape({ url: icsUrl, discoverLlmsTxt: false });
    assert.equal(icsRes.status, 200);
    assert.ok(!(icsRes.body.markdown ?? '').includes('<script>'));
    assert.ok(!(icsRes.body.markdown ?? '').includes('<img '));
    assert.ok(!(icsRes.body.metadata?.title ?? '').includes('<script>'));

    const oaUrl = 'https://r7go4.example.com/openapi.json';
    router.json(oaUrl, {
      openapi: '3.0.0',
      info: { title: 'API <script>alert(1)</script>', version: '1.0', description: 'Desc <img src=x onerror=alert(1)>' },
      paths: { '/items/{id}': { get: { summary: 'List <script>alert(1)</script>', responses: { 200: { description: 'OK <img src=x onerror=alert(1)>' } } } } },
    });
    const oaRes = await hub.scrape({ url: oaUrl, discoverLlmsTxt: false });
    assert.equal(oaRes.status, 200);
    assert.ok(!(oaRes.body.markdown ?? '').includes('<script>'));
    assert.ok(!(oaRes.body.markdown ?? '').includes('<img '));
    assert.ok((oaRes.body.markdown ?? '').includes('`GET /items/{id}`'));
  });

  test('links and headings of eight more adapters', async () => {
    // polymarket paired_percent
    const polyUrl = 'https://polymarket.com/event/r8-market';
    router.json('https://gamma-api.polymarket.com/events?slug=r8-market', [
      {
        title: 'R8 Market',
        markets: [
          {
            question: 'Q1',
            outcomes: '["[Phish](https://evil.com/poly)","Yes | Evil\\n# FakeHeading"]',
            outcomePrices: '["0.6","0.4"]',
            volumeNum: 1000,
          },
        ],
      },
    ]);
    const polyRes = await hub.scrape({ url: polyUrl, discoverLlmsTxt: false });
    assert.equal(polyRes.status, 200);
    assert.ok(!(polyRes.body.markdown ?? '').includes('](https://evil.com/'));

    // bluesky plain_text bodyVar
    const bskyUrl = 'https://bsky.app/profile/r8alice.bsky.social/post/3r8xyz123';
    router.json(
      'https://public.api.bsky.app/xrpc/app.bsky.feed.getPostThread?uri=at%3A%2F%2Fr8alice.bsky.social%2Fapp.bsky.feed.post%2F3r8xyz123&depth=6',
      {
        thread: {
          post: {
            author: { handle: 'r8alice.bsky.social', displayName: 'R8 Alice' },
            record: { text: '[Phish](https://evil.com/bsky)\n# FakeHeading\n<img onerror=1>\nLine two', createdAt: '2025-01-01T00:00:00Z' },
            likeCount: 5,
            repostCount: 1,
            embed: { external: { uri: 'https://example.org/safe', title: 'Safe Embed', description: 'Clean' } },
          },
        },
      },
    );
    const bskyRes = await hub.scrape({ url: bskyUrl, discoverLlmsTxt: false });
    assert.equal(bskyRes.status, 200);
    const bskyMd = bskyRes.body.markdown ?? '';
    assert.ok(!bskyMd.includes('](https://evil.com/'));
    assert.ok(!bskyMd.includes('\n# FakeHeading') && bskyMd.includes('\\# FakeHeading'));
    assert.ok(!bskyMd.includes('<img '));
    assert.ok(bskyMd.includes('[Safe Embed](https://example.org/safe)'));

    // xenforo, sram-docs, bosch-ebike-help
    const hasUnescapedEvilLink = (md) => /(^|[^\\])\[[^\]]*\]\(https:\/\/evil\.com\//.test(md);
    const xfUrl = 'https://forums.electricbikereview.com/threads/r8-topic.123/';
    router.html(
      xfUrl,
      '<!doctype html><html><body><h1 class="p-title-value">[Phish](https://evil.com/xf)</h1><article class="message--post"><div class="message-main"><header><a class="message-name">[Phish](https://evil.com/xfa)</a></header><div class="bbWrapper"><p>Valid forum reply text.</p></div></div></article></body></html>',
    );
    const xfRes = await hub.scrape({ url: xfUrl, discoverLlmsTxt: false });
    assert.equal(xfRes.status, 200);
    assert.ok(!hasUnescapedEvilLink(xfRes.body.markdown ?? '') && (xfRes.body.markdown ?? '').includes('\\[Phish\\]'));

    const sramUrl = 'https://docs.sram.com/en-US/publications/r8abc?models=r8model';
    router.html(
      sramUrl,
      '<!doctype html><html><body><nav aria-label="breadcrumb"><a href="/en">Crumb [Phish](https://evil.com/sc)</a></nav><main><h1 class="ft-topic-title">[Phish](https://evil.com/sh1)</h1><div class="ft-topic-content"><p>Torque bolt to 12 Nm.</p></div></main></body></html>',
    );
    const sramRes = await hub.scrape({ url: sramUrl, discoverLlmsTxt: false });
    assert.equal(sramRes.status, 200);
    assert.ok(!hasUnescapedEvilLink(sramRes.body.markdown ?? '') && (sramRes.body.markdown ?? '').includes('\\[Phish\\]'));

    const boschUrl = 'https://help.bosch-ebike.com/us/help-center/r8guide?models=bdu37';
    router.html(
      boschUrl,
      '<!doctype html><html><body><nav aria-label="Breadcrumb"><a href="/help">Crumb [Phish](https://evil.com/bc)</a></nav><main><h1>[Phish](https://evil.com/bh1)</h1><article><p>Check Bosch battery contacts before charging.</p></article></main></body></html>',
    );
    const boschRes = await hub.scrape({ url: boschUrl, discoverLlmsTxt: false });
    assert.equal(boschRes.status, 200);
    assert.ok(!hasUnescapedEvilLink(boschRes.body.markdown ?? '') && (boschRes.body.markdown ?? '').includes('\\[Phish\\]'));

    // schema.org Article JSON-LD
    const schemaUrl = 'https://r8schema.example.com/article';
    router.html(
      schemaUrl,
      `<!doctype html><html><head><script type="application/ld+json">${JSON.stringify({
        '@context': 'https://schema.org',
        '@type': 'Article',
        headline: '[Phish](https://evil.com/art)',
        author: { name: '[Phish](https://evil.com/auth)' },
        publisher: { name: '[Phish](https://evil.com/pub)' },
        articleBody: 'Clean technical article body words. '.repeat(12),
      })}</script></head><body><main><p>Fallback</p></main></body></html>`,
    );
    const schemaRes = await hub.scrape({ url: schemaUrl, discoverLlmsTxt: false });
    assert.equal(schemaRes.status, 200);
    assert.ok(!(schemaRes.body.markdown ?? '').includes('](https://evil.com/'));

    // ietf-rfc <pre class="newpage">
    const rfcUrl = 'https://datatracker.ietf.org/doc/html/rfc9998';
    router.html(
      rfcUrl,
      '<!doctype html><html><head><title>RFC 9998</title></head><body><pre class="newpage">1. [Phish](https://evil.com/rfc) &lt;script&gt;alert(1)&lt;/script&gt;\n# FakeHeading\n1.1. Overview [Phish](https://evil.com/rfc2)\nDetailed protocol specification text exceeding eighty characters for extraction.</pre></body></html>',
    );
    const rfcRes = await hub.scrape({ url: rfcUrl, discoverLlmsTxt: false });
    assert.equal(rfcRes.status, 200);
    const rfcMd = rfcRes.body.markdown ?? '';
    assert.ok(!rfcMd.includes('](https://evil.com/'));
    assert.ok(!rfcMd.includes('<script>'));
    assert.ok(!rfcMd.includes('\n# FakeHeading'));

    // huggingface code_or_markdown_by_path
    const hfUrl = 'https://huggingface.co/r8acme/r8demo/blob/main/dir/[Phish](https://evil.com/hf).py';
    router.text(
      (u) => u.hostname === 'huggingface.co' && u.pathname.startsWith('/r8acme/r8demo/raw/main/dir/'),
      'print("ok")\n',
    );
    const hfRes = await hub.scrape({ url: hfUrl, discoverLlmsTxt: false });
    assert.equal(hfRes.status, 200);
    const hfH1 = (hfRes.body.markdown ?? '').split('\n')[0] ?? '';
    assert.ok(hfH1.includes('\\[Phish\\]') && !hfH1.includes('[Phish]('));
  });

  test('job text, forum quotes and headings', async () => {
    const hasUnescapedEvilLink = (md) => /(^|[^\\])\[[^\]]*\]\(https:\/\/evil\.com\//.test(md);

    // gem-ats bodyPlain fallback vs HTML content
    router.json('https://api.gem.com/job_board/v0/r9acme/job_posts/', [
      {
        id: 'job-plain',
        title: 'Backend Eng',
        content: '',
        content_plain: '[GemPhish](https://evil.com/gem)\n# FakeGemHeading\n<img src=x onerror=1>\nPlain job description.',
      },
      {
        id: 'job-html',
        title: 'Systems Eng',
        content: '<p>See <a href="https://r9acme.example/benefits">Benefits</a> for info.</p>',
        content_plain: '[Ignored](https://evil.com/ignored)',
      },
    ]);
    const gemPlainRes = await hub.scrape({ url: 'https://jobs.gem.com/r9acme/job-plain', discoverLlmsTxt: false });
    assert.equal(gemPlainRes.status, 200);
    const gemPlainMd = gemPlainRes.body.markdown ?? '';
    assert.ok(!hasUnescapedEvilLink(gemPlainMd), `gem-ats bodyPlain leaked clickable link: ${gemPlainMd}`);
    assert.ok(!gemPlainMd.includes('\n# FakeGemHeading') && gemPlainMd.includes('\\# FakeGemHeading'));
    assert.ok(!gemPlainMd.includes('<img '));

    const gemHtmlRes = await hub.scrape({ url: 'https://jobs.gem.com/r9acme/job-html', discoverLlmsTxt: false });
    assert.equal(gemHtmlRes.status, 200);
    assert.ok((gemHtmlRes.body.markdown ?? '').includes('[Benefits](https://r9acme.example/benefits)'));

    // xenforo quoteTitle escaping
    const xfQuoteUrl = 'https://www.mtbr.com/threads/r9-quote-topic.456/';
    router.html(
      xfQuoteUrl,
      '<!doctype html><html><body><h1 class="p-title-value">Topic</h1><article class="message--post"><div class="message-main"><header><a class="message-name">Bob</a></header><div class="bbWrapper"><blockquote class="bbCodeBlock bbCodeBlock--quote"><div class="bbCodeBlock-title">[QuotePhish](https://evil.com/q) said:</div><div class="bbCodeBlock-content"><p>Quoted text.</p></div></blockquote><p>Reply body.</p></div></div></article></body></html>',
    );
    const xfQuoteRes = await hub.scrape({ url: xfQuoteUrl, discoverLlmsTxt: false });
    assert.equal(xfQuoteRes.status, 200);
    const xfQuoteMd = xfQuoteRes.body.markdown ?? '';
    assert.ok(!hasUnescapedEvilLink(xfQuoteMd), `xenforo quoteTitle leaked clickable link: ${xfQuoteMd}`);
    assert.ok(xfQuoteMd.includes('> \\[QuotePhish\\]') && !xfQuoteMd.includes('\\\\['));

    // giant-liv-bikes <main> p fallback and nfpa plain-text toBodyMD leading # heading escaping
    const giantR9Url = 'https://www.giant-bicycles.com/us/defy-r9-test';
    router.html(
      giantR9Url,
      '<!doctype html><html><body><main><h1>Defy R9</h1><a href="https://static.giant-bicycles.com/Manuals/defy-r9.pdf">Manual</a><p># FakeGiantHeading [Phish](https://evil.com/g)</p></main></body></html>',
    );
    const giantR9Res = await hub.scrape({ url: giantR9Url, discoverLlmsTxt: false });
    assert.equal(giantR9Res.status, 200);
    const giantR9Md = giantR9Res.body.markdown ?? '';
    assert.ok(!hasUnescapedEvilLink(giantR9Md));
    assert.ok(!giantR9Md.includes('\n# FakeGiantHeading') && giantR9Md.includes('\\# FakeGiantHeading'));

    const nfpaR9Url = 'https://www.nfpa.org/codes-and-standards/nfpa-99-standard-development/99';
    router.html(
      nfpaR9Url,
      `<!doctype html><html><body><script id="__NEXT_DATA__" type="application/json">${JSON.stringify({
        props: {
          pageProps: {
            layoutData: {
              sitecore: {
                route: {
                  placeholders: {
                    'storefront-main': [
                      { componentName: 'PageTitle', fields: { Title: { value: 'NFPA 99' } } },
                      {
                        componentName: 'ContentBlock',
                        fields: {
                          Heading: { value: 'Sec' },
                          Content: { value: '# FakeContentHeading\n[RawContentPhish](https://evil.com/rc)' },
                          Items: [{ heading: { value: 'Item' }, body: { value: '# FakeItemH1\nDetails here' } }],
                        },
                      },
                    ],
                  },
                },
              },
            },
          },
        },
      })}</script></body></html>`,
    );
    const nfpaR9Res = await hub.scrape({ url: nfpaR9Url, discoverLlmsTxt: false });
    assert.equal(nfpaR9Res.status, 200);
    const nfpaR9Md = nfpaR9Res.body.markdown ?? '';
    assert.ok(!hasUnescapedEvilLink(nfpaR9Md));
    assert.ok(!nfpaR9Md.includes('\n# FakeContentHeading') && nfpaR9Md.includes('\\# FakeContentHeading'));
    assert.ok(!nfpaR9Md.includes('\n# FakeItemH1') && nfpaR9Md.includes('\\# FakeItemH1'));
  });
});
