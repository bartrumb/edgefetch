// The hub reads robots.txt for the few requests it makes itself. Nodes have their own reader in Go.
import assert from 'node:assert/strict';
import test from 'node:test';

import { fetchOverflowRobots, isRobotsAllowed, parseOverflowRobotsTxt } from '../src/overflow.ts';

const AGENT = 'EdgeFetch/2.7';
const parse = (text: string) => parseOverflowRobotsTxt(text, AGENT);

test('robots.txt with invisible characters and odd spellings', () => {
  assert.equal(Boolean(parse('User-agent: *\nContent-Signal: ai-input=no\0\n').disallowAiInput), false);
  assert.equal(parse('User-agent: *\nContent-Signal: ai-input=no\0, ai-input=no\n').disallowAiInput, true);
  assert.equal(parse('User-agent: *\n\ufeffContent-Signal: ai-input=no\n').disallowAiInput, true);
  assert.equal(Boolean(parse('User-agent: *\nCONTENT-S\u0130GNAL: ai-input=no\n').disallowAiInput), false);
  assert.equal(parse('User-agent: *\nCrawl-delay: 1_0\n').crawlDelayMs, 0);
});

test('a path cannot be spelled around a robots.txt rule', () => {
  const rules = parse('\u200bUser-agent: *\n\u200bDisallow: /secret\n');
  for (const path of ['/secret', 'secret', '//secret', '/secret;v=1/x', '/secret#frag', '/public/../secret', '/secret/../public']) {
    assert.equal(isRobotsAllowed(rules, path), false, path);
  }
  assert.equal(isRobotsAllowed(rules, '/public/../open'), true);

  const trailing = parse('User-agent: *\nDisallow: /secret\u200b\n');
  assert.equal(isRobotsAllowed(trailing, '/secret'), true);
  assert.equal(isRobotsAllowed(trailing, '/secret%E2%80%8B'), false);
});

test('a robots.txt that never ends is given up at the deadline, and a 503 is tried once more', async () => {
  const never = () => new Promise<never>(() => {});
  const started = performance.now();
  const noAnswer = await fetchOverflowRobots('https://slow-headers.example.com', AGENT, never, Date.now() + 100);
  await fetchOverflowRobots(
    'https://slow-body.example.com',
    AGENT,
    async () => new Response(new ReadableStream({ pull: never }), { headers: { 'content-type': 'text/plain' } }),
    Date.now() + 100,
  );
  assert.equal(noAnswer.unreachable, true);
  assert.ok(performance.now() - started < 1_500);

  let tries = 0;
  const flaky = await fetchOverflowRobots(
    'https://flaky.example.com',
    AGENT,
    async () => (++tries === 1 ? new Response('busy', { status: 503 }) : new Response('User-agent: *\nAllow: /\n')),
    Date.now() + 5_000,
  );
  assert.equal(tries, 2);
  assert.equal(flaky.unreachable, false);
});
