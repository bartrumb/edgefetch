import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterPolicyById } from '../src/adapter-policy';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { applyPostFetchSiteExtractor, resolveSiteExtractorTwin } from '../src/extractors/registry';
import { executeScrapeCall, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2B_HELP_CENTER_IDS = [
  'freshdesk-portal',
  'intercom-help',
  'helpscout-docs',
  'kb-platform-pack',
  'servicenow-kb',
  'salesforce-knowledge',
  'confluence-public',
  'notion-public-site',
];

const noopHtmlToMd = () => ({ markdown: '', links: [] });

test('Wave 2B M2B-1: All 8 help-center adapter IDs registered in manifests and telemetry allowlists, and Rule 7 allowlists untouched', () => {
  const registered = new Map(DECLARATIVE_SITE_ADAPTERS.map((a) => [a.id, a]));
  const telemetrySrc = readFileSync(resolve('..', 'telemetry', 'src', 'index.ts'), 'utf8');
  for (const id of WAVE2B_HELP_CENTER_IDS) {
    const adapter = registered.get(id);
    assert.ok(adapter, `Missing Wave 2B M2B-1 manifest: ${id}`);
    assert.equal(adapter.universalEngine, true, `Expected universalEngine: true on ${id}`);
    assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing KNOWN_TELEMETRY_ADAPTER_IDS entry: ${id}`);
    assert.ok(telemetrySrc.includes(`'${id}'`), `Missing telemetry/src/index.ts entry: ${id}`);
  }

  // PSL & Rule 7 checks: notion-public-site must NOT claim *.notion.site in domains
  const notionAdapter = registered.get('notion-public-site')!;
  assert.equal(notionAdapter.domains.some((d) => d.includes('notion.site')), false);
  assert.ok(notionAdapter.domains.includes('www.notion.so'));

  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  assert.ok(compileSrc.includes('VALID_CATALOG_PLATFORMS = new Set([\'shopify\', \'woocommerce\'])'));
  for (const forbiddenWildcard of ['*.freshdesk.com', '*.intercom.help', '*.helpscoutdocs.com', '*.service-now.com', '*.force.com', '*.atlassian.net', '*.notion.site']) {
    assert.equal(compileSrc.includes(`'${forbiddenWildcard}'`), false, `Rule 7 violation: ${forbiddenWildcard} must not be added`);
  }

  // Crawl-delay / politeness policy checks
  assert.equal(resolveAdapterPolicyById('intercom-help').minIntervalMs, 1000);
  assert.equal(resolveAdapterPolicyById('confluence-public').minIntervalMs, 1000);
});

test('Wave 2B M2B-1: #43-#46 HTML extraction, 25-record cap, and negative/login rejection', async () => {
  resetIsolateBudgetForTests();

  // #43 freshdesk-portal fixture + 25-record folder cap
  const fdFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'freshdesk-portal.json'), 'utf8'));
  const fdRes = await executeScrapeCall({
    payload: { url: fdFx.inputUrl, formats: ['markdown'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'fd', url: fdFx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fdFx.mockPayload }],
      }),
    }),
  });
  assert.equal(fdRes.status, 200);
  assert.equal(fdRes.body.extractorId, 'freshdesk-portal');
  assert.ok(String(fdRes.body.markdown).includes('auto-forwarding in Gmail settings'));
  assert.equal(String(fdRes.body.markdown).includes('Enterprise Plan Only'), false);

  const folderItems = Array.from({ length: 30 }, (_, i) => `<li><a href="/support/solutions/articles/${2000 + i}-item">Guide ${i + 1}</a></li>`).join('');
  const fdFolderRes = await executeScrapeCall({
    payload: { url: 'https://support.freshdesk.com/support/solutions/folders/275395', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'fdf',
            url: 'https://support.freshdesk.com/support/solutions/folders/275395',
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: `<!doctype html><html><head><title>Folder</title></head><body><p class="page-title">Email Folder</p><ul class="folder-items">${folderItems}</ul></body></html>`,
          },
        ],
      }),
    }),
  });
  assert.equal(fdFolderRes.status, 200);
  assert.equal(fdFolderRes.body.extractorId, 'freshdesk-portal');
  assert.equal((fdFolderRes.body.records as unknown[]).length, 25);
  assert.equal(fdFolderRes.body.total, 30);
  assert.equal(fdFolderRes.body.returned, 25);
  assert.equal(fdFolderRes.body.truncated, true);

  // #44 intercom-help + #45 helpscout-docs + #46 kb-platform-pack (Document360, Helpjuice, KnowledgeOwl)
  for (const slug of ['intercom-help', 'helpscout-docs', 'kb-platform-pack']) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8'));
    const res = await executeScrapeCall({
      payload: { url: fx.inputUrl, formats: ['markdown'], discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: slug, url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
        }),
      }),
    });
    assert.equal(res.status, 200, `Expected 200 for ${slug}`);
    assert.equal(res.body.extractorId, slug);
    for (const needle of fx.expectMarkdownIncludes as string[]) {
      assert.ok(String(res.body.markdown).includes(needle), `${slug} missing ${needle}`);
    }
  }

  // Helpjuice hidden h1.intro ignored + /users/sign_in login wall rejected
  const hjRes = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>Helpjuice</title></head><body><h1 class="intro center">Modal Heading</h1><h1 class="article-title">Custom CSS Guide</h1><div class="helpjuice-article-body-content"><p>Customize your theme styles.</p></div></body></html>',
    'https://help.helpjuice.com/customization/custom-css',
    '',
    noopHtmlToMd,
  );
  assert.equal(hjRes?.extractorId, 'kb-platform-pack');
  assert.equal(hjRes?.title, 'Custom CSS Guide');

  const hjLogin = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>Helpjuice Login</title><meta name="robots" content="noindex"></head><body><h1>Welcome Back!</h1><form action="/users/sign_in"></form></body></html>',
    'https://helpjuice.com/users/sign_in',
    '',
    noopHtmlToMd,
  );
  assert.equal(hjLogin, null);
});

test('Wave 2B M2B-1: #47 ServiceNow & #48 Salesforce Knowledge extraction and soft-404 / Aura error / login rejection', async () => {
  resetIsolateBudgetForTests();

  for (const slug of ['servicenow-kb', 'salesforce-knowledge']) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8'));
    const res = await executeScrapeCall({
      payload: { url: fx.inputUrl, formats: ['markdown'], discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: slug, url: fx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: fx.mockPayload }],
        }),
      }),
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.extractorId, slug);
    for (const needle of fx.expectMarkdownIncludes as string[]) {
      assert.ok(String(res.body.markdown).includes(needle), `${slug} missing ${needle}`);
    }
  }

  // ServiceNow KB999999999 soft-404 rejected
  const snSoft404 = applyPostFetchSiteExtractor(
    '<!doctype html><html ng-app="sn.$sp"><head><title>Knowledge Article View - Now Support Portal</title></head><body><div>Loading...</div></body></html>',
    'https://support.servicenow.com/kb?id=kb_article_view&sysparm_article=KB999999999',
    '',
    noopHtmlToMd,
  );
  assert.notEqual(snSoft404?.extractorId, 'servicenow-kb');

  // Salesforce unhydrated Aura error shell & /s/login?ec=302 rejected
  const sfAuraErr = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>Salesforce Help</title><script type="application/ld+json">{"@type":"WebSite","name":"Salesforce Help"}</script></head><body><script>/* markup://siteforce:communityApp */</script><div>Salesforce Help Loading × Sorry to interrupt CSS Error Refresh</div></body></html>',
    'https://help.salesforce.com/s/articleView?id=000391748&type=1',
    '',
    noopHtmlToMd,
  );
  assert.notEqual(sfAuraErr?.extractorId, 'salesforce-knowledge');

  const sfLogin = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>Login</title></head><body><script>window.location="https://help.salesforce.com/s/login?ec=302";</script></body></html>',
    'https://help.salesforce.com/s/login?ec=302&inst=hi',
    '',
    noopHtmlToMd,
  );
  assert.equal(sfLogin, null);
});

test('Wave 2B M2B-1: #49 Confluence Public twin + SSR HTML + 403/404 rejection', async () => {
  resetIsolateBudgetForTests();

  const confFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'confluence-public.json'), 'utf8'));
  const twin = resolveSiteExtractorTwin(confFx.inputUrl);
  assert.ok(twin);
  assert.equal(twin.id, 'confluence-public');
  assert.equal(twin.fetchUrl, confFx.expectedFetchUrl);
  assert.equal(twin.minIntervalMs, 1000);

  const res = await executeScrapeCall({
    payload: { url: confFx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawReq) => {
      const req = JSON.parse(rawReq);
      assert.equal(req.requests[0].url, confFx.expectedFetchUrl);
      assert.equal(req.requests[0].minIntervalMs, 1000);
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'conf', url: confFx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: confFx.mockPayload }],
        }),
      };
    },
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'confluence-public');
  assert.ok(String(res.body.markdown).includes('cohort queries'));

  // Overview URL has no pageId -> falls back to confluence_public_html SSR extraction
  const overviewRes = await executeScrapeCall({
    payload: { url: 'https://openmrs.atlassian.net/wiki/spaces/docs/overview', formats: ['markdown'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'ov',
            url: 'https://openmrs.atlassian.net/wiki/spaces/docs/overview',
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>OpenMRS Wiki</title><meta name="ajs-site-title" content="OpenMRS Wiki"><meta name="ajs-space-key" content="docs"></head><body><main id="main-content"><div class="wiki-content"><p>Welcome to the OpenMRS Wiki!</p></div></main></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(overviewRes.status, 200);
  assert.equal(overviewRes.body.extractorId, 'confluence-public');
  assert.ok(String(overviewRes.body.markdown).includes('Welcome to the OpenMRS Wiki!'));

  // Redirect to error / cross-host rejected
  assert.equal(isTrustedTwinRedirectUrl('confluence-public', confFx.expectedFetchUrl, { finalUrl: 'https://openmrs.atlassian.net/error' }), false);
  assert.equal(isTwinRedirectedToErrorPage(confFx.expectedFetchUrl, { finalUrl: 'https://openmrs.atlassian.net/not-found' }), true);
  assert.equal(isTrustedTwinRedirectUrl('confluence-public', confFx.expectedFetchUrl, { finalUrl: 'https://evil.example.com/wiki' }), false);
});

test('Wave 2B M2B-1: #50 Notion Public Site POST loadCachedPageChunk twin, RequestBody UUID templating & fail-closed SPA shell', async () => {
  resetIsolateBudgetForTests();

  const notionFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'notion-public-site.json'), 'utf8'));
  const twin = resolveSiteExtractorTwin(notionFx.inputUrl);
  assert.ok(twin);
  assert.equal(twin.id, 'notion-public-site');
  assert.equal(twin.fetchUrl, 'https://matt-mike.notion.site/api/v3/loadCachedPageChunk');
  assert.equal(twin.method, 'POST');
  assert.equal(twin.contentType, 'application/json');
  const reqBody = JSON.parse(twin.requestBody!);
  assert.equal(reqBody.page.id, '201029b2-3666-8096-9986-e484d1aa4373');

  const res = await executeScrapeCall({
    payload: { url: notionFx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawReq) => {
      const req = JSON.parse(rawReq);
      assert.equal(req.requests[0].method, 'POST');
      assert.equal(req.requests[0].contentType, 'application/json');
      assert.equal(JSON.parse(req.requests[0].requestBody).page.id, '201029b2-3666-8096-9986-e484d1aa4373');
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'notion', url: notionFx.expectedFetchUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: notionFx.mockPayload }],
        }),
      };
    },
  });
  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'notion-public-site');
  assert.ok(String(res.body.markdown).includes('Featured Analytics Projects'));
  assert.ok(String(res.body.markdown).includes('Portfolio Repository'));

  // Empty recordMap soft-404 returns null in twin formatter & empty <title>Notion</title> SPA fails closed
  assert.equal(twin.formatTwin('{"cursor":{"stack":[]},"recordMap":{"__version__":3}}', notionFx.inputUrl, noopHtmlToMd), null);
  const spaHtml = '<!doctype html><html><head><title>Notion</title></head><body><div id="notion-app"></div><script>__notion_html_async.push("requiredRedirectMetadata",{});</script></body></html>';
  assert.equal(applyPostFetchSiteExtractor(spaHtml, notionFx.inputUrl, '', noopHtmlToMd), null);
});

test('Wave 2B M2B-1 Remediation: non-preemption, title/auth false-negative fixes, code blocks, Notion multi-UUID & Confluence expand', () => {
  resetIsolateBudgetForTests();

  // 1. Universal-engine non-preemption checks
  assert.equal(
    applyPostFetchSiteExtractor(
      '<!doctype html><html><head><title>Gravel Tire Pressure</title><script src="https://widget.intercom.io/widget/abc"></script><script src="https://js.intercomcdn.com/shim.latest.js"></script></head><body><article><h1>Gravel Tire Pressure</h1><p>Run 35 psi for 40mm tires.</p></article></body></html>',
      'https://cyclingblog.example.com/guides/tire-pressure',
      '',
      noopHtmlToMd,
    ),
    null,
  );
  assert.equal(
    applyPostFetchSiteExtractor(
      '<!doctype html><html><head><title>Helpdesk Review</title></head><body><article><h1>Top 5 Helpdesks</h1><p>Compare <a href="https://www.freshdesk.com">freshdesk.com</a> with others.</p></article></body></html>',
      'https://techblog.example.com/reviews/top-helpdesks',
      '',
      noopHtmlToMd,
    ),
    null,
  );
  assert.equal(
    applyPostFetchSiteExtractor(
      '<!doctype html><html><head><title>Enterprise AI</title><script type="application/ld+json">{"@type":"Article","headline":"Enterprise AI","articleBody":"<p>Marketing blog.</p>"}</script></head><body><article><h1>Enterprise AI</h1><p>Marketing blog.</p></article></body></html>',
      'https://www.servicenow.com/blogs/2026/enterprise-ai.html',
      '',
      noopHtmlToMd,
    ),
    null,
  );
  assert.equal(
    applyPostFetchSiteExtractor(
      '<!doctype html><html><head><title>Notes</title></head><body><main><article><div data-block-id="b1"><p>BlockNote text.</p></div></article></main></body></html>',
      'https://notes.example.com/doc/1',
      '',
      noopHtmlToMd,
    ),
    null,
  );

  // 2. Large (>220 KB) Intercom page with __NEXT_DATA__ near bottom
  const largePad = '<!-- pad -->'.repeat(22000);
  const largeIc = applyPostFetchSiteExtractor(
    `<!doctype html><html><head><title>Large Guide</title></head><body><div>${largePad}</div><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"articleContent":{"title":"Large Guide","blocks":[{"type":"paragraph","text":"Extracted past 220KB."}]}}}}</script></body></html>`,
    'https://help.customdomain.example.com/en/articles/10-large',
    '',
    noopHtmlToMd,
  );
  assert.equal(largeIc?.extractorId, 'intercom-help');
  assert.ok(String(largeIc?.markdown).includes('Extracted past 220KB.'));

  // 3. Valid 404/Access-Denied troubleshooting titles, Salesforce header /s/login, Confluence permission prose
  const hs404Guide = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>How to customize your 404 page | Help Scout</title></head><body><article id="fullArticle"><h1 class="title">How to customize your 404 page</h1><p>Open Docs Settings.</p></article></body></html>',
    'https://docs.acme.helpscoutdocs.com/article/99-customize-404-page',
    '',
    noopHtmlToMd,
  );
  assert.equal(hs404Guide?.extractorId, 'helpscout-docs');

  const sfHeaderLogin = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>SSO Setup | Acme</title></head><body><header><a href="/s/login">Log In</a></header><div class="selfServiceArticleLayout"><h1>SSO Setup</h1><div class="forceCommunityRichText"><p>Configure SAML SSO.</p></div></div></body></html>',
    'https://acme.my.site.com/s/article/sso-setup',
    '',
    noopHtmlToMd,
  );
  assert.equal(sfHeaderLogin?.extractorId, 'salesforce-knowledge');

  const confPermProse = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>Troubleshooting Access</title></head><body><div class="wiki-content"><h1>Troubleshooting Access</h1><p>If users see "You don\'t have permission to view this page" or "not permitted", grant read access.</p></div></body></html>',
    'https://acme.atlassian.net/wiki/spaces/IT/overview',
    '',
    noopHtmlToMd,
  );
  assert.equal(confPermProse?.extractorId, 'confluence-public');

  // 4. Notion multi-UUID leaf selection + unmangled code block + Intercom code block
  const multiTwin = resolveSiteExtractorTwin(
    'https://www.notion.so/11111111111111111111111111111111/Target-Subpage-201029b2366680969986e484d1aa4373',
  );
  assert.ok(multiTwin?.requestBody);
  assert.equal(JSON.parse(multiTwin.requestBody).page.id, '201029b2-3666-8096-9986-e484d1aa4373');
  const codeDoc = multiTwin.formatTwin(
    JSON.stringify({
      recordMap: {
        __version__: 3,
        block: {
          '201029b2-3666-8096-9986-e484d1aa4373': {
            value: { value: { id: '201029b2-3666-8096-9986-e484d1aa4373', type: 'page', properties: { title: [['Code']] }, content: ['c1'] } },
          },
          c1: {
            value: {
              value: {
                id: 'c1',
                type: 'code',
                properties: {
                  language: [['javascript']],
                  title: [['const xs: Array<string> = [arr[0]];\r\nconsole.log(xs);\n```breakout']],
                },
              },
            },
          },
        },
      },
    }),
    'https://www.notion.so/11111111111111111111111111111111/Target-Subpage-201029b2366680969986e484d1aa4373',
    noopHtmlToMd,
  );
  assert.ok(codeDoc?.markdown.includes('```javascript\nconst xs: Array<string> = [arr[0]];\nconsole.log(xs);\n\'\'\'breakout\n```'));

  // 5. Confluence direct REST v1/v2 default query params & empty-body rejection
  const confDirectV1 = resolveSiteExtractorTwin('https://acme.atlassian.net/wiki/rest/api/content/25462110');
  assert.equal(
    confDirectV1?.fetchUrl,
    'https://acme.atlassian.net/wiki/rest/api/content/25462110?expand=body.view%2Cspace%2Cversion%2Cancestors',
  );
  const confDirectV2 = resolveSiteExtractorTwin('https://acme.atlassian.net/wiki/api/v2/pages/25461128');
  assert.equal(confDirectV2?.fetchUrl, 'https://acme.atlassian.net/wiki/api/v2/pages/25461128?body-format=view');
  assert.equal(
    confDirectV1?.formatTwin(
      JSON.stringify({ id: '25462110', type: 'page', status: 'current', title: 'Empty Body Page', space: { key: 'DOCS', name: 'Docs' }, version: { number: 1 } }),
      'https://acme.atlassian.net/wiki/rest/api/content/25462110',
      noopHtmlToMd,
    ),
    null,
  );
});

test('Wave 2B M2B-1 Group 5C: reject CSS/JS-spoofed 404 shells & separator-anchored error titles while keeping valid troubleshooting articles', () => {
  resetIsolateBudgetForTests();

  const rejectedCases = [
    {
      name: 'intercom script DocsArticle_ 404 bypass',
      url: 'https://support.claude.com/en/articles/999999999-missing',
      html: '<!doctype html><html><head><title>Page Not Found | Claude Help</title><script>window.__THEME__ = { articleClass: "DocsArticle_container" };</script></head><body><article><h1>Page Not Found</h1><p>We could not find the article you requested.</p></article></body></html>',
    },
    {
      name: 'confluence script wiki-content 404 bypass',
      url: 'https://acme.atlassian.net/wiki/spaces/DOCS/pages/999999999/Missing',
      html: '<!doctype html><html><head><title>Page Not Found - Confluence</title><script>window.AJS_CLASSES = ["wiki-content", "ak-renderer-document"];</script></head><body><main><p>The page you are looking for could not be found.</p></main></body></html>',
    },
    {
      name: 'knowledgeowl style hg-article-body 404 bypass',
      url: 'https://support.knowledgeowl.com/help/missing-article',
      html: '<!doctype html><html><head><title>404 - Page Not Found | Acme Support</title><style>.hg-article-body { display: block; }</style></head><body class="hg-site"><div class="hg-article-body"><p>The article you requested could not be found.</p></div></body></html>',
    },
    {
      name: 'salesforce script forceCommunityRichText 404 bypass',
      url: 'https://help.salesforce.com/s/articleView?id=999999999',
      html: '<!doctype html><html><head><title>Page Not Found | Salesforce Help</title><script>window.__SF__ = "forceCommunityRichText";</script></head><body><div class="article-content"><p>This article is no longer available.</p></div></body></html>',
    },
    {
      name: 'freshdesk style article-content-wrapper 404 bypass',
      url: 'https://support.freshdesk.com/support/solutions/articles/999',
      html: '<!doctype html><html><head><title>404 - Page Not Found | Acme Support</title><style>.article-content-wrapper { padding: 20px; }</style></head><body><article><h1>Page Not Found</h1><p>Sorry, we could not find that article.</p></article></body></html>',
    },
    {
      name: 'helpscout Acme Docs - Page Not Found',
      url: 'https://docs.acme.helpscoutdocs.com/article/999999-missing',
      html: '<!doctype html><html><head><title>Acme Docs - Page Not Found</title></head><body><article id="fullArticle"><p>Sorry, we could not find this help article.</p></article></body></html>',
    },
    {
      name: 'intercom custom domain Acme Help - Page Not Found',
      url: 'https://support.acme.com/en/articles/999-missing',
      html: '<!doctype html><html><head><title>Acme Help - Page Not Found</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"helpCenterSite":{"customDomain":"support.acme.com"}}}}</script></head><body><article><h1>Page Not Found</h1><p>No article at this URL.</p></article></body></html>',
    },
    {
      name: 'separator-anchored Acme | Article Not Found & Acme : Access Denied',
      url: 'https://docs.acme.helpscoutdocs.com/article/999-missing',
      html: '<!doctype html><html><head><title>Acme | Article Not Found</title></head><body><article id="fullArticle"><p>Missing.</p></article></body></html>',
    },
    {
      name: 'Acme : Access Denied',
      url: 'https://support.freshdesk.com/support/solutions/articles/999',
      html: '<!doctype html><html><head><title>Acme : Access Denied</title></head><body><div class="article-content-wrapper"><p>Private.</p></div></body></html>',
    },
    {
      name: 'generic title with exact H1 Page Not Found',
      url: 'https://support.freshdesk.com/support/solutions/articles/999',
      html: '<!doctype html><html><head><title>Acme Support</title></head><body><article><h1>Page Not Found</h1><p>Missing article.</p></article></body></html>',
    },
    {
      name: 'non-KB host style/script bundle markers',
      url: 'https://example.com/guides/css',
      html: '<!doctype html><html><head><title>CSS Guide</title><style>.DocsArticle_box,.wiki-content,.article-content-wrapper,.hg-article-body,.forceCommunityRichText{display:block}</style></head><body><article><h1>CSS Guide</h1><p>Unrelated page.</p></article></body></html>',
    },
  ];

  for (const tc of rejectedCases) {
    assert.equal(applyPostFetchSiteExtractor(tc.html, tc.url, '', noopHtmlToMd), null, `Expected rejection for ${tc.name}`);
  }

  // Valid troubleshooting articles still extract cleanly
  const validFix404 = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>How to fix 404 Not Found errors</title></head><body><div class="article-main"><p class="page-title">How to fix 404 Not Found errors</p><div class="article-content-wrapper fw-content--single-article"><p>Verify DNS CNAME settings.</p></div></div></body></html>',
    'https://support.acme.freshdesk.com/support/solutions/articles/123-fix-404',
    '',
    noopHtmlToMd,
  );
  assert.equal(validFix404?.extractorId, 'freshdesk-portal');

  const validAccessDenied = applyPostFetchSiteExtractor(
    '<!doctype html><html><head><title>Troubleshooting Access Denied in S3</title></head><body class="hg-site"><h1 class="hg-article-title">Troubleshooting Access Denied in S3</h1><div class="hg-article-body"><p>Check IAM bucket policies.</p></div></body></html>',
    'https://support.knowledgeowl.com/help/s3-access-denied',
    '',
    noopHtmlToMd,
  );
  assert.equal(validAccessDenied?.extractorId, 'kb-platform-pack');
});

test('Wave 2B M2B-1 Group 6: HTML comment script/style skip, 403/permission guards, colon subtitles, SVG title, h2 & Confluence main soft-404s', () => {
  resetIsolateBudgetForTests();

  const validCases = [
    {
      name: 'freshdesk custom domain with <!-- <script> --> comment',
      url: 'https://kb.custom.example.com/support/solutions/articles/1-valid',
      html: '<!doctype html><html><head><title>Valid Guide</title><!-- <script> --></head><body><div class="article-content-wrapper"><h1>Valid Guide</h1><p>Real Freshdesk KB content.</p></div></body></html>',
      extractorId: 'freshdesk-portal',
      title: 'Valid Guide',
    },
    {
      name: 'confluence custom domain with <!-- legacy <style> --> comment',
      url: 'https://wiki.custom.example.com/display/ENG/Runbook',
      html: '<!doctype html><html><head><title>Runbook</title><!-- legacy <style> --></head><body><div class="wiki-content"><h1>Runbook</h1><p>Real Confluence KB content.</p></div></body></html>',
      extractorId: 'confluence-public',
      title: 'Runbook',
    },
    {
      name: '404 Error colon-subtitled valid troubleshooting title',
      url: 'https://support.acme.freshdesk.com/support/solutions/articles/102-debug-404',
      html: '<!doctype html><html><head><title>404 Error: How to Debug Missing Routes</title></head><body><div class="article-content-wrapper"><h1>404 Error: How to Debug Missing Routes</h1><p>Check your ingress rewrite rules.</p></div></body></html>',
      extractorId: 'freshdesk-portal',
      title: '404 Error: How to Debug Missing Routes',
    },
    {
      name: 'Access Denied colon-subtitled valid troubleshooting title',
      url: 'https://support.knowledgeowl.com/help/iam-access-denied',
      html: '<!doctype html><html><head><title>Access Denied: Troubleshooting IAM Roles</title></head><body class="hg-site"><h1 class="hg-article-title">Access Denied: Troubleshooting IAM Roles</h1><div class="hg-article-body"><p>Attach the sts:AssumeRole policy.</p></div></body></html>',
      extractorId: 'kb-platform-pack',
      title: 'Access Denied: Troubleshooting IAM Roles',
    },
    {
      name: 'How to fix 403 Forbidden errors in nginx',
      url: 'https://support.acme.freshdesk.com/support/solutions/articles/103-nginx-403',
      html: '<!doctype html><html><head><title>How to fix 403 Forbidden errors in nginx</title></head><body><div class="article-content-wrapper"><h1>How to fix 403 Forbidden errors in nginx</h1><p>Check directory permissions and index directive.</p></div></body></html>',
      extractorId: 'freshdesk-portal',
      title: 'How to fix 403 Forbidden errors in nginx',
    },
  ];

  for (const tc of validCases) {
    const res = applyPostFetchSiteExtractor(tc.html, tc.url, '', noopHtmlToMd);
    assert.equal(res?.extractorId, tc.extractorId, `Expected ${tc.name} to extract with ${tc.extractorId}`);
    assert.equal(res?.title, tc.title, `Expected title for ${tc.name}`);
  }

  const rejectedCases = [
    {
      name: 'freshdesk 403 Forbidden title',
      url: 'https://support.freshdesk.com/support/solutions/articles/999-forbidden',
      html: '<!doctype html><html><head><title>403 Forbidden</title></head><body><div class="article-content-wrapper"><p>You are not authorized to view this article.</p></div></body></html>',
    },
    {
      name: 'intercom 403 Forbidden title & h1',
      url: 'https://support.claude.com/en/articles/999-forbidden',
      html: '<!doctype html><html><head><title>403 Forbidden</title></head><body><article class="DocsArticle_body"><h1>403 Forbidden</h1><p>You do not have access.</p></article></body></html>',
    },
    {
      name: 'confluence generic title with h1 403 Forbidden',
      url: 'https://acme.atlassian.net/wiki/spaces/SEC/pages/999/Restricted',
      html: '<!doctype html><html><head><title>Acme Docs</title></head><body><div class="wiki-content"><h1>403 Forbidden</h1><p>Access to this space is restricted.</p></div></body></html>',
    },
    {
      name: 'freshdesk Sorry you dont have permission to access',
      url: 'https://support.freshdesk.com/support/solutions/articles/999-restricted',
      html: '<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><p>Sorry, you don\'t have permission to access this page.</p></div></body></html>',
    },
    {
      name: 'svg title before Page Not Found title',
      url: 'https://support.freshdesk.com/support/solutions/articles/999-svg',
      html: '<!doctype html><html><head><svg><title>Logo</title></svg><title>Page Not Found | Acme</title></head><body><div class="article-content-wrapper"><p>Missing article.</p></div></body></html>',
    },
    {
      name: 'helpscout Acme Docs - Page Not Found!',
      url: 'https://docs.acme.helpscoutdocs.com/article/999-bang',
      html: '<!doctype html><html><head><title>Acme Docs - Page Not Found!</title></head><body><article id="fullArticle"><p>Missing article.</p></article></body></html>',
    },
    {
      name: 'h2 Page Not Found with generic title',
      url: 'https://support.freshdesk.com/support/solutions/articles/999-h2',
      html: '<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><h2>Page Not Found</h2><p>The article you requested could not be found.</p></div></body></html>',
    },
    {
      name: 'confluence generic title with main soft-404 and no h1',
      url: 'https://acme.atlassian.net/wiki/spaces/DOCS/pages/999/Missing',
      html: '<!doctype html><html><head><title>Confluence</title></head><body><main><p>The page you are looking for could not be found.</p></main></body></html>',
    },
  ];

  for (const tc of rejectedCases) {
    assert.equal(applyPostFetchSiteExtractor(tc.html, tc.url, '', noopHtmlToMd), null, `Expected rejection for ${tc.name}`);
  }
});

test('Wave 2B M2B-1 Group 7: valid multi-section h2 error subheadings & portal-wrapper soft-404 rejection', () => {
  resetIsolateBudgetForTests();

  const validMultiSectionCases = [
    {
      name: 'freshdesk multi-section article with h2 403 Forbidden and h2 404 Not Found',
      url: 'https://support.acme.freshdesk.com/support/solutions/articles/105-http-error-codes',
      html: '<!doctype html><html><head><title>Common HTTP API Error Codes | Acme Docs</title></head><body><div class="article-content-wrapper"><h1>Common HTTP API Error Codes</h1><p>Use this reference to diagnose API responses.</p><h2>403 Forbidden</h2><p>Your API token lacks the required scope.</p><h2>404 Not Found</h2><p>The requested resource ID does not exist.</p></div></body></html>',
      extractorId: 'freshdesk-portal',
      title: 'Common HTTP API Error Codes',
    },
    {
      name: 'confluence multi-section article with h2 Access Denied and h2 Not Found',
      url: 'https://acme.atlassian.net/wiki/spaces/ENG/pages/55/Cloud-Errors',
      html: '<!doctype html><html><head><title>Troubleshooting Cloud Errors | Eng Wiki</title></head><body><div class="wiki-content"><h1>Troubleshooting Cloud Errors</h1><p>Common error headings you may encounter in logs:</p><h2>Access Denied</h2><p>Check IAM role trust policy.</p><h2>Not Found</h2><p>Verify region endpoint.</p></div></body></html>',
      extractorId: 'confluence-public',
      title: 'Troubleshooting Cloud Errors',
    },
    {
      name: 'confluence doc quoting this page could not be found in paragraph',
      url: 'https://acme.atlassian.net/wiki/spaces/DOCS/pages/56/Missing-Page-Debug',
      html: '<!doctype html><html><head><title>Debugging Missing Pages | Eng Wiki</title></head><body><div class="wiki-content"><h1>Debugging Missing Pages</h1><p>If a user sees "Sorry, this page could not be found." or "We could not find the resource", verify space permissions.</p></div></body></html>',
      extractorId: 'confluence-public',
      title: 'Debugging Missing Pages',
    },
  ];

  for (const tc of validMultiSectionCases) {
    const res = applyPostFetchSiteExtractor(tc.html, tc.url, '', noopHtmlToMd);
    assert.equal(res?.extractorId, tc.extractorId, `Expected ${tc.name} to extract with ${tc.extractorId}`);
    assert.equal(res?.title, tc.title, `Expected title for ${tc.name}`);
  }

  const rejectedWrapperSoft404s = [
    {
      name: 'freshdesk wrapper Sorry, this page could not be found.',
      url: 'https://support.freshdesk.com/support/solutions/articles/995-missing',
      html: '<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><p>Sorry, this page could not be found.</p></div></body></html>',
    },
    {
      name: 'confluence wrapper Sorry, this page could not be found.',
      url: 'https://acme.atlassian.net/wiki/spaces/DOCS/pages/995/Missing',
      html: '<!doctype html><html><head><title>Confluence</title></head><body><div class="wiki-content"><p>Sorry, this page could not be found.</p></div></body></html>',
    },
    {
      name: 'freshdesk wrapper We could not find / couldnt find',
      url: 'https://support.freshdesk.com/support/solutions/articles/996-missing',
      html: '<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><p>We\'re sorry, we couldn\'t find that page.</p></div></body></html>',
    },
    {
      name: 'empty h1 with h2 Page Not Found remains rejected',
      url: 'https://support.freshdesk.com/support/solutions/articles/997-empty-h1',
      html: '<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><h1> </h1><h2>Page Not Found</h2><p>Missing article.</p></div></body></html>',
    },
  ];

  for (const tc of rejectedWrapperSoft404s) {
    assert.equal(applyPostFetchSiteExtractor(tc.html, tc.url, '', noopHtmlToMd), null, `Expected rejection for ${tc.name}`);
  }
});
