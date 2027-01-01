import assert from 'node:assert/strict';
import test from 'node:test';

import { renderAutoHealFooter } from './adapter-auto-heal.mjs';
import { computeRotDiff, renderMarkdownReport, reportCode, sanitizeReportText } from './adapter-rot-report.mjs';

// What GitHub would turn into a link, a mention, a reference or markup if it were left in a report.
const LIVE_MARKUP = /:\/\/|www\.|mailto:|xmpp:|@|#\d|GH-\d|[<>`[\]()|]/i;

test('sanitizeReportText leaves nothing GitHub would link, with or without a word boundary', () => {
  const inputs = [
    'plain https://other.example/x',
    '1https://other.example/x',
    '_https://other.example/x',
    'xhttp://other.example/x',
    'HTTPS://other.example',
    'ftp://other.example/x',
    '_ftp://other.example/x',
    'www.other.example',
    '_www.other.example',
    '9WWW.other.example',
    'mailto:a@other.example',
    '_MAILTO:a@other.example',
    'xmpp:a@other.example',
    '@octocat',
    'x@octocat',
    'org/repo#12 #12 _#12',
    'GH-12 gh-12 xGH-12',
    '<img src=x> <!-- note -->',
    '[t](https://other.example) ![i](//other.example)',
    '`code` | cell |',
  ];
  for (const input of inputs) {
    const out = sanitizeReportText(input);
    assert.doesNotMatch(out.replace(/&#\d+;|&lt;|&gt;/g, ''), LIVE_MARKUP, `${JSON.stringify(input)} => ${JSON.stringify(out)}`);
  }
});

test('sanitizeReportText keeps ordinary text readable and is stable on its own output', () => {
  assert.equal(sanitizeReportText('HTTP 502 from upstream'), 'HTTP 502 from upstream');
  assert.equal(sanitizeReportText('llm_repaired'), 'llm_repaired');
  assert.equal(sanitizeReportText('a\nb\r\n\tc'), 'a b c');
  assert.equal(sanitizeReportText('1https://other.example'), '1https&#58;//other.example');
  assert.equal(sanitizeReportText('_www.other.example'), '_www&#46;other.example');
  assert.equal(sanitizeReportText('mailto:a'), 'mailto&#58;a');
  assert.equal(reportCode('alpha-api'), '`alpha-api`');
  // A value that already holds an entity is shown as written, not turned back into the character.
  assert.equal(sanitizeReportText('&#64;octocat'), '&&#35;64;octocat');
});

test('the health report escapes every field of a sweep entry', () => {
  const hostile = '@octocat #1 <b> [s](https://other.example) `x` _www.other.example';
  const diff = computeRotDiff(
    { adapters: { x: { status: 'works' }, 'y` @octocat': { status: 'broken' } } },
    {
      checkedAt: '2026-12-31 @octocat',
      total: '1 <b>',
      summary: { broken: '1 @octocat' },
      adapters: {
        x: {
          status: `broken ${hostile}`,
          detail: { outcome: hostile, status: hostile, extractorId: hostile, title: hostile, problem: hostile, workingFallbackUrl: hostile },
        },
        'y` @octocat': { status: 'works' },
      },
    },
  );
  const md = renderMarkdownReport(diff);
  for (const line of md.split('\n')) {
    assert.doesNotMatch(line, /@octocat|#1\b|<b>|\]\(|:\/\/|www\./, line);
  }
  const detail = md.split('\n').find((l) => l.startsWith('- `x`'));
  assert.ok(detail, 'detail line for x');
  assert.match(detail, /outcome=&#64;octocat &#35;1 &lt;b&gt;/);
  assert.match(detail, /status=&#64;octocat/);
  assert.match(detail, /to=broken &#64;octocat/);
  assert.ok(md.includes('- `y&#96; &#64;octocat`'), 'recovered id is escaped');
});

test('the auto-heal footer escapes id, action, reason and verification of every entry', () => {
  const hostile = 'x` @octocat <b>#1 [a](https://other.example)';
  const footer = renderAutoHealFooter(
    {
      actions: [
        { applied: true, id: hostile, action: hostile, explanation: hostile, liveVerification: hostile },
        { applied: false, id: hostile, action: hostile, reason: hostile },
      ],
      skipped: [{ id: hostile, reason: hostile }],
    },
    { prUrl: '' },
  );
  assert.doesNotMatch(footer, /@octocat|<b>|#1\b|\]\(|:\/\//);
  assert.equal(footer.split('&#64;octocat').length - 1, 9, 'every printed field went through the sanitiser');
});
