#!/usr/bin/env node
/**
 * Deterministic strict live probe runner for declarative adapters.
 *
 * Probes each adapter's first exampleUrl through a running EdgeFetch Hub (or local `edgefetch scrape --json`)
 * with robots.txt enabled and zero API keys (default keyless configuration), classifying each result as:
 *   works | needs_key | blocked_by_site | robots | broken
 *
 * Usage:
 *   EDGEFETCH_URL=http://127.0.0.1:8787 CALLER_TOKEN=... node scripts/adapter-live-sweep.mjs [--out docs/adapters/live-status.json] [--limit 10] [--concurrency 8]
 *   node scripts/adapter-live-sweep.mjs --cli ./edgefetch [--out docs/adapters/live-status.json] [--concurrency 8]
 */
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { existsSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const execFileAsync = promisify(execFile);

const BOT_BLOCK_SHELL_RE = /\b(?:access denied|request blocked|attention required|verify you are human|enable javascript and cookies|request for access|please complete the security check|too many requests|pardon our interruption|radware page|shieldsquare|captcha-delivery|datadome)\b/i;

export const RAW_API_URL_RE = /(?:\/api\/|\.(?:json|xml|rss|atom|csv)(?:$|[?#])|[?&]format=(?:json|xml|rss)(?:$|[&#])|^https?:\/\/(?:api\.|raw\.githubusercontent\.com\/))/i;

const ROBOTS_5XX_RE = /robots_unreachable[^]*HTTP\s*5\d\d/i;

const UPSTREAM_OUTAGE_PROBLEM_RE = /\b(?:http\s*50[234]|bad gateway|service unavailable|gateway timeout|timed out|timeout|connection reset|unexpected eof)\b/i;

export function pickProbeUrls(exampleUrls = []) {
  if (!Array.isArray(exampleUrls) || exampleUrls.length === 0) return [];
  const urls = [exampleUrls[0]];
  if (exampleUrls.length > 1 && RAW_API_URL_RE.test(exampleUrls[0])) {
    const htmlCandidate = exampleUrls.slice(1).find((u) => !RAW_API_URL_RE.test(u));
    if (htmlCandidate) urls.push(htmlCandidate);
  }
  return urls;
}

function clip(val, max = 140) {
  return String(val ?? '').replace(/\s+/g, ' ').trim().slice(0, max);
}

export function isUpstreamOutage(body) {
  if (!body || typeof body !== 'object') return false;
  if (body.outcome === 'relay_busy') return false;
  const isOk = body.ok === true || body.outcome === 'ok';
  if (isOk) return false;
  if (ROBOTS_5XX_RE.test(body.problem || '')) {
    return true;
  }
  if (
    body.blockedReason === 'robots' ||
    body.blocked?.reason === 'robots' ||
    body.error === 'robots' ||
    body.outcome === 'robots' ||
    /robots_disallowed|robots\.txt|robots_unreachable/i.test(body.problem || '')
  ) {
    return false;
  }
  if (
    body.waf ||
    body.cfMitigated ||
    body.outcome === 'blocked' ||
    body.outcome === 'challenge' ||
    body.outcome === 'rate_limited' ||
    body.blocked?.reason === 'challenge' ||
    body.blocked?.reason === 'rate_limited' ||
    body.error === 'challenge' ||
    body.error === 'rate_limited' ||
    /challenge|captcha|anti-bot/i.test(body.problem || '')
  ) {
    return false;
  }
  const status = Number(body.originStatus ?? body.status ?? 0);
  if (status === 502 || status === 503 || status === 504) return true;
  if (body.outcome === 'timeout') return true;
  if (UPSTREAM_OUTAGE_PROBLEM_RE.test(body.problem || '')) return true;
  return false;
}

export function buildDetail(body, extra = {}) {
  const detail = {
    outcome: clip(body?.outcome, 40),
    status: Number(body?.originStatus ?? body?.status ?? 0),
    extractorId: clip(body?.extractorId, 64),
    title: clip(body?.title, 100),
    problem: clip(body?.problem || body?.blockedReason, 140),
  };
  if (extra.upstreamOutage) detail.upstreamOutage = true;
  if (extra.probedUrl) detail.probedUrl = clip(extra.probedUrl, 240);
  if (extra.workingFallbackUrl) detail.workingFallbackUrl = clip(extra.workingFallbackUrl, 240);
  if (extra.recoveredViaFallbackUrl) detail.recoveredViaFallbackUrl = clip(extra.recoveredViaFallbackUrl, 240);
  return detail;
}

export async function evaluateAdapterProbes(meta, probeOne, { retryDelayMs = 3000, includeDiagnostics = false } = {}) {
  if (!meta.exampleUrls || meta.exampleUrls.length === 0) {
    const status = meta.authMode === 'key' || meta.authMode === 'page-key' || meta.requiresPageKeyOptIn ? 'needs_key' : 'broken';
    const detail = includeDiagnostics && status !== 'works'
      ? buildDetail({ outcome: 'no_example_url', status: 0, extractorId: '', title: '', problem: 'no exampleUrl' })
      : null;
    return { status, detail };
  }

  const probeUrls = pickProbeUrls(meta.exampleUrls);
  const probedSet = new Set(probeUrls);
  let status = 'works';
  let detail = null;

  for (const exampleUrl of probeUrls) {
    let res = await probeOne(exampleUrl);
    let curStatus = classify(meta, res, exampleUrl);
    if (curStatus === 'broken' || res?.outcome === 'relay_busy') {
      if (retryDelayMs > 0) await new Promise((r) => setTimeout(r, retryDelayMs));
      res = await probeOne(exampleUrl);
      curStatus = classify(meta, res, exampleUrl);
    }
    if (curStatus === 'works') continue;

    const primaryOutage = curStatus === 'broken' && isUpstreamOutage(res);
    const isRawApi = RAW_API_URL_RE.test(exampleUrl);
    const fallbacks = meta.exampleUrls.filter((u) => !probedSet.has(u) && RAW_API_URL_RE.test(u) === isRawApi);
    let workingFallbackUrl = '';
    let allOutages = primaryOutage;

    for (const candidateUrl of fallbacks) {
      probedSet.add(candidateUrl);
      const fbRes = await probeOne(candidateUrl);
      const fbStatus = classify(meta, fbRes, candidateUrl);
      if (fbStatus === 'works') {
        workingFallbackUrl = candidateUrl;
        allOutages = false;
        break;
      }
      if (!(fbStatus === 'broken' && isUpstreamOutage(fbRes))) {
        allOutages = false;
      }
    }

    if (workingFallbackUrl && primaryOutage) {
      if (includeDiagnostics) {
        detail = buildDetail(res, { probedUrl: exampleUrl, recoveredViaFallbackUrl: workingFallbackUrl });
      }
      continue;
    }

    status = curStatus;
    if (includeDiagnostics) {
      detail = buildDetail(res, {
        probedUrl: exampleUrl,
        upstreamOutage: curStatus === 'broken' && allOutages,
        workingFallbackUrl: workingFallbackUrl || undefined,
      });
    }
    break;
  }

  return { status, detail };
}

export function classify(meta, body, exampleUrl = '') {
  if (!body) return 'broken';
  const isOk = body.ok === true || body.outcome === 'ok';
  const status = Number(body.originStatus ?? body.status ?? 0);
  const md = (body.markdown || '').trim();
  const validIds = meta.validIds instanceof Set ? meta.validIds : new Set(meta.id ? [meta.id] : []);
  const probeText = `${body.title || ''}\n${md.slice(0, 1000)}`;

  if (/robots_unreachable/i.test(body.problem || '')) {
    if (ROBOTS_5XX_RE.test(body.problem || '')) {
      return 'broken';
    }
    return 'blocked_by_site';
  }
  if (ROBOTS_5XX_RE.test(body.problem || '')) {
    return true;
  }
  if (
    body.blockedReason === 'robots' ||
    body.blocked?.reason === 'robots' ||
    body.error === 'robots' ||
    body.outcome === 'robots' ||
    /robots_disallowed|robots\.txt/i.test(body.problem || '')
  ) {
    return 'robots';
  }
  if (
    body.waf ||
    body.cfMitigated ||
    body.outcome === 'blocked' ||
    body.outcome === 'challenge' ||
    body.outcome === 'rate_limited' ||
    body.blocked?.reason === 'challenge' ||
    body.blocked?.reason === 'rate_limited' ||
    body.error === 'challenge' ||
    body.error === 'rate_limited' ||
    /challenge|captcha|anti-bot/i.test(body.problem || '') ||
    ((!isOk || md.length < 600) && BOT_BLOCK_SHELL_RE.test(probeText))
  ) {
    return 'blocked_by_site';
  }
  if (
    isOk &&
    status >= 200 &&
    status < 300 &&
    validIds.has(body.extractorId) &&
    md.length >= 80 &&
    !isApiErrorOutput(md)
  ) {
    return 'works';
  }
  if (
    meta.authMode === 'key' ||
    meta.authMode === 'page-key' ||
    meta.requiresPageKeyOptIn ||
    hasPlaceholderKey(exampleUrl)
  ) {
    return 'needs_key';
  }
  if (status === 403 || status === 429 || BOT_BLOCK_SHELL_RE.test(probeText)) {
    return 'blocked_by_site';
  }
  return 'broken';
}

export function parseHeader(txt) {
  const id = (/^id:\s*(\S+)/m.exec(txt) || [])[1] || '';
  const validIds = new Set();
  if (id) validIds.add(id);
  for (const m of txt.matchAll(/^\s*(?:-\s*)?id:\s*["']?([a-z0-9][a-z0-9_-]*)["']?\s*$/gim)) {
    validIds.add(m[1]);
  }
  const authMode = (/^auth_mode:\s*(\S+)/m.exec(txt) || [])[1] || '';
  const requiresPageKeyOptIn = /^requires_page_key_opt_in:\s*true/m.test(txt);
  const mEx = /^exampleUrls:[ \t]*\r?\n((?:(?:[ \t]+-[ \t]+.*|[ \t]*#.*|[ \t]*)\r?\n?)+)/m.exec(txt);
  const exampleUrls = mEx
    ? [...mEx[1].matchAll(/^[ \t]+-[ \t]+["']?([^"'\r\n#]+?)["']?[ \t]*(?:#.*)?$/gm)]
        .map((m) => m[1].trim())
        .filter((u) => u.startsWith('https://'))
    : [];
  const dslMatch = /^dsl:\s*(\d+)/m.exec(txt);
  const dsl = dslMatch ? Number(dslMatch[1]) : 1;
  const hasHtmlRoutes = /^htmlRoutes:/m.test(txt);
  return { id, validIds, authMode, dsl, requiresPageKeyOptIn, exampleUrls, hasHtmlRoutes };
}

function hasPlaceholderKey(rawUrl) {
  return /YOUR_[A-Z0-9_]+|<[A-Z0-9_-]+>/i.test(rawUrl || '');
}

function isApiErrorOutput(md) {
  const trimmed = (md || '').trim();
  if (!trimmed) return false;
  const head = trimmed.slice(0, 1200);
  if (/passkey provided is invalid|invalid\s+(?:api[_\s-]?key|auth[_\s-]?key|passkey|token|credentials)|authentication\s+required|missing\s+api[_\s-]?key|\bunauthorized\b/i.test(head)) {
    return true;
  }
  // Reject job-listing outputs where every extracted role heading is just "Filter Results" sidebar chrome.
  if (/^#.*open roles?\b/im.test(head)) {
    const roleHeadings = [...trimmed.matchAll(/^###\s+(.+)$/gm)].map((m) => m[1].trim().toLowerCase());
    if (roleHeadings.length > 0 && roleHeadings.every((h) => h === 'filter results' || h === 'filters')) {
      return true;
    }
  }
  return false;
}

const isMain = Boolean(process.argv[1]) && resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isMain) {
  const args = process.argv.slice(2);
  if (args.includes('--self-test')) {
    const base = { id: 'demo', validIds: new Set(['demo']), authMode: 'pub', requiresPageKeyOptIn: false };
    const okMd = 'Valid extracted content '.repeat(6);
    assert.equal(classify(base, { ok: true, status: 200, extractorId: 'demo', markdown: okMd }), 'works');
    assert.equal(classify({ ...base, authMode: 'key' }, { ok: false, status: 401 }), 'needs_key');
    assert.equal(classify({ ...base, authMode: 'key' }, { ok: false, status: 403, problem: 'HTTP 403' }), 'needs_key');
    assert.equal(classify({ ...base, authMode: 'key' }, { ok: false, status: 403, outcome: 'challenge', cfMitigated: true, problem: 'Cloudflare challenge' }), 'blocked_by_site');
    assert.equal(classify(base, { ok: true, status: 200, extractorId: 'demo', title: 'Attention Required', markdown: 'Please complete the security check to continue. '.repeat(3) }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, status: 401 }), 'broken');
    assert.equal(classify(base, { ok: true, status: 200, extractorId: '', title: 'Radware Page', markdown: 'Blocked' }), 'blocked_by_site');
    assert.deepEqual(pickProbeUrls(['https://api.example.com/v1/items.json', 'https://example.com/items/1']), [
      'https://api.example.com/v1/items.json',
      'https://example.com/items/1',
    ]);
    assert.deepEqual(pickProbeUrls(['https://example.com/items/1', 'https://example.com/items/2']), ['https://example.com/items/1']);
    assert.equal(classify(base, { ok: false, outcome: 'robots', problem: 'robots_disallowed' }), 'robots');
    assert.equal(classify(base, { ok: false, outcome: 'stop', problem: 'robots_unreachable: /robots.txt returned HTTP 609' }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, outcome: 'stop', problem: 'robots_unreachable: /robots.txt returned HTTP 503' }), 'broken');
    assert.equal(isUpstreamOutage({ ok: false, outcome: 'stop', problem: 'robots_unreachable: /robots.txt returned HTTP 503' }), true);
    assert.equal(isUpstreamOutage({ ok: false, outcome: 'stop', problem: 'robots_unreachable: /robots.txt returned HTTP 609' }), false);
    assert.equal(classify(base, { ok: false, error: 'robots', blocked: { reason: 'robots' } }), 'robots');
    assert.equal(classify(base, { ok: false, error: 'challenge', blocked: { reason: 'challenge' } }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, error: 'rate_limited', blocked: { reason: 'rate_limited' } }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, outcome: 'challenge', status: 0, problem: 'Cloudflare challenge' }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, outcome: 'rate_limited', status: 0 }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, status: 403 }), 'blocked_by_site');
    assert.equal(classify(base, { ok: false, status: 429 }), 'blocked_by_site');
    assert.equal(
      classify(base, {
        ok: true,
        status: 200,
        extractorId: '',
        title: 'AZLyrics - request for access',
        markdown: 'Access denied from this network.',
      }),
      'blocked_by_site',
    );
    assert.equal(
      classify(base, { ok: true, status: 200, extractorId: 'generic', title: 'Some Page', markdown: okMd }),
      'broken',
    );
    const det = buildDetail({ outcome: 'challenge', status: 403, extractorId: '', title: 'Attention  Required', problem: 'cf-mitigated' });
    assert.deepEqual(det, { outcome: 'challenge', status: 403, extractorId: '', title: 'Attention Required', problem: 'cf-mitigated' });

    // Upstream outage detection and multi-exampleUrl fallback
    assert.equal(isUpstreamOutage({ ok: false, originStatus: 502, problem: 'HTTP 502' }), true);
    assert.equal(isUpstreamOutage({ ok: false, status: 504 }), true);
    assert.equal(isUpstreamOutage({ ok: false, outcome: 'timeout', problem: 'context deadline exceeded' }), true);
    assert.equal(isUpstreamOutage({ ok: false, outcome: 'relay_busy', status: 503 }), false);
    assert.equal(isUpstreamOutage({ ok: false, status: 404, problem: 'Not Found' }), false);
    assert.equal(isUpstreamOutage({ ok: true, status: 200, extractorId: 'generic' }), false);

    // 502 on primary + working secondary recovers cleanly as 'works'
    const recovered = await evaluateAdapterProbes(
      { ...base, exampleUrls: ['https://example.com/a', 'https://example.com/b'] },
      async (u) => (u.endsWith('/a')
        ? { ok: false, originStatus: 502, outcome: 'http_error', problem: 'HTTP 502 Bad Gateway' }
        : { ok: true, originStatus: 200, extractorId: 'demo', markdown: okMd }),
      { retryDelayMs: 0, includeDiagnostics: true },
    );
    assert.equal(recovered.status, 'works');
    assert.equal(recovered.detail?.recoveredViaFallbackUrl, 'https://example.com/b');

    // All exampleUrls returning 502 classifies as broken with upstreamOutage: true
    const allOutage = await evaluateAdapterProbes(
      { ...base, exampleUrls: ['https://www.bis.gov/about-bis', 'https://www.bis.gov/press-release/a'] },
      async () => ({ ok: false, originStatus: 502, outcome: 'http_error', problem: 'HTTP 502' }),
      { retryDelayMs: 0, includeDiagnostics: true },
    );
    assert.equal(allOutage.status, 'broken');
    assert.equal(allOutage.detail?.upstreamOutage, true);

    // 404 primary + working secondary stays broken and flags workingFallbackUrl for auto-heal promotion
    const stalePrimary = await evaluateAdapterProbes(
      { ...base, exampleUrls: ['https://example.com/old', 'https://example.com/fresh'] },
      async (u) => (u.endsWith('/old')
        ? { ok: false, originStatus: 404, outcome: 'http_error', problem: 'HTTP 404' }
        : { ok: true, originStatus: 200, extractorId: 'demo', markdown: okMd }),
      { retryDelayMs: 0, includeDiagnostics: true },
    );
    assert.equal(stalePrimary.status, 'broken');
    assert.equal(stalePrimary.detail?.upstreamOutage, undefined);
    assert.equal(stalePrimary.detail?.workingFallbackUrl, 'https://example.com/fresh');

    console.log('adapter-live-sweep self-test passed');
    process.exit(0);
  }

  const flag = (name) => {
    const i = args.indexOf(name);
    return i >= 0 && i + 1 < args.length ? args[i + 1] : '';
  };

  const outPath = resolve(flag('--out') || 'docs/adapters/live-status.json');
  const syncReadme = args.includes('--sync-readme');
  const cliBin = flag('--cli');
  const limit = Number(flag('--limit') || '0');
  const includeDiagnostics = args.includes('--include-diagnostics');
  const concurrency = Math.max(1, Math.min(16, Number(flag('--concurrency') || '8')));
  const hubUrl = (process.env.EDGEFETCH_URL || '').replace(/\/+$/, '');
  const token = process.env.CALLER_TOKEN || '';

  if (!cliBin && !hubUrl) {
    console.error('Set EDGEFETCH_URL (and optional CALLER_TOKEN) or pass --cli <path-to-edgefetch>.');
    process.exit(2);
  }

  const allowStaleCompiled = args.includes('--allow-stale-compiled');
  const adaptersRoot = resolve('internal/extract/adapters');
  const compiledPath = resolve('internal/extract/manifests/compiled.json');
  const yamlFiles = [];
  function walk(dir) {
    for (const ent of readdirSync(dir, { withFileTypes: true })) {
      const p = join(dir, ent.name);
      if (ent.isDirectory()) walk(p);
      else if (ent.name === 'adapter.yaml') yamlFiles.push(p);
    }
  }
  walk(adaptersRoot);
  yamlFiles.sort();
  if (!allowStaleCompiled && existsSync(compiledPath)) {
    const compiledMtime = statSync(compiledPath).mtimeMs;
    const staleFile = yamlFiles.find((p) => statSync(p).mtimeMs > compiledMtime + 1000);
    if (staleFile) {
      console.error(`Compiled manifest (${compiledPath}) is older than ${staleFile}. Run "node hub/scripts/compile-adapters.mjs" first (or pass --allow-stale-compiled).`);
      process.exit(2);
    }
  }

  async function probe(url) {
    if (cliBin) {
      try {
        const { stdout } = await execFileAsync(cliBin, ['scrape', '--json', url], {
          encoding: 'utf8',
          timeout: 30_000,
          maxBuffer: 8 * 1024 * 1024,
        });
        return JSON.parse(stdout);
      } catch (err) {
        const rawOut = (err.stdout || '').trim();
        if (rawOut) {
          try {
            const parsed = JSON.parse(rawOut);
            if (
              parsed &&
              typeof parsed === 'object' &&
              ('outcome' in parsed || 'status' in parsed || 'originStatus' in parsed || 'problem' in parsed || 'ok' in parsed)
            ) {
              return parsed;
            }
          } catch {
            // Fall through to structured error below.
          }
        }
        return {
          ok: false,
          outcome: err.killed ? 'timeout' : 'error',
          problem: clip(err.stderr || err.message || 'empty cli output', 180),
        };
      }
    }
    const headers = { 'content-type': 'application/json' };
    if (token) headers.authorization = `Bearer ${token}`;
    for (let attempt = 0; attempt < 2; attempt++) {
      try {
        const res = await fetch(`${hubUrl}/v1/scrape`, {
          method: 'POST',
          headers,
          body: JSON.stringify({ url, respectRobots: true, noCache: true }),
          signal: AbortSignal.timeout(45_000),
        });
        let json = {};
        try {
          json = await res.json();
        } catch {
          json = {};
        }
        if (res.status === 401 && json?.originStatus == null) {
          throw new Error('Hub authentication failed (HTTP 401)');
        }
        const originStatus = Number(json?.originStatus ?? json?.status ?? 0);
        const transient =
          res.status === 503 ||
          originStatus === 502 ||
          originStatus === 503 ||
          originStatus === 504 ||
          json?.outcome === 'timeout' ||
          /timeout|timed out|eof|reset/i.test(json?.problem || '');
        if (transient && attempt === 0) {
          await new Promise((r) => setTimeout(r, 2_000));
          continue;
        }
        if (res.status === 503) {
          return {
            ok: false,
            outcome: 'relay_busy',
            status: 503,
            problem: clip(json?.error || json?.problem || 'HTTP 503', 140),
          };
        }
        return json;
      } catch (err) {
        if (err instanceof Error && err.message === 'Hub authentication failed (HTTP 401)') {
          throw err;
        }
        if (attempt === 0) {
          await new Promise((r) => setTimeout(r, 2_000));
          continue;
        }
        return { ok: false, outcome: 'error', problem: String(err.message || err) };
      }
    }
  }

  async function preflightHub() {
    const headers = {};
    if (token) headers.authorization = `Bearer ${token}`;
    const res = await fetch(`${hubUrl}/agents`, {
      headers,
      signal: AbortSignal.timeout(15_000),
    });
    if (res.status === 401) {
      console.error('Hub authentication failed on GET /agents (HTTP 401)');
      process.exit(1);
    }
    if (res.status === 200) {
      const data = await res.json();
      const connected = Number(data?.connected || 0);
      if (connected < 1) {
        console.error('Hub preflight failed: 0 worker nodes connected');
        process.exit(1);
      }
      console.log(`Hub preflight OK: ${connected} node(s) connected`);
      return;
    }
    if (res.status === 403) {
      const health = await fetch(`${hubUrl}/health`, { signal: AbortSignal.timeout(15_000) });
      if (health.status !== 200) {
        console.error(`Hub preflight failed on GET /health (HTTP ${health.status})`);
        process.exit(1);
      }
      console.log('Hub preflight OK (/health; token lacks admin-read for /agents)');
      return;
    }
    console.error(`Hub preflight failed on GET /agents (HTTP ${res.status})`);
    process.exit(1);
  }

  if (!cliBin) {
    await preflightHub();
  }

  const today = new Date().toISOString().slice(0, 10);
  const list = limit > 0 ? yamlFiles.slice(0, limit) : yamlFiles;
  const metas = list.map((file) => parseHeader(readFileSync(file, 'utf8'))).filter((m) => m.id);

  const results = new Array(metas.length);
  let cursor = 0;

  async function worker() {
    while (true) {
      const idx = cursor++;
      if (idx >= metas.length) return;
      const meta = metas[idx];
      const { status, detail } = await evaluateAdapterProbes(meta, probe, {
        retryDelayMs: 3000,
        includeDiagnostics,
      });
      results[idx] = { id: meta.id, status, detail };
    }
  }

  await Promise.all(Array.from({ length: Math.min(concurrency, metas.length) }, () => worker()));

  const summary = { works: 0, needs_key: 0, blocked_by_site: 0, robots: 0, broken: 0 };
  const adapters = {};
  let keyedDeclared = 0;
  let pageKeyDeclared = 0;
  let keyedWorks = 0;
  let keyedBlocked = 0;
  for (let i = 0; i < metas.length; i++) {
    const isKey = metas[i].authMode === 'key';
    const isPageKey = metas[i].authMode === 'page-key' || metas[i].requiresPageKeyOptIn;
    if (isKey) keyedDeclared++;
    if (isPageKey) pageKeyDeclared++;
    const { id, status, detail } = results[i];
    if (isKey || isPageKey) {
      if (status === 'works') keyedWorks++;
      else if (status === 'blocked_by_site') keyedBlocked++;
    }
    summary[status]++;
    const entry = { status, checkedAt: today, liveTested: status === 'works' };
    if (includeDiagnostics && detail) entry.detail = detail;
    adapters[id] = entry;
  }

  const keyedBlockedNote = keyedBlocked > 0 ? `, and ${keyedBlocked} hit upstream WAF challenges as blocked_by_site` : '';
  const out = {
    checkedAt: today,
    total: Object.keys(adapters).length,
    methodology: {
      runner: 'scripts/adapter-live-sweep.mjs',
      passCriteria:
        "Each adapter is probed against its first exampleUrl (plus its first user-facing HTML exampleUrl when exampleUrls[0] is a raw API/feed endpoint) through EdgeFetch with robots.txt enabled and default keyless settings (no API keys, page-key opt-in off). " +
        "Classification order matches classify(): first 'robots' (disallowed by robots.txt) and explicit anti-bot/challenge/rate-limit/robots_unreachable responses ('blocked_by_site') are checked before 'works' and 'needs_key'; " +
        "next 'works' requires HTTP 2xx, body.extractorId matching adapter.id or one of its declared route IDs, >= 80 chars of Markdown, and no API auth error or filter-sidebar-only output across all probed URLs; " +
        "next 'needs_key' covers auth_mode: key/page-key, requires_page_key_opt_in, or a placeholder key (these are fixture-tested in CI and not live-tested against upstream APIs without a user-supplied key or opt-in page key); " +
        "finally remaining HTTP 403/429 or bot-block shell responses classify as 'blocked_by_site', and anything else as 'broken'.",
      authModeReconciliation:
        `${keyedDeclared} adapters declare auth_mode: key and ${pageKeyDeclared} declare page-key behavior; ` +
        `${summary.needs_key} report needs_key in the strict keyless sweep (fixture-tested only, not live-tested against upstream APIs without a user-supplied key or opt-in page key; ${keyedWorks} keyed/page-key adapters also expose keyless public routes that passed live as works${keyedBlockedNote}).`,
    },
    summary,
    adapters,
  };
  writeFileSync(outPath, `${JSON.stringify(out, null, 2)}\n`);
  console.log(`Wrote ${out.total} adapter probe results to ${outPath}`, summary);
  if (syncReadme) {
    const readmePath = resolve('README.md');
    let readme = readFileSync(readmePath, 'utf8');
    readme = readme.replace(
      /\b\d+\/\d+ site adapters verified keyless \([^)]+\)/,
      `${summary.works}/${out.total} site adapters verified keyless (${today} two-URL live sweep; ${summary.needs_key} keyed, ${summary.blocked_by_site} WAF-challenged, ${summary.robots} robots, ${summary.broken} broken)`,
    );
    readme = readme.replace(
      /In the \d{4}-\d{2}-\d{2} [^\n]*?\(\[`docs\/adapters\/live-status\.json`\]\(docs\/adapters\/live-status\.json\)\), \*\*\d+ of \d+\*\* declarative YAML adapters fired directly keyless out of the box \([^\n]*?\)\./,
      `In the ${today} two-URL live sweep ([\`docs/adapters/live-status.json\`](docs/adapters/live-status.json)), **${summary.works} of ${out.total}** declarative YAML adapters fired directly keyless out of the box (\`extractorId\` matching \`adapter.id\` or a declared route ID, HTTP 2xx, non-error output; **${summary.needs_key}** required a user-supplied API key or opt-in page-key setting and are fixture-tested only; **${summary.blocked_by_site}** returned upstream anti-bot/WAF challenges or rate limits; **${summary.robots}** robots-disallowed; **${summary.broken}** broken).`,
    );
    writeFileSync(readmePath, readme);
    console.log(`Synchronized README.md adapter counts (${summary.works}/${out.total}, ${today})`);
  }
}
