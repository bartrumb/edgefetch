import assert from 'node:assert/strict';
import test from 'node:test';
import { MAX_SPAN_PROBLEM_CHARS, buildCrawlChildSpans } from '../src/crawl-spans.ts';

test('buildCrawlChildSpans carries the node classifier problem as bounded, sanitized crawler.problem', () => {
  const spans = buildCrawlChildSpans({
    traceId: '55555555555555555555555555555555',
    parentSpanId: 'eeeeeeeeeeeeeeee',
    via: 'agent:node-1',
    endTimeMs: 1_700_000_000_000,
    replyText: JSON.stringify({
      results: [
        {
          url: 'https://store.example/products.json?limit=250&page=2',
          kind: 'feed',
          status: 429,
          outcome: 'rate_limited',
          problem: 'HTTP 429',
        },
        {
          url: 'https://blocked.example/page',
          kind: 'page',
          status: 0,
          outcome: 'stop',
          problem:
            'robots_unreachable: Get "https://blocked.example/robots.txt?sig=SECRET_SIG#frag":\ncontext deadline exceeded',
        },
        { url: 'https://long.example/', kind: 'page', status: 403, outcome: 'challenge', problem: 'x'.repeat(5000) },
        { url: 'https://ok.example/', kind: 'page', status: 200, outcome: 'ok', problem: '' },
      ],
    }),
  });
  assert.equal(spans.length, 4);

  assert.equal(spans[0]!.name, 'edgefetch.fetch.feed');
  assert.equal(spans[0]!.attributes?.['crawler.outcome'], 'rate_limited');
  assert.equal(spans[0]!.attributes?.['crawler.problem'], 'HTTP 429');

  const robots = String(spans[1]!.attributes?.['crawler.problem']);
  assert.ok(robots.startsWith('robots_unreachable: '), robots);
  assert.ok(robots.includes('blocked.example/robots.txt'), robots);
  assert.ok(robots.includes('context deadline exceeded'), robots);
  assert.ok(!robots.includes('SECRET_SIG') && !robots.includes('?') && !robots.includes('#frag'), robots);
  assert.ok(!robots.includes('\n'), robots);

  assert.equal(String(spans[2]!.attributes?.['crawler.problem']).length, MAX_SPAN_PROBLEM_CHARS);
  assert.equal(MAX_SPAN_PROBLEM_CHARS, 200);

  assert.equal(spans[3]!.attributes?.['crawler.problem'], undefined);
});
