#!/usr/bin/env node
/**
 * Compares a fresh live-status.json sweep against the committed docs/adapters/live-status.json
 * baseline and writes a Markdown health report + JSON summary for the automated weekly monitor.
 *
 * Usage:
 *   node scripts/adapter-rot-report.mjs --baseline docs/adapters/live-status.json --current /tmp/live-status.json --out-md /tmp/report.md --out-json /tmp/summary.json
 *   node scripts/adapter-rot-report.mjs --self-test
 */
import assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export function computeRotDiff(baseline, current) {
  const baseMap = baseline?.adapters || {};
  const curMap = current?.adapters || {};
  const regressions = [];
  const recoveries = [];
  const broken = [];
  const upstreamOutages = [];
  const robots = [];
  const blocked = [];
  const details = {};

  for (const id of Object.keys(curMap).sort()) {
    const prev = baseMap[id]?.status || 'unknown';
    const next = curMap[id]?.status || 'unknown';
    if (next === 'broken') {
      broken.push(id);
      if (curMap[id]?.detail?.upstreamOutage === true) upstreamOutages.push(id);
    }
    if (next === 'robots') robots.push(id);
    if (next === 'blocked_by_site') blocked.push(id);
    if (prev === 'works' && next !== 'works') regressions.push(id);
    if (prev === 'broken' && next === 'works') recoveries.push(id);
    if (next === 'broken' || next === 'robots' || next === 'blocked_by_site' || (prev === 'works' && next !== 'works')) {
      details[id] = { ...(curMap[id]?.detail || {}), from: prev, to: next };
    }
  }
  return {
    checkedAt: current?.checkedAt || new Date().toISOString().slice(0, 10),
    total: Number(current?.total || Object.keys(curMap).length),
    summary: current?.summary || {},
    regressions,
    recoveries,
    broken,
    upstreamOutages,
    robots,
    blocked,
    details,
  };
}

/**
 * Makes a value safe to print in a GitHub issue or pull request body: no HTML, link, image, table or code markup,
 * no link GitHub would create by itself (a scheme, `www.`, `mailto:`), no @mention and no #reference. Text read
 * from a page or a tool answer can sit directly after a letter, digit or underscore, so nothing here depends on a
 * word boundary.
 */
export function sanitizeReportText(value) {
  return String(value ?? '')
    .replace(/[\u0000-\u001f\u007f]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/#/g, '&#35;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/@/g, '&#64;')
    .replace(/`/g, '&#96;')
    .replace(/\[/g, '&#91;')
    .replace(/\]/g, '&#93;')
    .replace(/\(/g, '&#40;')
    .replace(/\)/g, '&#41;')
    .replace(/\|/g, '&#124;')
    .replace(/:\/\//g, '&#58;//')
    .replace(/(mailto|xmpp):/gi, '$1&#58;')
    .replace(/www\./gi, 'www&#46;')
    .replace(/GH-(\d)/gi, 'GH&#45;$1');
}

/** Prints a value from a sweep or repair report as inline code. */
export function reportCode(value) {
  return `\`${sanitizeReportText(value)}\``;
}

function reportCount(value) {
  const n = Number(value ?? 0);
  return Number.isFinite(n) ? String(n) : '0';
}

function formatDetailLine(id, details) {
  const d = details?.[id];
  if (!d) return `- ${reportCode(id)}`;
  const parts = [];
  if (d.to) parts.push(`to=${sanitizeReportText(d.to)}`);
  if (d.outcome) parts.push(`outcome=${sanitizeReportText(d.outcome)}`);
  if (d.status) parts.push(`status=${sanitizeReportText(d.status)}`);
  if (d.extractorId) parts.push(`extractorId=${sanitizeReportText(d.extractorId)}`);
  if (d.title) parts.push(`title=${JSON.stringify(sanitizeReportText(d.title))}`);
  if (d.problem) parts.push(`problem=${JSON.stringify(sanitizeReportText(d.problem))}`);
  if (d.workingFallbackUrl) parts.push(`workingFallbackUrl=${JSON.stringify(sanitizeReportText(d.workingFallbackUrl))}`);
  const suffix = d.upstreamOutage ? ' [upstream 5xx/timeout outage]' : '';
  return parts.length > 0 ? `- ${reportCode(id)} — ${parts.join(', ')}${suffix}` : `- ${reportCode(id)}${suffix}`;
}

export function renderMarkdownReport(diff, runUrl = '', mode = 'cli') {
  const s = diff.summary || {};
  const viaLabel = mode === 'hub' ? 'via EdgeFetch Hub (residential nodes)' : 'via local CLI';
  const lines = [
    `## Weekly Automated Adapter Live Health Report (${sanitizeReportText(diff.checkedAt)})`,
    '',
    `Probed **${reportCount(diff.total)}** declarative adapters ${viaLabel} under default keyless settings (\`extractorId === adapter.id\` required).`,
    '',
    '| Status | Count |',
    '|---|---:|',
    `| \`works\` | ${reportCount(s.works)} |`,
    `| \`needs_key\` | ${reportCount(s.needs_key)} |`,
    `| \`blocked_by_site\` | ${reportCount(s.blocked_by_site)} |`,
    `| \`robots\` | ${reportCount(s.robots)} |`,
    `| \`broken\` | ${reportCount(s.broken)} |`,
    '',
  ];
  if (diff.regressions.length > 0) {
    lines.push(`### New Regressions (\`works\` -> non-\`works\`, ${diff.regressions.length})`, '');
    for (const id of diff.regressions) lines.push(formatDetailLine(id, diff.details));
    lines.push('');
  } else {
    lines.push('### New Regressions', '', 'None since baseline.', '');
  }
  if (diff.recoveries.length > 0) {
    lines.push(`### Recoveries (\`broken\` -> \`works\`, ${diff.recoveries.length})`, '');
    for (const id of diff.recoveries) lines.push(`- ${reportCode(id)}`);
    lines.push('');
  }
  if (diff.robots?.length > 0) {
    lines.push(`### Disallowed by robots.txt (${diff.robots.length})`, '');
    for (const id of diff.robots) lines.push(formatDetailLine(id, diff.details));
    lines.push('');
  }
  if (diff.blocked?.length > 0) {
    lines.push(`### Blocked by Site (${diff.blocked.length})`, '');
    for (const id of diff.blocked) lines.push(formatDetailLine(id, diff.details));
    lines.push('');
  }
  if (diff.broken.length > 0) {
    const outageNote = diff.upstreamOutages?.length > 0
      ? ` — ${diff.upstreamOutages.length} upstream 5xx/timeout outage`
      : '';
    lines.push(`### Currently Broken (${diff.broken.length}${outageNote})`, '');
    for (const id of diff.broken) lines.push(formatDetailLine(id, diff.details));
    lines.push('');
  }
  if (runUrl) {
    lines.push(`Workflow run: ${runUrl}`, '');
  }
  return `${lines.join('\n')}`;
}

const isMain = Boolean(process.argv[1]) && resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isMain) {
  const args = process.argv.slice(2);
  if (args.includes('--self-test')) {
    const d = computeRotDiff(
      { adapters: { a: { status: 'works' }, b: { status: 'broken' }, c: { status: 'works' }, o: { status: 'works' }, r: { status: 'works' }, w: { status: 'works' } } },
      {
        checkedAt: '2026-12-26',
        total: 6,
        summary: { works: 2, needs_key: 0, blocked_by_site: 1, robots: 1, broken: 2 },
        adapters: {
          a: { status: 'broken', detail: { outcome: 'ok', status: 200, extractorId: 'generic', title: 'Bad', problem: '', workingFallbackUrl: 'https://example.com/ok' } },
          b: { status: 'works' },
          c: { status: 'works' },
          o: { status: 'broken', detail: { outcome: 'http_error', status: 502, extractorId: '', title: '', problem: 'HTTP 502', upstreamOutage: true } },
          r: { status: 'robots', detail: { outcome: 'robots', status: 0, extractorId: '', title: '', problem: 'robots_disallowed' } },
          w: { status: 'blocked_by_site', detail: { outcome: 'challenge', status: 403, extractorId: '', title: '', problem: 'Cloudflare challenge' } },
        },
      },
    );
    assert.deepEqual(d.regressions, ['a', 'o', 'r', 'w']);
    assert.deepEqual(d.recoveries, ['b']);
    assert.deepEqual(d.broken, ['a', 'o']);
    assert.deepEqual(d.upstreamOutages, ['o']);
    assert.deepEqual(d.robots, ['r']);
    assert.deepEqual(d.blocked, ['w']);
    const md = renderMarkdownReport(d, 'https://example.invalid/run/1');
    assert.ok(md.includes('`a` — to=broken, outcome=ok, status=200, extractorId=generic, title="Bad", workingFallbackUrl="https&#58;//example.com/ok"'));
    assert.ok(md.includes('### Currently Broken (2 — 1 upstream 5xx/timeout outage)'));
    assert.ok(md.includes('`o` — to=broken, outcome=http_error, status=502, problem="HTTP 502" [upstream 5xx/timeout outage]'));
    assert.ok(md.includes('`w` — to=blocked_by_site, outcome=challenge, status=403, problem="Cloudflare challenge"'));
    assert.ok(md.includes('### Blocked by Site (1)'));
    assert.ok(md.includes('### Disallowed by robots.txt (1)'));
    assert.ok(md.includes('`r` — to=robots, outcome=robots, problem="robots_disallowed"'));
    assert.ok(md.includes('`b`') && md.includes('2026-12-26'));

    const escaped = computeRotDiff(
      { adapters: { x: { status: 'works' } } },
      {
        checkedAt: '2026-12-29',
        total: 1,
        summary: { works: 0, needs_key: 0, blocked_by_site: 0, robots: 0, broken: 1 },
        adapters: {
          x: {
            status: 'broken',
            detail: {
              outcome: 'ok',
              status: 200,
              extractorId: 'bad`id|x',
              title: '<!-- adapter-rot-state: {} --> @user',
              problem: '![img](https://example.invalid/p)\nline2',
              workingFallbackUrl: 'https://example.com/ok',
            },
          },
        },
      },
    );
    const escapedMd = renderMarkdownReport(escaped);
    assert.ok(!escapedMd.includes('<!-- adapter-rot-state:'));
    assert.ok(!escapedMd.includes('@user'));
    assert.ok(!escapedMd.includes('![img](https://example.invalid/p)'));
    assert.ok(escapedMd.includes('&lt;!-- adapter-rot-state: {} --&gt; &#64;user'));
    assert.ok(escapedMd.includes('!&#91;img&#93;&#40;https&#58;//example.invalid/p&#41; line2'));
    assert.ok(escapedMd.includes('extractorId=bad&#96;id&#124;x'));
    assert.ok(escapedMd.includes('workingFallbackUrl="https&#58;//example.com/ok"'));
    const refSafe = sanitizeReportText('See https://example.org/a www.example.org #12 org/repo#34 GH-56');
    assert.ok(!refSafe.includes('https://') && !refSafe.includes('www.') && !refSafe.includes('#12') && !refSafe.includes('GH-56'));
    console.log('adapter-rot-report self-test passed');
    process.exit(0);
  }

  const flag = (name) => {
    const i = args.indexOf(name);
    return i >= 0 && i + 1 < args.length ? args[i + 1] : '';
  };

  const baselinePath = flag('--baseline') || 'docs/adapters/live-status.json';
  const currentPath = flag('--current');
  const outMd = flag('--out-md');
  const outJson = flag('--out-json');
  const runUrl = flag('--run-url') || '';
  const mode = flag('--mode') === 'hub' ? 'hub' : 'cli';

  if (!currentPath || !outMd || !outJson) {
    console.error('Required: --current <file> --out-md <file> --out-json <file>');
    process.exit(2);
  }

  const baseline = JSON.parse(readFileSync(baselinePath, 'utf8'));
  const current = JSON.parse(readFileSync(currentPath, 'utf8'));
  const diff = computeRotDiff(baseline, current);
  writeFileSync(outMd, renderMarkdownReport(diff, runUrl, mode));
  writeFileSync(
    outJson,
    `${JSON.stringify(
      {
        checkedAt: diff.checkedAt,
        total: diff.total,
        summary: diff.summary,
        regressionsCount: diff.regressions.length,
        recoveriesCount: diff.recoveries.length,
        brokenCount: diff.broken.length,
        upstreamOutagesCount: diff.upstreamOutages.length,
        robotsCount: diff.robots.length,
        blockedCount: diff.blocked.length,
        regressions: diff.regressions,
        broken: diff.broken,
        upstreamOutages: diff.upstreamOutages,
        robots: diff.robots,
        blocked: diff.blocked,
        details: diff.details,
      },
      null,
      2,
    )}\n`,
  );
  console.log(`Rot report written: regressions=${diff.regressions.length} broken=${diff.broken.length} upstreamOutages=${diff.upstreamOutages.length} recoveries=${diff.recoveries.length}`);
}
