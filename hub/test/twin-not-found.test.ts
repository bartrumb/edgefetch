import './helpers/fake-node';
import assert from 'node:assert/strict';
import test from 'node:test';

import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';

const PAGE = 'https://help.bosch-ebike.com/en/help-center/error/FFFFFE';

/** The error-code endpoint answers 404 with `body`; the page itself answers 200 with a menu. */
function node(body: string) {
  const asked: string[] = [];
  return {
    asked,
    executeHubFetch: async (_target: string, rawBody: string) => {
      const requests = (JSON.parse(rawBody) as { requests: Array<{ id: string; url: string }> }).requests;
      asked.push(...requests.map((r) => r.url));
      return {
        status: 200,
        via: 'agent:n',
        bodyText: JSON.stringify({
          results: requests.map((r) =>
            r.url === PAGE
              ? { id: r.id, url: r.url, status: 200, outcome: 'ok', contentType: 'text/html', body: `<html><head><title>Help</title></head><body><main><h1>Help</h1><p>${'Some help text for riders. '.repeat(20)}</p></main></body></html>` }
              : { id: r.id, url: r.url, status: 404, outcome: 'not_found', contentType: 'application/json', body },
          ),
        }),
      };
    },
  };
}

test('an adapter endpoint that says the entry does not exist is the final answer', async () => {
  const unknown = '{"internalcode":4040,"message":"Error Code not found","statusCode":404}';
  const s = node(unknown);
  const out = await executeScrapeCall({ payload: { url: PAGE }, env: {}, executeHubFetch: s.executeHubFetch });
  assert.equal(out.status, 422, JSON.stringify(out.body));
  assert.equal(out.body.outcome, 'not_found');
  assert.equal(s.asked.length, 1, JSON.stringify(s.asked));

  const e = node(unknown);
  const ext = await executeExtractCall({ payload: { urls: [PAGE] }, env: {}, executeHubFetch: e.executeHubFetch } as never);
  assert.equal(e.asked.length, 1, JSON.stringify(e.asked));
  assert.match(JSON.stringify(ext.body), /not_found/);
});

test('any other 404 of an adapter endpoint still reads the page', async () => {
  const s = node('{"message":"no route matched"}');
  await executeScrapeCall({ payload: { url: PAGE }, env: {}, executeHubFetch: s.executeHubFetch });
  assert.ok(s.asked.includes(PAGE), JSON.stringify(s.asked));
});

// NEOGOV answers an unknown agency with a short 200 error document instead of a 404. Before, the spec produced nothing
// (twin_unformatted) and the careers page, which redirects to the site's home page, came back as a successful scrape.
test('a short 200 error document with the notFoundText is the same final answer', async () => {
  const page = 'https://www.schooljobs.com/careers/lausd';
  const errDoc =
    '\ufeff<?xml version="1.0" encoding="utf-8"?>\r\n<Error>Invalid agency or RSS feed not enabled, please specify a valid agency key.</Error>';
  const asked: string[] = [];
  const executeHubFetch = async (_target: string, rawBody: string) => {
    const requests = (JSON.parse(rawBody) as { requests: Array<{ id: string; url: string }> }).requests;
    asked.push(...requests.map((r) => r.url));
    return {
      status: 200,
      via: 'agent:n',
      bodyText: JSON.stringify({
        results: requests.map((r) =>
          r.url === page
            ? { id: r.id, url: r.url, finalUrl: 'https://www.governmentjobs.com/', status: 200, outcome: 'ok', contentType: 'text/html', body: '<html><head><title>GovernmentJobs</title></head><body><main><h1>Find Your Career</h1></main></body></html>' }
            : { id: r.id, url: r.url, status: 200, outcome: 'ok', contentType: 'text/xml', body: errDoc },
        ),
      }),
    };
  };
  const out = await executeScrapeCall({ payload: { url: page }, env: {}, executeHubFetch });
  assert.equal(out.status, 422, JSON.stringify(out.body));
  assert.equal(out.body.outcome, 'not_found');
  assert.ok(!asked.includes(page), JSON.stringify(asked));
});
