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

export function computeRotDiff(baseline, current) {
  const baseMap = baseline?.adapters || {};
  const curMap = current?.adapters || {};
  const regressions = [];
  const recoveries = [];
  const broken = [];

  for (const id of Object.keys(curMap).sort()) {
    const prev = baseMap[id]?.status || 'unknown';
    const next = curMap[id]?.status || 'unknown';
    if (next === 'broken') broken.push(id);
    if (prev === 'works' && next === 'broken') regressions.push(id);
    if (prev === 'broken' && next === 'works') recoveries.push(id);
  }
  return {
    checkedAt: current?.checkedAt || new Date().toISOString().slice(0, 10),
    total: Number(current?.total || Object.keys(curMap).length),
    summary: current?.summary || {},
    regressions,
    recoveries,
    broken,
  };
}

export function renderMarkdownReport(diff, runUrl = '') {
  const s = diff.summary || {};
  const lines = [
    `## Weekly Automated Adapter Live Health Report (${diff.checkedAt})`,
    '',
    `Probed **${diff.total}** declarative adapters under default keyless settings (\`extractorId === adapter.id\` required).`,
    '',
    '| Status | Count |',
    '|---|---:|',
    `| \`works\` | ${s.works ?? 0} |`,
    `| \`needs_key\` | ${s.needs_key ?? 0} |`,
    `| \`blocked_by_site\` | ${s.blocked_by_site ?? 0} |`,
    `| \`robots\` | ${s.robots ?? 0} |`,
    `| \`broken\` | ${s.broken ?? 0} |`,
    '',
  ];
  if (diff.regressions.length > 0) {
    lines.push(`### New Regressions (\`works\` -> \`broken\`, ${diff.regressions.length})`, '');
    for (const id of diff.regressions) lines.push(`- \`${id}\``);
    lines.push('');
  } else {
    lines.push('### New Regressions', '', 'None since baseline.', '');
  }
  if (diff.recoveries.length > 0) {
    lines.push(`### Recoveries (\`broken\` -> \`works\`, ${diff.recoveries.length})`, '');
    for (const id of diff.recoveries) lines.push(`- \`${id}\``);
    lines.push('');
  }
  if (diff.broken.length > 0) {
    lines.push(`### Currently Broken (${diff.broken.length})`, '');
    for (const id of diff.broken) lines.push(`- \`${id}\``);
    lines.push('');
  }
  if (runUrl) {
    lines.push(`Workflow run: ${runUrl}`, '');
  }
  return `${lines.join('\n')}`;
}

const args = process.argv.slice(2);
if (args.includes('--self-test')) {
  const d = computeRotDiff(
    { adapters: { a: { status: 'works' }, b: { status: 'broken' }, c: { status: 'works' } } },
    {
      checkedAt: '2026-12-26',
      total: 3,
      summary: { works: 2, needs_key: 0, blocked_by_site: 0, robots: 0, broken: 1 },
      adapters: { a: { status: 'broken' }, b: { status: 'works' }, c: { status: 'works' } },
    },
  );
  assert.deepEqual(d.regressions, ['a']);
  assert.deepEqual(d.recoveries, ['b']);
  assert.deepEqual(d.broken, ['a']);
  const md = renderMarkdownReport(d, 'https://example.invalid/run/1');
  assert.ok(md.includes('`a`') && md.includes('`b`') && md.includes('2026-12-26'));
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

if (!currentPath || !outMd || !outJson) {
  console.error('Required: --current <file> --out-md <file> --out-json <file>');
  process.exit(2);
}

const baseline = JSON.parse(readFileSync(baselinePath, 'utf8'));
const current = JSON.parse(readFileSync(currentPath, 'utf8'));
const diff = computeRotDiff(baseline, current);
writeFileSync(outMd, renderMarkdownReport(diff, runUrl));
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
      regressions: diff.regressions,
      broken: diff.broken,
    },
    null,
    2,
  )}\n`,
);
console.log(`Rot report written: regressions=${diff.regressions.length} broken=${diff.broken.length} recoveries=${diff.recoveries.length}`);
