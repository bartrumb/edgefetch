// Documents, help centres and public records that need a second request, and what is returned when it fails.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { executeScrapeCall, extractHtmlDocument } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { postExtractHtml } from './post-fetch-wasm';

const simpleHtmlToMd = (frag: string, base?: string) => {
  const doc = extractHtmlDocument(`<!doctype html><html><body>${frag}</body></html>`, {
    baseUrl: base ?? 'https://example.com',
    onlyMainContent: false,
  });
  return { markdown: doc.markdown, links: doc.links };
};

function okFetchReply(url: string, contentType: string, body: string, finalUrl = url) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [
        {
          id: 'r1',
          url,
          finalUrl,
          status: 200,
          outcome: 'ok',
          contentType,
          body,
        },
      ],
    }),
  };
}

test('an unfiltered recall dump is refused with 422 before any request', async () => {
  resetIsolateBudgetForTests();
  let fetchCalls = 0;
  for (const badUrl of [
    'https://www.saferproducts.gov/RestWebServices/Recall?format=json',
    'https://saferproducts.gov/RestWebServices/Recall/',
    'https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=bad!query',
  ]) {
    const res = await executeScrapeCall({
      payload: { url: badUrl, formats: ['markdown'] },
      env: {},
      executeHubFetch: async () => {
        fetchCalls++;
        return { status: 200, via: 'agent:test', bodyText: '{"results":[]}' };
      },
    });
    assert.equal(res.status, 422, `expected 422 for ${badUrl}`);
    assert.equal(res.body.outcome, 'skip');
    assert.equal(res.body.code, 'UNBOUNDED_ENDPOINT_BLOCKED');
    assert.equal(fetchCalls, 0, 'must never invoke executeHubFetch for unfiltered saferproducts dump');
  }
});

test('Zendesk articles get their attachments, and fall back to the page on 404, 401, drafts and foreign redirects', async () => {
  resetIsolateBudgetForTests();
  const articleUrl = 'https://acme.zendesk.com/hc/en-us/articles/4408886858138-Manual';

  // Case 1: Article + /attachments.json enrichment
  const okRes = await executeScrapeCall({
    payload: { url: articleUrl, formats: ['markdown', 'links'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      assert.ok(rawBody.includes('"respectRobots":true'));
      if (u.includes('/attachments.json')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'att',
                url: u,
                finalUrl: u,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  article_attachments: [
                    {
                      file_name: 'service-manual.pdf',
                      content_url: 'https://acme.zendesk.com/hc/article_attachments/77/service-manual.pdf',
                      content_type: 'application/pdf',
                      size: 2097152,
                    },
                  ],
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'zd',
              url: u,
              finalUrl: u,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                article: {
                  title: 'Battery Care',
                  body: '<p>Follow safety guidelines.</p>',
                  updated_at: '2026-02-01T00:00:00Z',
                  html_url: articleUrl,
                  draft: false,
                },
                sections: [{ name: 'Safety', html_url: 'https://acme.zendesk.com/hc/en-us/sections/1' }],
                categories: [{ name: 'Manuals', html_url: 'https://acme.zendesk.com/hc/en-us/categories/2' }],
              }),
            },
          ],
        }),
      };
    },
  });
  assert.equal(okRes.status, 200);
  assert.equal(okRes.body.extractorId, 'zendesk-hc');
  assert.match(String(okRes.body.markdown ?? ''), /Manuals › Safety/);
  assert.match(String(okRes.body.markdown ?? ''), /service-manual\.pdf/);
  assert.ok((okRes.body.links as string[]).includes('https://acme.zendesk.com/hc/article_attachments/77/service-manual.pdf'));

  // Case 2: Attachments 401 -> article still succeeds
  const noAttRes = await executeScrapeCall({
    payload: { url: articleUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      if (u.includes('/attachments.json')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({ results: [{ id: 'att', url: u, status: 401, outcome: 'error' }] }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'zd',
              url: u,
              finalUrl: u,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                article: { title: 'Battery Care', body: '<p>Follow safety guidelines.</p>', draft: false },
              }),
            },
          ],
        }),
      };
    },
  });
  assert.equal(noAttRes.status, 200);
  assert.equal(noAttRes.body.extractorId, 'zendesk-hc');
  assert.match(String(noAttRes.body.markdown ?? ''), /Follow safety guidelines\./);

  // Case 3: draft: true fails open to standard HTML fetch
  const seenUrls: string[] = [];
  const draftRes = await executeScrapeCall({
    payload: { url: articleUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      seenUrls.push(u);
      if (u.includes('/api/v2/')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'zd',
                url: u,
                finalUrl: u,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  article: { title: 'Draft', body: '<p>Unpublished</p>', draft: true },
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'scrape-1',
              url: articleUrl,
              finalUrl: articleUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<!doctype html><html><head><title>HTML Fallback</title></head><body><main><h1>HTML Fallback</h1><p>Public HTML page content.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(draftRes.status, 200);
  assert.equal(draftRes.body.extractorId, undefined);
  assert.match(String(draftRes.body.markdown ?? ''), /Public HTML page content\./);
  assert.ok(seenUrls.includes(articleUrl), 'expected fail-open to original HTML URL');

  // Case 4: 404 on twin API fails open to HTML
  const notFoundRes = await executeScrapeCall({
    payload: { url: articleUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      if (u.includes('/api/v2/')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({ results: [{ id: 'zd', url: u, status: 404, outcome: 'not_found' }] }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'scrape-1',
              url: articleUrl,
              finalUrl: articleUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<!doctype html><html><body><main><h1>Fallback 404</h1><p>Standard HTML rendered.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(notFoundRes.status, 200);
  assert.match(String(notFoundRes.body.markdown ?? ''), /Standard HTML rendered\./);
});

test('a GovInfo document over 4 MiB falls back to its JSON summary', async () => {
  resetIsolateBudgetForTests();
  const cfrUrl = 'https://www.govinfo.gov/app/details/CFR-2023-title32-vol2';
  const fetchedUrls: string[] = [];

  const res = await executeScrapeCall({
    payload: { url: cfrUrl, formats: ['markdown', 'links'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      fetchedUrls.push(u);
      if (u.endsWith('.htm')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [{ id: 'twin', url: u, finalUrl: u, status: 200, outcome: 'ok', bodyOmitted: true }],
          }),
        };
      }
      if (u.includes('/wssearch/getContentDetail')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'sum',
                url: u,
                finalUrl: u,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  title: 'Title 32 - National Defense (Vol 2)',
                  packageId: 'CFR-2023-title32-vol2',
                  collectionName: 'Code of Federal Regulations',
                  dateIssued: '2023-07-01',
                  download: {
                    pdfLink: 'https://www.govinfo.gov/content/pkg/CFR-2023-title32-vol2/pdf/CFR-2023-title32-vol2.pdf',
                    xmlLink: 'https://www.govinfo.gov/content/pkg/CFR-2023-title32-vol2/xml/CFR-2023-title32-vol2.xml',
                  },
                }),
              },
            ],
          }),
        };
      }
      throw new Error(`Unexpected fallback to SPA URL: ${u}`);
    },
  });

  assert.equal(res.status, 200);
  assert.equal(res.body.extractorId, 'us-cfr-govinfo');
  assert.match(String(res.body.markdown ?? ''), /Title 32 - National Defense/);
  assert.match(String(res.body.markdown ?? ''), /CFR-2023-title32-vol2\.pdf/);
  assert.ok(!fetchedUrls.includes(cfrUrl), 'must not fall through to Angular /app/details/ SPA when wssearch succeeds');
  const warnings = (res.body.warnings as string[] | undefined) ?? [];
  assert.ok(warnings.some((w) => w.includes('4 MiB WASM input budget')));
});

test('CPSC recall pages are completed from the recall API, and keep the page text when it has nothing', async () => {
  resetIsolateBudgetForTests();
  const cpscUrl = 'https://www.cpsc.gov/Recalls/2024/Acme-Bike-Helmet';
  const recallHtml =
    '<!doctype html><html><head><title>Acme Bike Helmet Recall</title></head><body><main><h1>Acme Bike Helmet Recall</h1><p><strong>Recall Number:</strong> 24-123</p><p>Stop using immediately and contact Acme for a refund.</p></main></body></html>';

  // Case 1: Bounded saferproducts.gov returns matching JSON
  const enrichedRes = await executeScrapeCall({
    payload: { url: cpscUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      if (u.includes('saferproducts.gov')) {
        assert.ok(u.includes('RecallNumber=24123'), `expected stripped RecallNumber=24123, got ${u}`);
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'cpsc',
                url: u,
                finalUrl: u,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify([
                  {
                    RecallNumber: '24123',
                    Title: 'Acme Bike Helmet Recall (SaferProducts)',
                    RecallDate: '2024-03-14',
                    Description: 'Chin strap buckle can break.',
                    Hazards: [{ Name: 'Head injury hazard' }],
                    Remedies: [{ Name: 'Full refund' }],
                  },
                ]),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [{ id: 'scrape-1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/html', body: recallHtml }],
        }),
      };
    },
  });
  assert.equal(enrichedRes.status, 200);
  assert.equal(enrichedRes.body.extractorId, 'cpsc-recalls');
  assert.match(String(enrichedRes.body.markdown ?? ''), /Head injury hazard/);

  // Case 2: saferproducts.gov returns [] -> retains CPSC DOM extraction
  const domFallbackRes = await executeScrapeCall({
    payload: { url: cpscUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      if (u.includes('saferproducts.gov')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [{ id: 'cpsc', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'application/json', body: '[]' }],
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [{ id: 'scrape-1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/html', body: recallHtml }],
        }),
      };
    },
  });
  assert.equal(domFallbackRes.status, 200);
  assert.equal(domFallbackRes.body.extractorId, 'cpsc-recalls');
  assert.match(String(domFallbackRes.body.markdown ?? ''), /contact Acme for a refund/);
});

test('Docker Hub tags are added, and disallowed EUR-Lex, Open Library and Federal Register URLs are never requested', async () => {
  resetIsolateBudgetForTests();

  // Route guard invariants
  assert.equal(resolveSiteExtractorTwin('https://eur-lex.europa.eu/legal-content/EN/TXT/DOC/?uri=CELEX:32016R0679'), null);
  assert.equal(resolveSiteExtractorTwin('https://www.federalregister.gov/documents/current'), null);

  const olTwin = resolveSiteExtractorTwin('https://openlibrary.org/isbn/978-0-14-032872-1');
  assert.ok(olTwin);
  assert.equal(olTwin.fetchUrl, 'https://openlibrary.org/isbn/978-0-14-032872-1.json');
  assert.ok(!olTwin.fetchUrl.includes('/api/'), 'openlibrary twin must NEVER hit disallowed /api/*');

  // Docker Hub root + /tags companion enrichment
  const dhRes = await executeScrapeCall({
    payload: { url: 'https://hub.docker.com/_/alpine', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      if (u.includes('/tags')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'tags',
                url: u,
                finalUrl: u,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  count: 250,
                  results: [
                    {
                      name: '3.20',
                      full_size: 3670016,
                      last_updated: '2026-01-15T00:00:00Z',
                      images: [{ os: 'linux', architecture: 'amd64' }],
                    },
                  ],
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'dh',
              url: u,
              finalUrl: u,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                namespace: 'library',
                name: 'alpine',
                description: 'Minimal Alpine image',
                pull_count: 5000000,
                star_count: 9000,
                full_description: 'Lightweight container base.',
              }),
            },
          ],
        }),
      };
    },
  });
  assert.equal(dhRes.status, 200);
  assert.equal(dhRes.body.extractorId, 'docker-hub');
  assert.match(String(dhRes.body.markdown ?? ''), /Lightweight container base/);
  assert.match(String(dhRes.body.markdown ?? ''), /## Recent Tags/);
  assert.match(String(dhRes.body.markdown ?? ''), /`3\.20`/);

  // NuGet un-inlined & inlined check via TS bridge
  const ngTwin = resolveSiteExtractorTwin('https://nuget.org/packages/Serilog');
  assert.ok(ngTwin);
  assert.equal(ngTwin.fetchUrl, 'https://api.nuget.org/v3/registration5-gz-semver2/serilog/index.json');
  const ngDoc = ngTwin.formatTwin(
    JSON.stringify({
      items: [{ '@id': 'https://api.nuget.org/v3/registration5-gz-semver2/serilog/page/1.json', count: 120, lower: '1.0.0', upper: '4.2.0' }],
    }),
    'https://nuget.org/packages/Serilog',
    simpleHtmlToMd,
  );
  assert.ok(ngDoc);
  assert.match(ngDoc.markdown, /4\.2\.0/);
  assert.match(ngDoc.markdown, /Registration Pages/);
});

test('recall filters, script-only Zendesk articles, skipped renders and registry routes', async () => {
  resetIsolateBudgetForTests();

  // 1. cpsc-recalls guard: dashes-only, single-alnum-after-strip, duplicate mixed-case keys, and //RestWebServices/Recall
  let guardFetchCalls = 0;
  for (const badUrl of [
    'https://www.saferproducts.gov//RestWebServices/Recall',
    'https://www.saferproducts.gov//RestWebServices/Recall?format=json',
    'https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=--',
    'https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=---',
    'https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=-1',
    'https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=2-',
    'https://www.saferproducts.gov/RestWebServices/Recall?recallnumber=24123&RecallNumber=bad!',
    'https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=&recallnumber=24123',
  ]) {
    const res = await executeScrapeCall({
      payload: { url: badUrl, formats: ['markdown'] },
      env: {},
      executeHubFetch: async () => {
        guardFetchCalls++;
        return { status: 200, via: 'agent:test', bodyText: '{"results":[]}' };
      },
    });
    assert.equal(res.status, 422, `expected 422 for ${badUrl}`);
    assert.equal(res.body.outcome, 'skip');
    assert.equal(res.body.code, 'UNBOUNDED_ENDPOINT_BLOCKED');
    assert.equal(guardFetchCalls, 0, `must not invoke executeHubFetch for ${badUrl}`);
  }

  // 2. zendesk-hc <script>/<style>-only body fails open to HTML instead of leaking JS/CSS
  for (const leakBody of [
    '<script>alert(1)</script><style>body{}</style>',
    '<style>.secret{display:none}</style>',
  ]) {
    const articleUrl = 'https://acme.zendesk.com/hc/en-us/articles/440-Manual';
    const res = await executeScrapeCall({
      payload: { url: articleUrl, formats: ['markdown'] },
      env: {},
      executeHubFetch: async (_target, rawBody) => {
        const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
        const u = req.requests[0]!.url;
        if (u.includes('/api/v2/')) {
          return {
            status: 200,
            via: 'agent:test',
            bodyText: JSON.stringify({
              results: [
                {
                  id: 'zd',
                  url: u,
                  finalUrl: u,
                  status: 200,
                  outcome: 'ok',
                  contentType: 'application/json',
                  body: JSON.stringify({
                    article: { title: 'XSS Test', body: leakBody, draft: false },
                  }),
                },
              ],
            }),
          };
        }
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'scrape-1',
                url: articleUrl,
                finalUrl: articleUrl,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html',
                body: '<!doctype html><html><body><main><h1>Public Article</h1><p>Clean HTML fallback body.</p></main></body></html>',
              },
            ],
          }),
        };
      },
    });
    assert.equal(res.status, 200);
    assert.equal(res.body.extractorId, undefined, `expected fail-open for ${leakBody}`);
    assert.doesNotMatch(String(res.body.markdown ?? ''), /alert\(1\)|\.secret/);
    assert.match(String(res.body.markdown ?? ''), /Clean HTML fallback body/);
  }

  // 3. cpsc-recalls thin scripted HTML skips P3 headless Chromium render when SaferProducts enrichment succeeds
  const thinCpscUrl = 'https://www.cpsc.gov/Recalls/2024/Thin-Helmet';
  const cpscKinds: string[] = [];
  const thinCpscRes = await executeScrapeCall({
    payload: { url: thinCpscUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string; kind: string }> };
      const r = req.requests[0]!;
      cpscKinds.push(`${r.kind}:${r.url}`);
      if (r.kind === 'render') {
        throw new Error('P3 auto-render should not fire when cpscRecallDoc succeeded');
      }
      if (r.url.includes('saferproducts.gov')) {
        return {
          status: 200,
          via: 'agent:test',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'cpsc',
                url: r.url,
                finalUrl: r.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify([
                  {
                    RecallNumber: '24123',
                    Title: 'Thin Helmet Recall',
                    RecallDate: '2024-04-01',
                    Description: 'Strap may detach.',
                    Hazards: [{ Name: 'Fall hazard' }],
                    Remedies: [{ Name: 'Replacement' }],
                  },
                ]),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'scrape-1',
              url: r.url,
              finalUrl: r.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<!doctype html><html><head><script src="/app.js"></script></head><body><main><h1>Thin Helmet</h1><p>Recall Number: 24-123</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(thinCpscRes.status, 200);
  assert.equal(thinCpscRes.body.extractorId, 'cpsc-recalls');
  assert.match(String(thinCpscRes.body.markdown ?? ''), /Fall hazard/);
  assert.ok(!cpscKinds.some((k) => k.startsWith('render:')), `unexpected P3 render call: ${JSON.stringify(cpscKinds)}`);

  // 4. us-cfr-govinfo /summary subpath returns null from resolveSiteExtractorTwin
  assert.equal(
    resolveSiteExtractorTwin('https://www.govinfo.gov/app/details/CFR-2023-title16-vol2/CFR-2023-title16-vol2-part1500/summary'),
    null,
  );

  // 5-7. terraform-registry, maven-central, nuget-gallery route rejections + /latest support
  for (const badTwinUrl of [
    'https://registry.terraform.io/providers/hashicorp/random/docs',
    'https://registry.terraform.io/providers/hashicorp/random/latest/docs/resources/string',
    'https://registry.terraform.io/providers/hashicorp/random/3.8.1/docs/resources/string',
    'https://registry.terraform.io/providers/hashicorp/random/3.8.1%20OR%201',
    'https://registry.terraform.io/modules/terraform-aws-modules/vpc/aws/submodules/vpc-endpoints',
    'https://registry.terraform.io/modules/terraform-aws-modules/vpc/aws/examples/simple',
    'https://registry.terraform.io/modules/terraform-aws-modules/vpc/aws/5.1.0/submodules/vpc-endpoints',
    'https://registry.terraform.io/modules/terraform-aws-modules/vpc/aws/5.1.0/examples/simple',
    'https://central.sonatype.com/artifact/com.foo/bar/1.0:OR:a:evil',
    'https://central.sonatype.com/artifact/com.foo/bar/1.0%3AOR%3Aa%3Aevil',
    'https://central.sonatype.com/artifact/com.foo/bar/1.0%20OR%20*',
    'https://central.sonatype.com/artifact/com.fasterxml.jackson.core/jackson-databind/versions',
    'https://www.nuget.org/packages/Newtonsoft.Json/ReportAbuse',
    'https://www.nuget.org/packages/Newtonsoft.Json/ContactOwners',
    'https://www.nuget.org/packages/Newtonsoft.Json/versions',
  ]) {
    assert.equal(resolveSiteExtractorTwin(badTwinUrl), null, `expected null twin for ${badTwinUrl}`);
  }
  assert.equal(
    resolveSiteExtractorTwin('https://registry.terraform.io/providers/hashicorp/random/latest')?.fetchUrl,
    'https://registry.terraform.io/v1/providers/hashicorp/random',
  );
  assert.equal(
    resolveSiteExtractorTwin('https://registry.terraform.io/modules/terraform-aws-modules/vpc/aws/latest')?.fetchUrl,
    'https://registry.terraform.io/v1/modules/terraform-aws-modules/vpc/aws',
  );

  // 8. homebrew-formulae fullName fallback to name when full_name is missing
  const hbTwin = resolveSiteExtractorTwin('https://formulae.brew.sh/formula/jq')!;
  assert.ok(hbTwin);
  const hbDoc = hbTwin.formatTwin(
    JSON.stringify({ name: 'jq', desc: 'JSON processor' }),
    'https://formulae.brew.sh/formula/jq',
    simpleHtmlToMd,
  );
  assert.ok(hbDoc);
  assert.equal(hbDoc.title, 'jq (Homebrew Formula)');
});

test('SRAM and Bosch help pages drop inline images and error blocks, and never call Bosch\'s private API', async () => {
  resetIsolateBudgetForTests();
  const boschFetched: string[] = [];
  const boschBodyFiller =
    'Verify the rear wheel spoke magnet alignment with the sensor housing mark on the chainstay. ' +
    'Ensure the gap between magnet and sensor is between 5 mm and 17 mm, inspect the cable routing for kinks or pinches, ' +
    'and restart the drive unit after tightening the magnet screw to specification. If error code 503 persists after cleaning ' +
    'both contact surfaces and verifying battery charge state, consult your authorized dealer diagnostic report for wheel circumference calibration.';
  const boschHtml = `<!doctype html><html><body>
    <nav aria-label="breadcrumb"><a href="/us/help-center">Help Center</a><span>Error Codes</span></nav>
    <img src="data:image/png;base64,${'B'.repeat(4096)}" alt="inline" />
    <div class="dodo-service-include__error" aria-hidden="true">Broken include banner</div>
    <template id="B:0">Spinner</template>
    <div hidden id="S:0"><h1>Error 503</h1><p>Check speed sensor magnet. ${boschBodyFiller}</p><a href="https://help.bosch-ebike.com/files/guide.pdf">Guide</a></div>
    <script>$RC("B:0","S:0");</script>
  </body></html>`;

  const boschRes = await executeScrapeCall({
    payload: { url: 'https://help.bosch-ebike.com/us/help-center/ebw-error-codes?models=bdu37yy', formats: ['markdown', 'links'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      boschFetched.push(u);
      return okFetchReply(u, 'text/html', boschHtml);
    },
  });
  assert.equal(boschRes.status, 200);
  assert.deepEqual(boschFetched, ['https://help.bosch-ebike.com/us/help-center/ebw-error-codes?models=bdu37yy']);
  assert.equal(boschFetched.some((u) => u.includes('/api/')), false, 'must NEVER call /api/* on help.bosch-ebike.com');
  assert.equal(boschRes.body.detected?.adapter, 'bosch-ebike-help');
  const bmd = String(boschRes.body.markdown ?? '');
  assert.ok(bmd.includes('Check speed sensor magnet.'));
  assert.ok(bmd.includes('bdu37yy'));
  assert.ok(bmd.includes('https://help.bosch-ebike.com/files/guide.pdf'));
  assert.equal(bmd.includes('data:image/'), false);
  assert.equal(bmd.includes('Broken include banner'), false);

  // www.bosch-ebike.com must NOT match bosch-ebike-help
  const wwwRes = await executeScrapeCall({
    payload: { url: 'https://www.bosch-ebike.com/us/products', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', '<html><body><main><h1>Products</h1><p>Overview.</p></main></body></html>');
    },
  });
  assert.notEqual(wwwRes.body.detected?.adapter, 'bosch-ebike-help');

  // React 18 streaming Suspense ($RC) inside <main> (>= 20 chars shell) + out-of-band <div hidden id="S:0"> + .dodo-service-include__error
  const suspenseInMainHtml = `<!doctype html><html><body>
    <main><h1>Bosch Help</h1><p>Please wait while loading article details...</p><!--$?--><template id="B:0"></template><!--/$--></main>
    <div class="dodo-service-include__error">Error loading</div>
    <div hidden id="S:0"><h2>Error 503 Guide</h2><p>${boschBodyFiller}</p></div>
    <script>$RC("B:0","S:0")</script>
  </body></html>`;
  const suspenseRes = await executeScrapeCall({
    payload: { url: 'https://help.bosch-ebike.com/us/help-center/ebw-suspense', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', suspenseInMainHtml);
    },
  });
  assert.equal(suspenseRes.status, 200);
  assert.equal(suspenseRes.body.detected?.adapter, 'bosch-ebike-help');
  const smd = String(suspenseRes.body.markdown ?? '');
  assert.ok(smd.includes('Error 503 Guide'));
  assert.ok(smd.includes('Verify the rear wheel spoke magnet alignment'));
  assert.equal(smd.includes('Error loading'), false);
});

test('Bosch error-code pages read the public error-code JSON', async () => {
  resetIsolateBudgetForTests();
  // help.bosch-ebike.com/<lang>/help-center/error/<code> 302s to the hash-routed SPA shell; the error code itself
  // only exists in GET /v2/error_code (robots.txt disallows /api/* only). Captured body in the adapter fixture.
  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('bosch-ebike-help'), 'utf8')) as {
    inputUrl: string;
    expectedFetchUrl: string;
    mockPayload: string;
  };
  const fetched: string[] = [];
  const res = await executeScrapeCall({
    payload: { url: fx.inputUrl, formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      const u = req.requests[0]!.url;
      fetched.push(u);
      return okFetchReply(u, 'application/json', fx.mockPayload);
    },
  });
  assert.equal(res.status, 200);
  assert.deepEqual(fetched, [fx.expectedFetchUrl]);
  assert.equal(fetched.some((u) => u.includes('/api/')), false, 'must NEVER call /api/* on help.bosch-ebike.com');
  assert.equal(res.body.extractorId, 'bosch-ebike-help');
  const md = String(res.body.markdown ?? '');
  assert.ok(md.includes('6A0004'));
  assert.ok(md.includes('Remove the PowerMore battery and restart your eBike.'));
  assert.ok(md.includes('Allow the battery to slowly warm up to room temperature.'));
  assert.equal(md.includes('Any questions?'), false);
  assert.equal(md.includes('Rate your experience'), false);
  const records = res.body.records as Array<Record<string, unknown>>;
  assert.equal(records?.length, 2);
  assert.deepEqual(
    records.map((r) => [r.generation, r.code, r.severity]),
    [
      ['BES2', '6A0004', 'ERROR'],
      ['BES3', '6A0004', 'CRITICAL_ERROR'],
    ],
  );
});

test('a Bosch help page with a late-loaded block shows that block once', async () => {
  resetIsolateBudgetForTests();
  // With <main>, the orphan S:0 (and the S:2 inside it) stands beside the article. React's $RC removes a slot without
  // its placeholder, so a browser shows only <main>, and so does the spec (DSL v2 batch 55). Without <main> the slots
  // are the page, and S:2 comes out once.

  const orphanNestedWithMain = `<!doctype html><html><body>
    <main><h1>Missing Template Nested</h1><p>Main shell text over twenty characters.</p></main>
    <div hidden id="S:0"><p>OrphanOuter</p><template id="B:2"></template><p>OrphanAfter</p></div>
    <div hidden id="S:2"><p>OrphanInnerS2 Inspect the speed sensor magnet on the rear wheel spoke and ensure the gap is between 5 mm and 17 mm. Check cable routing along the chainstay for pinches or kinks, then restart the Bosch drive unit after tightening.</p></div>
    <script>$RC("B:0","S:0");$RC("B:2","S:2")</script>
  </body></html>`;

  const directWithMain = extractHtmlDocument(orphanNestedWithMain, {
    baseUrl: 'https://help.bosch-ebike.com/us/help-center/ebw-error-codes',
    onlyMainContent: true,
  });
  assert.ok(directWithMain.markdown.includes('Main shell text over twenty characters.'));
  assert.equal(directWithMain.markdown.includes('Orphan'), false);

  const scrapeWithMain = await executeScrapeCall({
    payload: { url: 'https://help.bosch-ebike.com/us/help-center/ebw-error-codes', formats: ['markdown'] },
    env: {},
    executeHubFetch: async (_target, rawBody) => {
      const req = JSON.parse(rawBody) as { requests: Array<{ url: string }> };
      return okFetchReply(req.requests[0]!.url, 'text/html', orphanNestedWithMain);
    },
  });
  assert.equal(scrapeWithMain.status, 200);
  assert.equal(scrapeWithMain.body.detected?.adapter, 'bosch-ebike-help');
  assert.ok(String(scrapeWithMain.body.markdown ?? '').includes('Main shell text over twenty characters.'));
  assert.equal(String(scrapeWithMain.body.markdown ?? '').includes('Orphan'), false);

  const orphanNestedNoMain = `<!doctype html><html><body>
    <div hidden id="S:0"><p>A</p><template id="B:2"></template></div>
    <div hidden id="S:2"><p>OrphanInnerS2</p></div>
    <script>$RC("B:0","S:0");$RC("B:2","S:2")</script>
  </body></html>`;
  const directNoMain = extractHtmlDocument(orphanNestedNoMain, {
    baseUrl: 'https://help.bosch-ebike.com/us/help-center/ebw-error-codes',
    onlyMainContent: true,
  });
  assert.equal(directNoMain.markdown.split('OrphanInnerS2').length - 1, 1);
});

test('AEM pages try .model.json, then .infinity.json, then the HTML', async () => {
  resetIsolateBudgetForTests();

  // 1. govinfo.gov /content/pkg/ non-collision
  const govTwin = resolveSiteExtractorTwin('https://www.govinfo.gov/app/details/CFR-2023-title16-vol2/CFR-2023-title16-vol2-part1500');
  assert.equal(govTwin?.id, 'us-cfr-govinfo');

  // 2. AEM .model.json 404 -> .infinity.json fallback succeeds
  const aemUrl = 'https://aem-brand.example.com/content/site/en/solutions.html';
  const aemInfRes = await executeScrapeCall({
    payload: { url: aemUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req.url.endsWith('.model.json')) {
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({ results: [{ id: req.id, url: req.url, status: 404, outcome: 'http_error' }] }),
        };
      }
      if (req.url.endsWith('.infinity.json')) {
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({ 'jcr:primaryType': 'cq:Page', 'jcr:content': { 'jcr:title': 'Infinity AEM Page', hero: { text: 'Loaded via .infinity.json fallback.' } } }),
            }],
          }),
        };
      }
      throw new Error(`Unexpected fallback fetch ${req.url}`);
    },
  });
  assert.equal(aemInfRes.status, 200);
  assert.equal(aemInfRes.body.extractorId, 'aem');
  assert.ok(String(aemInfRes.body.markdown).includes('Loaded via .infinity.json fallback.'));

  // 3. AEM both .model.json & .infinity.json 404 -> clean HTML fallback
  const aemHtmlFallback = await executeScrapeCall({
    payload: { url: aemUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req.url.endsWith('.model.json') || req.url.endsWith('.infinity.json')) {
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({ results: [{ id: req.id, url: req.url, status: 404, outcome: 'http_error' }] }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: aemUrl,
            finalUrl: aemUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            body: '<!doctype html><html><head><link rel="stylesheet" href="/etc.clientlibs/site.css"/></head><body><main><h1>AEM HTML Fallback</h1><p>Content rendered in HTML.</p></main></body></html>',
          }],
        }),
      };
    },
  });
  assert.equal(aemHtmlFallback.status, 200);
  assert.ok(String(aemHtmlFallback.body.markdown).includes('AEM HTML Fallback'));
});

test('Beamer changelogs load their posts from the same site', async () => {
  resetIsolateBudgetForTests();

  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('changelog-roadmap-pack'), 'utf8'));
  const cannyRes = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
  assert.equal(cannyRes?.extractorId, 'changelog-roadmap-pack');
  for (const needle of fx.expectMarkdownIncludes as string[]) {
    assert.ok(cannyRes?.markdown.includes(needle), `Canny missing ${needle}`);
  }

  // Beamer empty .feature.mockup skeleton MUST NOT be emitted as HTML; instead companion upgrades same-origin to /loadMoreNews (text/html)
  const beamerSkeletonHtml = '<!doctype html><html><head><title>Beamer Changelog</title></head><body data-powered-by="Powered by Beamer - www.getbeamer.com"><script>var _changelogView = true; var _product_id = "mZXqptmd65"; var _language = "EN";</script><div class="feature mockup"><div class="featureDate"><div class="category"></div><span></span></div><h3 class="featureTitle"><a class="redirected"></a></h3><div class="featureContent"></div></div></body></html>';
  assert.equal(postExtractHtml(beamerSkeletonHtml, 'https://app.getbeamer.com/beamer/changelog', ''), null);

  const beamerNewsHtml = '<div class="feature" data-description-id="182023664" data-post-title="Search Filters"><div class="featureDate"><div class="category">Improvement</div><span>2026-11-22</span></div><h3 class="featureTitle"><a href="/p/1">Search Filters</a></h3><div class="featureContent"><p>Filter releases by tag.</p></div></div>';
  let calledLoadMore = false;
  const beamerScrapeRes = await executeScrapeCall({
    payload: { url: 'https://app.getbeamer.com/beamer/changelog', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, rawReq) => {
      const req = JSON.parse(rawReq);
      const u = String(req.requests[0].url);
      if (u.includes('/loadMoreNews')) {
        calledLoadMore = true;
        assert.equal(u, 'https://app.getbeamer.com/loadMoreNews?app_id=mZXqptmd65&language=EN&page=0');
        assert.equal(req.requests[0].kind, 'text');
        assert.equal(req.requests[0].accept, 'text/html');
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: 'bm', url: u, outcome: 'ok', status: 200, contentType: 'text/html', body: beamerNewsHtml }],
          }),
        };
      }
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: 'bm-page', url: u, outcome: 'ok', status: 200, contentType: 'text/html', body: beamerSkeletonHtml }],
        }),
      };
    },
  });
  assert.equal(calledLoadMore, true);
  assert.equal(beamerScrapeRes.status, 200);
  assert.equal(beamerScrapeRes.body.extractorId, 'changelog-roadmap-pack');
  assert.ok(String(beamerScrapeRes.body.markdown).includes('Search Filters'));
  assert.ok(String(beamerScrapeRes.body.markdown).includes('Filter releases by tag.'));
});
