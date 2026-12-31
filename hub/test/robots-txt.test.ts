// The hub reads robots.txt only for the requests it makes with an API key. Nodes read it for all others. Both use the
// rules in Go's internal/politeness, whose tests run the same corpus.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';

import { checkRobotsTxt } from '../src/robots.ts';

const AGENT = 'EdgeFetch/2.7';
const UNREACHABLE = /^robots_unreachable: /;

type Answer = () => Response | Promise<Response>;

/** Asks for /page of a site whose robots.txt requests get these answers in turn; the last one repeats. */
async function check(answers: Answer | Answer[], { path = '/page', ms = 5_000, agent = AGENT, selfHost = '', origin = 'https://shop.example.com' } = {}) {
  const asked: string[] = [];
  const list = [answers].flat();
  const fetchFn = (async (input: string) => {
    asked.push(input);
    return list[Math.min(asked.length, list.length) - 1]!();
  }) as typeof fetch;
  return { verdict: await checkRobotsTxt(new URL(path, origin), agent, fetchFn, Date.now() + ms, selfHost), asked };
}

const file = (text: string): Answer => () => new Response(text);
const status = (code: number): Answer => () => new Response(null, { status: code });
const redirect = (location?: string): Answer => () => new Response(null, { status: 302, headers: location ? { location } : {} });

test('Go decides what robots.txt allows', async () => {
  const corpus = JSON.parse(
    readFileSync(resolve(process.env.EDGEFETCH_HUB_ROOT ?? process.cwd(), 'test', 'fixtures', 'robots-parity-corpus.json'), 'utf8'),
  ) as Array<{ id: string; robots: string; ua: string; disallowAiInput: boolean; checks: Array<{ path: string; allowed: boolean }> }>;
  let checks = 0;
  for (const tc of corpus) {
    for (const { path, allowed } of tc.checks) {
      // As a page address has it: a leading slash, "." and ".." resolved, no fragment.
      if (!path.startsWith('/') || path.startsWith('//') || new URL(path, 'https://shop.example.com').pathname !== path) continue;
      const { verdict } = await check(file(tc.robots), { path, agent: tc.ua });
      assert.equal(verdict.allowed, allowed, `[${tc.id}] ${path}`);
      checks++;
    }
  }
  assert.ok(checks >= 40, `only ${checks} checks`);
});

test('a refusal says why', async () => {
  const rules = 'User-agent: *\nDisallow: /private\n';
  assert.deepEqual((await check(file(rules), { path: '/private/a?b=1' })).verdict, { allowed: false, reason: 'robots.txt disallowed /private/a' });
  assert.deepEqual((await check(file(rules), { path: '/open' })).verdict, { allowed: true });
  assert.deepEqual((await check(file('User-agent: *\nAllow: /\nContent-Signal: search=yes, ai-input=no\n'))).verdict, {
    allowed: false,
    reason: 'content-signal: ai-input=no in robots.txt',
  });
});

test('a missing robots.txt allows the page, and so does one that cannot be reached; a busy server refuses it', async () => {
  for (const code of [400, 401, 403, 404, 410]) assert.equal((await check(status(code))).verdict.allowed, true, String(code));
  assert.equal((await check(() => new Response('made', { status: 201 }))).verdict.allowed, true);
  for (const code of [304, 429, 500, 503]) {
    const { verdict } = await check(status(code));
    assert.equal(verdict.allowed, false, String(code));
    assert.match(verdict.reason, UNREACHABLE);
    assert.match(verdict.reason, new RegExp(`HTTP ${code}\\b`));
  }
  for (const problem of [new Error('connection reset'), 'not an Error']) {
    assert.deepEqual((await check(() => Promise.reject(problem))).verdict, { allowed: true });
  }
});

test('a busy server is asked once more', async () => {
  const flaky = await check([status(503), file('User-agent: *\nAllow: /\n')]);
  assert.equal(flaky.verdict.allowed, true);
  assert.equal(flaky.asked.length, 2);
  assert.equal((await check(status(502))).asked.length, 2);
  assert.equal((await check(status(500))).asked.length, 1);
  assert.equal((await check(status(503), { ms: 300 })).asked.length, 1, 'no time left for a second try');
});

test('redirects are followed to public https addresses, five at most', async () => {
  const followed = await check([redirect('/rules/robots.txt'), file('User-agent: *\nDisallow: /\n')]);
  assert.equal(followed.verdict.allowed, false);
  assert.deepEqual(followed.asked, ['https://shop.example.com/robots.txt', 'https://shop.example.com/rules/robots.txt']);

  const endless = await check([
    redirect('https://shop.example.com/again-1'),
    redirect('https://shop.example.com/again-2'),
    redirect('https://shop.example.com/again-3'),
    redirect('https://shop.example.com/again-4'),
    redirect('https://shop.example.com/again-5'),
    redirect('https://shop.example.com/again-6'),
  ]);
  assert.equal(endless.asked.length, 6);
  assert.equal(endless.verdict.allowed, true, 'RFC 9309, 2.3.1.2');

  const loop = await check(redirect('https://shop.example.com/again'));
  assert.equal(loop.asked.length, 2);
  assert.ok(!loop.verdict.allowed && UNREACHABLE.test(loop.verdict.reason), 'redirect loop fails closed');

  const sameHostDowngrade = await check(redirect('http://shop.example.com/'));
  assert.equal(sameHostDowngrade.asked.length, 2);
  assert.ok(!sameHostDowngrade.verdict.allowed && UNREACHABLE.test(sameHostDowngrade.verdict.reason), 'same-host HTTPS->HTTP upgrade loop fails closed');

  // Matches internal/politeness/robotsanswer_test.go: empty Location allows, malformed non-empty Location and self subdomains refuse.
  assert.deepEqual((await check(redirect(undefined))).verdict, { allowed: true });
  for (const target of ['http://[bad', 'http://other.example.com/', 'https://127.0.0.1/', 'https://shop.example.com:8443/', 'https://u:p@shop.example.com/', 'https://hub.example.net/', 'https://sub.hub.example.net/']) {
    const { verdict, asked } = await check(redirect(target), { selfHost: 'hub.example.net' });
    assert.ok(!verdict.allowed && UNREACHABLE.test(verdict.reason), String(target));
    assert.equal(asked.length, 1, String(target));
  }
});

test('only the missing DNS name of the site itself means that the site is gone', async () => {
  const gone: Answer = () => Promise.reject(new Error('getaddrinfo ENOTFOUND shop.example.com'));
  const own = (await check(gone)).verdict;
  assert.ok(!own.allowed && own.dnsNotFound === true);
  assert.deepEqual((await check([redirect('https://cdn.example.net/robots.txt'), gone])).verdict, { allowed: true });
});

test('a robots.txt that does not arrive in time blocks nothing, but whole lines that arrived count', async () => {
  const never = () => new Promise<never>(() => {});
  const started = performance.now();
  const half = (text: string) => () => {
    let sent = false;
    return new Response(
      new ReadableStream({
        pull(c) {
          if (sent) return never();
          sent = true;
          c.enqueue(new TextEncoder().encode(text));
        },
      }),
    );
  };
  const silent = () => new Response(new ReadableStream({ pull: never }));
  for (const answer of [never, silent, half('User-agent: *\nAllow: /\n'), half('User-agent: *\nDisallow: /')]) {
    assert.deepEqual((await check(answer, { ms: 100 })).verdict, { allowed: true });
  }
  assert.equal((await check(half('User-agent: *\nDisallow: /page\nDisal'), { ms: 100 })).verdict.allowed, false);
  assert.ok(performance.now() - started < 2_000);

  const late = await check(file(''), { ms: -10 });
  assert.equal(late.verdict.allowed, false);
  assert.ok(!late.verdict.allowed && UNREACHABLE.test(late.verdict.reason));
  assert.equal(late.asked.length, 0);
});

test('a file over 1 MiB counts up to its last whole line', async () => {
  const start = 'User-agent: *\nDisallow: /\n';
  const filler = '#'.repeat(1_048_576 - start.length - 'Allow: /'.length - 1);
  // The limit falls after "Allow: /", which would open the whole site.
  assert.equal((await check(file(`${start}${filler}\nAllow: /public-docs`), { path: '/secret' })).verdict.allowed, false);

  let pulled = 0;
  const endless = () =>
    new Response(
      new ReadableStream({
        pull(c) {
          pulled++;
          c.enqueue(new TextEncoder().encode(`${'#'.repeat(65_535)}\n`));
        },
      }),
    );
  assert.equal((await check(endless)).verdict.allowed, true);
  assert.ok(pulled < 30, `read ${pulled} parts`);
});

test('a mid-stream read error on a 200 robots.txt fails closed', async () => {
  const brokenStream = () => {
    let sent = false;
    return new Response(
      new ReadableStream({
        pull(c) {
          if (!sent) {
            sent = true;
            c.enqueue(new TextEncoder().encode('User-agent: *\n'));
            return;
          }
          c.error(new Error('TCP RST'));
        },
      }),
      { status: 200 },
    );
  };
  const { verdict } = await check(brokenStream);
  assert.equal(verdict.allowed, false);
  assert.match(verdict.reason, UNREACHABLE);
});

test('fetching /robots.txt itself is always allowed per RFC 9309', async () => {
  const { verdict, asked } = await check(file('User-agent: *\nDisallow: /\n'), { path: '/robots.txt' });
  assert.deepEqual(verdict, { allowed: true });
  assert.equal(asked.length, 0);
});
